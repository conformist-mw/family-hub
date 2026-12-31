![Family Hub](docs/brand/banner.png)

A small self-hosted app for a family's schedule, money and kitchen, replacing a
fragile spreadsheet, two separate bots and a phone's reminders list. Five
domains live in it:

- **Lessons** — recurring extracurricular courses: attendance journal,
  payments, and how many prepaid lessons are left or when a monthly pass runs
  out. Evening reminders and a per-course reconciliation view.
- **Appointments** — one-off visits: the orthodontist, a haircut, a doctor.
  Captured from plain text in Telegram via Gemini (a message like "tomorrow
  11:30 orthodontist" becomes a confirmation card, then a saved row), and
  editable afterwards on the web or the phone.
- **Reminders** — recurring chores that are neither: enable the cashback on
  the 1st, log the car mileage, water the cactus every other week. A full RFC
  5545 rule decides when each comes due; the app records what actually did,
  and says in the evening what nobody closed.
- **Utilities** — the household bills for two properties: electricity, gas,
  water, security, internet. Meter readings entered once a month, priced by the
  tariff that applied then, with a running record of what was paid. A month can
  be sent to the family chat as a summary, or opened as a page made to be
  screenshotted into one.
- **Kitchen** — the family's own catalogue of dishes and a journal of what was
  planned and eaten. A morning menu, an evening check, weekly suggestions of
  something new, and a cooking log fed by photos of the plate.

Navigation is a hub and three worlds — Заняття, Дім, Статистика — with today's
appointments and open chores above all of them, because "what is happening now"
belongs over the domains rather than inside one.

Three ways in, one SQLite file behind them: a web UI for the desk, a Telegram
bot in the family group, and a phone app — inside Telegram as a Mini App, or
installed on the home screen from `/app/`. An ICS feed
carries the family's events to Home Assistant.

Every morning the bot posts what to cook today: three dishes for lunch and
three for dinner as buttons, yesterday's pot under «Доїдаємо», and a 🔀 per
meal for when nothing on offer appeals. The dishes rotate by when each was
last cooked or offered, and now and then one is a 🆕 the family has not tried.
In the evening it asks what was actually eaten — the planned dish by name,
yesterday's otherwise — unless a photo of the plate already said. A photo, or
`/cooked драники`, is read by a vision model against the catalogue and comes
back as a card to confirm; once a week the same model suggests a few new dishes
to add, think about, or turn down. `/menu` asks the day ahead — tomorrow by default — and
answers with three whole-day menus chosen with the last weeks in view; one tap
makes a variant the day's plan, which the next morning's menu then opens with.

The bot also follows the child's school gradebook in Moodle. New grades reach
the group within twenty minutes, one message per sync that finds any. The
teacher's weekly grade is shown as lesson points — what the lesson added out
of the most it could («+1,2 з 2,4», with the school's timetable saying how many
lessons share the week's 12), the week's total, and what the week can still
reach — with a warning when a low lesson leaves the week short of 7. `/grades` shows a table of every
subject's average and grades, weakest first, and on Monday a review of the week
just gone — a table of the same shape — says, per subject, how many of that
week's quizzes are graded, what was graded and the week's total, which
subjects earned praise and which need attention (with the week's topics to go
over), and forecasts the quarter: the
average so far, the most it can still reach, and what the weeks left need for
the next level. `/review` sends that review on
demand to the chat that asks. `/tomorrow` — and, the evening before a school
day, the bot on its own — lists the next school day's subjects with their
quarter and week grades and the topics of the week's lessons, weakest first:
"everything is handed in" says nothing about what was learnt, and a low
subject with its topic beside it says what to ask about. The timetable comes
from the school's report portal, since Moodle has none, and repeats last week's;
holidays are told to the bot with `/noschool 31.12-10.01`. The same portal says
which lessons he was late to, left early or missed: the first of a day is
posted as soon as the school records it, and the evening sums the day up.

## Why

The original spreadsheet had a few sharp edges this app removes:

- **Price changes** are first-class — bump a course price and historical
  payments stay intact, because each payment records its own amount.
- **Monthly passes** are supported alongside per-lesson billing, with correct
  coverage detection: a gap between two passes is not silently treated as paid.
- **Fast entry** — a phone-shaped form, or just a message to the bot, instead
  of fighting a spreadsheet on a small screen.

## Surfaces

| | Where | What it is for |
| --- | --- | --- |
| Web UI | behind oauth2-proxy | the whole data model: courses, payments, journal, reconciliation, recurring chores and what actually got done |
| Telegram bot | the family group | marking attendance, capturing a visit from free text, balance and spending, lesson reminders, a chore when it comes due, the evening list of chores nobody closed, the morning menu and evening meal check, weekly dish suggestions, `/menu` for the day ahead, the cooking log from a photo or `/cooked`, and school grades — new ones as they land, `/grades`, the weekly review, `/tomorrow` |
| Mini App | `/mini`, inside Telegram | what is going on today, the week's visits, the weekly lesson schedule, recording a payment, reconciling a course, managing recurring chores and reviewing how they are going |

The Mini App authenticates the person who opened it — an HMAC over Telegram's
launch payload plus an allowlist of user ids — so it bypasses oauth without
being open.

`/app/` is an installable PWA with screens of its own, grown from the Mini
App's. A phone that opens the site's root is sent there; a computer gets the web
UI. It stays behind the login proxy and takes the person from the proxy's
identity headers; `/mini/api` never reads those, because nothing in front of it
overwrites them. Without a network it opens and shows the last data it saw;
writes need a connection.

## Domain model

- **persons** — anyone attending, child or adult.
- **enrollments** — a course a person attends. Owns the class `name`, a
  `description` to tell look-alikes apart (two "Gymnastics" with different
  trainers), `billing_type` (`per_lesson` | `monthly`), current price and a
  low-balance threshold. Identity is the row id, never the name.
- **regular_slots** and **slot_versions** — the weekly schedule of a course,
  split the same way reminders are: the slot says that this course has a weekly
  lesson at all, and a *list* of versions says when it happened and from when.
  Editing one row in place rewrote the past, so moving Логопед to Thursday
  claimed it had always been Thursday; a window is now expanded with the
  version that was in force over it. Every surface except the calendar sees
  only the version in force today. Expanded in Go rather than sent to the
  calendar as an RRULE: a recurrence from a UTC start is computed in UTC, so
  its instances are 168h apart instead of at the same wall-clock time, and
  every lesson drifted an hour at each clock change.
- **visits** — one attendance event: date plus status
  (`done` / `rescheduled` / `cancelled` / `skipped`).
- **payments** — money in: either N prepaid lessons, or a date range for a
  monthly pass.
- **trainers** and **trainer_absences** — who teaches a course and their
  date-range absences, which mute reminders and punch holes in the feed.
- **appointments** — one-off events: title, who, location, start and optional
  end, status (`planned` / `done` / `cancelled`), note, cost, the raw message a
  parse came from, and `created_by` — whoever entered it. `person` (who the
  visit is *for*) and `created_by` (who *wrote it down*) are different
  questions, and only the second is one the server can answer on its own.
- **reminders**, **reminder_rules**, **reminder_occurrences** — a recurring
  chore is three facts, kept apart so history stays honest. The reminder says
  what the chore is; a *list* of rule versions says how it repeated and from
  when; an occurrence row says what actually came due, with a status of
  `pending` / `done` / `skipped`. Rules are versioned because schedules change:
  moving the cashback from the 1st to the 5th must not retroactively claim it
  was always the 5th. Occurrences are stored rather than recomputed because a
  generated occurrence proves nothing — a row written when the moment arrived
  is what distinguishes "you forgot it" from "it was never scheduled".

The balance dashboard rolls the lesson side up: prepaid minus attended for
per-lesson courses, and "is today covered by a paid period" for monthly passes.

## Stack

- Go (`net/http`, `html/template`)
- SQLite via `modernc.org/sqlite` (pure Go, no CGO)
- `pressly/goose` migrations, embedded
- `gopkg.in/telebot.v4` for the Telegram bot
- `google.golang.org/genai` for free-text parsing (Gemini)
- the OpenAI chat-completions protocol over plain `net/http` to read plate
  photos and suggest new dishes
- Preact and htm, vendored, for the Mini App — no build step

## Running locally

```sh
go run ./cmd/server          # serves on :8080, db at data/family-hub.db
```

Flags: `-addr` (listen address), `-db` (SQLite path). Configuration is env
only — copy `.env.example` to `.env` and fill in what you need. Without
`GEMINI_API_KEY` everything works except free-text capture. Without
`AI_API_KEY` the cooking log, the evening check's «Інше» and the weekly dish
suggestions are off; the morning menu and the rest of the evening check still
work. Without `SCHOOL_MOODLE_URL` and its login there is no grades sync, no
`/grades` and no weekly review; without `SCHOOL_MOODLE_PORTAL_PAGE` there is no
`/tomorrow`.

To open the Mini App in a normal browser, set `MINI_DEV_USER` to a Telegram
user id that is also in `TELEGRAM_MINI_USERS`. It skips signature verification
only, and only while no webhook URL is configured.

## Deployment

Built on the dev machine, pushed to Docker Hub, pulled on the server — no CI:

```sh
docker build -t olegsmedyuk/family-hub:latest .
docker push olegsmedyuk/family-hub:latest
# then, from the dotfiles repo:
just deploy-hetzner-tag family-hub
```

Runs as a container behind Traefik with oauth2-proxy in front, except three
paths that cannot carry an oauth session: the bot webhook (secret path), the
ICS feed (token), and `/mini` (its own per-request check).

[`DEPLOY.md`](DEPLOY.md) is the runbook — the steps above in full, plus what a
new bot needs beyond a deploy.

[`ARCHITECTURE.md`](ARCHITECTURE.md) has the data model, the deployment
pipeline (SOPS + Ansible + Docker Hub), the bot internals, operational recipes
and the open backlog.

[`docs/brand/`](docs/brand/) is the mark and the files cut from it, including
what BotFather wants.
