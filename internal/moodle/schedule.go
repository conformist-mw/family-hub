package moodle

import (
	"sort"
	"strings"
	"time"
	"unicode"
)

// scheduleLookback is how far back a weekday's lessons are looked for. The
// timetable repeats week to week, so the last time that weekday had lessons
// is the timetable for it; four weeks reach past a holiday week or two.
const scheduleLookback = 28

// ScheduledLesson is one lesson the timetable holds on a coming day.
type ScheduledLesson struct {
	Start   time.Time
	Subject string // the course's name as model.CourseName gives it
}

// nextSchoolDay is the first day after now's that the timetable has lessons
// on, with those lessons, read off the lessons that took place: a day's
// timetable is what the same weekday held the last time it held anything.
// Only days before today count, since today's lessons reach the portal hours
// after they end and a half-recorded day would pass for a short one. ok is
// false when no weekday has recent lessons.
//
// The school publishes no holidays, so the only ones known are those the
// family entered: off holds them (YYYY-MM-DD) and they are stepped over. Any
// other holiday is predicted as an ordinary day.
func nextSchoolDay(lessons []PortalLesson, off map[string]bool, now time.Time) (day time.Time, sched []ScheduledLesson, ok bool) {
	loc := now.Location()
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, loc)
	byDate := map[time.Time][]PortalLesson{}
	for _, l := range lessons {
		s := l.Start.In(loc)
		d := time.Date(s.Year(), s.Month(), s.Day(), 0, 0, 0, 0, loc)
		if d.Before(today) && !d.Before(today.AddDate(0, 0, -scheduleLookback)) {
			byDate[d] = append(byDate[d], l)
		}
	}
	// A week of days that are not off, however long the breaks between them.
	for ahead, tried := 1, 0; tried < 7; ahead++ {
		target := today.AddDate(0, 0, ahead)
		if off[target.Format(time.DateOnly)] {
			continue
		}
		tried++
		for back := (7 - ahead%7) % 7; back < scheduleLookback; back += 7 {
			// back+ahead is a multiple of 7: the same weekday, back days ago.
			past, held := byDate[today.AddDate(0, 0, -back)]
			if back == 0 || !held {
				continue
			}
			return target, onDay(past, target), true
		}
	}
	return time.Time{}, nil, false
}

// timetableOf is day's timetable read off the lessons before it: what the
// same weekday held the last time it held anything, within the lookback.
func timetableOf(lessons []PortalLesson, day time.Time) []ScheduledLesson {
	loc := day.Location()
	day = time.Date(day.Year(), day.Month(), day.Day(), 0, 0, 0, 0, loc)
	var latest time.Time
	var held []PortalLesson
	for _, l := range lessons {
		s := l.Start.In(loc)
		d := time.Date(s.Year(), s.Month(), s.Day(), 0, 0, 0, 0, loc)
		if d.Weekday() != day.Weekday() || !d.Before(day) || d.Before(day.AddDate(0, 0, -scheduleLookback)) {
			continue
		}
		switch {
		case d.After(latest):
			latest, held = d, []PortalLesson{l}
		case d.Equal(latest):
			held = append(held, l)
		}
	}
	return onDay(held, day)
}

// onDay moves a past day's lessons to day, keeping their clock times, in
// order of time.
func onDay(past []PortalLesson, day time.Time) []ScheduledLesson {
	out := make([]ScheduledLesson, 0, len(past))
	for _, l := range past {
		s := l.Start.In(day.Location())
		out = append(out, ScheduledLesson{
			Start:   time.Date(day.Year(), day.Month(), day.Day(), s.Hour(), s.Minute(), 0, 0, day.Location()),
			Subject: SubjectOf(l.Group),
		})
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Start.Before(out[j].Start) })
	return out
}

// SubjectOf drops the class group from a CRM group name ("Алгебра 9-А" →
// "Алгебра"), which leaves the name Moodle's course has once
// model.CourseName drops its class number. Only a last word with a digit in it
// is a group; a name without one is kept whole.
func SubjectOf(group string) string {
	group = strings.TrimSpace(group)
	i := strings.LastIndexFunc(group, unicode.IsSpace)
	if i < 0 || !strings.ContainsFunc(group[i:], unicode.IsDigit) {
		return group
	}
	return strings.TrimSpace(group[:i])
}

// lessonsPerWeek is how many lessons a week subject has: the commonest count
// over the four weeks before now's, the larger on a tie. A week without any
// of its lessons (a holiday) is left out rather than counted as none, and the
// current week is still being held and recorded. 0 when there is no such
// week.
func lessonsPerWeek(lessons []PortalLesson, subject string, now time.Time) int {
	loc := now.Location()
	thisWeek := mondayOf(time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, loc))
	from := thisWeek.AddDate(0, 0, -scheduleLookback)
	perWeek := map[time.Time]int{}
	for _, l := range lessons {
		s := l.Start.In(loc)
		day := time.Date(s.Year(), s.Month(), s.Day(), 0, 0, 0, 0, loc)
		if day.Before(from) || !day.Before(thisWeek) || SubjectOf(l.Group) != subject {
			continue
		}
		perWeek[mondayOf(day)]++
	}
	seen := map[int]int{}
	best, bestSeen := 0, 0
	for _, n := range perWeek {
		seen[n]++
		if seen[n] > bestSeen || (seen[n] == bestSeen && n > best) {
			best, bestSeen = n, seen[n]
		}
	}
	return best
}
