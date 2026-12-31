package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/joho/godotenv"

	"familyhub/internal/actor"
	"familyhub/internal/app"
	"familyhub/internal/bot"
	"familyhub/internal/db"
	"familyhub/internal/dish"
	"familyhub/internal/mini"
	"familyhub/internal/moodle"
	"familyhub/internal/parse"
	"familyhub/internal/reminders"
	"familyhub/internal/store"
	"familyhub/internal/web"
)

func main() {
	addr := flag.String("addr", ":8080", "HTTP listen address")
	dbPath := flag.String("db", "data/family-hub.db", "SQLite database path")
	flag.Parse()

	// Load .env for local development; absence is not an error (prod uses
	// real env vars from the Ansible role).
	_ = godotenv.Load()

	logger := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelInfo}))
	slog.SetDefault(logger)

	database, err := db.Open(*dbPath)
	if err != nil {
		logger.Error("open db", "err", err)
		os.Exit(1)
	}
	defer database.Close()

	if err := db.Migrate(database); err != nil {
		logger.Error("migrate", "err", err)
		os.Exit(1)
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	st := store.New(database)

	// One roster for both surfaces: a payment entered in the Mini App and a
	// meal recorded by the bot must carry the same name for the same person.
	people := actor.ParseRoster(os.Getenv("TELEGRAM_PEOPLE"))

	// The reminder materialiser runs independently of the bot and of whether
	// notifications are on at all. It writes the record of what came due, and
	// hanging that off RunDigests — which bails out without NOTIFICATIONS_ENABLED
	// or a notify chat — would put data integrity behind a flag for optional
	// messages: switch the digests off and the history silently stops.
	remindersSvc := reminders.NewService(st, time.Local, logger, time.Now)
	go remindersSvc.RunMaterialiser(ctx)

	// The Moodle sync, like the materialiser, does not depend on the bot: the
	// grades it stores are served by /grades whenever the bot comes up, so it
	// runs without TELEGRAM_BOT_TOKEN too, just with nobody to announce to.
	// It is built here, before the bot, because the bot's /grades and weekly
	// review read through it; the notify callback is attached after bot.New.
	schoolMoodle, err := schoolMoodleFromEnv(os.Getenv)
	if err != nil {
		logger.Warn("moodle: weekly review disabled", "err", err)
	}
	var moodleSvc *moodle.Service
	if schoolMoodle != nil {
		moodleSvc = moodle.NewService(st, moodle.NewClient(schoolMoodle.URL), schoolMoodle.Service,
			time.Local, logger, time.Now)
	} else {
		logger.Info("moodle: disabled (SCHOOL_MOODLE_URL, _USERNAME or _PASSWORD not set)")
	}

	var lessonsBot *bot.Bot
	var webhookHandler http.Handler
	var webhookPath string
	// Typed as the interface and assigned only when the bot can actually
	// send: a nil *bot.Bot stuffed into an interface would be non-nil and
	// the send button would render against a dead bot.
	var notifier web.Notifier
	// The same reason: the Mini App redraws the morning menu through the bot.
	var menuBoard mini.MenuBoard
	// Declared out here because the Mini App reads typed dish names through
	// it too; nil when AI_API_KEY is unset.
	var recognizer *dish.Recognizer
	token := os.Getenv("TELEGRAM_BOT_TOKEN")
	if token != "" {
		notifyChat, _ := strconv.ParseInt(os.Getenv("TELEGRAM_NOTIFY_CHAT"), 10, 64)
		reminderDelay := 60
		if v, err := strconv.Atoi(os.Getenv("TELEGRAM_REMINDER_DELAY_MIN")); err == nil {
			reminderDelay = v
		}
		costPromptDelay := 60
		if v, err := strconv.Atoi(os.Getenv("APPOINTMENT_COST_PROMPT_MIN")); err == nil {
			costPromptDelay = v
		}
		// Free-text capture is optional: without a Gemini key the bot runs with
		// a nil parser and everything except capture keeps working.
		var parser *parse.Parser
		if apiKey := os.Getenv("GEMINI_API_KEY"); apiKey != "" {
			modelName := os.Getenv("GEMINI_MODEL")
			if modelName == "" {
				modelName = "gemini-flash-lite-latest"
			}
			// A broken parser must not take the whole app down: lessons
			// reminders, the web UI and the ICS feed HA polls do not need it.
			// Capture degrades to "not registered", exactly as with no key.
			parser, err = parse.New(ctx, apiKey, modelName, time.Local, splitCSV(os.Getenv("VISIT_PEOPLE")))
			if err != nil {
				logger.Error("parser init failed, continuing without free-text capture", "err", err)
				parser = nil
			}
		}

		// The cooking log needs a model to look at the photograph; what it
		// sees is written to the local store. A missing key leaves the
		// recognizer nil, which the bot reads as "not configured" and skips.
		if aiKey := os.Getenv("AI_API_KEY"); aiKey != "" {
			// The model tier matters: on a plate holding a main dish plus side
			// salads, the cheaper tiers consistently answered with the whole
			// plate ("English breakfast") instead of the dish. The measured
			// default was gpt-5.6-luna; gpt-6-luna replaced it on price and
			// has not been through that plate.
			aiBase := os.Getenv("AI_BASE_URL")
			if aiBase == "" {
				aiBase = "https://api.openai.com/v1"
			}
			aiModel := os.Getenv("AI_MODEL")
			if aiModel == "" {
				aiModel = "gpt-6-luna"
			}
			recognizer = dish.New(aiBase, aiKey, aiModel)
		}

		cfg := bot.Config{
			Token:                token,
			WebhookURL:           os.Getenv("TELEGRAM_WEBHOOK_URL"),
			WebhookSecret:        os.Getenv("TELEGRAM_WEBHOOK_SECRET"),
			AllowedChats:         bot.ParseChatIDs(os.Getenv("TELEGRAM_ALLOWED_CHATS"), logger),
			NotifyChat:           notifyChat,
			ReminderDelayMin:     reminderDelay,
			CostPromptDelayMin:   costPromptDelay,
			Loc:                  time.Local, // TZ comes from the container env
			NotificationsEnabled: parseBool(os.Getenv("NOTIFICATIONS_ENABLED")),
			DailyDigestTime:      os.Getenv("DAILY_DIGEST_TIME"),
			WeeklyDigestDOW:      parseDOW(os.Getenv("WEEKLY_DIGEST_DOW")),
			WeeklyDigestTime:     os.Getenv("WEEKLY_DIGEST_TIME"),
			// Not behind NOTIFICATIONS_ENABLED: that flag is off in prod
			// because HA sends the appointment summaries, and HA has nothing
			// to say about what went unfinished.
			ReminderNagTime: os.Getenv("REMINDER_NAG_TIME"),
			Reminders:       remindersSvc,
			People:          people,
			Dish:            recognizer,
			Moodle:          moodleSvc,
			// Not behind NOTIFICATIONS_ENABLED either: HA knows nothing of
			// the school's site. Without Moodle (nil moodleSvc) the review
			// stays off whatever these say.
			SchoolReviewDOW:      parseDOW(os.Getenv("SCHOOL_MOODLE_REVIEW_DOW")),
			SchoolReviewTime:     strings.TrimSpace(os.Getenv("SCHOOL_MOODLE_REVIEW_TIME")),
			SchoolTomorrowTime:   strings.TrimSpace(os.Getenv("SCHOOL_MOODLE_TOMORROW_TIME")),
			SchoolAttendanceTime: strings.TrimSpace(os.Getenv("SCHOOL_MOODLE_ATTENDANCE_TIME")),
		}
		cfg = withMenuEnv(cfg, os.Getenv)
		// No deferred Stop(): telebot's Stop() handshakes with the Start()
		// loop, which webhook mode never runs and polling mode has already
		// stopped via ctx by the time defers fire — either way it deadlocks
		// and Docker escalates to SIGKILL. RunPolling owns its own stop.
		lessonsBot, err = bot.New(cfg, st, parser, logger)
		if err != nil {
			logger.Error("bot init", "err", err)
			os.Exit(1)
		}
		if moodleSvc != nil {
			moodleSvc.SetNotify(lessonsBot.NotifyNewGrades)
			moodleSvc.SetAttendanceNotify(lessonsBot.NotifyAttendance)
		}

		if lessonsBot.WebhookMode() {
			webhookHandler = lessonsBot.WebhookHandler()
			webhookPath = lessonsBot.WebhookPath()
			if err := lessonsBot.RegisterWebhook(); err != nil {
				logger.Error("bot: register webhook", "err", err)
			} else {
				logger.Info("bot: webhook registered")
			}
		} else {
			go lessonsBot.RunPolling(ctx)
		}
		// Two independent tickers: lesson reminders (always on) and appointment
		// digests (gated by NOTIFICATIONS_ENABLED — HA owns those summaries in
		// prod, so it stays off there).
		go lessonsBot.RunScheduler(ctx)
		go lessonsBot.RunDigests(ctx)
		go lessonsBot.RunCostPrompts(ctx)
		go lessonsBot.RunBillingReminders(ctx)
		if notifyChat != 0 {
			notifier = lessonsBot
			menuBoard = lessonsBot
		}
	} else {
		logger.Info("bot: disabled (TELEGRAM_BOT_TOKEN not set)")
	}
	// Started only now, so the first sync — which runs at once — already has
	// the bot's notify callback and does not swallow the grades it finds new.
	if moodleSvc != nil {
		go moodleSvc.Run(ctx)
	}

	webHandler := web.NewRouter(database, logger, webhookPath, webhookHandler, notifier, remindersSvc, menuBoard)

	// initData verification is an HMAC keyed by the bot token, so with no token
	// there is nothing to mount — the same shape as free-text capture without
	// a Gemini key.
	var miniHandler http.Handler
	if token == "" {
		logger.Info("mini: disabled (TELEGRAM_BOT_TOKEN not set)")
	} else {
		devUser, _ := strconv.ParseInt(os.Getenv("MINI_DEV_USER"), 10, 64)
		miniRouter, err := mini.NewRouter(st, logger, mini.Config{
			BotToken:     token,
			AllowedUsers: mini.ParseUserIDs(os.Getenv("TELEGRAM_MINI_USERS"), logger),
			People:       people,
			DevUser:      devUser,
			WebhookURL:   os.Getenv("TELEGRAM_WEBHOOK_URL"),
			Loc:          time.Local,
			// Same value the web UI gets: a visit added on a phone must reach the
			// family group exactly like one captured by the bot.
			Notifier:  notifier,
			Menu:      menuBoard,
			Dish:      recognizer,
			Reminders: remindersSvc,
			WebUser:   web.ActorName,
		})
		if err != nil {
			logger.Error("mini: init", "err", err)
			os.Exit(1)
		}
		miniHandler = miniRouter
		logger.Info("mini: mounted at /mini")
	}

	// The installed app needs the Mini App's API under it, so it is on when
	// that is.
	var appHandler http.Handler
	if miniHandler != nil {
		h, err := app.New(app.Config{Store: st, Logger: logger, Loc: time.Local})
		if err != nil {
			logger.Error("app: init", "err", err)
			os.Exit(1)
		}
		appHandler = h
		logger.Info("app: mounted at /app")
	}

	srv := &http.Server{
		Addr:              *addr,
		Handler:           buildHandler(webHandler, miniHandler, appHandler),
		ReadHeaderTimeout: 5 * time.Second,
	}

	go func() {
		logger.Info("listening", "addr", *addr)
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			logger.Error("listen", "err", err)
			stop()
		}
	}()

	<-ctx.Done()
	logger.Info("shutting down")

	shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := srv.Shutdown(shutdownCtx); err != nil {
		logger.Error("shutdown", "err", err)
	}
}

