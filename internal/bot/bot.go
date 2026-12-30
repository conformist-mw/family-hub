package bot

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	tele "gopkg.in/telebot.v4"

	"familyhub/internal/actor"
	"familyhub/internal/audit"
	"familyhub/internal/dish"
	"familyhub/internal/moodle"
	"familyhub/internal/parse"
	"familyhub/internal/reminders"
	"familyhub/internal/store"
)

type Config struct {
	Token            string
	WebhookURL       string
	WebhookSecret    string
	AllowedChats     []int64
	NotifyChat       int64 // where attendance reminders are pushed; 0 disables
	ReminderDelayMin int   // minutes after a slot's time to ask about it; <0 disables

	// CostPromptDelayMin is how long after an appointment starts the bot asks
	// what it cost; <0 disables the prompt entirely.
	CostPromptDelayMin int

	// Loc places stored wall-clock times: slot "HH:MM", appointment
	// starts_at, and the digest times below. It is time.Local in practice
	// (the deploy sets TZ in the container); the appointment code takes it
	// explicitly because it parses naive datetimes.
	Loc *time.Location

	// NotificationsEnabled gates the appointment digests (daily/weekly).
	// Default false: opt-in, so the app stays quiet unless explicitly turned
	// on. Home Assistant owns the morning/weekly summaries (its Remote
	// Calendar reads this app's ICS feed), so leaving this off avoids sending
	// the family group a duplicate message. Lesson reminders are unaffected.
	NotificationsEnabled bool
	DailyDigestTime      string // "HH:MM" in Loc; "" disables
	WeeklyDigestDOW      int    // 0=Sun..6=Sat; <0 disables
	WeeklyDigestTime     string // "HH:MM" in Loc

	// ReminderNagTime is when the bot lists the recurring chores nobody closed
	// today. "" disables it. Deliberately NOT behind NotificationsEnabled:
	// that flag is off in prod because Home Assistant already sends the
	// appointment summaries, and HA has nothing to say about what went
	// unfinished — it reads a calendar, not the record of what was closed.
	ReminderNagTime string

	// MenuTime is when the bot posts today's menu to choose from, and
	// MenuEveningTime when it asks what was actually eaten. "" disables
	// either. Not behind NotificationsEnabled: HA has no part in these — the
	// taps on their buttons come back to the bot.
	MenuTime        string
	MenuEveningTime string

	// DishSuggestDOW/Time is when the bot asks the model for new dishes to
	// try. DOW is 0=Sun..6=Sat and <0 disables, matching WeeklyDigestDOW; ""
	// for the time disables it too, and so does a nil Dish.
	DishSuggestDOW  int
	DishSuggestTime string

	// Reminders answers what came due and was left open. nil disables the nag
	// regardless of ReminderNagTime.
	Reminders *reminders.Service

	// People names the family by Telegram user id, so that "Я" in a captured
	// note and the byline on a cooking entry both resolve to the same person
	// even after somebody edits their Telegram profile. Empty just means
	// everyone is called whatever Telegram currently says.
	People actor.Roster

	// Dish works out which dishes a photograph shows. nil unless the deploy
	// carries a vision model; nil disables the cooking log and leaves the rest
	// of the bot untouched — the same bargain free-text capture makes with
	// GEMINI_API_KEY. The dishes themselves live in the local store.
	Dish *dish.Recognizer

	// Moodle syncs the school's gradebook into the local store. nil — a
	// deploy without Moodle credentials — leaves /grades unregistered: the
	// store would only ever answer that there are no grades yet.
	Moodle *moodle.Service

	// SchoolReviewDOW/Time is when the bot posts the review of the school
	// week. DOW is 0=Sun..6=Sat and <0 disables, matching DishSuggestDOW; ""
	// for the time disables it too, and so does a nil Moodle or one without a
	// week anchor — the review is about week N, and without the anchor there
	// is no N.
	SchoolReviewDOW  int
	SchoolReviewTime string

	// SchoolTomorrowTime is when the bot posts the next school day's plan,
	// on evenings before one; "" disables it. Like /tomorrow it needs the
	// report portal for the timetable and the week anchor for the topics.
	SchoolTomorrowTime string

	// SchoolAttendanceTime is when the bot sums up the day's lessons from the
	// school's CRM; "" disables it. It needs the report portal.
	SchoolAttendanceTime string
}

// menuEnabled and menuEveningEnabled gate on a configured time alone: the
// menu reads the local dish catalogue, which is there with or without a
// model, so a deploy without AI still gets the menu.
func (c Config) menuEnabled() bool {
	return c.MenuTime != ""
}

