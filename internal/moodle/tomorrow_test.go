package moodle

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakePortal is the Moodle web login, the page embedding the report portal,
// and the portal itself, on one server. lessons is the student-lessons
// report's body.
type fakePortal struct {
	t       *testing.T
	url     string
	lessons string
	mu      sync.Mutex
	steps   []string
}

const (
	portalPage  = "/local/reports/view.php?report=lessons"
	portalJWT   = "jwt.token-1"
	portalToken = "ses-77"
)

func (p *fakePortal) step(s string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.steps = append(p.steps, s)
}

func (p *fakePortal) handler() http.Handler {
	loginPage := `<form action="/login/index.php" method="post">` +
		`<input type="hidden" name="logintoken" value="csrf&amp;1"></form>`
	mux := http.NewServeMux()
	mux.HandleFunc("GET /login/index.php", func(w http.ResponseWriter, r *http.Request) {
		p.step("login page")
		_, _ = io.WriteString(w, loginPage)
	})
	mux.HandleFunc("POST /login/index.php", func(w http.ResponseWriter, r *http.Request) {
		p.step("login")
		if r.PostFormValue("logintoken") == "csrf&1" && r.PostFormValue("username") == testUser &&
			r.PostFormValue("password") == testPassword {
			http.SetCookie(w, &http.Cookie{Name: "MoodleSession", Value: "in", Path: "/"})
		}
		_, _ = io.WriteString(w, "<html>dashboard</html>")
	})
	mux.HandleFunc("GET /local/reports/view.php", func(w http.ResponseWriter, r *http.Request) {
		p.step("page")
		if c, err := r.Cookie("MoodleSession"); err != nil || c.Value != "in" {
			_, _ = io.WriteString(w, loginPage) // Moodle sends a stranger to log in
			return
		}
		_, _ = io.WriteString(w, `<div><iframe class="frame" data-src="`+p.url+
			`/portal/?t=`+portalJWT+`#report=lessons" title="Звіти"></iframe></div>`)
	})
	mux.HandleFunc("POST /portal/api/login", func(w http.ResponseWriter, r *http.Request) {
		p.step("session")
		var body struct{ Token string }
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body.Token != portalJWT {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		_, _ = io.WriteString(w, `{"session":"`+portalToken+`"}`)
	})
	mux.HandleFunc("GET /portal/api/report/student-lessons", func(w http.ResponseWriter, r *http.Request) {
		p.step("lessons")
		if r.Header.Get("X-BI-Session") != portalToken {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		_, _ = io.WriteString(w, p.lessons)
	})
	return mux
}

func newFakePortal(t *testing.T, lessons string) *fakePortal {
	t.Helper()
	p := &fakePortal{t: t, lessons: lessons}
	srv := httptest.NewServer(p.handler())
	t.Cleanup(srv.Close)
	p.url = srv.URL
	return p
}

// Lessons of the weeks before Wed 25 Nov 2026: Thursday's timetable last
// week, the Thursday before it, a Friday, and today's first lesson, which the
// timetable must not be read from.
const portalLessons = `{"kind":"student-lessons","rows":[
 {"start":"2026-11-25 09:00","group":"Фізика 9-А","visited":true,"on_time":true,"to_end":true,"minutes":45},
 {"start":"2026-11-20 10:00","group":"Географія 9-А","visited":true,"on_time":true,"to_end":true,"minutes":45},
 {"start":"2026-11-19 12:00","group":"Алгебра 9-А","visited":true,"on_time":false,"to_end":true,"minutes":43.5},
 {"start":"2026-11-19 11:00","group":"Хімія 9-А","visited":true,"on_time":true,"to_end":false,"minutes":40},
 {"start":"2026-11-19 10:00","group":"Фізика 9-А","visited":false,"on_time":false,"to_end":false,"minutes":0},
 {"start":"2026-11-19 09:00","group":"Алгебра 9-А","visited":true,"on_time":true,"to_end":true,"minutes":45},
 {"start":"2026-11-12 09:00","group":"Біологія 9-А","visited":true,"on_time":true,"to_end":true,"minutes":45}
]}`

func TestPortalLessons(t *testing.T) {
	p := newFakePortal(t, portalLessons)
	got, err := newPortal(p.url, portalPage).Lessons(context.Background(), testUser, testPassword, syncLoc)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 7 {
		t.Fatalf("got %d lessons, want 7", len(got))
	}
	want := PortalLesson{Start: time.Date(2026, 11, 19, 12, 0, 0, 0, syncLoc), Group: "Алгебра 9-А",
		Visited: true, OnTime: false, ToEnd: true, Minutes: 43.5}
	if got[2] != want {
		t.Errorf("lesson = %+v, want %+v", got[2], want)
	}
	if want := []string{"login page", "login", "page", "session", "lessons"}; !slices.Equal(p.steps, want) {
		t.Errorf("steps = %v, want %v", p.steps, want)
	}
}

// A refused login leaves Moodle showing the login form where the portal frame
// should be; the error says so and does not carry the password.
func TestPortalLoginRefused(t *testing.T) {
	p := newFakePortal(t, portalLessons)
	_, err := newPortal(p.url, portalPage).Lessons(context.Background(), testUser, "wrong-pass", syncLoc)
	if err == nil || !strings.Contains(err.Error(), "login refused") {
		t.Fatalf("err = %v, want the missing frame", err)
	}
	if strings.Contains(err.Error(), "wrong-pass") {
		t.Fatal("the error carries the password")
	}
}

func TestSubjectOf(t *testing.T) {
	for in, want := range map[string]string{
		"Алгебра 9-А":           "Алгебра",
		"Англійська мова 9D-26": "Англійська мова",
		"Історія України":       "Історія України",
		"Фізика":                "Фізика",
		"  Хімія 9  ":           "Хімія",
	} {
		if got := SubjectOf(in); got != want {
			t.Errorf("SubjectOf(%q) = %q, want %q", in, got, want)
		}
	}
}

func lessonsAt(starts ...string) []PortalLesson {
	var out []PortalLesson
	for _, s := range starts {
		at, subject, _ := strings.Cut(s, " | ")
		start, err := time.ParseInLocation("2006-01-02 15:04", at, syncLoc)
		if err != nil {
			panic(err)
		}
		out = append(out, PortalLesson{Start: start, Group: subject + " 9-А"})
	}
	return out
}

func scheduleText(s []ScheduledLesson) []string {
	var out []string
	for _, l := range s {
		out = append(out, l.Start.Format("02.01 15:04")+" "+l.Subject)
	}
	return out
}

func TestNextSchoolDay(t *testing.T) {
	wed := time.Date(2026, 11, 25, 20, 0, 0, 0, syncLoc)
	fri := time.Date(2026, 11, 27, 20, 0, 0, 0, syncLoc)
	for _, tc := range []struct {
		name    string
		now     time.Time
		lessons []PortalLesson
		off     map[string]bool
		day     string
		want    []string
	}{
		{
			name:    "a day off is stepped over",
			now:     wed,
			lessons: lessonsAt("2026-11-19 09:00 | Хімія", "2026-11-20 10:00 | Географія"),
			off:     map[string]bool{"2026-11-26": true},
			day:     "27.11",
			want:    []string{"27.11 10:00 Географія"},
		},
		{
			// Thursday to the next Friday: the first day back is a Monday
			// twelve days ahead, past the week looked at without a break.
			name:    "a break longer than a week",
			now:     wed,
			lessons: lessonsAt("2026-11-19 09:00 | Хімія", "2026-11-23 10:00 | Географія"),
			off: map[string]bool{"2026-11-26": true, "2026-11-27": true, "2026-11-28": true,
				"2026-11-29": true, "2026-11-30": true, "2026-12-01": true, "2026-12-02": true,
				"2026-12-03": true, "2026-12-04": true},
			day:  "07.12",
			want: []string{"07.12 10:00 Географія"},
		},
		{
			name: "tomorrow is last week's same weekday, in order of time",
			now:  wed,
			lessons: lessonsAt("2026-11-19 12:00 | Алгебра", "2026-11-19 09:00 | Хімія",
				"2026-11-12 10:00 | Біологія"),
			day:  "26.11",
			want: []string{"26.11 09:00 Хімія", "26.11 12:00 Алгебра"},
		},
		{
			// Thursday had no lessons last week (a holiday): the week before.
			name:    "a holiday week falls back to the week before",
			now:     wed,
			lessons: lessonsAt("2026-11-20 10:00 | Географія", "2026-11-12 10:00 | Біологія"),
			day:     "26.11",
			want:    []string{"26.11 10:00 Біологія"},
		},
		{
			name:    "after Friday comes Monday",
			now:     fri,
			lessons: lessonsAt("2026-11-23 13:00 | Алгебра", "2026-11-27 10:00 | Географія"),
			day:     "30.11",
			want:    []string{"30.11 13:00 Алгебра"},
		},
		{
			// Today's lessons are still arriving; they say nothing about next
			// Wednesday, which a week from now is taken from last Wednesday.
			name:    "today is never the source",
			now:     wed,
			lessons: lessonsAt("2026-11-25 09:00 | Фізика", "2026-11-18 11:00 | Історія України"),
			day:     "02.12",
			want:    []string{"02.12 11:00 Історія України"},
		},
		{
			name:    "lessons older than the lookback are forgotten",
			now:     wed,
			lessons: lessonsAt("2026-10-22 09:00 | Хімія"),
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			day, sched, ok := nextSchoolDay(tc.lessons, tc.off, tc.now)
			if tc.day == "" {
				if ok {
					t.Fatalf("found %s %v, want nothing", day.Format("02.01"), scheduleText(sched))
				}
				return
			}
			if !ok || day.Format("02.01") != tc.day {
				t.Fatalf("day = %s (ok=%v), want %s", day.Format("02.01"), ok, tc.day)
			}
			if got := scheduleText(sched); !slices.Equal(got, tc.want) {
				t.Errorf("schedule = %v, want %v", got, tc.want)
			}
		})
	}
}

func ptr(v float64) *float64 { return &v }

func TestWeekTotals(t *testing.T) {
	items := []GradeItem{
		{ItemType: "course", GradeRaw: ptr(5)},
		{ItemType: "category", ItemName: "Семестр I", GradeRaw: ptr(5)},
		{ItemType: "category", ItemName: "Чверть I", GradeRaw: ptr(8)},
		{ItemType: "category", ItemName: "Тиждень 8", GradeRaw: ptr(9)},
		{ItemType: "category", ItemName: "Чверть II", GradeRaw: ptr(1.025)},
		{ItemType: "category", ItemName: "Тиждень 12", GradeRaw: ptr(0)},
		{ItemType: "mod", ItemName: "Оцінка вчителя 13", GradeRaw: ptr(3)},
		{ItemType: "category", ItemName: "Тиждень 13", GradeRaw: ptr(3)},
		{ItemType: "category", ItemName: "Тиждень 14"},
		{ItemType: "category", ItemName: "Семестрова"},
		{ItemType: "category", ItemName: "Тиждень 40"},
	}
	for _, tc := range []struct {
		week         int
		wantW, wantQ *float64
		desc         string
	}{
		{13, ptr(3), ptr(1.025), "graded week of quarter II"},
		{12, ptr(0), ptr(1.025), "a zero is a grade"},
		{14, nil, ptr(1.025), "ungraded week"},
		{8, ptr(9), ptr(8), "quarter I"},
		{40, nil, nil, "after a category that is no quarter"},
		{5, nil, nil, "no such week"},
	} {
		w, q := weekTotals(items, tc.week)
		if !sameFloat(w, tc.wantW) || !sameFloat(q, tc.wantQ) {
			t.Errorf("%s: week %d = %v / %v", tc.desc, tc.week, deref(w), deref(q))
		}
	}
}

func sameFloat(a, b *float64) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return *a == *b
}

