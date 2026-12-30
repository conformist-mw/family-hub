# Architecture

Reference for how this codebase is organized, what it deploys to, and where
to look when picking it back up after a break.

## Stack

- Go (`net/http`, `html/template`)
- SQLite via `modernc.org/sqlite` (pure Go, no CGO) — the binary stays
  statically linkable into `distroless/static`
- `pressly/goose` migrations, embedded into the binary
- `gopkg.in/telebot.v4` for the Telegram bot
- `google.golang.org/genai` (Gemini) to parse appointments out of free text
- the OpenAI chat-completions protocol, spoken over plain `net/http`, to
  recognise a dish from a photograph and to suggest new dishes once a week —
  Gemini serves that protocol too, so which model looks at the plate (and
  pitches the dishes) is three environment variables, not a code path
- `joho/godotenv` to load `.env` in local development

## Domain model

- **`persons`** — anyone attending (kids or adults). `kind = child|adult`.
- **`enrollments`** — one course one person attends. Owns `name`,
  `description`, `billing_type` (`per_lesson` | `monthly`), `current_price`,
  `low_threshold`, `active`. Identity is the row `id`; the `name` is not
  unique by design — two "Гимнастика" for different people coexist,
  distinguished by `description`. `attendance_mode` (`per_session` |
  `exceptions_only`) gates reminders only, never money: a school with a fixed
  monthly fee owes the same amount either way, so it is not asked every
  evening whether a lesson happened, while its schedule stays for the calendar
  and the forecast. `payment_instructions` is free text (payee, IBAN,
  reference) carried into the payment reminder; it never reaches the ICS feed.
  `payment_notice_min` is how long before money is due to say so, in minutes.
  What it counts down to depends on the billing type — the next lesson nothing
  covers, or the last day of the paid period — and the form takes it as a
  number plus a unit, because the same question is answered in hours for a
  lesson and in days for a pass. `0` means never. For monthly courses it also
  owns the yellow badge, which leaves `low_threshold` meaning one thing again:
  lessons remaining, per-lesson courses only.
- **`regular_slots`** — weekly schedule of a course (weekday + time). Used
  by the bot to drive evening reminders.
- **`visits`** — one attendance event: `date`, `status`
  (`done` / `rescheduled` / `cancelled` / `skipped`), `comment`. One visit
  per enrollment per date, enforced by a UNIQUE index.
- **`payments`** — money in, of one of three `kind`s. A `course` payment is
  either prepaid lessons (`lessons_paid`) or a monthly pass (`covers_from` +
  `covers_until`). The transfer date and the period bought are separate facts
  and both are reported: September's school fee paid on 28 August counts in
  August on the "по місяцях" chart and in September on "за оплачені періоди".
  The payment form takes a month, not two dates, so a coverage range is always
  exactly one calendar month — otherwise a September-to-December payment would
  land wholly in September. A course paid ahead of the period it buys is not an
  empty balance (`Balance.PrepaidFrom`); the badge reads "з 01.09" rather than
  red.

  An `extra` is the third kind: money the course asked for that buys neither —
  a kimono, a kit, a grading fee, a trip — named by a free-text `label`. It is
  visible everywhere money is reported (the payment list, the dashboard, every
  `Stats` total, the audit ledger) and **deliberately invisible to the
  balance**. Nothing special enforces that: an extra carries neither
  `lessons_paid` nor a coverage range, and every query that feeds a balance
  already filters on those being present — `store.go` (lessons sum,
  `coveragePeriods`), `audit.go` (opening balance), `audit.RemainingPacks`,
  `audit.BuildLedger`. Two queries whose subject really is packs of lessons
  filter on the kind instead: `PaymentsForEnrollment` and `LastPaymentDate`,
  the latter so buying a kimono does not move where the audit ledger opens.
  In the ledger an extra is its own row kind and its total is reported apart
  from `Summary.PaidAmount`, which pairs with a lesson count.

  The shape of an extra (no lessons, no coverage, a non-empty label) is
  enforced in `payments.Form.Parse` — the single door both surfaces write
  through — and not by a `CHECK` such as `CHECK (kind IN (...))`:
  the invariant here is more than a list of allowed values, and SQLite cannot
  drop a `CHECK` without rebuilding the table. `Form.Parse` also sets `kind`
  on the course path rather than leaning on the column default, and the store
  normalises an empty one — a default stops applying the moment a query names
  the column, which both writes do.
- **`billing_reminders`** — which coverage endings the bot has already warned
  about, keyed `(enrollment_id, covers_until)`. See Bot.
- **`trainers`** + **`trainer_absences`** — who teaches a course
  (`enrollments.trainer_id`, nullable) and their date-range absences
  (vacation / sick / other, both bounds inclusive). While an absence covers
  today, the bot stays silent for that trainer's enrollments and the ICS
  feed drops their occurrences — the enrollment itself stays active. A
  trainer is created on the fly from the enrollment form's free-text field;
  absences are managed on `/trainers`.
- **`appointments`** — one-off events, the second domain of the app
  (orthodontist, manicure, doctors). `title`, `person` (free text, not a FK to
  `persons`: it can be a guest or "обоє"), `location`, `starts_at` and optional
  `ends_at` as naive local `2006-01-02T15:04`, `status`
  (`planned` / `done` / `cancelled`), `note`, and `raw` — the message the parse
  came from. `cost` is optional money — NULL means nobody wrote it down, `0`
  means it was free — and `cost_prompt_msg_id` is the notify-chat message that
  asked for it (see Bot). `ha_uid`/`ha_synced_at` are an unused outbox for a future push
  exporter; `deleted_at` is a soft delete, so the row survives long enough for
  such an exporter to issue a calendar delete. Nothing links appointments to
  enrollments — they are deliberately independent.
- **`reminders`** — a recurring chore, the third domain: what it is, and
  nothing about when. `title`, `person` (decorative free text like the
  appointment one, routing nothing), `duration_min` for the calendar event,
  `active`, `note`, `deleted_at`. `active_since` is the floor for the
  catch-up backfill — without it, switching a chore back on after a month's
  pause would invent a month of "you forgot" rows for exactly the time it was
  deliberately off.
- **`reminder_rules`** — how a chore repeated, and from when. A *list* of
  versions per reminder, each with `valid_from_at` (inclusive, a datetime),
  `dtstart` and a full RFC 5545 `rrule`. `dtstart` fixes both the time of day
  and the phase of any `INTERVAL` — "every two weeks" is undefined without it.
  `valid_from_at` is a datetime and not a date so a version made "from today"
  at 10:00 cannot claim today's 08:00 occurrence, which already happened under
  the old one.
- **`reminder_occurrences`** — what actually came due: `due_at` (local wall
  clock, to the minute), `status` (`pending` / `done` / `skipped`), `done_at`,
  `done_by`, and `rule_id` recording which version produced it. Identity is
  `UNIQUE(reminder_id, due_at)` — the whole instant, not the date, because a
  full RRULE can put two occurrences on one day (`BYHOUR=8,20`).
- **`log_entries`** + **`log_entry_tags`** — the chronicle (`/log`): something
  done on a day, written down so it is not forgotten — the generator refuelled
  at 151.7 engine hours, a filter changed. What used to go to Telegram's Saved
  Messages. An entry is a `date` and free `text` and nothing more structured:
  what is worth recording varies too much for columns. Tags group entries for
  looking back and live in their own table so a filter is an index lookup; they
  are stored normalised by `model.ParseTags` (lower case, no `#`, one word —
  spaces separate tags, so `#генератор #газ` and `генератор, газ` are the same
  two). Web only; nothing else reads it.

The schema reflects deliberate choices after a model review (see
`review/model_review.md`): no separate `activities` dictionary, no
`offerings` hierarchy, no `pricing_terms`. Each payment row keeps its own
amount, so spend reports are exact even when the unit price changed
mid-month. Price changes are reflected by editing
`enrollment.current_price`; historical rows stay as they were.

### The utilities half

Household bills, merged in from a separate app (`home-meters`) — see the
cutover section in `DEPLOY.md` for how the data arrived and what deliberately
did not.

- **`addresses`** — a property bills are paid for ("Дім", "Тьоща"). Nothing to
  do with `appointments.location`, which is where you go to see a dentist.
  `area` exists for tariffs charged per square metre, and `currency` is a code
  shown through `model.CurrencySymbol` — the one place in the app where a
  currency is stored rather than assumed.
- **`tariffs`** — a price list, global rather than per-service, because the same
  gas tariff serves both properties. Carries *how* it is calculated, not just
  the price: `kind` is `meter` | `meter_zoned` | `flat`, and that decides which
  of `rate1`/`rate2`/`unit` mean anything.
- **`utilities`** — one billed service at one property, "Електрика в Домі".
  Not called a service: in an app that also has trainers and courses, the bare
  word names nothing. `current_tariff_id` is what the *next* reading will use.
  `icon` is the emoji every list shows; `color` is seen only on
  `/meters/report`.
- **`readings`** — one month of one utility. `tariff_id` is the tariff that
  applied **then** and is never re-read: change the price today and every past
  month keeps the number it was actually billed at, the same reason
  `reminder_rules` is a list of versions rather than one mutable row. Which is
  also why a tariff's arithmetic (`kind`, `unit`, the rates) locks as soon as a
  reading has been priced by it, while its name, comment and `active` flag stay
  editable — archiving a superseded price is the normal thing to do, and
  production is full of archived tariffs that still carry history.
- `UNIQUE (utility_id, period, tariff_id)` is three columns deliberately. The
  month a meter is replaced carries two readings — the final one on the old
  meter and tariff, the first on the new — and a two-column key would have made
  that month unrecordable. The data carried over contains three such months, so
  every total SUMs a month's readings rather than taking one.
- `model.ComputeAmount` prices a reading against a tariff and clears every
  field the kind does not use, so a reading moved from a zoned tariff to a flat
  one does not keep half of its old arithmetic.

### The kitchen

What the family eats, for the morning menu and the cooking log — see "The
menu" under Bot for why these live here rather than in Mealie.

- **`dishes`** — something put on the table, named as the family names it.
  Unique by `name_key`, a normalised name computed in Go (`store.NameKey`),
  because SQLite's `lower()` folds only ASCII and "Борщ" and "борщ" would be
  two dishes. `meal` (`lunch` | `dinner` | `any`) and `days` (`any` |
  `weekend`) decide when the menu may offer it; `status` (`active` |
  `proposed` | `rejected`) is how a dish the model suggested lives in the same
  table as the family's own; `note` is the model's one-line pitch.
- **`meals`** — one dish at one meal of one day, `planned` or `eaten`, with
  `who` and `leftover`. `UNIQUE(dish_id, date, meal)` is the double-write
  guard: the morning tap, the evening answer and the photo of the plate all
  land on the same row.
- **`menu_messages`** — one row per day's morning menu: where it was posted,
  and `shown`, every dish the day offered per meal, shuffles included.
