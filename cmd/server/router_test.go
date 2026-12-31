package main

import (
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"familyhub/internal/app"
	"familyhub/internal/db"
	"familyhub/internal/mini"
	"familyhub/internal/store"
	"familyhub/internal/web"
)

// The Mini App adds a second HTTP surface next to the web UI. These tests pin
// the boundary between them: what each prefix answers, and that mounting the
// Mini App did not loosen the web side.

func testHandler(t *testing.T) http.Handler {
	t.Helper()
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))

	database, err := db.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	t.Cleanup(func() { database.Close() })
	if err := db.Migrate(database); err != nil {
		t.Fatalf("migrate: %v", err)
	}

	st := store.New(database)
	miniHandler, err := mini.NewRouter(st, logger, mini.Config{
		BotToken:     "123456:test-bot-token",
		AllowedUsers: []int64{42},
		DevUser:      42,
		Loc:          time.UTC,
		WebUser:      web.ActorName,
	})
	if err != nil {
		t.Fatalf("mini.NewRouter: %v", err)
	}
	appHandler, err := app.New(app.Config{Store: st, Logger: logger, Loc: time.UTC})
	if err != nil {
		t.Fatalf("app.New: %v", err)
	}

	return buildHandler(web.NewRouter(database, logger, "", nil, nil, nil, nil), miniHandler, appHandler)
}

func TestRoutesReachTheirOwnSurface(t *testing.T) {
	h := testHandler(t)

	cases := []struct {
		path string
		want int
	}{
		{"/mini/", http.StatusOK},                 // shell, public by design
		{"/mini/assets/app.js", http.StatusOK},    // asset, public by design
		{"/mini/api/appointments", http.StatusOK}, // dev fixture is on here
		{"/", http.StatusOK},                      // web dashboard
		{"/healthz", http.StatusOK},
		{"/mini/api/nope", http.StatusNotFound},
		{"/app/", http.StatusOK},
		{"/app/sw.js", http.StatusOK},
		{"/app/api/home", http.StatusOK},           // internal/mini's
		{"/app/api/meters/due", http.StatusOK},     // internal/app's
		{"/app/api/lessons/visits", http.StatusOK}, // internal/app's
		{"/app/api/nope", http.StatusNotFound},
	}
	for _, tc := range cases {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, tc.path, nil))
		if rec.Code != tc.want {
			t.Errorf("GET %s = %d, want %d", tc.path, rec.Code, tc.want)
		}
	}
}

// The Mini App prefix must not become a hole in the web UI's CSRF defence:
// web keeps rejecting cross-site POSTs exactly as before.
func TestWebStillRejectsCrossSitePost(t *testing.T) {
	h := testHandler(t)

	r := httptest.NewRequest(http.MethodPost, "/lessons/visits", strings.NewReader(""))
	r.Header.Set("Sec-Fetch-Site", "cross-site")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, r)

	if rec.Code != http.StatusForbidden {
		t.Fatalf("cross-site POST /visits = %d, want 403", rec.Code)
	}
}

// With no bot token there is no Mini App, and /mini must not resolve to the
// web UI's catch-all either.
func TestMiniAbsentWhenDisabled(t *testing.T) {
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	database, err := db.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	t.Cleanup(func() { database.Close() })
	if err := db.Migrate(database); err != nil {
		t.Fatalf("migrate: %v", err)
	}

	h := buildHandler(web.NewRouter(database, logger, "", nil, nil, nil, nil), nil, nil)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/mini/api/appointments", nil))

	if rec.Code == http.StatusOK {
		t.Fatalf("GET /mini/api/appointments = 200 with the Mini App disabled")
	}
}

func TestRootSendsPhonesToTheApp(t *testing.T) {
	h := testHandler(t)
	const (
		iphone = "Mozilla/5.0 (iPhone; CPU iPhone OS 26_0 like Mac OS X) AppleWebKit/605.1.15 Version/26.0 Mobile/15E148 Safari/604.1"
		mac    = "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/605.1.15 Version/26.0 Safari/605.1.15"
	)
	for _, tc := range []struct {
		name, path, ua, site string
		toApp                bool
	}{
		{"phone, typed or from an icon", "/", iphone, "none", true},
		{"phone, back from the login", "/", iphone, "same-site", true},
		{"phone, no fetch metadata", "/", iphone, "", true},
		{"phone, link inside the site", "/", iphone, "same-origin", false},
		{"phone, asked for the site", "/?site", iphone, "none", false},
		{"phone, another page of the site", "/stats", iphone, "none", false},
		{"computer", "/", mac, "none", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := httptest.NewRequest(http.MethodGet, tc.path, nil)
			r.Header.Set("User-Agent", tc.ua)
			if tc.site != "" {
				r.Header.Set("Sec-Fetch-Site", tc.site)
			}
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, r)
			toApp := rec.Code == http.StatusFound && rec.Header().Get("Location") == "/app/"
			if toApp != tc.toApp || (!tc.toApp && rec.Code != http.StatusOK) {
				t.Errorf("status %d, location %q", rec.Code, rec.Header().Get("Location"))
			}
		})
	}
}
