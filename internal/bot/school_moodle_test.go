package bot

import (
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"math"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	tele "gopkg.in/telebot.v4"

	"familyhub/internal/db"
	"familyhub/internal/model"
	"familyhub/internal/moodle"
	"familyhub/internal/store"
)

func avgOf(v float64) *float64 { return &v }

var htmlTag = regexp.MustCompile(`<(/?)([a-z]+)>`)

// assertLinesBalanced checks that every line opens and closes its own tags in
// order, so cutting the text between lines can never break the HTML.
func assertLinesBalanced(t *testing.T, text string) {
	t.Helper()
	for _, line := range strings.Split(text, "\n") {
		var stack []string
		for _, m := range htmlTag.FindAllStringSubmatch(line, -1) {
			if m[1] == "" {
				stack = append(stack, m[2])
				continue
			}
			if len(stack) == 0 || stack[len(stack)-1] != m[2] {
				t.Fatalf("unbalanced </%s> in line %q", m[2], line)
			}
			stack = stack[:len(stack)-1]
		}
		if len(stack) > 0 {
			t.Fatalf("unclosed <%s> in line %q", stack[len(stack)-1], line)
		}
	}
}

func assertContainsAll(t *testing.T, text string, want ...string) {
	t.Helper()
	for _, w := range want {
		if !strings.Contains(text, w) {
			t.Errorf("missing %q in:\n%s", w, text)
		}
	}
}

func TestFormatNewGrades(t *testing.T) {
	text := formatNewGrades([]model.SchoolGrade{
		{Name: "Контрольна робота 12", GradeRaw: 4, GradeText: "4,0", CourseName: "Історія & право",
			CourseAverage: "6,3", CoursePrevAverage: "7,5", CourseAverageNum: avgOf(6.3)},
	}, 13)
	want := `<h4>🆕 Нова оцінка</h4>` +
		`<table compact><tr><th>Предмет</th><th align="center">Оцінка</th><th align="center">Середній</th></tr>` +
		`<tr><td>🟡 Історія &amp; право</td><td align="center"><b>4</b></td><td align="center">7,5 → 6,3</td></tr>` +
		`</table><footer>Контрольна робота</footer>`
	if text != want {
		t.Fatalf("got:\n%s\nwant:\n%s", text, want)
	}
}

// Grades of different kinds say their kind beside the grade; an average that
// did not move, or had no value before, is shown once.
func TestFormatNewGradesMixedKinds(t *testing.T) {
	text := formatNewGrades([]model.SchoolGrade{
		{Name: "Контрольна робота 3", GradeText: "10,0", CourseName: "Фізика",
			CourseAverage: "8,0", CoursePrevAverage: "8", CourseAverageNum: avgOf(8)},
		{Name: "Тест <вступ>", GradeText: "9", CourseName: "Історія"},
	}, 13)
	want := `<h4>🆕 Нові оцінки · 2</h4>` +
		`<table compact><tr><th>Предмет</th><th align="center">Оцінка</th><th align="center">Середній</th></tr>` +
		`<tr><td>🟢 Фізика</td><td align="center"><b>10</b> <i>КР</i></td><td align="center">8</td></tr>` +
		`<tr><td>Історія</td><td align="center"><b>9</b> <i>Тест &lt;вступ&gt;</i></td><td align="center"></td></tr>` +
		`</table>`
	if text != want {
		t.Fatalf("got:\n%s\nwant:\n%s", text, want)
	}
}

func TestFormatNewGradesEmpty(t *testing.T) {
	if got := formatNewGrades(nil, 13); got != "" {
		t.Fatalf("no grades should give no message, got %q", got)
	}
}

// The teacher's weekly grades are lesson points: what this sync added, the
// week's total, and what the week can still reach; a week that can no longer
// make 7 is warned about. Other grades follow in their own table.
func TestFormatNewGradesLessonPoints(t *testing.T) {
	text := formatNewGrades([]model.SchoolGrade{
		// First lesson of two graded 0: the week can reach 6 at most.
		{Name: "Оцінка вчителя 13", GradeRaw: 0, GradeText: "0,0", CourseName: "Біологія", WeekLessons: 2},
		// Four lessons, 3 points each: 2 → 4,5 is two lessons graded, two left.
		{Name: "Оцінка вчителя 13", GradeRaw: 4.5, GradeText: "4,5", CourseName: "Англійська",
			PrevGradeRaw: avgOf(2), WeekLessons: 4},
		// A correction of last week, its lessons all graded.
		{Name: "Оцінка вчителя 12", GradeRaw: 5, GradeText: "5,0", CourseName: "Геометрія",
			PrevGradeRaw: avgOf(6), WeekLessons: 2},
		// The timetable could not be read: no ceiling, nothing to set it against.
		{Name: "Оцінка вчителя 13", GradeRaw: 4, GradeText: "4,0", CourseName: "Фізика"},
		{Name: "Контрольна робота 12", GradeRaw: 12, GradeText: "12,0", CourseName: "Алгебра",
			CourseAverage: "6,5", CoursePrevAverage: "6,3", CourseAverageNum: avgOf(6.5)},
	}, 13)
	want := `<h4>📝 Бали за уроки</h4>` +
		`<table compact><tr><th>Предмет</th><th align="center">Додано</th>` +
		`<th align="center">За тиждень</th><th align="center">Можливо</th></tr>` +
		`<tr><td>Біологія</td><td align="center"><b>🔴 0 з 6</b></td><td align="center">0</td><td align="center">⚠️ 6</td></tr>` +
		`<tr><td>Англійська</td><td align="center"><b>🟢 +2,5 з 3</b></td><td align="center">4,5</td><td align="center">10,5</td></tr>` +
		`<tr><td>Геометрія · тиж. 12</td><td align="center"><b>−1</b></td><td align="center">5</td><td align="center">⚠️ 5</td></tr>` +
		`<tr><td>Фізика</td><td align="center"><b>+4</b></td><td align="center">4</td><td align="center">—</td></tr>` +
		`</table>` +
		`<p>⚠️ Біологія: цього тижня вже не більше 6 з 12 — на наступному уроці треба постаратися.</p>` +
		`<p>⚠️ Геометрія: уроки тижня оцінено, вийшло 5 з 12.</p>` +
		`<p><i>За тиждень — до 12 балів, кожен урок — рівна частка: 12 ділиться на уроки предмета за тиждень за розкладом школи.</i></p>` +
		`<h4>🆕 Нова оцінка</h4>` +
		`<table compact><tr><th>Предмет</th><th align="center">Оцінка</th><th align="center">Середній</th></tr>` +
		`<tr><td>🟡 Алгебра</td><td align="center"><b>12</b></td><td align="center">6,3 → 6,5</td></tr>` +
		`</table><footer>Контрольна робота</footer>`
	if text != want {
		t.Fatalf("got:\n%s\nwant:\n%s", text, want)
	}
}