- **`evening_messages`** — one row per day's evening check: where it was
  posted, and `away`, the meals answered «Не вдома». That answer writes no
  meal row, and the check is now redrawn from the server (see the menu), which
  cannot read a message's keyboard back.

## Repository layout

```
cmd/
  server/      # web + bot process
  migrate/     # the schema step the deploy runs before touching the container
  add-dish/    # one dish into the catalogue from the command line (combinations)
internal/
  db/          # sql.Open + embedded goose migrations
  model/       # plain structs and constants
  store/       # repository layer (one file per concern)
  agenda/      # what is happening today: lessons + appointments + chores, one day for every surface
  audit/       # reconciliation: ledger, forecast, text, and the page both surfaces show
  web/         # http handlers, templates, static
  mini/        # Telegram Mini App: JSON API + Preact/htm frontend under /mini
  appointments/# appointment write rules, shared by web and mini
  payments/    # payment write rules and the group message, shared by web and mini
  schedule/    # weekly-slot write rules, shared by web and mini
  valid/       # the field-level validation error both write layers return
  bot/         # telebot.v4 wrapper, command handlers, scheduler, callbacks
  parse/       # Gemini client: free text -> appointments (and a bare datetime)
  dish/        # model client: photo of a plate -> which dishes; weekly new-dish suggestions; /menu day menus
  menu/        # which dishes the morning menu offers (pure: rotation, shown, 🆕)
  kitchen/     # the menu against the store, and the plan/eaten write path the Mini App and web share
  ics/         # the VCALENDAR feed HA polls
  moodle/      # the school's Moodle: client, grades sync, the week's graded quizzes
data/          # local SQLite (gitignored)
```

## Worlds

The app is a hub and four worlds, not one flat site. A single row of eight
links already mixed the daily (Баланс, Заняття) with the reference (Курси,
Тренери), and the four utilities screens could not be added to it at all.

- `/` is the hub: what is happening today, across everything — today's lessons,
  appointments and chores in one time-ordered list, then what comes after it.
  The day is built by `internal/agenda` and the Mini App's home screen shows
  the same one, so the two surfaces cannot answer "what is today" differently.
  Chores stop at today: a daily one projected over a week would crowd the
  lessons out of "what is coming", and the Справи screen is the forward view of
  the rules. **No utilities status here.** The hub answers "what now", and a
  month's bills are not a now.
- `/appointments` and `/reminders` sit in the header beside it rather than
  inside a world. They are not a domain you administer; they are what is
  happening.
- `/lessons/*`, `/meters/*`, `/kitchen/*` and `/stats/*` are the four worlds. The header
  picks one, the second row picks a page inside it. `pageData.Space` is derived
  from `Active` through `spaceOf` (`render.go`) rather than passed, because a
  page's world is a property of the page, not of the request that reached it —
  passing it would have meant editing two dozen `render` calls to restate
  something every one of them already implies.
- The Mini App has the same two tiers: a `space` above the `tab`, with the hub
  as a space like any other, so there is one kind of navigation rather than a
  top-level list plus a separate notion of a world. Only spaces with screens
  appear; the utilities world has none there yet, and no flag stands in for it.
- The pre-worlds URLs (`/visits*`, `/payments*`, `/enrollments*`, `/trainers*`)
  redirect by prefix, keeping tail and query: `301` for a GET bookmark, `308`
  for anything else, because a `301` lets a browser retry a POST as GET and
  turn a form submitted from a stale-but-open page into a silent no-op.

## Web

- `cmd/server/main.go` boots: loads `.env`, opens DB, runs migrations,
  optionally creates a Bot, registers the HTTP mux, starts the server.
- Routes (see `internal/web/router.go`):
  - `/` — the hub: what is happening today, across every world
  - `/lessons` — balance dashboard, and the Заняття world's landing page
  - `/lessons/visits`, `/lessons/visits/new`, `/lessons/visits/{id}/edit`, …
  - `/appointments`, `/appointments/new`, `/appointments/{id}/edit`,
    `POST /appointments/{id}/delete` (soft) — the hands-on side of what the bot
    captures: the list puts upcoming first and dims the past, the form owns
    location/note/status/cost which free-text capture never sets — including
    filling in an amount long after the visit
  - `/lessons/payments`, `/lessons/payments/new`, …
  - `/lessons/enrollments`, `/lessons/enrollments/{id}/edit` (price, threshold,
    schedule, trainer)
  - `/lessons/enrollments/{id}/audit` — reconciliation ("сверка") for one course:
    a visits+payments ledger with a running balance over a period (since
    last payment / this month / all time / custom), a forecast of upcoming
    lessons (grey; unpaid ones flagged with the top-up amount; trainer
    absences excluded), copy-as-text, and "send to group" via the bot
    (`POST .../audit/send`). The ledger, the forecast and the assembly of
    the whole view live in `internal/audit`, shared with the Mini App's
    Звірка screen, so the two cannot disagree about what a period means; the bot
    is reached through the small `web.Notifier` interface (`NotifyText` for
    this button, `NotifyHTML` for the appointment notifications below), so
    `internal/web` never imports telebot and the button hides when the bot
    is off.
  - `/lessons/trainers` — trainers with their absences; add/delete an absence
  - `/kitchen` — the Кухня world: a journal of what was eaten, two weeks a
    page (`?to=` pages back), a day per card, a meal's plan shown in grey while
    nothing is eaten, the days ahead listed once they have a plan.
    `/kitchen/meals/{date}/{meal}` records what was eaten (today or earlier)
    and `/kitchen/menu/{date}` makes a day's menu (today through a week
    ahead), both meals in one form. They are plain forms — a checkbox per
    dish, the usual ones first, the rest of the catalogue behind a filter —
    and write through `kitchen.Recorder`, the Mini App's own write path, so a
    meal saved at a desk redraws the bot's messages and announces the finished
    day exactly as one saved on a phone. Today's menu offers what the morning
    message showed; another day gets fresh picks, not remembered. `🔀` posts
    the same form and re-renders it with every tick kept, the suggestions on
    screen carried as hidden fields. A name typed in «Інша страва» is created
    as typed: the desk has no model to read it through
  - `/stats` — the Статистика world's landing page: each world's totals side by
    side. Only Заняття has figures so far; the utilities row joins it when its
    statistics exist rather than standing as an empty promise
  - `/stats/lessons` — totals (month/year/all time) and CSS bar charts by
    month, by person, by course
  - `/visits*`, `/payments*`, `/enrollments*`, `/trainers*` — the pre-worlds
    addresses, redirected under `/lessons` by prefix (`movedToLessons`) so the
    nested routes need no second copy of the route table. Tail and query are
    kept; `301` for a GET bookmark, `308` for anything else, because a `301`
    lets a browser retry a POST as GET and turn a form submitted from a
    stale-but-open page into a silent no-op
  - `/calendar.ics` — one feed for HA's Remote Calendar: weekly RRULE events
    per lesson slot (with EXDATE holes for trainer absences), all-day absence
    events titled by the active courses they cancel (the trainer's name only
    when there are none), one VEVENT per appointment (from 30 days back, non-cancelled), and
    one VEVENT per reminder occurrence (−30…+90 days; closed ones stay, marked
    `✓` for done and `✗` for skipped). UIDs are `slot-N` / `absence-N` /
    `appointment-N` / `reminder-N-<yyyymmddThhmm>`, all suffixed `@familyhub`.
    A reminder's uid carries the whole instant rather than the date, because a
    full RRULE can put two occurrences on one day. Calendars key on the uid, so
    it must stay stable. Token-guarded via `ICS_TOKEN`.
  - `/static/…`, `/healthz`
- Templates and static assets are embedded into the binary
  (`//go:embed`), so the image carries everything except the SQLite file.
- Mobile-friendly: native HTML5 `<input type="date">`, quick-pick chips
  for frequent courses and recent comments, status pills, responsive CSS.
- Auth in production is provided by `tinyauth` via the Traefik forward-auth
  middleware `auth-chain@file`; the app itself has no login. It learns who
  signed in from the headers the middleware sets — `WEB_IDENTITY_HEADERS`,
  defaulting to tinyauth's `Remote-Name,Remote-User,Remote-Email`. Every name
  in that list must also appear in the middleware's `authResponseHeaders`,
  which is what makes Traefik overwrite it instead of passing the browser's
  own value through.

## Mini App

- `internal/mini` serves everything under one prefix: `/mini` is a data-free
  shell, `/mini/assets/*` its JS and CSS, `/mini/api/*` the JSON it talks to.
  One prefix means Traefik needs exactly one oauth bypass rule.
- **Auth is per request, not a session.** Telegram's signed `initData` travels
  as `Authorization: tma <initData>`; the server recomputes the HMAC (secret
  derived once at startup), checks `auth_date` freshness, then checks the
  Telegram **user** id against `TELEGRAM_MINI_USERS`. No cookie: on Telegram
  Web and Desktop the app runs in a cross-site iframe where a `SameSite=Lax`
  cookie is never sent. No ambient credential also means no CSRF surface, so
  `/mini/*` deliberately does not pass through web's `csrfGuard`.
- `TELEGRAM_MINI_USERS` is **users**, not chats — `TELEGRAM_ALLOWED_CHATS`
  lists chats including the family group, while a Mini App authenticates the
  individual who tapped it. Empty means nobody.
- All received `initData` fields except `hash` join the check string,
  **including `signature`**. Widely repeated advice says to strip both; that
  describes Telegram's separate Ed25519 flow and rejects every real payload.
- Without `TELEGRAM_BOT_TOKEN` the routes are not mounted at all — the HMAC is
  keyed by it, so there is nothing to verify against.
- `MINI_DEV_USER` accepts unsigned requests locally so screens open in a plain
  browser. It is honoured only while `TELEGRAM_WEBHOOK_URL` is empty, which
  production always sets, and the id must still be on the allowlist.
- Frontend is Preact + htm as one vendored ES module — no build step, no
  `package.json`, embedded with `//go:embed` like the web assets. Assets are
  served `no-store` and their URLs carry `?v=<process start>`: without an
  explicit header Cloudflare and friends cache `.js` for hours, and a deployed
  change simply never arrives.
- Write rules live above the store in `internal/appointments`,
  `internal/schedule` and `internal/payments`, shared with the web form so the
  two surfaces cannot drift on what a valid appointment, slot or payment is.
  `store.UpdateSlot` moves a slot rather than delete-and-recreate: the ICS uid
  is `slot-<id>`, and calendars key on it.
- Screens: Головна (today, what comes next, balances, recent payments), Записи
  (upcoming list, read card, edit form), Заняття (courses, their editable schedule,
  recording a payment against one, and its reconciliation), Справи (recurring
  chores: what is still open, what is coming, and the rule behind each), Кухня
  (the last week of meals and the picker that records one).
