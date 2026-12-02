package bot

import (
	"context"
	"fmt"
	"html"
	"math"
	"regexp"
	"sort"
	"strings"
	"time"

	tele "gopkg.in/telebot.v4"

	"familyhub/internal/model"
	"familyhub/internal/moodle"
)

// The school's Moodle in the family chat: new grades as the sync finds them,
// /grades for the whole gradebook, and the Friday review of the school week.
// The formatters below are pure — the sync and the store hand them data, the
// handlers send what they return. Each is one rich message: tables exist
// nowhere else in Telegram, and a rich message is never cut.

// NotifyNewGrades posts the grades one sync found to the family group, as a
// rich-message table. It is the sync's notify callback, so it has nobody to
// return an error to: a failed send is logged, and those grades stay visible
// in /grades.
func (b *Bot) NotifyNewGrades(grades []model.SchoolGrade) {
	week := -1
	if svc := b.cfg.Moodle; svc != nil && svc.HasWeekAnchor() {
		week = svc.Week(b.now()).N
	}
	text := formatNewGrades(grades, week)
	if text == "" {
		return
	}
	if _, err := b.sendToGroup(&tele.InputRichMessage{HTML: text}); err != nil {
		b.logger.Error("bot: notify new grades", "err", err, "grades", len(grades))
	}
}

// sendSchoolReview posts the review of the school week reviewWeek picks. Like
// the dish suggestions it runs off the ticker's goroutine, so a slow Moodle
// does not hold back the other clocks, and one run at a time. A failed read is
// logged and the review skipped: half a review would read as a quiet week.
// The service bounds how long the reads may take; ctx is only the server's.
//
// A week before the anchor is the summer before the school year: there is no
// school week to review, so nothing is posted.
func (b *Bot) sendSchoolReview(ctx context.Context, now time.Time) {
	// RunDigests only calls this when schoolReviewEnabled, which requires the
	// service; the check stays because a nil one reached from that goroutine
	// would take the whole server down.
	svc := b.cfg.Moodle
	if svc == nil {
		return
	}
	week := b.reviewWeek(now)
	if week.N < 0 {
		b.logger.Info("bot: school review skipped, the school year has not started", "week", week.N)
		return
	}
	if !b.schoolReviewRunning.CompareAndSwap(false, true) {
		b.logger.Warn("bot: school review still running, skipping this one")
		return
	}
	go func() {
		defer b.schoolReviewRunning.Store(false)

		report, err := svc.WeekProgress(ctx, week)
		if err != nil {
			b.logger.Error("bot: school review", "week", week.N, "err", err)
			return
		}
		if _, err := b.sendToGroup(&tele.InputRichMessage{HTML: formatWeekReview(week, report)}); err != nil {
			b.logger.Error("bot: send school review", "week", week.N, "err", err)
		}
	}()
}

// reviewWeek is the school week a review at now covers: from Friday to
// Sunday the week now is in, from Monday to Thursday the one before. A week
// is not settled when its lessons end: tests are done over the weekend and
// the last lesson points come in on Monday morning, so the review after that
// is the one about the week just gone.
func (b *Bot) reviewWeek(now time.Time) moodle.Week {
	svc := b.cfg.Moodle
	switch now.In(b.cfg.Loc).Weekday() {
	case time.Monday, time.Tuesday, time.Wednesday, time.Thursday:
		return svc.Week(now.AddDate(0, 0, -7))
	default:
		return svc.Week(now)
	}
}

// reviewTimeout bounds /review: the wait for a sync in progress plus the
// service's own bound on the reads.
const reviewTimeout = 10 * time.Minute

// cmdReview answers /review with the review of the week reviewWeek picks, in
// the chat that asked: the weekly one posted on demand, to check it in a
// private chat or post it again. Unlike /grades it reads Moodle, so it takes a
// while; the handler runs on its own goroutine.
func (b *Bot) cmdReview(c tele.Context) error { return b.reviewInChat(c, b.now()) }

// reviewInChat sends the review of the week reviewWeek picks at now to c's
// chat.
func (b *Bot) reviewInChat(c tele.Context, now time.Time) error {
	svc := b.cfg.Moodle
	week := b.reviewWeek(now)
	if week.N < 0 {
		return c.Send("📅 Навчальний рік ще не почався — огляду немає.")
	}
	_ = c.Notify(tele.Typing)
	ctx, cancel := context.WithTimeout(context.Background(), reviewTimeout)
	defer cancel()
	report, err := svc.WeekProgress(ctx, week)
	if err != nil {
		b.logger.Error("bot: /review", "week", week.N, "err", err)
		return c.Send("Не вдалося прочитати Moodle — спробуйте пізніше.")
	}
	return c.Send(&tele.InputRichMessage{HTML: formatWeekReview(week, report)})
}