func (c Config) menuEveningEnabled() bool {
	return c.MenuEveningTime != ""
}

// dishSuggestEnabled needs the recognizer as well as a day and a time: the
// suggestions come from the model, and arming the clock without one would call a nil receiver in RunDigests'
// goroutine and take the whole server down with it.
func (c Config) dishSuggestEnabled() bool {
	return c.DishSuggestTime != "" && c.DishSuggestDOW >= 0 && c.Dish != nil
}

// schoolReviewEnabled needs the Moodle service and its week anchor as well as
// a day and a time: the clock firing without the service would call a nil
// receiver in RunDigests' goroutine, and without the anchor every review would
// name a week that is not the one on the school's site.
func (c Config) schoolReviewEnabled() bool {
	return c.SchoolReviewTime != "" && c.SchoolReviewDOW >= 0 &&
		c.Moodle != nil && c.Moodle.HasWeekAnchor()
}

// reviewCommandEnabled: /review reads the week the anchor names, so it needs
// both, but not the Friday clock.
func (c Config) reviewCommandEnabled() bool {
	return c.Moodle != nil && c.Moodle.HasWeekAnchor()
}

// tomorrowCommandEnabled: /tomorrow takes the timetable from the report portal
// and the topics from the week the anchor names.
func (c Config) tomorrowCommandEnabled() bool {
	return c.Moodle != nil && c.Moodle.HasWeekAnchor() && c.Moodle.HasPortal()
}

// schoolAttendanceEnabled: the summary reads the portal; the week anchor is
// not needed.
func (c Config) schoolAttendanceEnabled() bool {
	return c.SchoolAttendanceTime != "" && c.Moodle != nil && c.Moodle.HasPortal()
}

// schoolTomorrowEnabled adds the evening clock to what /tomorrow needs.
func (c Config) schoolTomorrowEnabled() bool {
	return c.SchoolTomorrowTime != "" && c.tomorrowCommandEnabled()
}

type Bot struct {
	b       *tele.Bot
	cfg     Config
	store   *store.Store
	logger  *slog.Logger
	allowed map[int64]bool

	// parser is nil when GEMINI_API_KEY is unset: the lessons half of the bot
	// works fine without an LLM, so a missing key disables free-text capture
	// instead of refusing to start.
	parser   *parse.Parser
	pending  *pendingStore
	awaiting *awaitingStore

	// cookedCards holds the confirmation cards of the cooking log between the
	// recognition and the taps that correct and confirm it.
	cookedCards *cookedPending

	// suggestRunning guards the weekly dish suggestions, which leave the
	// ticker's goroutine: without it a model call slow enough to outlast a
	// minute would have a second one started on top of the first.
	suggestRunning atomic.Bool

	// schoolReviewRunning does the same for the school review, the other
	// message built off the ticker's goroutine: it reads a page per course
	// from Moodle and first waits out any sync in progress.
	schoolReviewRunning atomic.Bool

	// schoolTomorrowRunning guards the evening plan the same way, and
	// attendanceRunning the attendance summary.
	schoolTomorrowRunning atomic.Bool
	attendanceRunning     atomic.Bool

	// paidTaps holds the warnings whose "оплатив" button has been taken, so a
	// double tap records one payment, not two. In memory only: the tap edits
	// the buttons away, so after a restart there is nothing left to tap.
	paidTaps sync.Map
}

// ParseChatIDs parses a comma-separated list of int64 chat ids.
// Empty entries are skipped; invalid entries are logged at warn level.
func ParseChatIDs(raw string, logger *slog.Logger) []int64 {
	var out []int64
	for _, p := range strings.Split(raw, ",") {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		id, err := strconv.ParseInt(p, 10, 64)
		if err != nil {
			if logger != nil {
				logger.Warn("bot: bad chat id in TELEGRAM_ALLOWED_CHATS", "value", p)
			}
			continue
		}
		out = append(out, id)
	}
	return out
}

