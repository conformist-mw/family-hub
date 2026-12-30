package bot

import (
	"io"
	"log/slog"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"familyhub/internal/db"
	"familyhub/internal/store"
)

func TestParseDaysOff(t *testing.T) {
	dec30 := time.Date(2026, 12, 30, 0, 0, 0, 0, time.UTC)
	jan5 := time.Date(2027, 1, 5, 0, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		arg      string
		today    time.Time
		from, to string // empty from: refused
	}{
		{"31.12-10.01", dec30, "2026-12-31", "2027-01-10"},
		{"31/12 – 10/01", dec30, "2026-12-31", "2027-01-10"},
		{"31.12-10.01", jan5, "2026-12-31", "2027-01-10"}, // already begun
		{"31.12.2026-10.01", dec30, "2026-12-31", "2027-01-10"},
		{"31.12.2026-10.01.2027", dec30, "2026-12-31", "2027-01-10"},
		{"завтра", dec30, "2026-12-31", "2026-12-31"},
		{"30.12", dec30, "2026-12-30", "2026-12-30"},
		{"08.03", dec30, "2027-03-08", "2027-03-08"},
		{"10.01-05.01", dec30, "", ""}, // the wrong way round
		{"31.02", dec30, "", ""},
		{"31.12-", dec30, "", ""},
		{"-10.01", dec30, "", ""},
		{"", dec30, "", ""},
		{"канікули", dec30, "", ""},
	} {
		from, to, ok := parseDaysOff(tc.arg, tc.today)
		if ok != (tc.from != "") {
			t.Errorf("%q: ok = %v (%s – %s)", tc.arg, ok, from, to)
			continue
		}
		if ok && (from.Format(time.DateOnly) != tc.from || to.Format(time.DateOnly) != tc.to) {
			t.Errorf("%q = %s – %s, want %s – %s", tc.arg, from, to, tc.from, tc.to)
		}
	}
}

func TestNoSchoolCommand(t *testing.T) {
	database, err := db.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { database.Close() })
	if err := db.Migrate(database); err != nil {
		t.Fatal(err)
	}
	b := &Bot{store: store.New(database), logger: slog.New(slog.NewTextHandler(io.Discard, nil))}
	b.cfg.Loc = time.UTC
	day := func(ahead int) string { return b.now().AddDate(0, 0, ahead).Format("02.01") }

	for _, step := range []struct{ arg, want string }{
		{"", "попереду не записано"},
		{day(1) + "-" + day(5), "Шкільні вихідні: " + day(1) + "–" + day(5) + "\n"},
		{"Скасувати " + day(3), "Шкільні вихідні: " + day(1) + "–" + day(2) + ", " + day(4) + "–" + day(5) + "\n"},
		{"скасувати " + day(3), "вихідних і не було"},
		{"колись", "Не зрозумів дати"},
	} {
		if got := b.noSchool(step.arg); !strings.Contains(got, step.want) {
			t.Errorf("/noschool %s = %q, want %q in it", step.arg, got, step.want)
		}
	}
}