func TestPointsAddedOutOfALesson(t *testing.T) {
	for _, tc := range []struct {
		prev     *float64
		now, per float64
		want     string
	}{
		{nil, 1.2, 2.4, "🟡 +1,2 з 2,4"},
		{avgOf(2), 2, 2.4, "🔴 0 з 2,4"},
		{avgOf(1), 3.4, 2.4, "🟢 +2,4 з 2,4"},
		// Two lessons entered at once: out of two lessons' worth.
		{avgOf(2), 6.5, 2.4, "🟢 +4,5 з 4,8"},
		// One lesson a week: out of the whole week.
		{nil, 3, 12, "🔴 +3 з 12"},
		{avgOf(5), 4, 2.4, "−1"},
		{nil, 4, 0, "+4"},
	} {
		g := model.SchoolGrade{GradeRaw: tc.now, PrevGradeRaw: tc.prev}
		if got := pointsAdded(g, tc.per); got != tc.want {
			t.Errorf("%v → %v per %v: %q, want %q", tc.prev, tc.now, tc.per, got, tc.want)
		}
	}
}

func TestReachOfWeek(t *testing.T) {
	for _, tc := range []struct {
		total   float64
		lessons int
		ceiling float64
		left    int
	}{
		{0, 2, 6, 1},     // one lesson graded nothing
		{6, 2, 12, 1},    // a full first lesson
		{6.5, 2, 6.5, 0}, // more than one lesson's worth: both graded
		{2.5, 3, 10.5, 2},
		{4.5, 4, 10.5, 2},
		{12, 4, 12, 0},
		{0, 1, 0, 0},
		{13, 2, 12, 0}, // above the maximum: capped, nothing left
	} {
		got := reachOfWeek(tc.total, tc.lessons)
		if got.ceiling != tc.ceiling || got.left != tc.left {
			t.Errorf("reachOfWeek(%v, %d) = %+v, want ceiling %v, left %d", tc.total, tc.lessons, got, tc.ceiling, tc.left)
		}
	}
}

func TestFormatGradesTable(t *testing.T) {
	text := formatGradesTable([]model.SchoolCourse{
		{Name: "Алгебра", Average: avgOf(5.5), AverageText: "5,5", Grades: []model.SchoolGrade{
			{Name: "Оцінка вчителя 1", GradeRaw: 7.8, GradeText: "7,80"},
			{Name: "Контрольна робота 1", GradeRaw: 10, GradeText: "10,0"},
			{Name: "Тест 3", GradeRaw: 9, GradeText: "9"},
		}},
		{Name: "Хімія"},
		{Name: "Історія & право", Average: avgOf(9.25), AverageText: "9,3", Grades: []model.SchoolGrade{
			{Name: "Оцінка вчителя 1", GradeRaw: 9.25, GradeText: "9,25"},
		}},
		{Name: "Фізика", Average: avgOf(3.5), AverageText: "3,5", Grades: []model.SchoolGrade{
			{Name: "Оцінка вчителя 1", GradeRaw: 3.5, GradeText: "3,5"},
		}},
		{Name: "Географія", Grades: []model.SchoolGrade{
			{Name: "Оцінка вчителя 1", GradeRaw: 8, GradeText: "8,0"},
		}},
		{Name: "Біологія"},
		{Name: "Мистецтво", Average: avgOf(7), AverageText: ""},
	}, reviewFriday)
	want := `<h3>📚 Оцінки · 27.11</h3>` +
		`<table striped compact><tr><th>Предмет</th><th align="center">Сер.</th><th>Оцінки</th></tr>` +
		`<tr><td>🔴 Фізика</td><td align="center"><b>3,5</b></td><td>3,5</td></tr>` +
		`<tr><td>🟡 Алгебра</td><td align="center"><b>5,5</b></td><td>7,8 · <b>10</b> · 9</td></tr>` +
		`<tr><td>🟢 Мистецтво</td><td align="center"><b>7</b></td><td></td></tr>` +
		`<tr><td>🟢 Історія &amp; право</td><td align="center"><b>9,3</b></td><td>9,25</td></tr>` +
		`<tr><td>Географія</td><td align="center"></td><td>8</td></tr>` +
		`</table><footer>Жирним — контрольні. Ще 2 предмети без оцінок.</footer>`
	if text != want {
		t.Fatalf("got:\n%s\nwant:\n%s", text, want)
	}
}

