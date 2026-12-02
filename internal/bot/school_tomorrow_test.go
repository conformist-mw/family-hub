package bot

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	tele "gopkg.in/telebot.v4"

	"familyhub/internal/moodle"
)

var tomorrowEvening = time.Date(2026, 12, 2, 19, 0, 0, 0, time.UTC)

func lessonAt(day time.Time, hm string) time.Time {
	t, err := time.Parse("15:04", hm)
	if err != nil {
		panic(err)
	}
	return time.Date(day.Year(), day.Month(), day.Day(), t.Hour(), t.Minute(), 0, 0, day.Location())
}

func dayPlanFixture() moodle.DayPlan {
	thu := time.Date(2026, 12, 3, 0, 0, 0, 0, time.UTC)
	return moodle.DayPlan{
		Date:    thu,
		Week:    moodle.Week{N: 13},
		Current: moodle.Week{N: 13},
		Subjects: []moodle.SubjectPlan{
			{Name: "Хімія", CourseID: 1, Times: []time.Time{lessonAt(thu, "09:00")}, Quarter: avgOf(2),
				Topics: []string{"Електроліз", "Гальванічний елемент"}},
			{Name: "Українська мова", CourseID: 2, Times: []time.Time{lessonAt(thu, "10:00")}, Quarter: avgOf(9.28),
				Topics: []string{"Заява"}},
			{Name: "Геометрія", CourseID: 3, Times: []time.Time{lessonAt(thu, "13:00"), lessonAt(thu, "14:00")},
				Quarter: avgOf(5.19), WeekGrade: avgOf(2.5), Topics: []string{"Рівняння <фігури>"}},
			{Name: "Фізика", CourseID: 4, Times: []time.Time{lessonAt(thu, "15:00")}, Unavailable: true},
			{Name: "Мистецтво", Times: []time.Time{lessonAt(thu, "16:00")}},
		},
	}
}

func TestFormatDayPlan(t *testing.T) {
	got := formatDayPlan(dayPlanFixture(), tomorrowEvening)
	for _, want := range []string{
		"<h3>📚 Завтра · чт 03.12</h3>",
		`<th align="center">Тиж. 13</th>`,
		// The timetable keeps its order; a double lesson is one row.
		`<tr><td>09:00</td><td>🔴 Хімія</td><td align="center"><b>2</b></td><td align="center">—</td></tr>`,
		`<tr><td>13:00, 14:00</td><td>🟡 Геометрія</td><td align="center"><b>5,2</b></td><td align="center">2,5</td></tr>`,
		`<tr><td>16:00</td><td>Мистецтво</td><td align="center">—</td><td align="center">—</td></tr>`,
		"<h4>🗣 Що спитати — теми тижня 13</h4>",
		"<p>🔴 <b>Хімія</b> — Електроліз; Гальванічний елемент</p>",
		"<p>🟡 <b>Геометрія</b> — Рівняння &lt;фігури&gt;</p>",
		"<p><b>Фізика</b> — Moodle не віддав теми.</p>",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in\n%s", want, got)
		}
	}
	// Topics go weakest first: the ones to ask about lead.
	chem, geo, ukr := strings.Index(got, "<b>Хімія</b> —"), strings.Index(got, "<b>Геометрія</b> —"),
		strings.Index(got, "<b>Українська мова</b> —")
	if !(chem < geo && geo < ukr) {
		t.Errorf("topics not weakest first: chemistry %d, geometry %d, Ukrainian %d", chem, geo, ukr)
	}
	// A subject without a course has no topics to list.
	if strings.Contains(got, "<b>Мистецтво</b>") {
		t.Error("a subject without topics got a topics line")
	}
}

// Asked on Friday, the next school day is Monday: named by its date, not as
// tomorrow.
func TestFormatDayPlanAfterTheWeekend(t *testing.T) {
	plan := dayPlanFixture()
	plan.Date = time.Date(2026, 12, 7, 0, 0, 0, 0, time.UTC)
	got := formatDayPlan(plan, time.Date(2026, 12, 4, 19, 0, 0, 0, time.UTC))
	if !strings.Contains(got, "<h3>📚 пн 07.12</h3>") {
		t.Errorf("header wrong in\n%s", got)
	}
}