// buildHandler composes the two HTTP surfaces. They are deliberately separate
// handlers rather than one shared mux: /mini/* must not pass through web's
// csrfGuard — it authenticates each request with a header and so has no
// ambient credential to protect — and must not inherit the web layout or its
// OAuth-proxy assumptions. /app/* is the installed app behind the proxy: its
// screens from internal/app, its API from the Mini App's handlers, which bring
// their own cross-site check. A nil miniHandler means the Mini App is off; a
// nil appHandler means the installed app is.
func buildHandler(webHandler, miniHandler, appHandler http.Handler) http.Handler {
	root := http.NewServeMux()
	root.Handle("/", webHandler)
	if miniHandler != nil {
		root.Handle("/mini/", miniHandler)
	}
	if miniHandler != nil && appHandler != nil {
		root.Handle("GET /{$}", phoneToApp(webHandler))
		root.Handle("/app/", appHandler)
		root.Handle("/app/api/", miniHandler)
		for _, p := range app.APIPrefixes {
			root.Handle(p, appHandler)
		}
	}
	return root
}

// phoneToApp sends a phone that arrives at the site's root to the installed
// app: the root is the address people type and save, and an icon saved from it
// would open the desktop site. Only an arrival is sent on. A link inside the
// site still leads to its front page, and ?site asks for it by name, for the
// app's own link, which iOS may open in a browser view that looks like an
// arrival.
func phoneToApp(site http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		phone := r.Header.Get("Sec-CH-UA-Mobile") == "?1" || strings.Contains(r.UserAgent(), "Mobi")
		if phone && r.Header.Get("Sec-Fetch-Site") != "same-origin" && !r.URL.Query().Has("site") {
			w.Header().Set("Cache-Control", "no-store")
			http.Redirect(w, r, "/app/", http.StatusFound)
			return
		}
		site.ServeHTTP(w, r)
	})
}