func TestGradeLevelFollowsTheNumber(t *testing.T) {
	// The level follows the stored number, not Moodle's rounded text.
	for _, tc := range []struct {
		avg  *float64
		want string
	}{{nil, ""}, {avgOf(0), "🔴"}, {avgOf(3.96), "🔴"}, {avgOf(4), "🟡"}, {avgOf(6.99), "🟡"}, {avgOf(7), "🟢"}, {avgOf(12), "🟢"}} {
		if got := gradeLevel(tc.avg); got != tc.want {
			t.Errorf("gradeLevel(%v) = %q, want %q", tc.avg, got, tc.want)
		}
	}
}

func TestFormatGradesTableNoGradesYet(t *testing.T) {
	got := formatGradesTable([]model.SchoolCourse{{Name: "Алгебра"}}, reviewFriday)
	if got != "<h3>📚 Оцінки · 27.11</h3><footer>Жирним — контрольні. Ще 1 предмет без оцінок.</footer>" {
		t.Fatalf("courses without grades: got %q", got)
	}
}

// An average Moodle sent no text for is rendered from the number.
func TestAverageCellFromTheNumber(t *testing.T) {
	if got := averageCell(avgOf(3.5), ""); got != "<b>3,5</b>" {
		t.Errorf("averageCell(3.5, \"\") = %q, want \"<b>3,5</b>\"", got)
	}
	if got := averageCell(nil, ""); got != "" {
		t.Errorf("averageCell(nil, \"\") = %q, want empty", got)
	}
}

// report wraps courses as a review of data synced just now.
func report(courses ...moodle.CourseProgress) moodle.WeekReport {
	return moodle.WeekReport{Courses: courses, SyncedAt: reviewWeek().Start.AddDate(0, 0, 4)}
}

func reviewWeek() moodle.Week {
	loc := time.FixedZone("EET", 2*3600)
	start := time.Date(2026, 11, 16, 0, 0, 0, 0, loc)
	return moodle.Week{N: 11, Start: start, End: start.AddDate(0, 0, 7)}
}

const reviewHead = `<table striped compact><tr><th>Предмет</th><th align="center">Тиж. 11</th>` +
	`<th align="center">Тести</th><th>Оцінки тижня</th></tr>`

func TestFormatWeekReview(t *testing.T) {
	text := formatWeekReview(reviewWeek(), report(
		moodle.CourseProgress{Name: "Алгебра", Average: avgOf(5.5), AverageText: "5,5", QuizzesGraded: 1, QuizzesTotal: 3,
			WeekTotal: avgOf(7.8), Topics: []string{"Квадратні рівняння"}, Grades: []model.SchoolGrade{
				{Name: "Оцінка вчителя 11", GradeRaw: 7.8, GradeText: "7,8"},
				{Name: "Контрольна робота 2", GradeRaw: 10, GradeText: "10,0"},
			}},
		moodle.CourseProgress{Name: "Фізика", Average: avgOf(3.2), AverageText: "3,2", QuizzesGraded: 0, QuizzesTotal: 2,
			WeekTotal: avgOf(2), Topics: []string{"Сила", "Тиск <і> опір"}},
		// No quiz and no grade this week: left out.
		moodle.CourseProgress{Name: "Фізкультура", Average: avgOf(9), AverageText: "9,0"},
		// No section of its own, but graded this week: shown, named below.
		moodle.CourseProgress{Name: "Хімія", NoSection: true, Grades: []model.SchoolGrade{
			{Name: "Оцінка вчителя 11", GradeRaw: 6, GradeText: "6,0"},
		}},
		// No section and nothing graded: left out.
		moodle.CourseProgress{Name: "Мистецтво", NoSection: true},
		// Not a weekly course, but graded this week: its grades, no note.
		moodle.CourseProgress{Name: "Історія", NotWeekly: true, Grades: []model.SchoolGrade{
			{Name: "Семестрова контрольна робота", GradeRaw: 8, GradeText: "8,0"},
		}},
		moodle.CourseProgress{Name: "Право", NotWeekly: true},
		// Progress unreadable: shown anyway, grades and average still there.
		moodle.CourseProgress{Name: "Біологія", Unavailable: true, Average: avgOf(8.4), AverageText: "8,4", Grades: []model.SchoolGrade{
			{Name: "Оцінка вчителя 11", GradeRaw: 9, GradeText: "9"},
		}},
		moodle.CourseProgress{Name: "Географія", Unavailable: true},
	))
	want := `<h3>📅 Тиждень 11 · 16.11–22.11</h3>` + reviewHead +
		// Weakest week first; the ones without a week total after, by average.
		`<tr><td>🔴 Фізика</td><td align="center"><b>2</b></td><td align="center">0/2</td><td></td></tr>` +
		`<tr><td>🟢 Алгебра</td><td align="center"><b>7,8</b></td><td align="center">1/3</td><td>7,8 · <b>10</b></td></tr>` +
		`<tr><td>Біологія</td><td align="center">—</td><td align="center">?</td><td>9</td></tr>` +
		`<tr><td>Хімія</td><td align="center">—</td><td align="center">—</td><td>6</td></tr>` +
		`<tr><td>Історія</td><td align="center">—</td><td align="center">—</td><td>8</td></tr>` +
		`<tr><td>Географія</td><td align="center">—</td><td align="center">?</td><td></td></tr>` +
		`</table>` +
		`<h4>👏 Можна похвалити</h4><p>Алгебра — 7,8</p>` +
		`<h4>👀 Потрібна увага</h4><p>🔴 <b>Фізика</b> — 2. Повторити: Сила; Тиск &lt;і&gt; опір.</p>` +
		`<footer>Тиж. 11 — підсумок тижня в Moodle. Тести — скільки тестів тижня вже оцінено. Жирним — контрольні. ` +
		`«?» — Moodle не віддав прогрес. Без секції «Тиждень 11»: Хімія.</footer>`
	if text != want {
		t.Fatalf("got:\n%s\nwant:\n%s", text, want)
	}
}