func New(cfg Config, st *store.Store, parser *parse.Parser, logger *slog.Logger) (*Bot, error) {
	// In webhook mode the secret header is the auth layer in front of
	// ProcessUpdate: authMiddleware trusts the chat id from the update body,
	// so without the secret anyone who learns the (secret) path could forge
	// updates from an allowlisted chat. Refuse to start rather than run
	// silently unprotected — prod always has it via SOPS.
	if cfg.WebhookURL != "" && cfg.WebhookSecret == "" {
		return nil, fmt.Errorf("webhook mode requires TELEGRAM_WEBHOOK_SECRET")
	}
	pref := tele.Settings{Token: cfg.Token}
	// Use long polling only when no webhook URL is configured — otherwise we
	// process updates via the HTTP handler and do not need a poller.
	if cfg.WebhookURL == "" {
		pref.Poller = &tele.LongPoller{Timeout: 10 * time.Second}
	}

	tb, err := tele.NewBot(pref)
	if err != nil {
		return nil, err
	}

	if cfg.Loc == nil {
		cfg.Loc = time.Local
	}
	bot := &Bot{
		b:        tb,
		cfg:      cfg,
		store:    st,
		parser:   parser,
		logger:   logger,
		allowed:  make(map[int64]bool, len(cfg.AllowedChats)),
		pending:  newPendingStore(),
		awaiting: newAwaitingStore(),

		cookedCards: newCookedPending(),
	}
	for _, id := range cfg.AllowedChats {
		bot.allowed[id] = true
	}

	tb.Use(bot.authMiddleware)

	tb.Handle("/start", bot.cmdStart)
	tb.Handle("/help", bot.cmdHelp)
	tb.Handle("/balance", bot.cmdBalance)
	tb.Handle("/stats", bot.cmdStats)
	tb.Handle("/add", bot.cmdAdd)
	tb.Handle("/app", bot.cmdApp)

	tb.Handle(&tele.Btn{Unique: "rem_visit"}, bot.onReminderTap)
	tb.Handle(&tele.Btn{Unique: "add_course"}, bot.onAddCourse)
	tb.Handle(&tele.Btn{Unique: "add_date"}, bot.onAddDate)
	tb.Handle(&tele.Btn{Unique: "add_status"}, bot.onAddStatus)
	tb.Handle(&tele.Btn{Unique: "add_cancel"}, bot.onAddCancel)
	tb.Handle(&tele.Btn{Unique: "vis_reason"}, bot.onReasonTap)
	tb.Handle(&tele.Btn{Unique: "rem_chore"}, bot.onChoreTap)
	tb.Handle(&tele.Btn{Unique: paidUnique}, bot.onPaidTap)

	// The morning menu reads the local catalogue and needs no model, so its
	// buttons are live on every deploy — including one that sent a menu
	// before MENU_TIME was switched off.
	tb.Handle(&tele.Btn{Unique: menuPickUnique}, bot.onMenuPick)
	tb.Handle(&tele.Btn{Unique: menuShufUnique}, bot.onMenuShuf)
	tb.Handle(&tele.Btn{Unique: menuLeftUnique}, bot.onMenuLeft)
	// /menu composes with the model when there is one and falls back to the
	// rotation when there is not, so it is live on every deploy as well.
	tb.Handle("/menu", bot.cmdMenu)
	tb.Handle(&tele.Btn{Unique: planPickUnique}, bot.onPlanPick)
	tb.Handle(&tele.Btn{Unique: planMoreUnique}, bot.onPlanMore)
	// The evening check's answers only write rows, so they are live on every
	// deploy as well; "Інше" is the exception, registered with the cooking
	// log below, because its answer goes to the recognizer.
	tb.Handle(&tele.Btn{Unique: eveYesUnique}, bot.onEveningYes)
	tb.Handle(&tele.Btn{Unique: evePickUnique}, bot.onEveningPick)
	tb.Handle(&tele.Btn{Unique: eveHomeUnique}, bot.onEveningHome)
	tb.Handle(&tele.Btn{Unique: eveRejUnique}, bot.onEveningRej)

	// Appointments. /list, /week and their callbacks only read and edit stored
	// rows, so they work with or without a parser. OnText is registered
	// unconditionally too: it also delivers the reply to a field-edit prompt
	// (title/who), which needs no LLM — free-text capture inside it is what
	// the parser gates.
	tb.Handle("/week", bot.cmdWeek)
	tb.Handle("/list", bot.cmdList)
	tb.Handle(&tele.Btn{Unique: "lst_nav"}, bot.onNav)
	tb.Handle(&tele.Btn{Unique: "lst_arm"}, bot.onArm)
	tb.Handle(&tele.Btn{Unique: "lst_del"}, bot.onDel)
	tb.Handle(&tele.Btn{Unique: "appt_cost"}, bot.onCostButton)
	tb.Handle(tele.OnText, bot.onText)

	if parser != nil {
		tb.Handle("/visit", bot.cmdVisit)
		tb.Handle(&tele.Btn{Unique: "appt_save"}, bot.onSave)
		tb.Handle(&tele.Btn{Unique: "appt_update"}, bot.onUpdate)
		tb.Handle(&tele.Btn{Unique: "appt_cancel"}, bot.onCancel)
	} else {
		logger.Info("bot: free-text capture disabled (GEMINI_API_KEY not set)")
	}

	// The cooking log. OnPhoto is registered only with a recognizer: without
	// one a photo has nowhere to go, and the handler would download every
	// picture the family posts to find that out.
	if cfg.Dish != nil {
		tb.Handle("/cooked", bot.cmdCooked)
		tb.Handle(tele.OnPhoto, bot.onPhoto)
		tb.Handle(&tele.Btn{Unique: "ckd_ok"}, bot.onCookedConfirm)
		tb.Handle(&tele.Btn{Unique: "ckd_new"}, bot.onCookedNew)
		tb.Handle(&tele.Btn{Unique: "ckd_day"}, bot.onCookedDay)
		tb.Handle(&tele.Btn{Unique: "ckd_slot"}, bot.onCookedSlot)
		tb.Handle(&tele.Btn{Unique: "ckd_item"}, bot.onCookedItem)
		tb.Handle(&tele.Btn{Unique: "ckd_back"}, bot.onCookedBack)
		tb.Handle(&tele.Btn{Unique: "ckd_pick"}, bot.onCookedPick)
		tb.Handle(&tele.Btn{Unique: "ckd_drop"}, bot.onCookedDrop)
		tb.Handle(&tele.Btn{Unique: "ckd_cancel"}, bot.onCookedCancel)
		tb.Handle(&tele.Btn{Unique: eveOtherUnique}, bot.onEveningOther)
		// The suggestions come from the same model, so without one there is
		// never a card for these buttons to belong to.
		tb.Handle(&tele.Btn{Unique: suggAddUnique}, bot.onSuggestAdd)
		tb.Handle(&tele.Btn{Unique: suggMaybeUnique}, bot.onSuggestMaybe)
		tb.Handle(&tele.Btn{Unique: suggNoUnique}, bot.onSuggestNo)
	} else {
		logger.Info("bot: cooking log disabled (AI_API_KEY not set)")
	}

	// /grades reads the store the sync fills, never Moodle itself.
	if cfg.Moodle != nil {
		tb.Handle("/grades", bot.cmdGrades)
	}
	// /review needs the anchor to name the week, like the Friday clock.
	if cfg.reviewCommandEnabled() {
		tb.Handle("/review", bot.cmdReview)
	}
	if cfg.tomorrowCommandEnabled() {
		tb.Handle("/tomorrow", bot.cmdTomorrow)
		tb.Handle("/noschool", bot.cmdNoSchool)
	}

	// Populate the "/" menu — how the group discovers the appointment commands
	// (best-effort; a network hiccup here must not block startup).
	cmds := []tele.Command{
		{Text: "app", Description: "Відкрити застосунок"},
		{Text: "add", Description: "Відмітити заняття"},
		{Text: "balance", Description: "Баланс по курсах"},
		{Text: "stats", Description: "Скільки витрачено"},
	}
	if parser != nil {
		cmds = append(cmds, tele.Command{Text: "visit", Description: "Записати візит: /visit завтра 15:00 педикюр"})
	}
	cmds = append(cmds, tele.Command{Text: "menu", Description: "Що готувати завтра: кілька варіантів меню"})
	if cfg.Dish != nil {
		cmds = append(cmds, tele.Command{Text: "cooked", Description: "Що приготували: фото тарілки або /cooked драники"})
	}
	if cfg.Moodle != nil {
		cmds = append(cmds, tele.Command{Text: "grades", Description: "Шкільні оцінки й середні по предметах"})
	}
	if cfg.reviewCommandEnabled() {
		cmds = append(cmds, tele.Command{Text: "review", Description: "Огляд шкільного тижня"})
	}
	if cfg.tomorrowCommandEnabled() {
		cmds = append(cmds, tele.Command{Text: "tomorrow", Description: "Що завтра в школі: уроки, теми, що спитати"},
			tele.Command{Text: "noschool", Description: "Шкільні вихідні й канікули: /noschool 31.12-10.01"})
	}
	cmds = append(cmds,
		tele.Command{Text: "week", Description: "Записи на найближчий тиждень"},
		tele.Command{Text: "list", Description: "Записи по тижнях: перенести, виправити, скасувати"},
		tele.Command{Text: "help", Description: "Довідка"},
	)
	if err := tb.SetCommands(cmds); err != nil {
		logger.Warn("bot: set commands", "err", err)
	}

	return bot, nil
}