- **Кухня's picker records several dishes for one meal at once** (`GET`/`PUT
  /mini/api/meals/{date}/{meal}`). It exists because a Telegram keyboard
  answers one dish per tap: the evening check closed the meal on the first
  one, so yesterday's mash with a different salad could not be said there.
  The `PUT` carries the whole set — ticked dish ids plus names typed into the
  search that the catalogue lacks — and `store.SetEaten` makes the meal's
  eaten rows exactly that set in one transaction, every dish through the same
  `recordEatenTx` the photo and the evening check use: a plan is confirmed
  rather than doubled, a proposal eaten becomes active, and a dish eaten the
  day before is marked a leftover. New names go through `EnsureDish` first,
  outside that transaction, so a retry finds the dish by name. The picker
  opens with the plan, yesterday's pot and the most-eaten dishes as chips;
  the rest of the catalogue (all but the rejected) is searched in the
  browser, since it is a few dozen names. A future date is refused. The
  evening check links here per meal with `?startapp=meal_<date>_<meal>`,
  which the app reads as `start_param` and routes to that picker.
- Cancelled visits stay in the Записи list, dimmed, and the card cancels or
  restores one with a single button (`PUT /mini/api/appointments/{id}/status`,
  status only). A visit called off on the day is a phone action, and deleting
  the row to say so would lose it.
- Головна opens on the day from `internal/agenda` — the same day the web hub
  shows, with every string rendered server-side. Nothing in the frontend
  formats a time or names a weekday: two implementations of "Ср 16:00" is how
  the phone and the browser would start telling different stories about one
  day. Rows already answered keep their place with their label rather than
  disappearing, because a row that vanishes once marked cannot be told from one
  nobody has answered yet. The day is the one block on that screen
  carrying the accent — a band with the date on it, rather than a fourth white
  card under a fourth grey heading — because everything below it (what is
  coming, the courses, the last payments) is reference and this is the part
  being lived. The date is on the band and nowhere else; a screen title plus a
  section called "Сьогодні" named the same day twice.
- The Справи screen answers the daily question first — what is still open —
  and lists the chores themselves below it. Managing a rule is rare; closing
  this morning's item is what happens every day. Whether an occurrence can be
  closed is decided by the server (`canMark`), not the browser, so the rule
  that a future occurrence cannot be marked lives in one place.
- A rule is shown as words («раз на 2 тижні, сб»), never as the stored RRULE.
  The raw text appears in exactly one place, the form field where a rule is
  edited or pasted. What the describer cannot express — a positional day like
  `BYDAY=2SU` — is called «за власним правилом» rather than described wrongly:
  a half-right sentence reads as a bug.
- A payment is written under its course (`POST
  /mini/api/courses/{id}/payments`), never by picking one from a list: the
  course is already decided by the card that was tapped. Which question the
  form asks — how many lessons, or which month — follows the enrollment's
  billing type, and the server re-derives it from the enrollment rather than
  trusting the body. Months are four chips (previous through two ahead), not
  an `<input type="month">`, which iOS renders as a bare text box.
- Editing and deleting a payment are keyed by the payment instead
  (`PUT`/`DELETE /mini/api/payments/{id}`), reached by tapping a row in
  Останні оплати — the one editable thing on an otherwise read-only home
  screen, because a wrong amount is noticed while reading that list. The
  course a payment belongs to is not editable from a phone: the update takes
  it from the stored row, and moving a payment between courses stays on the
  web. The row carries the form's values as well as its display strings, so
  the editor opens filled without a second request. The delete is a hard one —
  `payments` has no `deleted_at`, and a row still in the table is still in the
  balance.
- Звірка (`GET /mini/api/courses/{id}/audit`) is the web reconciliation on a
  phone: the same three presets plus a custom period, the ledger as rows rather
  than a table, and the forecast when the period reaches past today. Every
  string is formatted server-side — summary and forecast arrive as ready-made
  lines, so the client only picks a period and renders. A rejected period does
  not blank the screen: the default one is returned with a `notice` saying
  why (which is not the API error contract — the payload is valid). The screen
  also copies the text version and posts it to the family group
  (`POST .../audit/send`), which rebuilds the reconciliation from the period
  instead of trusting a body — what reaches the group is the app's answer.
  That is the one action needing the bot rather than the database, so it
  answers `bot_off` (503) when there is none and `canSend` tells the screen to
  hide the button. `mini.Config.Notifier` therefore carries both modes: HTML
  for the write notifications, plain text for this.
- The visit form fills «Що» and «Хто» from chips (`GET /mini/api/suggestions`)
  — the titles and the people this family actually books, most-used first,
  counted over the visits still in the table. Both fields stay free text: a
  visit can be for a grandmother or be called something nobody has booked
  before. The people list keeps the whole household behind the frequent names,
  because the first dentist visit is booked for whoever has never had one; the
  same list also fills the field's `<datalist>`. Ordered by use rather than by
  recency, the way the payment form's labels are: a course of six-weekly
  appointments must survive a month of one-off ones.
- The date field keeps the native picker and spells the chosen date out under
  it ("14 серпня 2026", `dateLong` in `api.js`). A native `<input type="date">`
  renders in whatever order the OS regional settings say — `mm/dd/yyyy` on a
  US-configured Mac — and the page cannot change that, so `10/08` is a reading
  ambiguity a written-out month simply does not have. It submits ISO either
  way; this is display only.

## Utilities: no domain service, and no events

`internal/appointments` and `internal/payments` exist because a write rule and
a group message have to be identical across two surfaces. The utilities world
has no equivalent package, and that is a decision rather than an omission: with
the automatic messages gone there is no domain logic left to hold. The
arithmetic is `model.ComputeAmount`, the month's rollup is a store query, and
composing the chat text is a dozen lines beside the handler. A package with one
function in it is a layer, not a boundary.

The old app posted two automatic messages per property per month. Neither
survived:

- *everything is entered* said what a closed chore already says. Chore #5
  carries its own reminders, the evening nag, and the record of whether it was
  actually done — which is why the old scheduler did not move with the data.
- *everything is paid* had to be re-checked from two places, writing a reading
  and toggling paid, and a forgotten second call meant it would never fire at
  all.

Both are one button on the month view, which sends any month rather than only
the one that happened to complete itself while the app was watching. Nothing is
recorded about what was sent: pressing the button is the decision, and pressing
it twice is a decision too. `utility_deliveries` was dropped in migration 0009
for exactly that reason.

## Bot

- `internal/bot` wraps `telebot.v4`.
- Two transport modes:
  - **Long polling** when `TELEGRAM_WEBHOOK_URL` is empty (local dev).
  - **Webhook** when `TELEGRAM_WEBHOOK_URL` is set (production).
- Webhook path is a **secret** held in SOPS (`family_hub_webhook_path`),
  composed into both `TELEGRAM_WEBHOOK_URL` and the Traefik
  `PathPrefix` of the bypass router. Telegram's
  `X-Telegram-Bot-Api-Secret-Token` header is the second layer.
- Allowlist via `TELEGRAM_ALLOWED_CHATS` (comma-separated chat IDs).
  Unknown chats receive a short "доступ запрещён".
- Commands: `/start`, `/help`, `/balance`, `/stats`, `/add` (lessons),
  `/visit`, `/week`, `/list` (appointments), `/app` (Mini App) and, when
  Moodle is configured, `/grades` and, with the week anchor, `/review` and —
  with the report portal too — `/tomorrow` and `/noschool` (see "School grades"). The "/" menu is set
  on startup.
- **Opening the Mini App from the group** (`internal/bot/miniapp.go`): a menu
  button and an inline `web_app` button are both private-chat only, so what
  works in a group is a `t.me/<bot>?startapp` deep link behind a plain `url`
  button. It rides every message `sendToGroup` posts — the point is that
  whatever arrived last is the way in — and replaces the keyboard-clearing
  `&tele.ReplyMarkup{}` at the end of the lesson and cost-prompt flows, so an
  answered reminder stays an entry point too. The link comes from
  `b.Me.Username`, not an env var, and needs the Main Mini App set in
  BotFather; without it `?startapp` opens the chat with the bot.
- `/add` is an inline three-step flow (course chips → date chips →
  status buttons). The state is encoded into callback data; each tap
  edits the same message to advance.
- A non-done status (reminder or `/add`) adds a **reason step**: chips
  from `FrequentComments` (same source as the web form) plus "Другое".
  The visit is created before the step, so abandoning it loses only the
  comment; "Другое" leaves the comment empty for later editing in the
  web UI. The chosen reason is saved as the visit comment and shown in
  the final message ("… · отменено · заболел").
- **Appointment capture** is the free-text path: text → Gemini
  (`internal/parse`) → confirmation card → save. It only runs in private chats
  (`onText` bails out in groups, where every message is other people's
  chatter), so **`/visit <text>` is the only capture path in the family
  group** — do not remove it. A same-time collision offers "update the existing
  one" instead of silently adding a second row. Pending cards
  (`internal/bot/pending.go`) and armed field edits
  (`internal/bot/awaiting.go`) are in-memory with eviction: a restart drops
  them, the user just re-sends.
- **The family group hears about every appointment write**, whichever surface
  made it: the bot mirrors its private-chat add/edit/cancel there
  (`mirrorToGroup`, a no-op in the group itself where the confirmation card is
  already visible), and the web form and the Mini App reach the same messages
  through `appointments.Service`, which announces after a successful write.
  The text and the byline are built in `internal/appointments` so all three
  read alike; it is Telegram HTML with everything a person typed escaped.
  Sending is best-effort — the row is already saved, and reporting a Telegram
  outage as a failed save invites a duplicate. The byline comes from
  `actor.Roster` for the bot and the Mini App — the family by Telegram user
  id, falling back to the display name for anyone unlisted; on the web it is
  whatever the forward-auth proxy forwards, falling back to "веб". Both
  surfaces read the same roster, so one person cannot turn up under two names
  depending on which one they wrote from.
- **And about every payment**, on the same terms: `payments.Service` announces
  an add, an edit and a delete, so "я вже заплатила за футбол" and "треба
  заплатити за футбол" stop being true in the same evening. The message names
  the course, the child, the amount and what it bought — a pack of lessons, a
  named month, or, for an extra, its label (`internal/payments/notify.go`).
  The label is escaped where it is returned, because `Format` appends that
  result raw: an unescaped "&" makes Telegram reject the message after the row
  is already saved, so the group would hear nothing at all.
- `/list` is one self-editing message: a calendar week at a time, tap a number
  for the card → edit / cancel, all state encoded in the callback data. Text
  edits (reschedule, rename, change who) are private-chat only, because in a
  group the "next message" could be anyone's. `✕ Закрити` ends the interaction
  by stripping the keyboard while keeping the week readable — without it every
  `/list` ever sent keeps offering live buttons.
- Without `GEMINI_API_KEY` the parser is nil: `/visit` and free-text capture
  are not registered, everything else (including `/week`, `/list`, cancel and
  the lessons half) works.
- **Cost prompts** (`internal/bot/costprompts.go`): `APPOINTMENT_COST_PROMPT_MIN`
  minutes (default `60`, `<0` disables) after an appointment starts, the bot
  asks in the notify chat what it cost. The amount arrives as a **reply** to
  that message — deliberately not the button-armed "your next message is the
  value" flow the field edits use, because that one is private-chat only (in a
  group the next message can be anyone's), while a reply names its target and
  is delivered to bots even with group privacy mode on. The prompt→appointment
  link lives in `appointments.cost_prompt_msg_id`, not in memory: deploys are
  frequent and the prompt message outlives the process. That column doubles as
  the already-asked flag, so a restart cannot ask twice. The sweep only reaches
  24h back (`costPromptLookback`) — without that bound, the first tick after
  the feature shipped would have asked about every appointment in the history.
  `✗ Без суми` closes the prompt leaving `cost` NULL. Capture fills `cost`
  straight from the text when a price is stated («педикюр 800»); the parser is
  strict about it (anything that is not a plain number counts as no price)
  because a wrong amount is worse than an absent one, and an absent one just
  means the prompt asks later.
- Four independent tickers run as separate goroutines: `RunScheduler` for
  lesson reminders (below), `RunDigests` (`internal/bot/digests.go`),
  `RunCostPrompts` for the above, and `RunBillingReminders` (below). All four
  need a configured notify chat.
- `RunDigests` hosts nine wall-clock messages with **separate** gates: the
  appointment daily/weekly digests, gated by `NOTIFICATIONS_ENABLED` (off in
  prod — HA owns those summaries), the evening chore nag, gated by
  `REMINDER_NAG_TIME` alone, the three menu messages — the morning menu (`MENU_TIME`), the evening check
  (`MENU_EVENING_TIME`) and the weekly dish suggestions
  (`DISH_SUGGEST_DOW`/`_TIME` **and** a configured model), see "The menu" —
  the weekly review of the school week (`SCHOOL_MOODLE_REVIEW_DOW`/`_TIME`
  **and** a configured Moodle with a week anchor), the day's attendance
  (`SCHOOL_MOODLE_ATTENDANCE_TIME` **and** the report portal) and the evening plan of the
  next school day (`SCHOOL_MOODLE_TOMORROW_TIME` **and** the report portal as
  well), see "School grades". They
  are split because HA can send the first and cannot send the others. It reads
  a calendar, so it knows nothing about what was closed. The menu messages have a plainer reason: their
  buttons are answered by the bot, not by HA. One shared flag would have left
  all of them permanently silent in prod, the only place they matter. Which
  clocks are due in a minute is `Config.dueThisMinute`, and whether the loop
  runs at all is `Config.anyDigestEnabled` — both pulled out of the loop so
  that a new clock forgotten in either is a failing test, not a silent one.
- A fifth ticker lives outside the bot entirely — `reminders.RunMaterialiser`,
  started from `main.go`. It records what came due, which is data rather than a
  message, so it must not answer to a notification flag or to a notify chat
  being configured. The Moodle grades sync is the sixth, also started from
  `main.go`, for the same reason: the grades it stores are what `/grades` and
  the weekly review read, whether or not there is a bot to announce them.
- **Billing reminders** (`internal/bot/billing.go`): an hourly ticker that
  warns when a monthly course's paid period is about to run out, so the next
  month gets paid before it starts. How far ahead is the course's own
  `payment_notice_min`, which also turns the dashboard badge yellow
  (`Balance.NoticeDue`), so one number on the course form drives both and they
  cannot disagree. Coverage is measured in whole days, so a notice shorter than
  a day lands on the last day. It is deliberately not tied to a slot time: a school
  charging a fixed monthly fee owes the same amount whether or not anyone
  showed up. The trigger is the coverage boundary alone, and three wanted
  behaviours follow from that: nothing is sent over the summer (coverage ended
  in May, no boundary is approaching), an overdue month stops nagging once its
  last day passes (the dashboard badge carries the debt), and a course's first
  payment has to be entered by hand, since until something is covered there is
  no boundary to warn about. The window is a range rather than one day, so an
  app that was down on the 29th still warns on the 30th. `billing_reminders`
  is the sent-state, keyed by the period's last day and claimed with
  `INSERT OR IGNORE` before sending, which makes "check then send" atomic.
- The **scheduler** (`internal/bot/scheduler.go`) is a once-a-minute
  ticker. `TELEGRAM_REMINDER_DELAY_MIN` minutes (default `60`, container
  TZ is `Europe/Kyiv`) after each active `regular_slot` matching today's
  weekday it sends a message to `TELEGRAM_NOTIFY_CHAT`, with the same
  four inline buttons. One reminder per enrollment per day; visits
  already recorded for today are skipped. Sent-state is in-memory, so a
  mid-day restart re-sends still-unanswered reminders. Enrollments whose
  trainer has an absence covering today are filtered out in SQL
  (`SlotsForWeekday`), which silences both the reminder and the
  empty-balance warning for the whole absence.
- The scheduler also sends a buttonless **empty-balance warning**
  `payment_notice_min` minutes before a slot — the course's own field, same
  one the billing reminder reads — when nothing paid covers the lesson:
  zero/negative remaining (per-lesson) or no active pass (monthly). Only
  inside the `[slot−notice, slot)` window — never after the lesson has
  started — and once per enrollment per day. A notice longer than the slot's
  time of day just means "from midnight", since the scheduler only looks at
  today's slots.
- After a lesson is marked via inline buttons (reminder or `/add`), the
  final message carries a one-line balance: 🟢/🟡/🔴 per `Balance.State()`,
  the paid stock for per-lesson, "Абонемент до …, залишилось N дн." for monthly.
- The **paid stock** (`paidFragment`, shared by `/balance` and that
  post-marking line) reads "3 з 4 — до 10.08": lessons left out of the pack
  that funded them, and the date the last of them falls on. The denominator is
  the *pack* size — `audit.RemainingPacks` spends `done` against payments
  oldest-first — not "the most recent payment". That distinction is the whole
  point: a pack size stays put for the pack's life, so a count drifting against
  it is visible, whereas the old "most recent payment" denominator changed the
  moment money was paid ahead and produced things like "16 из 15".
- Paying ahead while lessons remain is normal, so the stock can span several
  payments; then each pack gets its own line under the total and the untouched
  ones are labelled `передплата`. Dates come from `audit.UpcomingDates`, a walk
  over the active slots minus trainer absences with a two-year horizon — a pack
  whose last lesson falls past the horizon (or an enrollment with no slots at
  all) simply shows no date instead of a guessed one. Any lookup failure
  degrades to the bare remainder rather than dropping the balance.

### The cooking log

Photograph a plate, and the bot writes down which dishes were eaten. It began
as the half Mealie could not do — its AI import reads a *recipe* out of an
image, a page of a cookbook, and answers a photo of dinner with `No recipe was
found in the provided source` — and it now writes into this app's own
`dishes` and `meals` tables, the same ones the morning menu reads (see "The
menu" for why Mealie went).

- **Entry points** (`internal/bot/cooked.go`). A bare photo counts only in a
  private chat. In the family group it takes `/cooked` in the caption: this
  bot can read every message there, and running the family's snapshots through
  a vision model would be both expensive and none of its business. `/cooked
  <text>` is the same flow without a picture, and works anywhere. The one
  exception to the gate is a photo from somebody who has just tapped «Інше» on
  the evening check: they were asked for a picture, so it needs no command.
- A caption is a **hint, never a key**. The cook writes Russian and the
  dishes are Ukrainian, so nothing is matched locally — the caption goes to
  the model as context, along with the catalogue as `id | name` (active dishes
  and the proposals nobody has decided on — eating one *is* the decision), and
  one call answers with the plate read as a **list of dishes**: each one named
  in Ukrainian and matched to a dish id or marked as one the catalogue has
  never heard of, with up to two other readings of that same dish, plus the
  meal, the day and a line about what is on the plate. An id the model
  invented is dropped (`internal/dish`); rejected dishes are not on the list,
  so one that turns up anyway comes back as new.
- **The plate is a list, not one dish with runners-up.** Meat, porridge and
  salad are three lines on the card and three buttons, each asking "is this
  the right dish?" about its own dish. The card used to be a main dish with
  alternatives beside it, and the model answered in the shape it was asked in:
  a plate of three dishes came back as one dish and two rivals, so the
  porridge was offered as a competing reading of the meat and the salad was
  not offered at all.
- **A dish is what is put on the table, and a combination is one dish.** This
  section used to argue the opposite: that "goulash with mash" as one recipe
  was rejected because it multiplies out to every pairing the kitchen makes,
  and each combination accumulates the history the dishes themselves stop
  accumulating. That decision is reversed. The pairings this kitchen actually
  serves turned out to be few, and splitting them had a cost the old argument
  never weighed once there was a menu: «Гречка» offered as a lunch button,
  which answers nothing. So «Пюре зі скумбрією» is one dish, the prompt tells
  the model to return a combination as one item when the catalogue has it,
  and the side dishes were left out of the catalogue. A plate that really holds
  separate dishes — goulash next to a chicken cutlet — is still several items,
  and nothing in the prompt calls them "sides": an earlier one did, described
  garnish, and a cutlet that fitted no category was silently dropped.
- **Alternatives belong to a dish, not to the meal**, because деруни, оладки
  and сирники look alike and all three are in the catalogue. Up to two per
  dish, offered on that dish's own card, so a near miss costs a tap instead of
  a wrong entry.
- **Similar is not the same, and the prompt says so with examples.** Given a
  closed list to answer from, the model will always find something close
  enough: «смажене м'ясо з цибулею» came back as «Відбивні» — breaded and
  beaten — with «Гуляш», which is stewed in tomato, offered as the
  alternative. The rule is to match only when it is genuinely the same dish
  and otherwise to answer with no id at all, putting the near misses in that
  dish's alternatives. A dish proposed as new costs one tap to create; a meal
  recorded against somebody else's dish is a false line in the history that
  also skews the rotation. A match the model itself called uncertain is marked
  «(не точно)» on the card, because a stretch and a real match otherwise look
  identical until the history is already wrong.
- **A dish the catalogue does not have stays on the card** as one to create,
  because it was eaten. Creating it is its own tap and deliberately does not
  also record the meal — the dish is one decision and the plate is another,
  and a card that wrote the meal down the moment a side dish was created was
  a card whose buttons could not be predicted. It is created with the meal and
  days the model read for it, through `EnsureDish` rather than `CreateDish`: a
  dish on the plate is the family's, so a proposal of the same name becomes
  active and an earlier "no" to it is overruled. Until then the confirmation
  reads «Зафіксувати без нових», and the closing message names what went
  unrecorded.
- **One button writes the whole plate**, because a plate with a main, a side
  and a salad is one meal and approving it three times is three chances to
  give up half way. Everything else on the card only redraws it. A dish is
  corrected on a card of its own — take another reading of it, or say it was
  not there — because those are questions about that one dish, and answering
  them in rows on the meal's card is what made the buttons unreadable. There
  is no main dish any more: it existed to decide which recipe got the
  photograph, and now that every dish is simply its own eaten row, which one
  came first changes nothing that is stored.
- **What a confirmation writes**: one `RecordEaten` per dish, at the card's
  day and meal. That call does the reconciling with the morning's plan — the
  planned dish, if it is on the plate, turns eaten; a plan for a dish that is
  not on it stays a plan beside what was eaten, because "picked borscht, ate
  plov" is the history that later shows which picks hold; a proposed dish that
  was eaten stops being a proposal. The rows are not one transaction, so a
  failure part way leaves the earlier dishes written and names the dish it
  stopped at; retrying is safe because a dish already eaten at that meal
  comes back as «вже було записано» rather than twice.
- **Two cooks, two meals, no collision.** "Goulash for me, sushi for her" at
  the same dinner is two rows. What is caught is the *same* dish recorded
  twice at the same meal — `meals_once` makes that one row, whichever of the
  photo, the evening check or a second confirmation got there first.
- **Photographs are not kept.** The picture is used for the recognition and
  then dropped: what the history needs is which dish and when, and a folder of
  plates nobody looks at is a thing to back up and nothing else.
- **The model tier matters more than the prompt here.** Measured on fourteen
  photographs, `gemini-flash-lite-latest` scored 12/14 but failed the case
  that actually matters — a real plate holding a main dish plus eggs, salad
  and mushrooms — answering "англійський сніданок" three times out of three:
  it saw the deruny and still described the whole plate. `gpt-5.6-luna` and
  `gemini-flash-latest` both read the main dish correctly. The default in
  `main.go` is now `gpt-6-luna`, chosen on price (half of 5.6 Luna) and not
  yet measured on that plate; `AI_BASE_URL`/`AI_MODEL`/`AI_API_KEY` move it.
  The same model writes the weekly dish suggestions.
- Cards live in memory (`cookedPending`): they are a draft — the model's
  reading plus the cook's corrections — that only means anything while the
  cook is looking at it. A restart drops them and the photo is re-sent, the
  same bargain the appointment cards make. The card is claimed once, so a
  double tap cannot write the plate twice, and creating a dish holds the card
  busy for the same reason. The menu, which several people tap over a whole
  day, is the opposite case and keeps nothing in memory (below).
- **Who cooked it comes from `TELEGRAM_PEOPLE`, keyed by user id** — see
  `actor.Roster`. A display name is the person's to change, and when they do,
  every "Я" they write starts resolving to a new string while the rows already
  written keep the old one: one human, two names, no way to tell. The id never
  changes. Unlisted senders keep their Telegram display name, and the same
  lookup serves the appointment capture and the menu taps, so the calendar and
  the kitchen cannot disagree about who somebody is.
- Without `AI_API_KEY` the whole flow is not registered — including
  `OnPhoto`, so that a bot with no cooking log does not download every
  picture the family posts to discover it has nowhere to put it — and neither
  are the evening check's «Інше» and the suggestion buttons, which need the
  same model. The morning menu and the rest of the evening check do not: they
  read and write local rows only.

### The menu

What to cook today, asked the way the family actually decides it: in the
morning the bot posts a few dishes per meal and a link to the Mini App, where
the day's menu is made; in the evening it asks what was eaten after all, and
once a week the model pitches a few new dishes. No ingredients, no shopping list, no plan for the week ahead. Three
clocks in `RunDigests`; the bot posts to the notify chat itself rather than
leaving it to HA, because the answers are button taps and those come back to
the bot. The choice is `internal/menu` (pure), the messages are
`internal/bot/menu.go` and `internal/bot/suggest.go`, the tables are
`0013_menu.sql`.

- **Why not Mealie.** This replaces a Mealie meal plan that a planner in this
  app filled a week ahead. Two months of it showed that the Mealie model —
  recipe → ingredients → shopping list → meal plan — answered a question
  nobody was asking: the ingredients were never bought, the plan was never
  edited, because editing it meant opening Mealie. What was wanted was only
  "what else could we cook". Worse, **its history was invented.** Of 89
  "made this" entries, nearly all were Mealie's own nightly auto-mark at 20:45
  of whatever stood in the plan; about three came from real photos. The
  planner filled the plan at 05:30, Mealie marked it eaten that evening, and
  the planner then rotated on a `lastMade` it had itself made up. And the
  menu arrived for *tomorrow*, when nobody in the family plans tomorrow: they
  cook, and shop for, today. So the menu is for today, lives in this app's
  database under the same nightly backup as everything else, and knows
  dishes and meals, nothing more.
- **A dish is what is put on the table** (see the cooking log): one button
  per plate, never a lone side.
- **The menu is made in the Mini App, not on the keyboard.** A keyboard plans
  one dish per tap and closes the meal, and a meal is often two dishes. So
  the morning message lists the day's suggestions as text under one url
  button, `🍽 Скласти меню` (`?startapp=menu_<date>`; `✏️ Змінити меню` once
  both meals have a plan). The screen behind it (`GET`/`PUT
  /mini/api/menu/{date}`, today only — an older link answers `past_menu`)
  opens with yesterday's pot marked ↩ and the suggestions the message
  showed, read from `menu_messages.shown`; each meal takes any number of
  dishes, `🔀 Ще варіанти` (`POST .../{meal}/more`) appends a fresh row and
  records it as shown, and the catalogue is searched in the browser. Saving
  is `store.SetPlan` per meal, and the server then has the bot redraw the
  message from the store (`Bot.RedrawMenu`, reached through
  `mini.Config.Menu`) — the message id is in `menu_messages` — so the group
  sees «✅ Обід: Борщ · Салат — Олег» as a tap used to produce. The
  picking is `internal/kitchen`, shared by the bot, the Mini App and the web: the
  first picks of a day and a fresh row on request, so both offer the same.
  The old keyboard is still drawn when the bot's username did not resolve,
  and its buttons are still handled for a message posted before the link.
  A message that already links into the app does not get the generic
  `📱 Відкрити застосунок` button as well.
- **Plan and fact are two statuses of one row.** The Mini App writes a meal's
  plan as a set (`SetPlan`: the listed dishes planned, the others' plans
  dropped, an eaten meal left alone). A morning tap on the old keyboard writes a
  `planned` row (`PlanMeal`, which replaces any other plan for that meal and
  never touches what was already eaten — a tap on a meal already reported
  eaten writes nothing and says what was eaten, because a plan next to an
  eaten row would never be closed). The evening answer or a photo turns
  it `eaten`, or records the dish that really was eaten beside it — the pick
  stays in the journal as a plan, and a meal with an eaten row is answered, so
  nothing asks about it again — or, "not at home", deletes it. A meal with a dish, planned or eaten, loses its
  buttons on the redraw — the leftover button for it, its dishes and its 🔀 —
  and the message shows «✅ Обід: Борщ — Олег» instead; once both meals have
  one, the keyboard is gone. A keyboard still offering the other dishes read
  as a question left open. A change of mind is recorded the way any meal is,
  with a photo or `/cooked плов`; the message's ✅ line then shows what was
  eaten, and the morning's pick is left as it was. History reads only `eaten`; rotation reads both, or
  yesterday's unanswered borscht would come back tomorrow as "not had in a
  while".
- **Leftovers need no flag on the dish.** «Доїдаємо» is simply everything
  confirmed eaten yesterday. Finishing the pot is itself recorded as eaten
  (with `leftover=1`), so it is "eaten yesterday" again the next morning: a
  big borscht carries over for two or three days on its own and drops out the
  first day nobody picks it. Each leftover gets a row of two buttons, one per
  meal. Picking yesterday's dish on the evening check counts as a leftover for
  the same reason.
- **How the dishes are picked** (`menu.Pick`). The pool is the active dishes
  for that meal or for either; weekend-only dishes — delivery, bought
  ready-made — only on Friday dinner, Saturday and Sunday, because Friday
  evening is when the family actually orders in. The pool is shuffled and
  *then* stably sorted by the day each dish was last planned, eaten or
  offered (see below), and
  three are drawn at random from the oldest `max(2n, n+3)`. Without the
  shuffle, every dish on the first day has the same zero date and they would
  come out in id order, the same three every morning; without the random
  draw, the top of the list is fixed until somebody eats it. The second meal
  is picked with the first's row kept out, so a dish good for either meal is
  not offered twice in one message unless nothing else is left, and
  yesterday's pot is kept out of both, being on the message already. The
  random source is passed in, so the tests are deterministic.
- **What was shown ages too.** A dish offered every morning and never picked
  would otherwise never age, and would sit in the window for good.
  `menu_messages.shown` records everything the day offered, shuffles
  included, and it is used twice. What was shown yesterday, at either meal,
  is not offered today; when that empties the pool, yesterday's are let back
  first, then today's — the shuffle has gone round the circle. And a dish
  ranks by the later of the day it was last planned or eaten and the day it
  was last offered, or a dish passed over every time would keep the rank of
  "never seen" and come back every other morning. This is the whole reason
  the table keeps `shown`; which dishes are on screen right now is read from
  the message.
- **🆕 is exactly `proposed`.** New dishes live in the same table with a
  status: `active`, `proposed`, `rejected`. The 🆕 is drawn once per message
  (`menu.RollNew`, one morning in three — `newChance` is the dial) and
  offered to one meal picked at random, taking its last slot; the other meal
  gets it only when no proposal fits the first. A shuffle never draws again:
  it keeps a 🆕 slot only on a row that already had one, so the message
  carries at most one and a few taps of 🔀 do not turn the menu into the
  suggestion channel. A planned proposal that is then eaten becomes `active`
  by itself; a plan alone does not. Dishes imported from Mealie arrive as
  ordinary `active` ones, not 🆕.
- **The state is in the database, not in memory** — the opposite of the plate
  card, on purpose. The plate card is one cook's draft for a minute; the menu
  is a message several people tap over a whole day, and deploys happen in the
  middle of days. So nothing about it is held by the process: the dishes on
  each row are read back from the message's own keyboard (the pattern
  `choreRefsFromMarkup` set), what was chosen comes from `meals`, and the date
  travels in the callback data (`2026-09-24|lunch|17`). A button from an
  earlier day writes nothing — «Це меню вже минуло» — so yesterday's menu
  tapped by mistake cannot plan today's lunch. A restart in the minute of
  sending does not post twice: today's `menu_messages` row exists, so the
  clock skips. The menu buttons are registered unconditionally, so a menu
  already sent stays live on a deploy without a model or with `MENU_TIME`
  switched off. An empty catalogue for both meals sends nothing and logs it.
- **🔀 per meal** offers a fresh row: nothing shown today at either meal,
  nothing on screen, nothing shown yesterday, and the new row is appended to
  the day's `shown` so the next shuffle moves on again. Every store
  transaction takes SQLite's write lock at `BEGIN` (`_txlock=immediate` in
  the DSN): a deferred one that reads and then writes fails at once with
  `SQLITE_BUSY` when another writer committed in between, and the handlers
  run concurrently — two people shuffling at once would lose each other's
  rows. The row that did not change is taken from the keyboard as it is.
- **The evening check** asks about every meal of the day without an `eaten`
  row. With a plan: «Обід: Борщ · Салат — так?» and `Так` / `🍽 Вибрати
  страви` / `Інше` / `Не вдома`, plus `Ні, не наше` for each planned dish
  that is a proposal, which drops that plan, rejects the dish, and keeps
  asking about the meal without it. `Так` confirms the whole plan in one
  `SetEaten`; its data still names one dish, the first, which is all an older
  single-dish check carried. Without a plan: `🍽 Вибрати страви`, then `Інше` and `Не
  вдома`. `🍽 Вибрати страви` is a url button into the Mini App's picker for
  that meal (see Mini App), which takes several dishes at once; a keyboard
  tap answers one and closes the meal. Being a url button it carries no
  callback, so the meals still asked about are read back from the others.
  Only when the bot's username did not resolve, and so there is no link,
  are yesterday's dishes offered as buttons instead, since the pot most often
  lasts a second day. A meal saved in the picker redraws the check in the
  group (`Bot.RedrawEvening`) and the morning menu, whose ✅ lines show what
  was eaten: the check's message id is kept in `evening_messages`, and so is
  `Не вдома`, which a redraw from the store would otherwise forget.
  Those redraws are edits, and Telegram edits silently, so the picker also
  posts the day — «🍽 Що їли · Сьогодні, …» with every meal — once its last
  meal is answered (eaten, or `Не вдома` on the check); a save that changed
  nothing posts nothing. Filling the day in before 20:15 otherwise left the
  group with no message at all, the check then having nothing to ask.
- **A typed dish name goes through the model** (`POST
  /mini/api/dishes/resolve`, the same `dish.Recognizer.Identify` the caption
  path uses, given the catalogue). Stored as typed, "морковь по-корейски"
  became a second dish beside "Морква по-корейськи" and a line naming three
  dishes became one. The screen ticks the catalogue dishes the model matched
  and adds the new ones under the model's Ukrainian name with its `meal` and
  `days`, which the save passes to `EnsureDish` (`newDishes`). Without
  `AI_API_KEY` the answer is `no_model` and the name goes in as typed. Every button names its meal, because the two
  rows sit one under the other. When every meal is already answered — the
  photo got there first — nothing is sent, and nothing either when no meal
  has an answer besides `Не вдома` (no plan, nothing from yesterday, no
  model behind `Інше`): a check that can only be answered "not at home"
  would arrive every evening the menu went unused. `Ні, не наше` drops the
  plan and rejects the dish in one transaction (`TurnDown`), and rejects only
  a dish still proposed — one eaten since is the family's, whatever the
  button says. A `Так` or a dish button left on screen after the meal was
  answered with another dish (through `Інше` or a photo) only redraws: it
  would otherwise add the planned dish as a second lunch. "Not at home" writes nothing, so
  that answer is kept the way the menu keeps its rows: a meal with no buttons
  left and no eaten row reads «не їли вдома». An answer tapped after midnight
  is still about the evening it was asked, so earlier dates are accepted and
  only a future one is refused.
- **«Інше» hands the answer to the cooking log.** It arms the tapper's next
  message — text or a photo — in `awaitingStore`, now with an explicit kind
  (`appt_edit` or `meal_other`), because an entry for a meal has a zero
  appointment id and taking it for an edit would reschedule appointment 0.
  The reply goes to the recognizer and comes back as the usual plate card
  with the day and meal already set by the question rather than read from
  the hint or the clock. A reply the model could not read re-arms the
  question once (`take()` already cleared it), and only once: while it is
  armed, whatever that person writes in the group goes to the model, so
  re-arming on every miss would answer their ordinary chat with a paid call
  and a "could not read" each. After the second miss the buttons under the
  check are still there for whoever would rather tap.
- **The weekly suggestions** (`dish.Recognizer.Suggest`) ask for three dishes
  the family does not cook yet. The system prompt says only how the household
  eats — two meals a day, home cooking — and carries no rules about who won't
  eat what: tastes are read from the catalogue itself, and a dish nobody
  wants is answered `✖ Ні` once and stays out. The user prompt lists the active, proposed and rejected
  dishes, the rejected list being the one that matters, or a dish turned down
  last week comes back this week. The model repeats itself anyway, so every
  suggestion is also checked in Go against the whole catalogue by
  `NameKey`. The survivors are written as `proposed` **before** the card goes
  out, which makes an ignored card mean "maybe" with no code at all. Each row
  answers `➕ <name>` / `🤔 Подумаю` / `✖ Ні`: add and no set the status
  whatever it was, so a changed mind is one more tap — except that no leaves
  alone a dish the family has eaten since, which is its own by then; maybe
  writes nothing and is kept as the ✓ on its button. The call runs in its own goroutine behind an
  atomic guard, because the model can take a
  minute and the ticker drops the ticks it waits through. A failed call, or
  nothing new left after the filter, is logged and sends nothing.
- **`/menu` is the day ahead, asked on purpose** (`internal/bot/dayplan.go`,
  `dish.Recognizer.PlanDay`). The morning menu is for today because that is
  when the family decides by default; `/menu` is the other moment — the
  evening before, "what do we cook tomorrow" — and so defaults to tomorrow
  (`сьогодні`, `післязавтра` also). It answers with three whole-day menus,
  lunch and dinner together, because the two are decided together: a soup at
  lunch makes a soup at dinner wrong. The model gets each open meal's pool as
  `id | name` — already filtered by `menu.Fits`, so the meal and weekend rules
  stay the menu's — the last three weeks per meal (eaten, else the plan, as
  the rotation reads it) and the day before's pot, and chooses up to two
  dishes per meal with a line of why. An id outside the pool is dropped, as is
  a variant left without a dish for an open meal or repeating another.
  Without `AI_API_KEY`, or when the call fails, the rotation fills the
  variants instead (`menu.Pick`, a dish per meal), so the command needs no
  model to work. A meal already eaten that day is shown, not planned. Each
  variant's dishes travel in its `✅ N` button (`date|1.2|3`, inside
  Telegram's 64 bytes), and `🔀 Інші варіанти` reads them back as what not to
  repeat. A tap is `SetPlan` per meal, the Mini App's own write, with a dish
  from the day before marked a leftover; the message collapses to the ✅
  lines. Nothing else is needed for the plan to carry: tomorrow's morning menu
  opens with both meals decided and the evening check asks about them. A plan
  for today also redraws the morning menu. A past day writes nothing.
- **Gates.** `MENU_TIME` and `MENU_EVENING_TIME` alone — the menu reads the
  local catalogue and needs no model. The suggestions need
  `DISH_SUGGEST_DOW`/`_TIME` **and** `AI_API_KEY`: a nil recognizer reached from the `RunDigests` goroutine
  would take the whole server down. An unset `DISH_SUGGEST_DOW` is `-1`, off,
  not Sunday. None of the three is behind `NOTIFICATIONS_ENABLED`.
- **The catalogue came from Mealie once**, by a one-off import that has since
  been deleted along with Mealie itself. Only the recipes came across, never
  the history, since the history was the auto-marks; sides that are not a
  plate by themselves were left out and the usual pairings re-added as
  combinations.
- **The catalogue has no screen of its own.** Dishes arrive from the plate
  card's «Створити», from the suggestions, and from `cmd/add-dish` — which
  exists for combinations, since the model reads a plate of two dishes as
  two;
  there is no UI to rename a dish, fix its meal or days, or delete it. A
  mis-tagged import is fixed in SQL (the python-in-a-container recipe under
  the home-meters cutover in `DEPLOY.md`), never by inserting rows by hand:
  `name_key` is computed in Go, because SQLite's `lower()` does not fold
  Cyrillic.

## Reminders

Recurring chores — cashback on the 1st, the car's mileage, the cactus. Three
tables rather than one, because a repeating chore has three separate facts and
conflating them makes history lie.

**The boundary is `now`, and it is an instant, not a date.**

- `due_at <= now` is read from `reminder_occurrences`. A row written when the
  moment arrived is *evidence* that it arrived, and it survives the rule being
  changed afterwards.
- `due_at > now` is expanded from the rule versions. The horizon is unbounded
  and an edit takes effect immediately.

Nothing is ever both. Splitting by date instead would have dropped a chore due
later today: at 08:00 its row does not exist yet, so reading "today" from rows
would lose it.

**Why rules are versioned.** Schedules change. With one mutable rule, moving
the cashback from the 1st to the 5th would recompute every past occurrence
under today's rule, so the record of what was scheduled — and of what was
missed — would silently change. Expanding a window cuts it at each version
boundary, so August is expanded with August's rule.

**Why occurrences are stored.** A generated occurrence proves nothing. Without
a row, "you forgot the cashback in August" is indistinguishable from "August
was never scheduled" the moment the schedule moves. `pending` is therefore a
real state, not a derivation: a pending row in the past is the evidence.

**Materialisation** (`internal/reminders/materialize.go`) is its own ticker,
started from `main.go`, deliberately outside the bot: it writes the record,
which is data rather than a message, and hanging it off `RunDigests` would have
put data integrity behind a flag for optional notifications. Each pass
re-expands the last 30 days and inserts rows for occurrences that lack one,
made idempotent by the unique index — so a container down across a reminder
catches up on its next tick, with no watermark to keep in sync. `Upcoming`
runs a pass before reading, too: the ticker fires once a minute, and without
that repair a just-due occurrence would fall through the gap for up to a
minute.

**Timezone.** `due_at` is wall-clock, and expansion happens in the app's zone
(`internal/recur`), so 08:00 stays 08:00 across a DST transition rather than
drifting an hour the way fixed UTC arithmetic does. Both transitions are
pinned by tests: at the autumn fall-back, where a local time happens twice,
exactly one occurrence comes back (at the second instant), so a chore set for
03:30 fires once that day; at the spring gap, where a local time does not
exist, it normalises forward to 04:30. Neither is rejected — there is no time
a person can pick that the app refuses.

**Known compromises**, all deliberate:

- Amending a past rule version (the "I mistyped it, it was always the 5th"
  case) does not rebuild occurrences already written under the old text. Those
  rows are what actually came due; rewriting them is the history-editing this
  design exists to prevent. The form offers both meanings — "from this moment"
  appends a version, "correct the record" amends one — and defaults to the
  former.
- Downtime longer than the 30-day backfill window leaves those occurrences
  unrecorded for good.
- A future occurrence cannot be marked. A row ahead of `now` would be invisible
  to the calendar and the list, which both project that half from the rules,
  and orphaned the moment the rule changed. Close it when it comes due.

## School grades (Moodle)

The school is a distance-learning one on Moodle, and what it gives a parent is
a gradebook, not a timetable: the calendar, the assignments and the quizzes'
opening dates are all empty, and the course sections carry no dates. So the bot
follows grades — a message in the family group when a new one lands, `/grades`
for the whole picture, and a weekly review of the school week. `internal/moodle`
is the client and the sync service; the messages are built in
`internal/bot/school_moodle.go` by pure formatters that the sync, the store and
the handlers feed.

- **The mobile app's token, not scraping.** Login is `POST /login/token.php`
  with `service=moodle_mobile_app` — the web service any Moodle that supports
  the official app exposes — so the pupil's ordinary login is enough and nobody
  at the school had to issue an API token. Every call after it goes to
  `webservice/rest/server.php` with the token, the function and its parameters
  in the POST body, never in the query string: Go's `*url.Error` carries the
  whole URL, and a token in it would be in the logs on the first network
  failure. Moodle reports an error as HTTP 200 with an `exception` object, which
  the client turns into a typed error. It never logs the username, the pupil's
  name or the token.
- **Log in on every run.** Each sync and each review logs in afresh instead of
  keeping a token. At one sync every twenty minutes that is one extra request, and
  there is no expired-token path to get wrong. The client is not safe for
  concurrent use and the review's clock can fire mid-sync, so one mutex
  serialises them. The review reads the store only once it holds the lock, so
  after waiting out a sync it sees what that sync wrote. The new-grade callback
  runs after the lock is released, so a slow Telegram send does not hold up the
  review.
- **What is stored.** `school_courses` and `school_grades` (migration 0017),
  keyed by Moodle's own ids — the grade item id is the one thing that tells a
  new grade from the same grade seen again. Only graded activity items are kept
  (`itemtype = mod` with a raw grade): course and category totals are what the
  course average already says. A grade is new when its item was not stored or
  its raw value changed. A grade Moodle gives no date is dated by the store at
  the sync that first saw it and keeps that date while its value stands;
  re-dating it on every sync would drag the same old grade into every weekly
  review.
- **A sync is the whole truth, so a gap must not reach the store.** A course
  missing from a sync is deleted with its grades, so a new school year does not
  mix into last year's averages, and a grade the teacher removed goes too. That
  makes a partial sync dangerous — written with one course timed out, it would
  wipe that course and later re-seed it silently, losing whatever was graded in
  between. So a failed request (the site down, a timeout, an HTTP error) writes
  nothing. A course whose gradebook Moodle itself refuses — an `exception` in
  the answer, which will most likely come back on every run — must not block
  the other courses for good, so it keeps the grades the store holds; one the
  store does not know yet is left out and seeded silently once it can be read.
  A course that hides its gradebook from pupils (`showgrades` off) is not
  mirrored. An enrolment list that comes back empty while courses are stored is
  refused rather than taken as the child leaving every subject: a new year's
  first list replaces the old one anyway.
- **Seeding is per course, not per first run.** A course not yet in
  `school_courses` is written silently: its grades are history, not news. Only
  a course the store already knows produces a message. A single "first sync"
  flag gets three cases wrong that this gets right: an empty first sync (the
  next one would announce the whole year), a course that failed on the first
  sync (the same), and a course added mid-year.
- **Quiet hours.** No sync between 22:00 and 07:00 in the app's zone, the one
  at startup included. Teachers do grade at night, but a message at one in the
  morning helps nobody; the first sync at seven announces it. The interval is
  `SCHOOL_MOODLE_SYNC_INTERVAL`, twenty minutes by default: a low lesson is
  worth knowing about before the next one, and a sync is some twenty requests.
- **A failed announcement is lost, on purpose.** There is no `notified_at`. If
  Telegram is down when a sync finds a grade, that message never goes out; the
  grade is still in `/grades` and in the weekly review. Tracking delivery would
  mean a retry loop and its own dedupe for a message whose content is one
  command away.
- **`/grades` reads the store, never Moodle**, so it answers at once and works
  while the school's site is down. It is a table, one row per subject, the
  weakest average first: 🔴 below 4, 🟡 4–6, 🟢 7 and up (the school's levels,
  judged on the stored number, not Moodle's text), the average, then the grades
  in order with only the tests in bold — the «ОВ/КР» labels were the hardest
  part of the old list to read.
- **How the school grades a week.** The school told us on the phone, and the
  gradebook bears it out to the hundredth: a week is out of 12, and each of its
  lessons is worth an equal share — 12 / lessons that week, so two lessons are
  up to 6 each. «Оцінка вчителя N» is not one grade but week N's running total:
  the teacher adds each lesson's points to it, sometimes a day or two late (a
  jump of 4,5 can be two lessons), may raise or lower it after the pupil argues
  an answer, and the last points of a week can land on Monday morning. A lesson
  graded 0 means the pupil did not answer; it is a real grade and caps the week.
  Moodle's week total is 90% that grade plus 10% the week's «Контрольна робота»
  (done online, often over the weekend), and the course average is the plain
  mean of the weeks — so while a week is in progress its partial total drags
  the average down.
- **A teacher's weekly grade is announced as lesson points**: per subject the
  points the sync added, set against the most that lesson could bring
  («🟡 +1,2 з 2,4», «🔴 0 з 6», «−1» for a correction — the store hands over
  the value it held) and coloured by the school's levels on that share of 12;
  a jump bigger than a lesson is out of the fewest lessons that hold it. Then
  the week's total, and the most it can still reach. The lessons a week are
  the timetable's, from the school's report portal (see "The next school
  day"): the commonest count over the four weeks before this one, a week
  without any left out as a holiday. Moodle's `lesson` pages were counted
  first and were wrong — they are topics, and algebra's five lessons a week
  had two. The sync reads the portal only when a teacher's grade is among the
  new ones; without it, or when it fails, the grade is announced without the
  share and the ceiling. Which lessons are graded
  nobody says, so the count is the fewest that explain the total — at least
  one, and no fewer than total / per-lesson rounded up. The ceiling can come
  out too high but never too low, so a warning may come late, never falsely. A
  week that can no longer reach 7 (where «достатній» starts) is marked ⚠️ with
  a line naming the lessons left to make up for it. A grade of a past week
  says which week and, its lessons being over, counts as that week's result.
  The average is left out: mid-week it moves with every lesson.
- **Any other new grade is a table too**: subject with its level, the grade, and the
  average as the sync moved it («7,5 → 6,3»). The "was" is the course's
  average_text read in the same transaction before the sync overwrites it, so
  it needs no column of its own. The grade's kind («Контрольна робота») goes under
  the table, or beside each grade when one sync brings several kinds; the
  item's running number never shows — «ОВ 12 — 4» read as two grades.
- **The weekly review is a table like `/grades`, about the week**: subject
  coloured by the week, the week's total as Moodle has it (the «Тиждень N»
  category of the gradebook, read live with the contents), the week's quizzes
  graded («1/2»; «—» when the week has none, «?» when its contents could not
  be read) and the grades given that week, tests in bold, weakest week first.
  The course average it used to show is the year's and hardly moves; the
  week's total is what says how the week went — the school's report portal
  shows the same. A line of «Предмет — оцінено 0/2 тестів · сер. 8,2» per
  subject with the grades on a second line read as a wall of text, and «ОВ 12
  — 4» as two grades. Then the verdict: «👏 Можна похвалити» names the
  subjects whose week reached 7, «👀 Потрібна увага» each one below 4 with
  that week's lesson topics to go over — what a parent does with the table,
  said outright. Under it, the **quarter
  forecast**: per subject the quarter's average over the weeks up to the
  reviewed one, the most it can still reach if every week left gets 12, and
  the average the weeks left need for the next level (4, 7, 10; at the top,
  to hold 10) — «на 4 — по 8», «на 7 не вийде». The quarter's grade is the
  plain mean of its graded weeks, so both are arithmetic on the week totals:
  with sum over k graded weeks and r left, (sum + 12r)/(k + r) and
  (T(k + r) − sum)/r. The weeks come from the course's gradebook, read live
  with its contents: Moodle lists a quarter's category right before its
  weeks, which is the only way the API tells which quarter a week is in. The
  week after the reviewed one counts as left even with points in it — on
  Monday it holds a lesson or two — and a holiday week counts as left too,
  so the ceiling errs high. A course whose gradebook cannot be read just has
  no forecast line. A week is settled only on
  Monday morning (weekend tests, late lesson points), so from Monday to
  Thursday the review covers the week before and from Friday to Sunday the
  current one; the clock runs on Monday at noon. `/review` builds the same
  message and sends it to the chat that asked — to check it privately or post
  it again — reading Moodle live like the clock does.
- **`/grades`, the new grades and the review are rich messages.** Tables exist only in Bot API rich messages
  (`sendRichMessage`, Rich HTML style), sent as `tele.InputRichMessage`. One
  rich message holds 32768 characters, far more than a year of grades, so it
  is never split; a refused one is the command's error, with no plain-text
  fallback to keep in step.
- **The week anchor.** Sections are named «Тиждень N» and carry no dates, and
  nothing in Moodle says which week is the current one. So the number is
  counted from `SCHOOL_MOODLE_WEEK0`, the Monday of week 0, in calendar days so
  a DST change cannot move a boundary. It is configuration rather than derived
  because it can drift: a holiday the school does not number shifts every week
  after it. When it does, the review says the section is missing — in one line
  when no course has it, rather than twenty — and the date moves. Without the
  anchor the review is off; the sync and `/grades` do not need it.
- **Why the review counts graded quizzes, not completion.** The obvious
  progress signal, Moodle's activity completion, turned out unused: across the
  year so far almost nothing was ever marked complete, so «done X of Y»
  read 0/N in every subject. What the school does reliably is grade quizzes. So
  for each course the review counts the quiz modules in that week's section and
  how many of them have a stored grade — matched on `item_module = 'quiz'` and
  the module's instance, because instance ids are per module type and a graded
  lesson 501 must not mark quiz 501. Lessons, labels and books carry no signal
  and are not counted. A quiz counts as graded whenever its grade came, so a
  week-12 quiz marked a week later still closes week 12, while the grade itself
  is listed under the week it was given. The week's grades come from the store
  by `graded_at`, Monday to Sunday; the courses and averages come from the last
  sync. Only the course contents are read live.
- **Courses that are not weekly.** Some courses hold only their term tests and
  have no «Тиждень N» section at all. They have no week to report on, so the
  review shows only their grades, with «—» for quizzes and no «без секції»
  note, and they do not
  count towards "the section is missing everywhere".
- **How the review fails.** It runs in its own goroutine behind an
  `atomic.Bool`, like the dish suggestions: it may first wait out a running
  sync, then reads one page per course within five minutes, counted from when
  it gets the client so a long sync does not eat that time. A course whose
  contents cannot be read shows «?» for its quizzes, with its grades and
  average, rather than costing the whole message. A failed login sends nothing,
  because an empty review would read as a quiet week. For the same reason a
  review before the first successful sync says there is nothing synced yet,
  and one whose last good sync is older than two intervals (at least three
  hours) plus the night pause
  opens with a warning that the week may be missing grades. A course with no
  quizzes that week and no grades is left out. A week before the anchor (the
  summer before the year starts) gets no review at all.
- **The next school day comes from the school's report portal**
  (`internal/moodle/portal.go`, `schedule.go`, `tomorrow.go`). A pupil who
  says everything is handed in has said nothing about what was learnt, so
  `/tomorrow` — and, at `SCHOOL_MOODLE_TOMORROW_TIME`, the evening before a
  school day — lists the next school day's subjects with each one's quarter
  and week grade and the topics of that week's lessons, weakest subject
  first: the low ones are what to ask him to explain. Moodle cannot give the
  timetable: its «Урок N» pages are topics, not lessons (a subject taught once
  a week has two), and there are no dates anywhere. The lessons that took
  place are in the school's CRM, which a separate report portal shows inside
  a Moodle page. That page (`SCHOOL_MOODLE_PORTAL_PAGE`, a secret like the
  address) embeds the portal in an iframe whose address carries a token good
  for minutes; the portal trades it for a session, and its reports are JSON
  behind that session. So a read is a Moodle web login with the same
  credentials (the login form's CSRF token, a cookie jar), the page, the
  token exchange and the report — all per read, nothing kept. It is the
  school's internal interface with no promise behind it, so a failure there
  is an error reply ("could not read"), never an empty day.
- **The timetable is last time's.** A weekday's lessons are the ones the same
  weekday had the last time it had any, within four weeks: the timetable
  repeats week to week, and going back past an empty one skips a holiday
  week. Today is never the source, because a lesson reaches the portal two to
  three hours after it ends and a half-recorded day would pass for a short
  one. The school publishes no holidays, so the family enters them:
  `/noschool 31.12-10.01` in the bot (`internal/bot/school_days_off.go`; table
  `school_days_off`, migration 0019, a row per day) marks days that `/tomorrow`
  and the evening plan step over; `/noschool скасувати …` unmarks them, and
  with no dates it lists what is ahead. A holiday nobody entered is planned as
  an ordinary day. A CRM group («Алгебра 9-А») matches the
  Moodle course whose name, without its class number, is the group's name
  without its last word.
- **Topics and grades are Moodle's, read live.** For each subject of the day:
  the lesson pages in its section of the day's week, titles without their
  «Урок N.», each once; and from the gradebook the category totals — the
  current week's «Тиждень N» and the quarter it falls in. The API does not say
  which quarter a week belongs to, but Moodle lists a quarter's category right
  before its weeks, so it is the last «Чверть» before the week. Colours are
  the school's levels, the same as `/grades`. A subject whose course cannot
  be read says so in place of its topics; one Moodle has no course for keeps
  its times. The evening clock fires every day and posts only when the next
  school day is tomorrow, so there is nothing on a Friday or Saturday night.
- **Attendance comes from the same portal** (`internal/moodle/attendance.go`,
  `internal/bot/school_attendance.go`). The CRM records for every lesson
  whether he came, came on time and stayed to the end, with the minutes he
  was there. After each sync the service reads the lessons report and stores
  the lessons it has not seen (`school_attendance`, migration 0018, keyed by
  start and group; an empty table is seeded silently, like the grades). The
  first of today's new lessons that went wrong — missed, late or left early —
  is posted at once, unless an earlier lesson of today already went wrong:
  one message a day, so it is talked about while fresh, and the flags are
  strict enough (two minutes short is «не до кінця») that one per lesson
  would be noise. A lesson of an earlier day arriving late is stored, not
  announced. At `SCHOOL_MOODLE_ATTENDANCE_TIME` the day's lessons are summed
  up — each with how it went, the count of what went wrong, or praise for a
  day without — and a day with no lesson recorded gets nothing. A lesson
  reaches the portal about two hours after it ends, so the summary is set
  well after the last one, and says when the timetable holds more lessons
  than are recorded. A lesson is stored once: a later correction in the CRM
  is not news.
- **Off unless configured.** Without `SCHOOL_MOODLE_URL`, `_USERNAME` and
  `_PASSWORD` there is no service: no sync, no `/grades`, and the review's clock
  does not count towards `anyDigestEnabled`. The bot's config holds a concrete
  `*moodle.Service`, not an interface, because a nil pointer inside an
  interface is not nil. Without `TELEGRAM_BOT_TOKEN` the sync still runs, with
  nobody to announce to, and the grades are there when the bot comes up. The
  school's address exists only in the environment; the code has no default and
  the repository never names it.

## Deployment

- Image built on the dev machine (Mac arm64), pushed to Docker Hub
  `olegsmedyuk/family-hub:latest`. Hetzner is arm64 too, so no cross-build.
- Ansible role `roles/family-hub` lives in `~/dev/dotfiles`, included from
  `hetzner.yml`. Deploy with:

  ```sh
  cd ~/dev/dotfiles
  just deploy-hetzner-tag family-hub
  ```

  Use `just`, not raw `ansible-playbook` — `just` loads the `.env` that
  carries the BWS access token used by other roles.
- Container runs as `1000:1000`, mounts `~/server_data/family-hub` for the
  SQLite file, `family-hub.db`.
- Four Traefik routers on the same host, `family.conformist.name`:
  - the app router → `auth-chain@file` middleware (tinyauth in front).
  - the bot router — host plus `PathPrefix(<webhook path>)` →
    `no-auth-chain@file`, so Telegram can POST without going through
    oauth. The path is loaded from SOPS, so the repo never reveals it.
  - the Mini App router — host plus `PathPrefix(/mini)` → `no-auth-chain@file`,
    guarded by the `initData` signature and the user allowlist instead. Needs
    `priority: 100` or the catch-all host router wins and it hits oauth.
  - the ICS router — host plus `PathPrefix(/calendar.ics)` →
    `no-auth-chain@file`, guarded by `ICS_TOKEN` instead, so HA can poll.
    On the compound routers the host alternation must stay parenthesized:
    `(Host(a) || Host(b)) && PathPrefix(...)` — `||` binds looser than `&&`,
    and an unparenthesized rule would expose the whole app without auth.
- No GitHub Actions. Master on GitHub is upstream history; deploy is a
  local Ansible run.

## Secrets

- SOPS + age. Private key at
  `~/Library/Application Support/sops/age/keys.txt` (macOS default; sops
  auto-detects). Public recipient lives in `dotfiles/.sops.yaml`.
- Encrypted file: `dotfiles/host_vars/hetzner/secrets.sops.yaml`, decrypted by
  the `community.sops.sops` vars plugin with no explicit load task. Every
  `family_hub_*` secret lives there; the role carries no `vars/` of its own.
- Keys currently used:
  - `family_hub_bot_token`
  - `family_hub_webhook_path`
  - `family_hub_webhook_secret`
  - `family_hub_allowed_chats`
  - `family_hub_notify_chat`
  - `family_hub_gemini_api_key`
  - `family_hub_reminder_hour` (optional override)
  - `family_hub_ai_api_key` — the model that reads a photograph of a plate
    and pitches the weekly new dishes
  - `family_hub_people` — `<telegram id>:<name>` pairs, the family by user id.
    Secret because it is real names against real ids in a public repo.
  - `family_hub_mini_users` — the Telegram **user** ids allowed into the Mini
    App, comma-separated. Store it as a quoted string: as a bare YAML number
    it decrypts back as a float with a `.0` glued on.
  - `family_hub_school_moodle_url`, `family_hub_school_moodle_username`,
    `family_hub_school_moodle_password` — the school's Moodle and the pupil's
    login there. The address is secret too: it names the school, and the code
    carries no default for it. Unlike the keys above these default to empty in
    the role, which turns the integration off rather than failing the play.
    The week anchor and the review's day and time are not secrets — they are
    plain role variables (`family_hub_school_moodle_week0`, `_review_dow`,
    `_review_time`).
- Edit a value: `cd ~/dev/dotfiles && sops edit host_vars/hetzner/secrets.sops.yaml`.
- Rotate without echoing: `sops --set '["key"] "value"' …`.
- The rest of the dotfiles still uses Bitwarden Secrets Manager. Full
  migration is planned together with the k3s move
  (`dotfiles/MIGRATION.md`).

## Local development

- `.env` at repo root (gitignored); `.env.example` documents every variable.
  The minimum is:

  ```
  TELEGRAM_BOT_TOKEN=<dev bot token>
  GEMINI_API_KEY=<key>          # only needed to test free-text capture
  ```

- `go run ./cmd/server` — boots web on `:8080` plus a polling bot.
- Reset to an empty DB: `rm data/family-hub.db` — migrations rebuild the schema on the next boot.
- The dev bot is a different Telegram bot than prod, so messaging it
  doesn't touch the production app.

## Common operations

- **Add a course or person**: web `/enrollments/new`. The person input
  is a datalist that accepts free text — a new person is created on
  submit if needed.
- **Change a price**: web `/enrollments/{id}/edit`, save. Historical
  payments untouched.
- **Archive a course**: same edit screen, uncheck Active. It disappears
  from the dashboard but stays on the courses list and keeps history.
- **Manage schedule**: same screen — add weekday/time slots; the bot
  scheduler reads from there.
- **Rotate a secret**: `sops --set` (or `sops edit`), then
  `just deploy-hetzner-tag family-hub`. The bot re-registers the webhook
  on startup, so a path rotation propagates to Telegram automatically.

## Backlog

Not yet built; will be picked off as the project is used.

- **Ukrainian translation.** The lesson half of the UI and the bot is still
  Russian; the appointment pages are Ukrainian. Lands as its own PR right
  after the merge — pure strings, status codes and DB values stay English.
- ~~**Reminders.**~~ Built as recurring chores (see the section above). They
  did get their own tables rather than a stretched `appointments`, as expected,
  but the shape landed differently: what the family actually wanted was
  repetition with a record of what got closed, not one-offs without a time.
- **Bot — morning low-balance check.** A second daily push: courses with
  `remaining <= low_threshold` get listed in `TELEGRAM_NOTIFY_CHAT`
  around 08:00 Kyiv. Avoids "we ran out of paid lessons" surprises.
- **Bot — weekly summary.** Sunday evening: "за неделю прошло N
  занятий, потрачено M ₴", broken down by person.
- **Bot — edit / delete a visit.** Today only the web supports it.
- **Bot — `/add` doesn't capture a reason** (the comment field is left
  empty). Could add reason chips at a fourth step.
- **Scheduler is in-memory.** A container restart after the reminder
  hour re-fires the day's reminders. Acceptable in practice; if it
  bites, persist `last_sent_date` in SQLite.
- **Web UX polish.** Many small items the owner has been jotting down;
  expected to land as GitHub issues over time.
- **SOPS migration of the other roles.** Move homepage / segments /
  pihole / traefik / commeilfaut off Bitwarden Secrets Manager. No
  rush — planned with the k3s move.
- ~~**SQLite backup.**~~ Done: a nightly snapshot at 03:20 through
  SQLite's backup API, mirrored to Backblaze, plus one before every
  migration (see "Migrations" in `DEPLOY.md`).
- ~~**Pauses vs archive.**~~ Solved by trainer absences: a date-range
  absence mutes reminders while the course stays active. A course-level
  pause independent of the trainer hasn't been needed so far.