func TestFormatWeekReviewNoSectionAnywhere(t *testing.T) {
	// Every readable course lacks the week's section: the anchor is off, and
	// that is said once rather than per subject.
	// A course that is not weekly does not count either way.
	text := formatWeekReview(reviewWeek(), report(
		moodle.CourseProgress{Name: "Алгебра", NoSection: true, AverageText: "5,5", Average: avgOf(5.5), Grades: []model.SchoolGrade{
			{Name: "Оцінка вчителя 11", GradeRaw: 7, GradeText: "7"},
		}},
		moodle.CourseProgress{Name: "Фізика", NoSection: true},
		moodle.CourseProgress{Name: "Право", NotWeekly: true},
	))
	want := `<h3>📅 Тиждень 11 · 16.11–22.11</h3>` +
		`<p><i>Секції «Тиждень 11» немає в жодному предметі.</i></p>` + reviewHead +
		`<tr><td>Алгебра</td><td align="center">—</td><td align="center">—</td><td>7</td></tr>` +
		`</table><footer>Тиж. 11 — підсумок тижня в Moodle. Тести — скільки тестів тижня вже оцінено. Жирним — контрольні.</footer>`
	if text != want {
		t.Fatalf("got:\n%s\nwant:\n%s", text, want)
	}
}

func TestFormatWeekReviewEmpty(t *testing.T) {
	got := formatWeekReview(reviewWeek(), report(moodle.CourseProgress{Name: "Алгебра", AverageText: "5,5", Average: avgOf(5.5)}))
	if got != "<h3>📅 Тиждень 11 · 16.11–22.11</h3><p>За тиждень ні завдань, ні оцінок.</p>" {
		t.Errorf("no quizzes: got %q", got)
	}
}

// Before the first sync there is no week to review, not an empty one.
func TestFormatWeekReviewBeforeTheFirstSync(t *testing.T) {
	got := formatWeekReview(reviewWeek(), moodle.WeekReport{})
	if got != "<h3>📅 Тиждень 11 · 16.11–22.11</h3><p>Moodle ще не синхронізувався — огляду немає.</p>" {
		t.Errorf("got %q", got)
	}
}

func TestFormatWeekReviewStale(t *testing.T) {
	r := report(moodle.CourseProgress{Name: "Алгебра", QuizzesGraded: 1, QuizzesTotal: 2})
	r.Stale = true
	r.SyncedAt = time.Date(2026, 11, 18, 21, 30, 0, 0, time.UTC)
	text := formatWeekReview(reviewWeek(), r)
	assertContainsAll(t, text,
		`</h3><p><i>⚠️ Moodle не синхронізувався з 18.11 21:30 — оцінки тижня можуть бути неповні.</i></p><table`,
		`<td align="center">1/2</td>`)
}

func TestFormatWeekReviewEscapesNames(t *testing.T) {
	text := formatWeekReview(reviewWeek(), report(
		moodle.CourseProgress{Name: "Мова <і> література", NoSection: true, Grades: []model.SchoolGrade{
			{Name: "Есе", GradeRaw: 8, GradeText: "<8>"},
		}},
		moodle.CourseProgress{Name: "Фізика", QuizzesTotal: 1},
	))
	assertContainsAll(t, text, "<td>Мова &lt;і&gt; література</td>", "<td>&lt;8&gt;</td>",
		"Без секції «Тиждень 11»: Мова &lt;і&gt; література.")
}

func TestTidyGrade(t *testing.T) {
	for in, want := range map[string]string{
		"7,8":   "7,8",
		"7,80":  "7,8",
		"10,0":  "10",
		"10,00": "10",
		"100,0": "100",
		"10":    "10",
		"-":     "",
		"":      "",
		" 5,5 ": "5,5",
		"A":     "A",
		"85 %":  "85 %",
	} {
		if got := tidyGrade(in); got != want {
			t.Errorf("tidyGrade(%q) = %q, want %q", in, got, want)
		}
	}
}

// sentMessage is one sendMessage or sendRichMessage call the fake Telegram
// API received. A rich message has its content in Rich.HTML and no Text;
// telebot sends rich_message as a JSON-encoded string, kept in RichRaw.
type sentMessage struct {
	ChatID    json.Number `json:"chat_id"`
	Text      string      `json:"text"`
	ParseMode string      `json:"parse_mode"`
	RichRaw   string      `json:"rich_message"`
	Rich      struct {
		HTML string `json:"html"`
	} `json:"-"`
}

// fakeTelegram points b at an offline telebot whose API is a local server
// that accepts every sendMessage and sendRichMessage and keeps it (a chat
// action is accepted and dropped). The returned func reads what was sent so
// far.
func fakeTelegram(t *testing.T, b *Bot) func() []sentMessage {
	t.Helper()
	var mu sync.Mutex
	var sent []sentMessage
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/sendChatAction") {
			fmt.Fprint(w, `{"ok":true,"result":true}`)
			return
		}
		if !strings.HasSuffix(r.URL.Path, "/sendMessage") && !strings.HasSuffix(r.URL.Path, "/sendRichMessage") {
			t.Errorf("unexpected Telegram call %s", r.URL.Path)
			http.Error(w, "unexpected", http.StatusNotFound)
			return
		}
		var m sentMessage
		if err := json.NewDecoder(r.Body).Decode(&m); err != nil {
			t.Errorf("decode %s: %v", r.URL.Path, err)
		}
		if m.RichRaw != "" {
			if err := json.Unmarshal([]byte(m.RichRaw), &m.Rich); err != nil {
				t.Errorf("decode rich_message %q: %v", m.RichRaw, err)
			}
		}
		mu.Lock()
		sent = append(sent, m)
		n := len(sent)
		mu.Unlock()
		fmt.Fprintf(w, `{"ok":true,"result":{"message_id":%d,"date":0,"chat":{"id":1,"type":"group"}}}`, n)
	}))
	t.Cleanup(srv.Close)
	tb, err := tele.NewBot(tele.Settings{Token: "test", URL: srv.URL, Offline: true})
	if err != nil {
		t.Fatal(err)
	}
	b.b = tb
	return func() []sentMessage {
		mu.Lock()
		defer mu.Unlock()
		return append([]sentMessage(nil), sent...)
	}
}