func TestIsTomorrow(t *testing.T) {
	if !isTomorrow(time.Date(2026, 12, 3, 0, 0, 0, 0, time.UTC), tomorrowEvening) {
		t.Error("Thursday is not tomorrow on Wednesday")
	}
	if isTomorrow(time.Date(2026, 12, 7, 0, 0, 0, 0, time.UTC), tomorrowEvening) {
		t.Error("Monday is tomorrow on Wednesday")
	}
	if isTomorrow(time.Time{}, tomorrowEvening) {
		t.Error("no day is tomorrow")
	}
}

// portalMoodle is a Moodle service with the week anchor and a portal page,
// at site.
func portalMoodle(site string, b *Bot) *moodle.Service {
	return moodle.NewService(b.store, moodle.NewClient(site), moodle.Config{
		Username: "pupil", Password: "secret",
		Week0:      time.Date(2026, 8, 31, 0, 0, 0, 0, time.UTC),
		PortalPage: "/reports",
	}, time.UTC, b.logger, func() time.Time { return tomorrowEvening })
}

func TestTomorrowCommandWhenThePortalFails(t *testing.T) {
	site := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadGateway)
	}))
	t.Cleanup(site.Close)
	b := menuBot(t)
	b.cfg.Moodle = portalMoodle(site.URL, b)
	sent := fakeTelegram(t, b)

	c := b.b.NewContext(tele.Update{Message: &tele.Message{Chat: &tele.Chat{ID: 42}, Text: "/tomorrow"}})
	if err := b.cmdTomorrow(c); err != nil {
		t.Fatalf("cmdTomorrow: %v", err)
	}
	if got := sent(); len(got) != 1 || !strings.Contains(got[0].Text, "Не вдалося прочитати розклад") {
		t.Fatalf("sent %+v, want the failure reply", got)
	}
}

func TestTomorrowNeedsThePortalAndTheAnchor(t *testing.T) {
	b := menuBot(t)
	cfg := Config{Moodle: portalMoodle("http://moodle.invalid", b), SchoolTomorrowTime: "19:00"}
	if !cfg.tomorrowCommandEnabled() || !cfg.schoolTomorrowEnabled() {
		t.Fatal("a service with portal and anchor does not arm /tomorrow")
	}
	for name, svc := range map[string]*moodle.Service{
		"no service": nil,
		"no portal":  anchoredMoodle(),
		"no anchor": moodle.NewService(nil, moodle.NewClient("http://moodle.invalid"),
			moodle.Config{PortalPage: "/reports"}, time.UTC, nil, nil),
	} {
		cfg := Config{Moodle: svc, SchoolTomorrowTime: "19:00"}
		if cfg.tomorrowCommandEnabled() || cfg.schoolTomorrowEnabled() {
			t.Errorf("%s: /tomorrow is armed", name)
		}
	}
}

// The evening plan fires every day at its minute — whether tomorrow has
// lessons is the sender's question — and once.
func TestTheTomorrowPlanFiresDailyAtItsMinute(t *testing.T) {
	b := menuBot(t)
	cfg := Config{DishSuggestDOW: -1, SchoolReviewDOW: -1,
		Moodle: portalMoodle("http://moodle.invalid", b), SchoolTomorrowTime: "19:00"}
	d := cfg.dueThisMinute(tomorrowEvening, lastFired{})
	if !d.schoolTomorrow {
		t.Fatal("did not fire at its minute")
	}
	if n := countDue(d); n != 1 {
		t.Fatalf("%d clocks fired, want only the plan: %+v", n, d)
	}
	if cfg.dueThisMinute(tomorrowEvening.Add(time.Minute), lastFired{}).schoolTomorrow {
		t.Error("fired at the wrong minute")
	}
	last := lastFired{schoolTomorrow: tomorrowEvening.Format("2006-01-02")}
	if cfg.dueThisMinute(tomorrowEvening, last).schoolTomorrow {
		t.Error("re-fired within the same day")
	}
	if !cfg.dueThisMinute(tomorrowEvening.AddDate(0, 0, 1), last).schoolTomorrow {
		t.Error("did not fire the next day")
	}
	cfg.NotifyChat = -100
	if !cfg.anyDigestEnabled() {
		t.Error("the plan alone does not keep the digest loop alive")
	}
}
