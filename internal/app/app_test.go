package app

import (
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func quiet() *slog.Logger { return slog.New(slog.NewTextHandler(io.Discard, nil)) }

func TestServes(t *testing.T) {
	h, err := New(Config{Logger: quiet(), Now: func() time.Time { return time.Unix(42, 0) }})
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		path, want string
	}{
		{"/app/", "/app/assets/42/app.js"},
		{"/app/sw.js", "fh-42"},
		{"/app/assets/42/app.js", "import"},
		{"/app/assets/42/style.css", ":root"},
	} {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, tc.path, nil))
		if rec.Code != http.StatusOK {
			t.Errorf("%s: status %d", tc.path, rec.Code)
			continue
		}
		if !strings.Contains(rec.Body.String(), tc.want) {
			t.Errorf("%s: body lacks %q", tc.path, tc.want)
		}
		if cc := rec.Header().Get("Cache-Control"); !strings.HasPrefix(cc, "no-store") {
			t.Errorf("%s: Cache-Control %q", tc.path, cc)
		}
	}
}

// An import by absolute path would lose the deploy's version, and the service
// worker would go on answering it with the previous deploy's module.
func TestModulesImportRelatively(t *testing.T) {
	files, err := staticFS.ReadDir("static")
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range files {
		if !strings.HasSuffix(f.Name(), ".js") {
			continue
		}
		body, err := staticFS.ReadFile("static/" + f.Name())
		if err != nil {
			t.Fatal(err)
		}
		for _, line := range strings.Split(string(body), "\n") {
			if strings.HasPrefix(line, "import ") && !strings.Contains(line, "from './") {
				t.Errorf("%s: %s", f.Name(), line)
			}
		}
	}
}

// The Mini App's part of the API is not this package's: a request for it must
// not be answered with the shell or an asset.
func TestLeavesMiniAPIAlone(t *testing.T) {
	h, _ := New(Config{Logger: quiet(), Store: newFake()})
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/app/api/home", nil))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("status %d", rec.Code)
	}
}