// seedSchool stores courses and their grades the way a first sync does.
func seedSchool(t *testing.T, b *Bot, courses []model.SchoolCourse, grades []model.SchoolGrade) {
	t.Helper()
	if _, err := b.store.ApplySchoolSync(courses, grades, reviewFriday.Add(-time.Hour)); err != nil {
		t.Fatalf("seed school: %v", err)
	}
}

func runGrades(t *testing.T, b *Bot) {
	t.Helper()
	c := b.b.NewContext(tele.Update{Message: &tele.Message{Chat: &tele.Chat{ID: 42}, Text: "/grades"}})
	if err := b.cmdGrades(c); err != nil {
		t.Fatalf("cmdGrades: %v", err)
	}
}

func TestGradesCommandAnswersFromTheStore(t *testing.T) {
	b := menuBot(t)
	sent := fakeTelegram(t, b)
	seedSchool(t, b, []model.SchoolCourse{
		{ID: 11, Name: "Алгебра", Position: 0, Average: avgOf(5.5), AverageText: "5,5"},
		{ID: 12, Name: "Фізика", Position: 1},
	}, []model.SchoolGrade{
		{ItemID: 101, CourseID: 11, Name: "Оцінка вчителя 1", GradeRaw: 7.8, GradeText: "7,8", GradedAt: "2026-11-10T10:00"},
		{ItemID: 102, CourseID: 11, Name: "Контрольна робота 1", GradeRaw: 3.2, GradeText: "3,2", GradedAt: "2026-11-12T10:00"},
	})

	runGrades(t, b)
	got := sent()
	if len(got) != 1 {
		t.Fatalf("sent %d messages, want 1: %+v", len(got), got)
	}
	if got[0].ChatID != "42" || got[0].Text != "" {
		t.Fatalf("sent %+v, want a rich message to chat 42", got[0])
	}
	assertContainsAll(t, got[0].Rich.HTML,
		"<table striped compact>",
		`<tr><td>🟡 Алгебра</td><td align="center"><b>5,5</b></td><td>7,8 · <b>3,2</b></td></tr>`,
		"Ще 1 предмет без оцінок.")
}

func TestGradesCommandBeforeTheFirstSync(t *testing.T) {
	b := menuBot(t)
	sent := fakeTelegram(t, b)
	runGrades(t, b)
	got := sent()
	if len(got) != 1 || !strings.Contains(got[0].Text, "Оцінок поки немає") {
		t.Fatalf("sent %+v, want the empty-state answer", got)
	}
}

// A refused rich message is the command's error, for the handler's logging:
// there is no second format to fall back to.
func TestGradesCommandRichSendFailure(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprint(w, `{"ok":false,"error_code":400,"description":"Bad Request: can't parse rich message"}`)
	}))
	t.Cleanup(srv.Close)
	b := menuBot(t)
	seedSchool(t, b, []model.SchoolCourse{{ID: 11, Name: "Алгебра", Average: avgOf(5.5), AverageText: "5,5"}}, nil)
	tb, err := tele.NewBot(tele.Settings{Token: "test", URL: srv.URL, Offline: true})
	if err != nil {
		t.Fatal(err)
	}
	b.b = tb
	c := b.b.NewContext(tele.Update{Message: &tele.Message{Chat: &tele.Chat{ID: 42}, Text: "/grades"}})
	if err := b.cmdGrades(c); err == nil || !strings.Contains(err.Error(), "rich message") {
		t.Fatalf("cmdGrades error = %v, want the API's refusal", err)
	}
}

func TestNotifyNewGrades(t *testing.T) {
	fresh := []model.SchoolGrade{
		{Name: "Оцінка вчителя 12", GradeRaw: 2.2, GradeText: "2,2", CourseName: "Алгебра", CourseAverage: "5,5"},
	}

	t.Run("posts the grades to the group as a rich message", func(t *testing.T) {
		b := menuBot(t)
		b.cfg.NotifyChat = -100
		sent := fakeTelegram(t, b)
		b.NotifyNewGrades(fresh)
		got := sent()
		if len(got) != 1 || got[0].ChatID != "-100" || got[0].Rich.HTML != formatNewGrades(fresh, -1) {
			t.Fatalf("sent %+v", got)
		}
	})

	t.Run("no grades, no message", func(t *testing.T) {
		b := menuBot(t)
		b.cfg.NotifyChat = -100
		sent := fakeTelegram(t, b)
		b.NotifyNewGrades(nil)
		if got := sent(); len(got) != 0 {
			t.Fatalf("sent %+v", got)
		}
	})

	t.Run("no notify chat, nothing sent", func(t *testing.T) {
		b := menuBot(t)
		sent := fakeTelegram(t, b)
		b.NotifyNewGrades(fresh)
		if got := sent(); len(got) != 0 {
			t.Fatalf("sent %+v", got)
		}
	})
}

