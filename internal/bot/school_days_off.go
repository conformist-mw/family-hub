package bot

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"

	tele "gopkg.in/telebot.v4"
)

// /noschool: the days without lessons. The timetable is last week's and the
// school publishes no calendar, so a holiday is known only once somebody says
// so; the evening plan and /tomorrow then step over it.

const noSchoolUsage = "Додати: /noschool 31.12-10.01, /noschool 08.03 або /noschool завтра\n" +
	"Скасувати: /noschool скасувати 31.12-10.01"

// noSchoolMaxDays is the longest stretch taken in one go. The summer fits;
// dates typed the wrong way round come out as most of a year and do not.
const noSchoolMaxDays = 100

func (b *Bot) cmdNoSchool(c tele.Context) error {
	return c.Send(b.noSchool(commandPayload(c.Text())))
}

// noSchool carries out the command's argument and returns the reply.
func (b *Bot) noSchool(arg string) string {
	now := b.now()
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location())
	arg = strings.ToLower(strings.TrimSpace(arg))

	head := ""
	if arg != "" {
		cancel := false
		if first, rest, _ := strings.Cut(arg, " "); first == "скасувати" || first == "відмінити" || first == "отменить" {
			cancel, arg = true, rest
		}
		from, to, ok := parseDaysOff(arg, today)
		if !ok {
			return "Не зрозумів дати.\n\n" + noSchoolUsage
		}
		period := formatPeriod(from, to)
		if cancel {
			n, err := b.store.RemoveSchoolDaysOff(from, to)
			if err != nil {
				b.logger.Error("bot: /noschool cancel", "err", err)
				return "Не вдалося скасувати."
			}
			head = "📚 " + period + " — знову звичайні дні.\n\n"
			if n == 0 {
				head = period + " — тут вихідних і не було.\n\n"
			}
		} else {
			if err := b.store.AddSchoolDaysOff(from, to); err != nil {
				b.logger.Error("bot: /noschool", "err", err)
				return "Не вдалося зберегти."
			}
			head = "🏖 " + period + " — без уроків, план на ці дні не надсилатиму.\n\n"
		}
	}

	days, err := b.store.SchoolDaysOff(today)
	if err != nil {
		b.logger.Error("bot: /noschool list", "err", err)
		return head + "Не вдалося прочитати список вихідних."
	}
	list := "Шкільних вихідних попереду не записано."
	if periods := daysOffPeriods(days, today.Location()); len(periods) > 0 {
		list = "Шкільні вихідні: " + strings.Join(periods, ", ")
	}
	return head + list + "\n\n" + noSchoolUsage
}

var (
	daysOffRange = regexp.MustCompile(`\s*[-–—]\s*`)
	daysOffDate  = regexp.MustCompile(`^(\d{1,2})[./](\d{1,2})(?:[./](\d{4}))?$`)
)

// parseDaysOff reads one day ("08.03", "завтра") or a range of them
// ("31.12-10.01"). A date without a year is the coming one: the end is the
// first such date from today on, and the start the last one before the end, so
// a break that has already begun is still this one.
func parseDaysOff(arg string, today time.Time) (from, to time.Time, ok bool) {
	parts := daysOffRange.Split(strings.TrimSpace(arg), -1)
	if len(parts) > 2 || parts[0] == "" {
		return from, to, false
	}
	last := parts[len(parts)-1]
	if m := daysOffDate.FindStringSubmatch(parts[0]); len(parts) == 2 && m != nil && m[3] != "" {
		// The start names its year, so the end follows it.
		if from, ok = dayOffDate(parts[0], today, 1); !ok {
			return from, to, false
		}
		to, ok = dayOffDate(last, from, 1)
	} else {
		if to, ok = dayOffDate(last, today, 1); !ok {
			return from, to, false
		}
		from, ok = to, true
		if len(parts) == 2 {
			from, ok = dayOffDate(parts[0], to, -1)
		}
	}
	if !ok || to.Before(from) || !to.Before(from.AddDate(0, 0, noSchoolMaxDays)) {
		return from, to, false
	}
	return from, to, true
}

// dayOffDate reads one date. Without a year it is the nearest one to near,
// near included, going forward (step 1) or back (step -1).
func dayOffDate(s string, near time.Time, step int) (time.Time, bool) {
	m := daysOffDate.FindStringSubmatch(s)
	if m == nil {
		if s == "" {
			return time.Time{}, false
		}
		return planDayFrom(s, near)
	}
	day, _ := strconv.Atoi(m[1])
	month, _ := strconv.Atoi(m[2])
	on := func(year int) (time.Time, bool) {
		d := time.Date(year, time.Month(month), day, 0, 0, 0, 0, near.Location())
		return d, d.Day() == day && int(d.Month()) == month
	}
	if m[3] != "" {
		year, _ := strconv.Atoi(m[3])
		return on(year)
	}
	d, ok := on(near.Year())
	if (step > 0 && d.Before(near)) || (step < 0 && d.After(near)) {
		d, ok = on(near.Year() + step)
	}
	return d, ok
}

func formatPeriod(from, to time.Time) string {
	if from.Equal(to) {
		return from.Format("02.01")
	}
	return fmt.Sprintf("%s–%s", from.Format("02.01"), to.Format("02.01"))
}

// daysOffPeriods folds days in order (YYYY-MM-DD) into runs without a gap.
func daysOffPeriods(days []string, loc *time.Location) []string {
	var out []string
	var from, to time.Time
	for _, s := range days {
		d, ok := localDay(s, loc)
		if !ok {
			continue
		}
		if !from.IsZero() && d.Equal(to.AddDate(0, 0, 1)) {
			to = d
			continue
		}
		if !from.IsZero() {
			out = append(out, formatPeriod(from, to))
		}
		from, to = d, d
	}
	if !from.IsZero() {
		out = append(out, formatPeriod(from, to))
	}
	return out
}
