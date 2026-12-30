package bot

import (
	"context"
	"fmt"
	"html"
	"sort"
	"strings"
	"time"

	tele "gopkg.in/telebot.v4"

	"familyhub/internal/model"
	"familyhub/internal/moodle"
)

// The next school day, for the evening: which subjects, what the week's
// lessons in them are about, and how each is going. "Everything is handed in"
// says nothing about what was learnt; a low subject on tomorrow's timetable
// with its topic next to it says what to ask him to explain.

// tomorrowTimeout bounds /tomorrow and the evening message: the wait for a
// sync in progress plus the service's own bound on the reads.
const tomorrowTimeout = 10 * time.Minute

// cmdTomorrow answers /tomorrow with the next school day's plan in the chat
// that asked. It reads the portal and Moodle live, so it takes a while.
func (b *Bot) cmdTomorrow(c tele.Context) error {
	_ = c.Notify(tele.Typing)
	ctx, cancel := context.WithTimeout(context.Background(), tomorrowTimeout)
	defer cancel()
	plan, err := b.cfg.Moodle.NextSchoolDay(ctx)
	if err != nil {
		b.logger.Error("bot: /tomorrow", "err", err)
		return c.Send("Не вдалося прочитати розклад або Moodle — спробуйте пізніше.")
	}
	if plan.Date.IsZero() {
		return c.Send("📚 Найближчим часом уроків не видно — розклад порожній.")
	}
	return c.Send(&tele.InputRichMessage{HTML: formatDayPlan(plan, b.now())})
}

// sendSchoolTomorrow posts the plan in the evening before a school day. On an
// evening before a day off (Friday, Saturday, a day from /noschool) there is nothing to prepare
// for tomorrow, so nothing is posted. It runs off the ticker's goroutine, one
// at a time, like the review.
func (b *Bot) sendSchoolTomorrow(ctx context.Context, now time.Time) {
	svc := b.cfg.Moodle
	if svc == nil {
		return
	}
	if !b.schoolTomorrowRunning.CompareAndSwap(false, true) {
		b.logger.Warn("bot: tomorrow's plan still running, skipping this one")
		return
	}
	go func() {
		defer b.schoolTomorrowRunning.Store(false)
		ctx, cancel := context.WithTimeout(ctx, tomorrowTimeout)
		defer cancel()
		plan, err := svc.NextSchoolDay(ctx)
		if err != nil {
			b.logger.Error("bot: tomorrow's plan", "err", err)
			return
		}
		if !isTomorrow(plan.Date, now) {
			b.logger.Info("bot: tomorrow's plan skipped, no lessons tomorrow", "next", plan.Date)
			return
		}
		if _, err := b.sendToGroup(&tele.InputRichMessage{HTML: formatDayPlan(plan, now)}); err != nil {
			b.logger.Error("bot: send tomorrow's plan", "err", err)
		}
	}()
}

func isTomorrow(day, now time.Time) bool {
	if day.IsZero() {
		return false
	}
	t := now.AddDate(0, 0, 1)
	d := day.In(now.Location())
	return d.Year() == t.Year() && d.YearDay() == t.YearDay()
}

var weekdayShort = [...]string{"нд", "пн", "вт", "ср", "чт", "пт", "сб"}

// formatDayPlan is the Rich HTML of a day's plan: the timetable with each
// subject's quarter and week, then the week's topics, the weakest subject
// first — those are the ones to ask about.
func formatDayPlan(plan moodle.DayPlan, now time.Time) string {
	var sb strings.Builder
	when := fmt.Sprintf("%s %s", weekdayShort[plan.Date.Weekday()], plan.Date.Format("02.01"))
	if isTomorrow(plan.Date, now) {
		when = "Завтра · " + when
	}
	fmt.Fprintf(&sb, "<h3>📚 %s</h3>", html.EscapeString(when))

	sb.WriteString(`<table compact><tr><th>Час</th><th>Предмет</th>` +
		`<th align="center">Чверть</th>` +
		fmt.Sprintf(`<th align="center">Тиж. %d</th></tr>`, plan.Current.N))
	for _, s := range plan.Subjects {
		times := make([]string, len(s.Times))
		for i, t := range s.Times {
			times[i] = t.Format("15:04")
		}
		name := html.EscapeString(s.Name)
		if dot := gradeLevel(subjectLevel(s)); dot != "" {
			name = dot + " " + name
		}
		fmt.Fprintf(&sb, `<tr><td>%s</td><td>%s</td><td align="center">%s</td><td align="center">%s</td></tr>`,
			strings.Join(times, ", "), name, planGrade(s.Quarter, true), planGrade(s.WeekGrade, false))
	}
	sb.WriteString("</table>")

	ordered := make([]moodle.SubjectPlan, len(plan.Subjects))
	copy(ordered, plan.Subjects)
	sort.SliceStable(ordered, func(i, j int) bool {
		return weaker(subjectLevel(ordered[i]), subjectLevel(ordered[j]))
	})
	var topics strings.Builder
	for _, s := range ordered {
		name := "<b>" + html.EscapeString(s.Name) + "</b>"
		if dot := gradeLevel(subjectLevel(s)); dot != "" {
			name = dot + " " + name
		}
		switch {
		case s.Unavailable:
			fmt.Fprintf(&topics, "<p>%s — Moodle не віддав теми.</p>", name)
		case len(s.Topics) > 0:
			escaped := make([]string, len(s.Topics))
			for i, t := range s.Topics {
				escaped[i] = html.EscapeString(t)
			}
			fmt.Fprintf(&topics, "<p>%s — %s</p>", name, strings.Join(escaped, "; "))
		}
	}
	if topics.Len() > 0 {
		fmt.Fprintf(&sb, "<h4>🗣 Що спитати — теми тижня %d</h4>", plan.Week.N)
		sb.WriteString(topics.String())
	}

	sb.WriteString("<footer>Розклад — як цього дня тижня минулого разу. Свята й канікули — командою /noschool. " +
		"Теми — з тижневої секції Moodle, на весь тиждень, а не на один урок. " +
		"Кольори — за чвертю, рівнями школи: 🔴 до 4, 🟡 4–6, 🟢 від 7.</footer>")
	return sb.String()
}

// subjectLevel is what a subject's colour and order go by: the quarter's
// average, or this week's total while the quarter has none.
func subjectLevel(s moodle.SubjectPlan) *float64 {
	if s.Quarter != nil {
		return s.Quarter
	}
	return s.WeekGrade
}

func planGrade(v *float64, bold bool) string {
	if v == nil {
		return "—"
	}
	if bold {
		return "<b>" + model.FormatGrade(*v) + "</b>"
	}
	return model.FormatGrade(*v)
}
