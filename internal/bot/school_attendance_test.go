package bot

import (
	"strings"
	"testing"
	"time"

	"familyhub/internal/model"
	"familyhub/internal/moodle"
)

func schoolLesson(at, group string, visited, onTime, toEnd bool, minutes float64) model.SchoolLesson {
	return model.SchoolLesson{StartsAt: at, Group: group, Visited: visited, OnTime: onTime, ToEnd: toEnd, Minutes: minutes}
}

func TestFormatAmissLesson(t *testing.T) {
	for _, tc := range []struct {
		l    model.SchoolLesson
		want string
	}{
		{schoolLesson("2026-12-02T13:00", "Алгебра 9-А", true, false, true, 43.77),
			"⏰ <b>Алгебра</b> 13:00 — запізнився, на уроці 44 хв з 45."},
		{schoolLesson("2026-12-02T11:00", "Історія України 9-А", true, true, false, 43.6),
			"🚪 <b>Історія України</b> 11:00 — пішов раніше, на уроці 44 хв з 45."},
		{schoolLesson("2026-12-01T12:00", "Англійська мова 9-А", true, false, false, 38.5),
			"⏰🚪 <b>Англійська мова</b> 12:00 — запізнився й пішов раніше, на уроці 39 хв з 45."},
		{schoolLesson("2026-12-01T09:00", "Біологія 9-А", false, false, false, 0),
			"❌ <b>Біологія</b> 09:00 — не був на уроці."},
	} {
		got := formatAmissLesson(tc.l)
		if !strings.HasPrefix(got, tc.want+"\n") {
			t.Errorf("got %q, want it to start with %q", got, tc.want)
		}
	}
}

func TestFormatDayAttendance(t *testing.T) {
	day := moodle.DayLessons{
		Day: time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC),
		Lessons: []model.SchoolLesson{
			schoolLesson("2026-12-01T09:00", "Біологія 9-А", true, true, false, 40.5),
			schoolLesson("2026-12-01T11:00", "Фізика 9-А", true, true, true, 45),
			schoolLesson("2026-12-01T12:00", "Англійська мова 9-А", true, false, false, 38.5),
			schoolLesson("2026-12-01T13:00", "Алгебра 9-А", false, false, false, 0),
		},
		Expected: 5,
	}
	got := formatDayAttendance(day)
	for _, want := range []string{
		"<h4>🏫 Уроки · вт 01.12</h4>",
		"<tr><td>09:00</td><td>Біологія</td><td>🚪 пішов раніше, на уроці 41 хв з 45</td></tr>",
		"<tr><td>11:00</td><td>Фізика</td><td>✅</td></tr>",
		"<tr><td>12:00</td><td>Англійська мова</td><td>⏰🚪 запізнився й пішов раніше, на уроці 39 хв з 45</td></tr>",
		"<tr><td>13:00</td><td>Алгебра</td><td>❌ не був на уроці</td></tr>",
		"<p>4 уроки: пропущено 1, запізнень 1, ранніх виходів 2. Варто спитати, що сталося.</p>",
		"За розкладом уроків 5 — решта ще не записана.",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in\n%s", want, got)
		}
	}

	day.Lessons, day.Expected = day.Lessons[1:2], 1
	got = formatDayAttendance(day)
	if !strings.Contains(got, "<p>✅ Урок — вчасно й до кінця. Можна похвалити.</p>") ||
		strings.Contains(got, "решта") {
		t.Errorf("a good day:\n%s", got)
	}
}

func TestLessonsWord(t *testing.T) {
	for n, want := range map[int]string{1: "1 урок", 2: "2 уроки", 4: "4 уроки", 5: "5 уроків",
		11: "11 уроків", 12: "12 уроків", 21: "21 урок", 22: "22 уроки"} {
		if got := lessonsWord(n); got != want {
			t.Errorf("lessonsWord(%d) = %q, want %q", n, got, want)
		}
	}
}

func TestAttendanceSummaryClock(t *testing.T) {
	b := menuBot(t)
	cfg := Config{DishSuggestDOW: -1, SchoolReviewDOW: -1, NotifyChat: -100,
		Moodle: portalMoodle("http://moodle.invalid", b), SchoolAttendanceTime: "18:00"}
	evening := time.Date(2026, 12, 2, 18, 0, 0, 0, time.UTC)
	d := cfg.dueThisMinute(evening, lastFired{})
	if !d.schoolAttendance || countDue(d) != 1 {
		t.Fatalf("due = %+v, want only the attendance summary", d)
	}
	if cfg.dueThisMinute(evening, lastFired{schoolAttendance: "2026-12-02"}).schoolAttendance {
		t.Error("re-fired the same day")
	}
	if !cfg.anyDigestEnabled() {
		t.Error("the summary alone does not keep the digest loop alive")
	}
	cfg.Moodle = anchoredMoodle() // no portal
	if cfg.schoolAttendanceEnabled() || cfg.dueThisMinute(evening, lastFired{}).schoolAttendance {
		t.Error("armed without the portal")
	}
}