// withMenuEnv sets the menu's three clocks. The menu is exempt from
// NOTIFICATIONS_ENABLED too: HA has no part in it, the taps on its buttons
// come back to the bot. An unset DISH_SUGGEST_DOW parses to -1, so the
// suggestions stay off rather than landing on Sunday. It sits outside the
// bot.Config literal, unlike the other clocks, only as a test seam: getenv is
// injected so main_test can check the wiring without touching the process env.
func withMenuEnv(cfg bot.Config, getenv func(string) string) bot.Config {
	cfg.MenuTime = getenv("MENU_TIME")
	cfg.MenuEveningTime = getenv("MENU_EVENING_TIME")
	cfg.DishSuggestDOW = parseDOW(getenv("DISH_SUGGEST_DOW"))
	cfg.DishSuggestTime = getenv("DISH_SUGGEST_TIME")
	return cfg
}

// schoolMoodleEnv is the SCHOOL_MOODLE_* configuration of the sync: the site
// and the service's settings. The weekly review's day and time go straight
// into bot.Config.
type schoolMoodleEnv struct {
	URL     string
	Service moodle.Config
}

// schoolMoodleFromEnv reads SCHOOL_MOODLE_*. It returns nil when the URL,
// username or password is missing: there is no default site, and a sync that
// cannot log in would only fill the log with errors. An unset, unparseable or
// non-positive SCHOOL_MOODLE_SYNC_INTERVAL leaves Interval zero, which the
// service reads as its default. An unparseable SCHOOL_MOODLE_WEEK0 leaves the
// sync on and only the weekly review off (no anchor, no week number); the
// error says why. SCHOOL_MOODLE_PORTAL_PAGE, the Moodle page that embeds the
// school's report portal, is optional: without it there is no timetable and
// no /tomorrow.
func schoolMoodleFromEnv(getenv func(string) string) (*schoolMoodleEnv, error) {
	url := strings.TrimSpace(getenv("SCHOOL_MOODLE_URL"))
	username := strings.TrimSpace(getenv("SCHOOL_MOODLE_USERNAME"))
	password := getenv("SCHOOL_MOODLE_PASSWORD")
	if url == "" || username == "" || password == "" {
		return nil, nil
	}
	env := &schoolMoodleEnv{
		URL: url,
		Service: moodle.Config{
			Username:   username,
			Password:   password,
			PortalPage: strings.TrimSpace(getenv("SCHOOL_MOODLE_PORTAL_PAGE")),
		},
	}
	if d, err := time.ParseDuration(strings.TrimSpace(getenv("SCHOOL_MOODLE_SYNC_INTERVAL"))); err == nil && d > 0 {
		env.Service.Interval = d
	}
	var err error
	if w := strings.TrimSpace(getenv("SCHOOL_MOODLE_WEEK0")); w != "" {
		var week0 time.Time
		if week0, err = time.Parse("2006-01-02", w); err != nil {
			err = fmt.Errorf("SCHOOL_MOODLE_WEEK0 %q is not YYYY-MM-DD", w)
		} else {
			env.Service.Week0 = week0
		}
	}
	return env, err
}