func TestGradesIsListedOnlyWithMoodle(t *testing.T) {
	without := &Bot{}
	with := &Bot{cfg: Config{Moodle: &moodle.Service{}}}
	if strings.Contains(without.helpText(), "/grades") || strings.Contains(without.startText(1), "/grades") {
		t.Error("/grades is advertised without Moodle")
	}
	if !strings.Contains(with.helpText(), "/grades") || !strings.Contains(with.startText(1), "/grades") {
		t.Error("/grades is missing from help or start with Moodle")
	}
}

// fakeMoodle is a Moodle site with one course, 11, whose «Тиждень 12» section
// has a lesson, a label and two quizzes (instances 502 and 504). Each login waits for gate (when not
// nil) and is counted in logins; failLogin makes it refuse the credentials.
func fakeMoodle(t *testing.T, gate <-chan struct{}, logins *atomic.Int32, failLogin bool) string {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := r.ParseForm(); err != nil {
			t.Errorf("parse form: %v", err)
		}
		if r.URL.Path == "/login/token.php" {
			logins.Add(1)
			if gate != nil {
				<-gate
			}
			if failLogin {
				fmt.Fprint(w, `{"error":"Invalid login","errorcode":"invalidlogin"}`)
				return
			}
			fmt.Fprint(w, `{"token":"test-token"}`)
			return
		}
		switch fn := r.PostForm.Get("wsfunction"); fn {
		case "core_course_get_contents":
			fmt.Fprint(w, `[{"id":912,"name":"Тиждень 12. Квадратні рівняння","section":12,"modules":[
				{"id":701,"name":"Урок 1","modname":"lesson","instance":501},
				{"id":702,"name":"Контрольна робота 2","modname":"quiz","instance":502},
				{"id":703,"name":"Пояснення","modname":"label","instance":503},
				{"id":704,"name":"Оцінка вчителя 12","modname":"quiz","instance":504}]}]`)
		case "core_webservice_get_site_info":
			fmt.Fprint(w, `{"userid":1001}`)
		case "gradereport_user_get_grade_items":
			// Quarter II, weeks 9–16, of which 10–12 are graded: 6, 0, 2,2.
			fmt.Fprint(w, `{"usergrades":[{"gradeitems":[
				{"id":1,"itemname":"Чверть II","itemtype":"category","graderaw":2.733},
				{"id":2,"itemname":"Тиждень 9","itemtype":"category","graderaw":null},
				{"id":3,"itemname":"Тиждень 10","itemtype":"category","graderaw":6},
				{"id":4,"itemname":"Тиждень 11","itemtype":"category","graderaw":0},
				{"id":5,"itemname":"Тиждень 12","itemtype":"category","graderaw":2.2},
				{"id":6,"itemname":"Тиждень 13","itemtype":"category","graderaw":null},
				{"id":7,"itemname":"Тиждень 14","itemtype":"category","graderaw":null},
				{"id":8,"itemname":"Тиждень 15","itemtype":"category","graderaw":null},
				{"id":9,"itemname":"Тиждень 16","itemtype":"category","graderaw":null},
				{"id":10,"itemname":"Семестрова","itemtype":"category","graderaw":null}]}]}`)
		default:
			t.Errorf("unexpected Moodle call %q", fn)
			fmt.Fprint(w, `{"exception":"x","errorcode":"unexpected","message":"unexpected"}`)
		}
	}))
	t.Cleanup(srv.Close)
	return srv.URL
}

// reviewBot is a bot posting to the group, wired to a Moodle service on site
// and holding course 11 with a grade in week 12 (23–29.11.2026) and one from
// the week before. Only the week-12 grade is on a quiz of that week (502);
// quiz 504 is still ungraded.
func reviewBot(t *testing.T, site string) (*Bot, func() []sentMessage) {
	t.Helper()
	b := menuBot(t)
	b.cfg.NotifyChat = -100
	b.cfg.Moodle = moodle.NewService(b.store, moodle.NewClient(site), moodle.Config{
		Username: "pupil", Password: "secret",
		Week0: time.Date(2026, 8, 31, 0, 0, 0, 0, time.UTC),
	}, time.UTC, b.logger, func() time.Time { return reviewFriday })
	seedSchool(t, b, []model.SchoolCourse{
		{ID: 11, Name: "Алгебра", Position: 0, Average: avgOf(5.5), AverageText: "5,5"},
	}, []model.SchoolGrade{
		{ItemID: 101, CourseID: 11, ItemModule: "quiz", ItemInstance: 490, Name: "Оцінка вчителя 11", GradeRaw: 7, GradeText: "7,0", GradedAt: "2026-11-18T10:00"},
		{ItemID: 102, CourseID: 11, ItemModule: "quiz", ItemInstance: 502, Name: "Оцінка вчителя 12", GradeRaw: 2.2, GradeText: "2,2", GradedAt: "2026-11-24T10:00"},
	})
	return b, fakeTelegram(t, b)
}

var reviewFriday = time.Date(2026, 11, 27, 19, 45, 0, 0, time.UTC)

func TestSchoolReviewPostsTheCurrentWeek(t *testing.T) {
	var logins atomic.Int32
	b, sent := reviewBot(t, fakeMoodle(t, nil, &logins, false))

	b.sendSchoolReview(t.Context(), reviewFriday)
	waitFor(t, "the review to finish", func() bool { return !b.schoolReviewRunning.Load() })

	got := sent()
	if len(got) != 1 || got[0].ChatID != "-100" || got[0].Text != "" {
		t.Fatalf("sent %+v, want one rich message to the group", got)
	}
	assertContainsAll(t, got[0].Rich.HTML, "<h3>📅 Тиждень 12 · 23.11–29.11</h3>",
		`<tr><td>🔴 Алгебра</td><td align="center"><b>2,2</b></td><td align="center">1/2</td><td>2,2</td></tr>`,
		// The week was weak: its topics to go over.
		`<h4>👀 Потрібна увага</h4><p>🔴 <b>Алгебра</b> — 2,2. Повторити: Урок 1.</p>`)
}