func (b *Bot) WebhookMode() bool { return b.cfg.WebhookURL != "" }

// WebhookPath returns the path component of the configured webhook URL.
// It is used to mount the HTTP handler on the right route. Falls back to
// /tgwebhook if the URL is malformed or has no path.
func (b *Bot) WebhookPath() string {
	u, err := url.Parse(b.cfg.WebhookURL)
	if err != nil || u.Path == "" || u.Path == "/" {
		return "/tgwebhook"
	}
	return u.Path
}

// RunPolling starts long-polling in the foreground and returns when ctx is
// cancelled. It is the only place telebot's Stop() may be called: Stop()
// handshakes over an unbuffered channel that only the Start() loop drains,
// so calling it in webhook mode (no Start loop) or a second time after the
// loop exited blocks forever.
func (b *Bot) RunPolling(ctx context.Context) {
	go func() {
		<-ctx.Done()
		b.b.Stop()
	}()
	b.logger.Info("bot: starting polling")
	b.b.Start()
}

// NotifyText posts plain text to the notify chat. Implements web.Notifier for
// the audit page's "send to group" button.
func (b *Bot) NotifyText(text string) error { return b.notify(text) }

// NotifyHTML posts with Telegram's HTML parse mode, for the group notifications
// internal/appointments builds — they carry <b> markup and escape the rest.
// Implements appointments.Notifier, so a visit written down on the web or in the
// Mini App reaches the group the same way one captured by the bot does.
func (b *Bot) NotifyHTML(text string) error { return b.notify(text, tele.ModeHTML) }