// cmdGrades answers /grades from the store, never from Moodle: it is what
// the last sync saw, and it answers even while Moodle is down. The answer is a
// rich message: tables exist nowhere else in Telegram.
func (b *Bot) cmdGrades(c tele.Context) error {
	courses, err := b.store.SchoolSummary()
	if err != nil {
		b.logger.Error("bot: grades summary", "err", err)
		return c.Send("Не вдалося прочитати оцінки.")
	}
	if len(courses) == 0 {
		return c.Send("📚 Оцінок поки немає — Moodle ще не синхронізувався.")
	}
	return c.Send(&tele.InputRichMessage{HTML: formatGradesTable(courses, b.now())})
}

// lowAverage marks a subject whose average is below it 🔴 (початковий рівень).
const lowAverage = 4.0

// goodWeek is the week's teacher's grade below which the week is warned
// about: 7 is where the school's «достатній» level starts.
const goodWeek = 7.0

// formatNewGrades is the Rich HTML of the grades one sync found. The
// teacher's weekly grades come first, as lesson points (formatLessonPoints);
// any other grade (a test, a term grade) follows in a table of its own. No
// grades, no message (""). week is the current school week, -1 when unknown.
func formatNewGrades(grades []model.SchoolGrade, week int) string {
	var lessons, others []model.SchoolGrade
	for _, g := range grades {
		if _, ok := model.TeacherGradeWeek(g.Name); ok {
			lessons = append(lessons, g)
		} else {
			others = append(others, g)
		}
	}
	return formatLessonPoints(lessons, week) + formatOtherGrades(others)
}

// formatLessonPoints shows each new teacher's grade as what it is: the
// week's running total. Per subject the points this sync added («+2,5», «0»
// for a lesson graded nothing, «−1» for a correction), the week's total, and
// the most the week can still reach. A week that can no longer reach goodWeek
// is marked ⚠️ and named under the table, with the lessons left to make up
// for it. A grade of a past week (graded late, or corrected) says which week,
// and its lessons being over, it is that week's result.
func formatLessonPoints(grades []model.SchoolGrade, week int) string {
	if len(grades) == 0 {
		return ""
	}
	var sb strings.Builder
	sb.WriteString("<h4>📝 Бали за уроки</h4>")
	sb.WriteString(`<table compact><tr><th>Предмет</th><th align="center">Додано</th>` +
		`<th align="center">За тиждень</th><th align="center">Можливо</th></tr>`)
	var perLesson, warnings []string
	for _, g := range grades {
		n, _ := model.TeacherGradeWeek(g.Name)
		name := html.EscapeString(g.CourseName)
		subject := name
		if week >= 0 && n != week {
			subject += fmt.Sprintf(" · тиж. %d", n)
		}
		reach := "—"
		if g.WeekLessons > 0 {
			wr := reachOfWeek(g.GradeRaw, g.WeekLessons)
			if week >= 0 && n < week {
				// Its lessons are over: what came late is the week's result.
				wr.ceiling, wr.left = g.GradeRaw, 0
			}
			reach = model.FormatGrade(wr.ceiling)
			perLesson = append(perLesson, name+" "+model.FormatGrade(wr.perLesson))
			if wr.ceiling < goodWeek {
				reach = "⚠️ " + reach
				warnings = append(warnings, weekWarning(name, wr))
			}
		}
		fmt.Fprintf(&sb, `<tr><td>%s</td><td align="center"><b>%s</b></td><td align="center">%s</td><td align="center">%s</td></tr>`,
			subject, pointsAdded(g), html.EscapeString(tidyGrade(g.GradeText)), reach)
	}
	sb.WriteString("</table>")
	for _, w := range warnings {
		fmt.Fprintf(&sb, "<p>%s</p>", w)
	}
	note := "За тиждень — до 12 балів, кожен урок — рівна частка."
	if len(perLesson) > 0 {
		note += " Максимум за урок: " + strings.Join(perLesson, ", ") + "."
	}
	fmt.Fprintf(&sb, "<p><i>%s</i></p>", note)
	return sb.String()
}