func deref(p *float64) any {
	if p == nil {
		return nil
	}
	return *p
}

func TestWeekTopics(t *testing.T) {
	sections := []Section{
		{Name: "Тиждень 12", Modules: []Module{{ModName: "lesson", Name: "Урок 19. Обмін речовин"}}},
		{Name: "Тиждень 13", Modules: []Module{
			{ModName: "lesson", Name: "Урок 25. Рівняння фігури"},
			{ModName: "label", Name: "Тема 4"},
			{ModName: "lesson", Name: "Урок 26. Рівняння фігури"},
			{ModName: "quiz", Name: "Оцінка вчителя 13"},
			{ModName: "lesson", Name: "Lesson 3.1 Vocabulary"},
		}},
	}
	got := weekTopics(sections, 13)
	if want := []string{"Рівняння фігури", "Lesson 3.1 Vocabulary"}; !slices.Equal(got, want) {
		t.Errorf("topics = %q, want %q", got, want)
	}
}

// algebraBook is course 201's gradebook with its quarter and week totals.
const algebraBook = `{"usergrades":[{"courseid":201,"userid":1001,"gradeitems":[
 {"id":3001,"itemname":"Оцінка вчителя 12","itemtype":"mod","itemmodule":"quiz","iteminstance":501,"graderaw":3,"gradedategraded":1794643200,"gradeformatted":"3,0"},
 {"id":3100,"itemname":"Чверть II","itemtype":"category","graderaw":5.5,"gradeformatted":"5,5"},
 {"id":3101,"itemname":"Тиждень 11","itemtype":"category","graderaw":8,"gradeformatted":"8,0"},
 {"id":3102,"itemname":"Тиждень 12","itemtype":"category","graderaw":3,"gradeformatted":"3,0"}
]}],"warnings":[]}`

