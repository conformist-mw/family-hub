// Package app serves the installable phone app at /app/: its shell, its
// scripts and styles, its service worker, and the part of its API that the
// Mini App never had. It started as the Mini App's screens grown apart from
// Telegram.
//
//	/app/               shell
//	/app/sw.js          service worker, here so its scope can be the whole of /app/
//	/app/assets/<v>/*   JS, CSS, vendored Preact+htm; <v> is the deploy
//	/app/api/meters/*   Дім: the month's readings, the reading form
//	/app/api/lessons/*  the visits journal and its form, the payments list
//
// The rest of /app/api/* is still internal/mini's handlers, routed there by
// cmd/server. Everything under /app sits behind the forward-auth proxy, so a
// request that reaches this package is a signed-in family member's. The
// manifest and the icons therefore stay under /mini/assets/, the one prefix
// without the login: a phone installing the app fetches them without the
// session cookie.
package app

import (
	"embed"
	"encoding/json"
	"io/fs"
	"log/slog"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"familyhub/internal/model"
	"familyhub/internal/store"
)

//go:embed static
var staticFS embed.FS

// Store is what this package reads and writes. *store.Store has all of it;
// tests hand in a fake.
type Store interface {
	AddressesActive() ([]model.Address, error)
	AddressByID(id int64) (model.Address, error)
	UtilityByID(id int64) (model.Utility, error)
	TariffByID(id int64) (model.Tariff, error)
	CurrentMonthStatus(period string, addressID int64) ([]store.UtilityMonthlyStatus, error)
	ReadingByID(id int64) (store.ReadingView, error)
	LatestReadingForUtility(utilityID int64) (store.ReadingView, error)
	CreateReading(r model.Reading) (int64, error)
	UpdateReading(r model.Reading) error
	TogglePaid(id int64, today string) error
	DeleteReading(id int64) error

	ListEnrollments(activeOnly bool) ([]model.Enrollment, error)
	FrequentActiveEnrollments(limit int) ([]model.Enrollment, error)
	FrequentComments(limit int) ([]string, error)
	ListVisits(f store.VisitFilter) ([]model.Visit, error)
	GetVisit(id int64) (model.Visit, error)
	CreateVisit(enrollmentID int64, date, status, comment string) (int64, error)
	UpdateVisit(id, enrollmentID int64, date, status, comment string) error
	DeleteVisit(id int64) error
	ListPayments(f store.PaymentFilter) ([]model.Payment, error)
	TotalPaid(personID int64) (float64, error)
}

type Config struct {
	Store  Store
	Logger *slog.Logger
	// Loc is the family's clock, for "this month" and "today"; nil is
	// time.Local.
	Loc *time.Location
	// Now is injectable for tests; nil means time.Now.
	Now func() time.Time
}

type handler struct {
	store Store
	log   *slog.Logger
	loc   *time.Location
	now   func() time.Time
}

// New returns the handler for /app/ except the API paths that stay with
// internal/mini; see APIPrefixes for the ones it answers.
func New(cfg Config) (http.Handler, error) {
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	if cfg.Loc == nil {
		cfg.Loc = time.Local
	}
	if cfg.Logger == nil {
		cfg.Logger = slog.Default()
	}
	assets, err := fs.Sub(staticFS, "static")
	if err != nil {
		return nil, err
	}
	h := &handler{store: cfg.Store, log: cfg.Logger, loc: cfg.Loc, now: cfg.Now}

	// The process start time busts caches on restart, which is exactly when
	// the assets can have changed. There is no build step and so no hashed
	// filenames to do it instead. It is a path segment and not ?v=, because the
	// modules import each other by relative URL: a path is inherited by every
	// import, a query only by the file that was asked for, and the service
	// worker would pair a new app.js with the last deploy's modules.
	version := strconv.FormatInt(cfg.Now().Unix(), 10)

	mux := http.NewServeMux()
	mux.HandleFunc("GET /app/{$}", page(cfg.Logger, "index.html", "text/html; charset=utf-8", version))
	mux.HandleFunc("GET /app/sw.js", page(cfg.Logger, "sw.js", "text/javascript; charset=utf-8", version))
	files := http.FileServerFS(assets)
	mux.Handle("GET /app/assets/{version}/", noStore(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.StripPrefix("/app/assets/"+r.PathValue("version"), files).ServeHTTP(w, r)
	})))
	if h.store != nil {
		h.mountMeters(mux)
		h.mountLessons(mux)
	}
	return sameOriginWrites(cfg.Logger, mux), nil
}