// weekReach is what a week's teacher's grade can still become.
type weekReach struct {
	perLesson float64 // the most one lesson adds
	ceiling   float64 // the most the week can still reach
	left      int     // lessons of the week not graded yet
}

// reachOfWeek works out a week's ceiling from its running total and its
// number of lessons. Which lessons are already graded nobody says, and the
// teacher may enter two at once, so the count is the fewest that explain the
// total: at least one (there is a grade), and no fewer than total/perLesson
// rounded up. More may be graded than that, so the ceiling can be too high —
// a warning may come late, never falsely.
func reachOfWeek(total float64, lessons int) weekReach {
	per := model.WeekGradeMax / float64(lessons)
	graded := max(1, int(math.Ceil(total/per-1e-9)))
	graded = min(graded, lessons)
	left := lessons - graded
	return weekReach{
		perLesson: per,
		ceiling:   min(model.WeekGradeMax, total+float64(left)*per),
		left:      left,
	}
}

// weekWarning is the line under the table for a week that can no longer
// reach goodWeek.
func weekWarning(subject string, wr weekReach) string {
	ceiling := model.FormatGrade(wr.ceiling)
	switch wr.left {
	case 0:
		return fmt.Sprintf("⚠️ %s: уроки тижня оцінено, вийшло %s з 12.", subject, ceiling)
	case 1:
		return fmt.Sprintf("⚠️ %s: цього тижня вже не більше %s з 12 — на наступному уроці треба постаратися.", subject, ceiling)
	default:
		return fmt.Sprintf("⚠️ %s: цього тижня вже не більше %s з 12 — на наступних %d уроках треба постаратися.", subject, ceiling, wr.left)
	}
}

// pointsAdded is what this sync changed a weekly grade by: «+2,5», «0» for a
// lesson graded nothing, «−1» when the teacher lowered it.
func pointsAdded(g model.SchoolGrade) string {
	prev := 0.0
	if g.PrevGradeRaw != nil {
		prev = *g.PrevGradeRaw
	}
	d := g.GradeRaw - prev
	s := model.FormatGrade(math.Abs(d))
	switch {
	case s == "0":
		return "0"
	case d > 0:
		return "+" + s
	default:
		return "−" + s
	}
}

// formatOtherGrades is the Rich HTML table of the new grades that are not a
// teacher's weekly grade: per grade the subject with its level, the grade,
// and the subject's average as it moved («7,5 → 6,3»). What kind of grade it
// is goes under the table when all are of one kind, else beside each grade —
// never the item's running number, which read as a second grade.
func formatOtherGrades(grades []model.SchoolGrade) string {
	if len(grades) == 0 {
		return ""
	}
	kinds := map[string]bool{}
	for _, g := range grades {
		kinds[gradeKind(g)] = true
	}
	mixed := len(kinds) > 1

	var sb strings.Builder
	if len(grades) == 1 {
		sb.WriteString("<h4>🆕 Нова оцінка</h4>")
	} else {
		fmt.Fprintf(&sb, "<h4>🆕 Нові оцінки · %d</h4>", len(grades))
	}
	sb.WriteString(`<table compact><tr><th>Предмет</th><th align="center">Оцінка</th><th align="center">Середній</th></tr>`)
	for _, g := range grades {
		grade := "<b>" + html.EscapeString(tidyGrade(g.GradeText)) + "</b>"
		if mixed {
			grade += " <i>" + html.EscapeString(shortKind(g)) + "</i>"
		}
		fmt.Fprintf(&sb, `<tr><td>%s</td><td align="center">%s</td><td align="center">%s</td></tr>`,
			strings.TrimSpace(gradeLevel(g.CourseAverageNum)+" "+html.EscapeString(g.CourseName)),
			grade, averageMove(g.CoursePrevAverage, g.CourseAverage))
	}
	sb.WriteString("</table>")
	if !mixed {
		fmt.Fprintf(&sb, "<footer>%s</footer>", html.EscapeString(gradeKind(grades[0])))
	}
	return sb.String()
}

// averageMove is a subject's average across one sync: «7,5 → 6,3» when it
// moved, just the new one when it did not or there was none before.
func averageMove(was, now string) string {
	was, now = html.EscapeString(tidyGrade(was)), html.EscapeString(tidyGrade(now))
	if was == "" || was == now {
		return now
	}
	return was + " → " + now
}

