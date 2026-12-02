package bot

import (
	"context"
	"fmt"
	"html"
	"strings"
	"time"

	tele "gopkg.in/telebot.v4"

	"familyhub/internal/model"
	"familyhub/internal/moodle"
)

// Attendance in the family chat: the first lesson of a day that went wrong
// (late, left early, or missed) as soon as the school's CRM shows it, so it is
// talked about the same day, and an evening summary of the day's lessons.

// lessonLength is a lesson's length in minutes, what «43 хв» is out of.
const lessonLength = 45

// attendanceTimeout bounds the evening summary's read of the portal.
const attendanceTimeout = 5 * time.Minute

// NotifyAttendance posts the day's first lesson that went wrong to the family
// group. It is the service's attendance callback; a failed send is logged.
func (b *Bot) NotifyAttendance(l model.SchoolLesson) {
	if _, err := b.sendToGroup(formatAmissLesson(l), tele.ModeHTML); err != nil {
		b.logger.Error("bot: notify attendance", "err", err)
	}
}

// formatAmissLesson is the message for one lesson that went wrong.
func formatAmissLesson(l model.SchoolLesson) string {
	when := l.StartsAt
	if t, err := time.Parse(model.LocalDatetime, l.StartsAt); err == nil {
		when = t.Format("15:04")
	}
	return fmt.Sprintf("%s <b>%s</b> %s — %s.\nРешта за день — у вечірньому підсумку.",
		lessonMark(l), html.EscapeString(moodle.SubjectOf(l.Group)), when, html.EscapeString(lessonHow(l)))
}

// lessonMark is the sign of how a lesson went.
func lessonMark(l model.SchoolLesson) string {
	switch {
	case l.Missed():
		return "❌"
	case l.Late() && l.LeftEarly():
		return "⏰🚪"
	case l.Late():
		return "⏰"
	case l.LeftEarly():
		return "🚪"
	default:
		return "✅"
	}
}

// lessonHow says in words how a lesson went.
func lessonHow(l model.SchoolLesson) string {
	var what string
	switch {
	case l.Missed():
		return "не був на уроці"
	case l.Late() && l.LeftEarly():
		what = "запізнився й пішов раніше"
	case l.Late():
		what = "запізнився"
	case l.LeftEarly():
		what = "пішов раніше"
	default:
		return "вчасно й до кінця"
	}
	return fmt.Sprintf("%s, на уроці %d хв з %d", what, int(l.Minutes+0.5), lessonLength)
}

// sendAttendanceSummary posts the day's lessons in the evening. A day with no
// lesson recorded (a weekend, a holiday) gets nothing. It runs off the
// ticker's goroutine, one at a time.
func (b *Bot) sendAttendanceSummary(ctx context.Context) {
	svc := b.cfg.Moodle
	if svc == nil {
		return
	}
	if !b.attendanceRunning.CompareAndSwap(false, true) {
		b.logger.Warn("bot: attendance summary still running, skipping this one")
		return
	}
	go func() {
		defer b.attendanceRunning.Store(false)
		ctx, cancel := context.WithTimeout(ctx, attendanceTimeout)
		defer cancel()
		day, err := svc.TodayAttendance(ctx)
		if err != nil {
			b.logger.Error("bot: attendance summary", "err", err)
			return
		}
		if len(day.Lessons) == 0 {
			b.logger.Info("bot: attendance summary skipped, no lessons today")
			return
		}
		if _, err := b.sendToGroup(&tele.InputRichMessage{HTML: formatDayAttendance(day)}); err != nil {
			b.logger.Error("bot: send attendance summary", "err", err)
		}
	}()
}

// formatDayAttendance is the Rich HTML of a day's lessons: each with how it
// went, then the count of what went wrong, or praise for a day without.
func formatDayAttendance(day moodle.DayLessons) string {
	var sb strings.Builder
	fmt.Fprintf(&sb, "<h4>🏫 Уроки · %s %s</h4>", weekdayShort[day.Day.Weekday()], day.Day.Format("02.01"))
	sb.WriteString(`<table compact><tr><th>Час</th><th>Предмет</th><th>Як</th></tr>`)
	late, early, missed := 0, 0, 0
	for _, l := range day.Lessons {
		when := l.StartsAt
		if t, err := time.Parse(model.LocalDatetime, l.StartsAt); err == nil {
			when = t.Format("15:04")
		}
		how := lessonMark(l)
		if l.Amiss() {
			how += " " + lessonHow(l)
		}
		fmt.Fprintf(&sb, "<tr><td>%s</td><td>%s</td><td>%s</td></tr>",
			when, html.EscapeString(moodle.SubjectOf(l.Group)), html.EscapeString(how))
		switch {
		case l.Missed():
			missed++
		default:
			if l.Late() {
				late++
			}
			if l.LeftEarly() {
				early++
			}
		}
	}
	sb.WriteString("</table>")

	n := len(day.Lessons)
	switch {
	case late+early+missed == 0 && n == 1:
		sb.WriteString("<p>✅ Урок — вчасно й до кінця. Можна похвалити.</p>")
	case late+early+missed == 0:
		fmt.Fprintf(&sb, "<p>✅ Усі %s — вчасно й до кінця. Можна похвалити.</p>", lessonsWord(n))
	default:
		var parts []string
		if missed > 0 {
			parts = append(parts, fmt.Sprintf("пропущено %d", missed))
		}
		if late > 0 {
			parts = append(parts, fmt.Sprintf("запізнень %d", late))
		}
		if early > 0 {
			parts = append(parts, fmt.Sprintf("ранніх виходів %d", early))
		}
		fmt.Fprintf(&sb, "<p>%s: %s. Варто спитати, що сталося.</p>", capitalize(lessonsWord(n)), strings.Join(parts, ", "))
	}

	foot := "Дані — з CRM школи; урок з'являється там за дві-три години після кінця."
	if day.Expected > n {
		foot += fmt.Sprintf(" За розкладом уроків %d — решта ще не записана.", day.Expected)
	}
	fmt.Fprintf(&sb, "<footer>%s</footer>", foot)
	return sb.String()
}

// lessonsWord is "5 уроків" with the noun agreeing with the number.
func lessonsWord(n int) string {
	switch {
	case n%10 == 1 && n%100 != 11:
		return fmt.Sprintf("%d урок", n)
	case n%10 >= 2 && n%10 <= 4 && (n%100 < 12 || n%100 > 14):
		return fmt.Sprintf("%d уроки", n)
	default:
		return fmt.Sprintf("%d уроків", n)
	}
}

func capitalize(s string) string {
	if s == "" {
		return s
	}
	r := []rune(s)
	return strings.ToUpper(string(r[0])) + string(r[1:])
}
