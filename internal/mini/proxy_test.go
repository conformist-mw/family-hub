package mini

import (
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"familyhub/internal/actor"
	"familyhub/internal/db"
	"familyhub/internal/store"
)

func proxiedApp(t *testing.T) (http.Handler, *store.Store) {
	t.Helper()
	conn, err := db.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	t.Cleanup(func() { conn.Close() })
	if err := db.Migrate(conn); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	st := store.New(conn)
	h, err := NewRouter(st, discardLogger(), Config{
		BotToken:     testToken,
		AllowedUsers: []int64{42},
		Loc:          time.UTC,
		Now:          func() time.Time { return testNow },
		WebUser: func(r *http.Request) string {
			if v := r.Header.Get("Remote-User"); v != "" {
				return v
			}
			return actor.Unknown
		},
	})
	if err != nil {
		t.Fatalf("NewRouter: %v", err)
	}
	return h, st
}

func send(h http.Handler, method, path, body string, header map[string]string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	for k, v := range header {
		r.Header.Set(k, v)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

// Traefik passes client headers through on /mini, so an identity header that
// signs somebody in there would open the family's data to anyone.
func TestIdentityHeaderCountsOnlyUnderApp(t *testing.T) {
	h, _ := proxiedApp(t)
	signed := map[string]string{"Remote-User": "wife"}

	cases := []struct {
		name, path string
		header     map[string]string
		want       int
	}{
		{"app, named by the proxy", "/app/api/home", signed, http.StatusOK},
		{"app, not named", "/app/api/home", nil, http.StatusBadRequest},
		{"mini ignores the header", "/mini/api/home", signed, http.StatusBadRequest},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if w := send(h, http.MethodGet, tc.path, "", tc.header); w.Code != tc.want {
				t.Errorf("GET %s = %d, want %d", tc.path, w.Code, tc.want)
			}
		})
	}
}

func TestAppWrites(t *testing.T) {
	const body = `{"title":"Стоматолог","person":"я","date":"2026-12-30","time":"10:00","status":"planned"}`

	cases := []struct {
		name   string
		header map[string]string
		ok     bool
	}{
		{"own page", map[string]string{"Sec-Fetch-Site": "same-origin"}, true},
		{"own page, no fetch metadata", map[string]string{"Origin": "http://example.com"}, true},
		{"another subdomain", map[string]string{"Sec-Fetch-Site": "same-site"}, false},
		{"another site, no fetch metadata", map[string]string{"Origin": "https://evil.test"}, false},
		{"neither header", nil, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h, st := proxiedApp(t)
			header := map[string]string{"Remote-User": "Котя", "Content-Type": "application/json"}
			for k, v := range tc.header {
				header[k] = v
			}
			w := send(h, http.MethodPost, "/app/api/appointments", body, header)

			rows, err := st.UpcomingAppointments("2000-01-01T00:00", 10)
			if err != nil {
				t.Fatal(err)
			}
			if !tc.ok {
				if w.Code != http.StatusForbidden || len(rows) != 0 {
					t.Fatalf("code = %d, rows = %d; want 403 and nothing written", w.Code, len(rows))
				}
				return
			}
			if w.Code >= 300 || len(rows) != 1 {
				t.Fatalf("code = %d, rows = %d, body %s", w.Code, len(rows), w.Body)
			}
			if rows[0].Person != "Котя" {
				t.Errorf("person = %q, want the signed-in user", rows[0].Person)
			}
		})
	}
}