const algebraWeeks = `[
 {"id":912,"name":"Тиждень 12","section":12,"modules":[
  {"id":701,"name":"Урок 21. Квадратні рівняння","instance":501,"modname":"lesson"},
  {"id":702,"name":"Урок 22. Квадратні рівняння","instance":502,"modname":"lesson"},
  {"id":703,"name":"Урок 23. Теорема Вієта","instance":503,"modname":"lesson"},
  {"id":704,"name":"Оцінка вчителя 12","instance":501,"modname":"quiz"}
 ]}
]`

// The plan of Thursday 26 Nov, asked on Wednesday 25 Nov (week 12): algebra
// twice with its topics and grades, physics whose page Moodle will not give,
// and chemistry, which has no Moodle course.
func TestNextSchoolDayPlan(t *testing.T) {
	f := newSyncFixture(t, day)
	f.svc.cfg.Week0 = time.Date(2026, 8, 31, 0, 0, 0, 0, time.UTC)
	f.site.set("201", algebraBook)
	f.site.courseBody[courseKey(fnContents, "201")] = algebraWeeks
	f.site.courseStatus[courseKey(fnContents, "202")] = http.StatusInternalServerError
	f.syncOK(t)
	f.svc.portal = newPortal(newFakePortal(t, portalLessons).url, portalPage)

	plan, err := f.svc.NextSchoolDay(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if got := plan.Date.Format("Mon 02.01"); got != "Thu 26.11" {
		t.Fatalf("day = %s, want Thu 26.11", got)
	}
	if plan.Week.N != 12 || plan.Current.N != 12 {
		t.Errorf("weeks = %d/%d, want 12/12", plan.Week.N, plan.Current.N)
	}
	var names []string
	for _, s := range plan.Subjects {
		names = append(names, s.Name)
	}
	if want := []string{"Алгебра", "Фізика", "Хімія"}; !slices.Equal(names, want) {
		t.Fatalf("subjects = %v, want %v", names, want)
	}

	alg := plan.Subjects[0]
	if alg.CourseID != 201 || len(alg.Times) != 2 || alg.Times[1].Format("15:04") != "12:00" {
		t.Errorf("algebra = %+v", alg)
	}
	if want := []string{"Квадратні рівняння", "Теорема Вієта"}; !slices.Equal(alg.Topics, want) {
		t.Errorf("algebra topics = %q, want %q", alg.Topics, want)
	}
	if !sameFloat(alg.WeekGrade, ptr(3)) || !sameFloat(alg.Quarter, ptr(5.5)) {
		t.Errorf("algebra grades = %v / %v, want 3 / 5.5", deref(alg.WeekGrade), deref(alg.Quarter))
	}
	if phys := plan.Subjects[1]; phys.CourseID != 202 || !phys.Unavailable {
		t.Errorf("physics = %+v, want unavailable", phys)
	}
	if chem := plan.Subjects[2]; chem.CourseID != 0 || chem.Unavailable || chem.Topics != nil {
		t.Errorf("chemistry = %+v, want times only", chem)
	}
}

func TestNextSchoolDayWithoutPortal(t *testing.T) {
	f := newSyncFixture(t, day)
	if f.svc.HasPortal() {
		t.Fatal("a service without a portal page has a portal")
	}
	if _, err := f.svc.NextSchoolDay(context.Background()); err == nil {
		t.Fatal("no error without a portal")
	}
}