// /review answers in the chat that asked, not the group, with the same review.
func TestReviewCommandAnswersInTheChat(t *testing.T) {
	var logins atomic.Int32
	b, sent := reviewBot(t, fakeMoodle(t, nil, &logins, false))
	c := b.b.NewContext(tele.Update{Message: &tele.Message{Chat: &tele.Chat{ID: 42}, Text: "/review"}})
	if err := b.reviewInChat(c, reviewFriday); err != nil {
		t.Fatalf("reviewInChat: %v", err)
	}
	got := sent()
	if len(got) != 1 || got[0].ChatID != "42" {
		t.Fatalf("sent %+v, want one message to chat 42", got)
	}
	assertContainsAll(t, got[0].Rich.HTML, "<h3>📅 Тиждень 12 · 23.11–29.11</h3>", `<td align="center">1/2</td>`,
		// The quarter forecast, from the course's gradebook.
		"<h4>📈 Чверть II · тиждень 4 з 8, лишилось 4</h4>",
		`<tr><td>🔴 Алгебра</td><td align="center"><b>2,7</b></td><td align="center">8</td><td>на 4 — по 5</td></tr>`)
}

// From Monday to Thursday the review is about the week just gone.
func TestReviewOnMondayCoversTheWeekBefore(t *testing.T) {
	var logins atomic.Int32
	b, sent := reviewBot(t, fakeMoodle(t, nil, &logins, false))
	monday := time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)
	c := b.b.NewContext(tele.Update{Message: &tele.Message{Chat: &tele.Chat{ID: 42}, Text: "/review"}})
	if err := b.reviewInChat(c, monday); err != nil {
		t.Fatalf("reviewInChat: %v", err)
	}
	got := sent()
	if len(got) != 1 {
		t.Fatalf("sent %+v, want one review", got)
	}
	assertContainsAll(t, got[0].Rich.HTML, "<h3>📅 Тиждень 12 · 23.11–29.11</h3>")
}

func TestReviewCommandWhenMoodleFails(t *testing.T) {
	var logins atomic.Int32
	b, sent := reviewBot(t, fakeMoodle(t, nil, &logins, true))
	c := b.b.NewContext(tele.Update{Message: &tele.Message{Chat: &tele.Chat{ID: 42}, Text: "/review"}})
	if err := b.reviewInChat(c, reviewFriday); err != nil {
		t.Fatalf("reviewInChat: %v", err)
	}
	if got := sent(); len(got) != 1 || !strings.Contains(got[0].Text, "Не вдалося прочитати Moodle") {
		t.Fatalf("sent %+v, want the failure reply", got)
	}
}

// A review still reading Moodle is not joined by a second one: the group would
// get the week twice.
func TestSchoolReviewRunsOneAtATime(t *testing.T) {
	gate := make(chan struct{})
	var logins atomic.Int32
	b, sent := reviewBot(t, fakeMoodle(t, gate, &logins, false))

	b.sendSchoolReview(t.Context(), reviewFriday)
	waitFor(t, "the first review to reach Moodle", func() bool { return logins.Load() == 1 })
	b.sendSchoolReview(t.Context(), reviewFriday)
	close(gate)
	waitFor(t, "the review to finish", func() bool { return !b.schoolReviewRunning.Load() })

	if n := logins.Load(); n != 1 {
		t.Fatalf("Moodle was logged into %d times, want once", n)
	}
	if got := sent(); len(got) != 1 {
		t.Fatalf("sent %d messages, want one review", len(got))
	}
}

// A review that cannot read Moodle is not sent: an empty one would read as a
// quiet week.
func TestSchoolReviewSkipsWhenMoodleFails(t *testing.T) {
	var logins atomic.Int32
	b, sent := reviewBot(t, fakeMoodle(t, nil, &logins, true))

	b.sendSchoolReview(t.Context(), reviewFriday)
	waitFor(t, "the review to finish", func() bool { return !b.schoolReviewRunning.Load() })

	if logins.Load() != 1 {
		t.Fatal("the review never tried Moodle")
	}
	if got := sent(); len(got) != 0 {
		t.Fatalf("sent %+v, want nothing", got)
	}
}

// The summer before the anchor's school year has no week to review.
func TestSchoolReviewSkipsBeforeTheSchoolYear(t *testing.T) {
	var logins atomic.Int32
	b, sent := reviewBot(t, fakeMoodle(t, nil, &logins, false))
	b.sendSchoolReview(t.Context(), time.Date(2026, 8, 21, 19, 45, 0, 0, time.UTC))
	if b.schoolReviewRunning.Load() || logins.Load() != 0 {
		t.Fatal("a review started before the school year")
	}
	if got := sent(); len(got) != 0 {
		t.Fatalf("sent %+v", got)
	}
}

func TestGradesCommandStoreFailure(t *testing.T) {
	database, err := db.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	b := &Bot{cfg: Config{Loc: time.UTC}, store: store.New(database),
		logger: slog.New(slog.NewTextHandler(io.Discard, nil))}
	database.Close() // every read now fails
	sent := fakeTelegram(t, b)
	runGrades(t, b)
	if got := sent(); len(got) != 1 || got[0].Text != "Не вдалося прочитати оцінки." {
		t.Fatalf("sent %+v, want the failure reply", got)
	}
}