// shortKind is a grade item without its running number: "ОВ", "КР", or the
// item's own (shortened) name for anything else ("Тест").
func shortKind(g model.SchoolGrade) string {
	if m := numberedItem.FindStringSubmatch(model.ShortItemName(g.Name)); m != nil {
		return m[1]
	}
	return model.ShortItemName(g.Name)
}

// gradeKind spells shortKind out for the line under the table.
func gradeKind(g model.SchoolGrade) string {
	switch k := shortKind(g); k {
	case "ОВ":
		return "Оцінка вчителя"
	case "КР":
		return "Контрольна робота"
	default:
		return k
	}
}

// numberedItem is a grade item that is a kind plus its running number
// ("ОВ 12", "Тест 3").
var numberedItem = regexp.MustCompile(`^(.+?)\s+\d+$`)

// formatGradesTable is the /grades answer as a Rich HTML table: one row per
// subject that has grades, the weakest average first, with its level, its
// average and its grades in the order they were given, tests in bold. Courses
// without a grade or an average are only counted under the table.
func formatGradesTable(courses []model.SchoolCourse, now time.Time) string {
	var shown []model.SchoolCourse
	empty := 0
	for _, c := range courses {
		if len(c.Grades) == 0 && c.Average == nil {
			empty++
			continue
		}
		shown = append(shown, c)
	}
	// Weakest first; a subject with grades but no average yet goes last.
	// Stable, so equal averages keep Moodle's order.
	sort.SliceStable(shown, func(i, j int) bool { return weaker(shown[i].Average, shown[j].Average) })

	var sb strings.Builder
	fmt.Fprintf(&sb, "<h3>📚 Оцінки · %s</h3>", now.Format("02.01"))
	if len(shown) > 0 {
		sb.WriteString(`<table striped compact><tr><th>Предмет</th><th align="center">Сер.</th><th>Оцінки</th></tr>`)
		for _, c := range shown {
			grades := make([]string, len(c.Grades))
			for i, g := range c.Grades {
				grades[i] = tableGrade(g)
			}
			avg := averageCell(c.Average, c.AverageText)
			fmt.Fprintf(&sb, `<tr><td>%s</td><td align="center">%s</td><td>%s</td></tr>`,
				strings.TrimSpace(gradeLevel(c.Average)+" "+html.EscapeString(c.Name)), avg, strings.Join(grades, " · "))
		}
		sb.WriteString("</table>")
	}
	foot := "Жирним — контрольні."
	if empty > 0 {
		foot += fmt.Sprintf(" Ще %s без оцінок.", model.Plural(empty, "предмет", "предмети", "предметів"))
	}
	fmt.Fprintf(&sb, "<footer>%s</footer>", foot)
	return sb.String()
}

// weaker orders averages weakest first, a missing one last.
func weaker(a, b *float64) bool {
	if a == nil || b == nil {
		return a != nil && b == nil
	}
	return *a < *b
}

// gradeLevel is the level of an average on the school's 12-point scale:
// 🔴 below 4 (початковий), 🟡 4–6 (середній), 🟢 7 and up (достатній,
// високий). "" while there is no average.
func gradeLevel(avg *float64) string {
	switch {
	case avg == nil:
		return ""
	case *avg < lowAverage:
		return "🔴"
	case *avg < 7:
		return "🟡"
	default:
		return "🟢"
	}
}

// tableGrade is one grade in the /grades table: just the grade, in bold for
// a test ("КР …"); the column already says what the numbers are.
func tableGrade(g model.SchoolGrade) string {
	s := html.EscapeString(tidyGrade(g.GradeText))
	if strings.HasPrefix(model.ShortItemName(g.Name), "КР") {
		return "<b>" + s + "</b>"
	}
	return s
}