// messageLimit is the size a message is split to, in bytes: Telegram caps a
// message at 4096 characters, and bytes never undercount them.
const messageLimit = 4000

// notify sends to the notify chat, split into ≤messageLimit chunks. The split
// falls on line boundaries and every line closes its own tags, so chunking
// cannot cut HTML in half. No notify chat means nowhere to post, which is not
// an error.
func (b *Bot) notify(text string, opts ...any) error {
	if b.cfg.NotifyChat == 0 {
		return nil
	}
	chunks := audit.SplitMessage(text, messageLimit)
	for i, chunk := range chunks {
		// Only the last chunk carries the app button: one per chunk would put
		// three of them under a long reconciliation.
		var err error
		if i == len(chunks)-1 {
			_, err = b.sendToGroup(chunk, opts...)
		} else {
			_, err = b.b.Send(tele.ChatID(b.cfg.NotifyChat), chunk, opts...)
		}
		if err != nil {
			return err
		}
	}
	return nil
}

// sendToGroup is the only way this bot posts to the family group on its own
// initiative, so the "open the app" button (see miniapp.go) cannot be forgotten
// on a new kind of message. It returns a nil message when no notify chat is
// configured — there is nowhere to post, which is not an error.
func (b *Bot) sendToGroup(what any, opts ...any) (*tele.Message, error) {
	if b.cfg.NotifyChat == 0 {
		return nil, nil
	}
	return b.b.Send(tele.ChatID(b.cfg.NotifyChat), what, b.withAppButton(opts)...)
}

// RegisterWebhook tells Telegram to deliver updates to our public URL.
func (b *Bot) RegisterWebhook() error {
	w := &tele.Webhook{
		Endpoint:    &tele.WebhookEndpoint{PublicURL: b.cfg.WebhookURL},
		SecretToken: b.cfg.WebhookSecret,
	}
	return b.b.SetWebhook(w)
}

// WebhookHandler serves incoming Telegram updates from our HTTP mux.
func (b *Bot) WebhookHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if b.cfg.WebhookSecret != "" {
			if r.Header.Get("X-Telegram-Bot-Api-Secret-Token") != b.cfg.WebhookSecret {
				http.Error(w, "forbidden", http.StatusForbidden)
				return
			}
		}
		var u tele.Update
		if err := json.NewDecoder(r.Body).Decode(&u); err != nil {
			b.logger.Warn("bot: bad webhook payload", "err", err)
			http.Error(w, "bad request", http.StatusBadRequest)
			return
		}
		b.b.ProcessUpdate(u)
		w.WriteHeader(http.StatusOK)
	})
}

func (b *Bot) authMiddleware(next tele.HandlerFunc) tele.HandlerFunc {
	return func(c tele.Context) error {
		// If no whitelist is configured, allow everyone but warn — the user
		// has the only knowledge of the bot's username, but it's still loose.
		if len(b.allowed) == 0 {
			return next(c)
		}
		chat := c.Chat()
		if chat == nil || !b.allowed[chat.ID] {
			id := int64(0)
			username := ""
			if chat != nil {
				id = chat.ID
			}
			if c.Sender() != nil {
				username = c.Sender().Username
			}
			b.logger.Warn("bot: unauthorized chat", "chat_id", id, "user", username)
			return c.Send("Доступ заборонено.")
		}
		return next(c)
	}
}