// parseDOW returns 0..6 for a valid day-of-week, or -1 (disabled) otherwise.
func parseDOW(s string) int {
	s = strings.TrimSpace(s)
	if s == "" {
		return -1
	}
	n, err := strconv.Atoi(s)
	if err != nil || n < 0 || n > 6 {
		return -1
	}
	return n
}

// parseBool reports whether s is a truthy value (1/t/true/yes/on, any case).
// Anything else — including empty/unset — is false, so the appointment digests
// stay opt-in.
func parseBool(s string) bool {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "1", "t", "true", "yes", "y", "on":
		return true
	default:
		return false
	}
}

// envInt reads an integer env var, falling back to def when unset or unparseable.
func envInt(key string, def int) int {
	if v, err := strconv.Atoi(strings.TrimSpace(os.Getenv(key))); err == nil {
		return v
	}
	return def
}

// envDuration reads a Go duration env var ("12h", "30m"), falling back to def
// when unset, unparseable or non-positive.
func envDuration(key string, def time.Duration) time.Duration {
	if d, err := time.ParseDuration(strings.TrimSpace(os.Getenv(key))); err == nil && d > 0 {
		return d
	}
	return def
}

// splitCSV parses a comma-separated list, dropping empty entries — the people
// hint list the parser uses to normalize "who".
func splitCSV(s string) []string {
	var out []string
	for _, p := range strings.Split(s, ",") {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}