// A failed send is logged and swallowed: the sync calling it has nobody to
// hand the error to.
func TestNotifyNewGradesSendFailure(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, `{"ok":false,"error_code":500,"description":"down"}`, http.StatusInternalServerError)
	}))
	t.Cleanup(srv.Close)
	var logs strings.Builder
	b := menuBot(t)
	b.cfg.NotifyChat = -100
	b.logger = slog.New(slog.NewTextHandler(&logs, nil))
	tb, err := tele.NewBot(tele.Settings{Token: "test", URL: srv.URL, Offline: true})
	if err != nil {
		t.Fatal(err)
	}
	b.b = tb
	b.NotifyNewGrades([]model.SchoolGrade{{Name: "ОВ 1", GradeText: "7", CourseName: "Алгебра"}})
	if !strings.Contains(logs.String(), "notify new grades") {
		t.Errorf("send failure not logged: %q", logs.String())
	}
}

func TestSchoolReviewWithoutMoodleDoesNothing(t *testing.T) {
	b := menuBot(t)
	b.cfg.NotifyChat = -100
	sent := fakeTelegram(t, b)
	b.sendSchoolReview(t.Context(), reviewFriday)
	if b.schoolReviewRunning.Load() {
		t.Fatal("a review started without a service")
	}
	if got := sent(); len(got) != 0 {
		t.Fatalf("sent %+v", got)
	}
}

func quarterII(avg *float64, graded map[int]float64) *moodle.Quarter {
	return &moodle.Quarter{Name: "Чверть II", Average: avg,
		Weeks: []int{9, 10, 11, 12, 13, 14, 15, 16}, Graded: graded}
}

func TestOutlookOf(t *testing.T) {
	for _, tc := range []struct {
		name    string
		q       *moodle.Quarter
		n       int
		current float64
		ceiling string
		target  float64
		need    string
		left    int
	}{
		// Week 9 ungraded and past: it does not count, the average is of four.
		{"low, the next level is 4", quarterII(avgOf(1.025), map[int]float64{10: 0, 11: 1.1, 12: 0, 13: 3}),
			13, 1.025, "5,7", 4, "8", 3},
		{"top level, holding it", quarterII(nil, map[int]float64{9: 10, 10: 11, 11: 9, 12: 10, 13: 12}),
			13, 10.4, "11", 10, "9,3", 3},
		{"zeros with one week left", quarterII(avgOf(0), map[int]float64{9: 0, 10: 0, 11: 0, 12: 0, 13: 0, 14: 0, 15: 0}),
			15, 0, "1,5", 4, "32", 1},
		{"quarter over", quarterII(avgOf(6), map[int]float64{15: 6, 16: 6}), 16, 6, "6", 7, "0", 0},
	} {
		o, ok := outlookOf(*tc.q, tc.n)
		if !ok {
			t.Fatalf("%s: no outlook", tc.name)
		}
		if math.Abs(o.current-tc.current) > 1e-9 || model.FormatGrade(o.ceiling) != tc.ceiling ||
			o.target != tc.target || model.FormatGrade(o.need) != tc.need || o.left != tc.left {
			t.Errorf("%s: %+v, want current %v ceiling %s target %v need %s left %d",
				tc.name, o, tc.current, tc.ceiling, tc.target, tc.need, tc.left)
		}
	}
	if _, ok := outlookOf(*quarterII(nil, map[int]float64{}), 13); ok {
		t.Error("an outlook with no graded week")
	}
}

func TestFormatQuarterForecast(t *testing.T) {
	block, note := formatQuarterForecast(13, []moodle.CourseProgress{
		{Name: "Фізика", Quarter: quarterII(avgOf(10.4), map[int]float64{9: 10, 10: 11, 11: 9, 12: 10, 13: 12})},
		{Name: "Біологія", Quarter: quarterII(avgOf(1.025), map[int]float64{10: 0, 11: 1.1, 12: 0, 13: 3})},
		{Name: "Хімія", Quarter: quarterII(avgOf(0), map[int]float64{9: 0, 10: 0, 11: 0, 12: 0, 13: 0})},
		{Name: "Мистецтво"}, // not weekly: no quarter
		{Name: "Право", Quarter: quarterII(nil, map[int]float64{})},
	})
	want := `<h4>📈 Чверть II · тиждень 5 з 8, лишилось 3</h4>` +
		`<table compact><tr><th>Предмет</th><th align="center">Зараз</th><th align="center">Макс.</th><th>Що треба</th></tr>` +
		`<tr><td>🔴 Хімія</td><td align="center"><b>0</b></td><td align="center">4,5</td><td>на 4 — по 10,7</td></tr>` +
		`<tr><td>🔴 Біологія</td><td align="center"><b>1</b></td><td align="center">5,7</td><td>на 4 — по 8</td></tr>` +
		`<tr><td>🟢 Фізика</td><td align="center"><b>10,4</b></td><td align="center">11</td><td>на 10 — по 9,3</td></tr>` +
		`</table>`
	if block != want {
		t.Fatalf("got:\n%s\nwant:\n%s", block, want)
	}
	if !strings.Contains(note, "наступний рівень") {
		t.Errorf("note = %q", note)
	}
	if b, n := formatQuarterForecast(13, []moodle.CourseProgress{{Name: "Мистецтво"}}); b != "" || n != "" {
		t.Errorf("forecast without quarters: %q / %q", b, n)
	}
}

// A week after the reviewed one is still being graded: its first lesson's
// points do not make it a week of the average.
func TestOutlookLeavesTheWeekInProgress(t *testing.T) {
	o, ok := outlookOf(*quarterII(avgOf(4.5), map[int]float64{12: 9, 13: 0}), 12)
	if !ok || o.current != 9 || o.left != 4 {
		t.Fatalf("outlook = %+v, want current 9 with 4 weeks left", o)
	}
}