// APIPrefixes are the /app/api/ subtrees this package answers; cmd/server
// routes them here and the rest of /app/api/ to internal/mini.
var APIPrefixes = []string{"/app/api/meters/", "/app/api/lessons/"}

// page serves one embedded file with __V__ replaced by the asset version.
func page(logger *slog.Logger, name, contentType, version string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		body, err := staticFS.ReadFile("static/" + name)
		if err != nil {
			logger.Error("app: read", "file", name, "err", err)
			http.Error(w, "internal error", http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", contentType)
		w.Header().Set("Cache-Control", "no-store")
		w.Write([]byte(strings.ReplaceAll(string(body), "__V__", version)))
	}
}

// noStore keeps the assets out of Cloudflare's default four-hour cache; see
// the same function in internal/mini for the evening that taught it.
func noStore(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store, must-revalidate")
		next.ServeHTTP(w, r)
	})
}

// sameOriginWrites refuses a write another site's page sent. The proxy's
// session is a cookie, an ambient credential that such a page could ride;
// browsers put Origin (and Sec-Fetch-Site) on every non-GET fetch, so a write
// with neither did not come from this app either.
func sameOriginWrites(logger *slog.Logger, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet || r.Method == http.MethodHead || sameOrigin(r) {
			next.ServeHTTP(w, r)
			return
		}
		logger.Warn("app: cross-site write rejected", "path", r.URL.Path,
			"origin", r.Header.Get("Origin"), "sec_fetch_site", r.Header.Get("Sec-Fetch-Site"))
		writeJSON(logger, w, http.StatusForbidden, errorBody(&apiError{code: "forbidden", message: "Доступ заборонено"}))
	})
}

func sameOrigin(r *http.Request) bool {
	if site := r.Header.Get("Sec-Fetch-Site"); site != "" {
		return site == "same-origin"
	}
	u, err := url.Parse(r.Header.Get("Origin"))
	return err == nil && u.Host != "" && u.Host == r.Host
}

// ── JSON ─────────────────────────────────────────────────────────────────────

// apiError is the shape the client's api() reads: a code to branch on, a
// message to show, and the form field it belongs to, if any.
type apiError struct {
	status  int
	code    string
	field   string
	message string
}

func errorBody(e *apiError) map[string]any {
	body := map[string]any{"code": e.code, "message": e.message}
	if e.field != "" {
		body["field"] = e.field
	}
	return map[string]any{"error": body}
}

func writeJSON(logger *slog.Logger, w http.ResponseWriter, status int, body any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	if err := json.NewEncoder(w).Encode(body); err != nil {
		logger.Error("app: write json", "err", err)
	}
}

func (h *handler) writeJSON(w http.ResponseWriter, status int, body any) {
	writeJSON(h.log, w, status, body)
}

func (h *handler) fail(w http.ResponseWriter, e *apiError) {
	h.writeJSON(w, e.status, errorBody(e))
}

func (h *handler) internal(w http.ResponseWriter, what string, err error) {
	h.log.Error("app: "+what, "err", err)
	h.fail(w, &apiError{status: http.StatusInternalServerError, code: "internal", message: "Щось пішло не так"})
}

// readJSON decodes a request body, answering 400 itself when it cannot.
func (h *handler) readJSON(w http.ResponseWriter, r *http.Request, dst any) bool {
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10))
	if err := dec.Decode(dst); err != nil {
		h.fail(w, &apiError{status: http.StatusBadRequest, code: "bad_request", message: "Не вдалося прочитати запит"})
		return false
	}
	return true
}