// formatWeekReview is the Friday review as a Rich HTML table, laid out like
// /grades: per subject its level and average, how many of the week's quizzes
// are graded, and the grades given this week, tests in bold; the weakest
// average first. A subject with no quiz this week and no grade in it is left
// out; one whose progress could not be read is always shown, with "?" for its
// quizzes.
//
// A course with no "Тиждень N" sections at all (only term tests) has no week
// to report on and shows just its grades. A weekly course missing this week's
// section is named under the table, only when it is shown anyway. When no
// readable weekly course has the section, the week number itself is off
// (holidays moved the anchor), and that gets one line instead of twenty.
//
// Before the first sync there is nothing to review, and the message says so
// rather than reporting an empty week. Grades from a sync that has been
// failing for long carry a warning: the week may be missing some.
func formatWeekReview(week moodle.Week, report moodle.WeekReport) string {
	var sb strings.Builder
	last := week.End.AddDate(0, 0, -1)
	fmt.Fprintf(&sb, "<h3>📅 Тиждень %d · %s–%s</h3>", week.N, week.Start.Format("02.01"), last.Format("02.01"))
	if len(report.Courses) == 0 {
		sb.WriteString("<p>Moodle ще не синхронізувався — огляду немає.</p>")
		return sb.String()
	}
	if report.Stale {
		fmt.Fprintf(&sb, "<p><i>⚠️ Moodle не синхронізувався з %s — оцінки тижня можуть бути неповні.</i></p>",
			report.SyncedAt.Format("02.01 15:04"))
	}

	readable, missing := 0, 0
	for _, p := range report.Courses {
		if !p.Unavailable && !p.NotWeekly {
			readable++
			if p.NoSection {
				missing++
			}
		}
	}
	noWeek := readable > 0 && missing == readable
	if noWeek {
		fmt.Fprintf(&sb, "<p><i>Секції «Тиждень %d» немає в жодному предметі.</i></p>", week.N)
	}

	var shown []moodle.CourseProgress
	for _, p := range report.Courses {
		if p.Unavailable || p.QuizzesTotal > 0 || len(p.Grades) > 0 {
			shown = append(shown, p)
		}
	}
	if len(shown) == 0 {
		if !noWeek {
			sb.WriteString("<p>За тиждень ні завдань, ні оцінок.</p>")
		}
		return sb.String()
	}
	sort.SliceStable(shown, func(i, j int) bool { return weaker(shown[i].Average, shown[j].Average) })

	var noSection []string
	unavailable := false
	sb.WriteString(`<table striped compact><tr><th>Предмет</th><th align="center">Сер.</th>` +
		`<th align="center">Тести</th><th>Оцінки тижня</th></tr>`)
	for _, p := range shown {
		quizzes := "—"
		switch {
		case p.Unavailable:
			quizzes, unavailable = "?", true
		case p.NoSection:
			if !noWeek {
				noSection = append(noSection, html.EscapeString(p.Name))
			}
		case p.QuizzesTotal > 0:
			quizzes = fmt.Sprintf("%d/%d", p.QuizzesGraded, p.QuizzesTotal)
		}
		avg := averageCell(p.Average, p.AverageText)
		grades := make([]string, len(p.Grades))
		for i, g := range p.Grades {
			grades[i] = tableGrade(g)
		}
		fmt.Fprintf(&sb, `<tr><td>%s</td><td align="center">%s</td><td align="center">%s</td><td>%s</td></tr>`,
			strings.TrimSpace(gradeLevel(p.Average)+" "+html.EscapeString(p.Name)), avg, quizzes, strings.Join(grades, " · "))
	}
	sb.WriteString("</table>")

	foot := []string{"Тести — скільки тестів тижня вже оцінено.", "Жирним — контрольні."}
	if unavailable {
		foot = append(foot, "«?» — Moodle не віддав прогрес.")
	}
	if len(noSection) > 0 {
		foot = append(foot, fmt.Sprintf("Без секції «Тиждень %d»: %s.", week.N, strings.Join(noSection, ", ")))
	}
	fmt.Fprintf(&sb, "<footer>%s</footer>", strings.Join(foot, " "))
	return sb.String()
}

// averageCell renders a course average for a table, in bold: Moodle's text,
// tidied, or the number when Moodle sent no text; "" when the course has none.
func averageCell(avg *float64, text string) string {
	s := html.EscapeString(tidyGrade(text))
	if s == "" && avg != nil {
		s = model.FormatGrade(*avg)
	}
	if s == "" {
		return ""
	}
	return "<b>" + s + "</b>"
}

var decimalGrade = regexp.MustCompile(`^\d+,\d+$`)

// tidyGrade drops the zeros Moodle pads decimals with ("10,0" → "10",
// "7,80" → "7,8"); "-" (no grade) becomes "". Anything that is not a plain
// decimal (a letter grade, a percentage) is left as Moodle wrote it.
func tidyGrade(text string) string {
	text = strings.TrimSpace(text)
	if text == "-" {
		return ""
	}
	if decimalGrade.MatchString(text) {
		text = strings.TrimRight(text, "0")
		text = strings.TrimSuffix(text, ",")
	}
	return text
}
