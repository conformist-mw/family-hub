package moodle

import (
	"context"
	"errors"
	"time"

	"familyhub/internal/model"
)

// Attendance: the school's CRM records for every lesson whether the pupil came,
// came on time and stayed to the end, and the report portal shows it two to
// three hours after the lesson. The bot says so the first time a day goes
// wrong — so that it is talked about while it is fresh — and sums the day up
// in the evening.

// SetAttendanceNotify sets the callback that receives the day's first lesson
// that went wrong. Like SetNotify it must be called before Run.
func (s *Service) SetAttendanceNotify(fn func(model.SchoolLesson)) {
	s.attendanceNotify = fn
}

// CheckAttendance reads the lessons from the portal, stores the new ones and,
// when one of today's new lessons went wrong and no earlier lesson of today
// did, hands the first of them to the attendance callback: one message a day
// at most, the rest is the evening's summary. A lesson of an earlier day that
// arrives late is stored, not announced.
func (s *Service) CheckAttendance(ctx context.Context) error {
	_, err := s.checkAttendance(ctx)
	return err
}

func (s *Service) checkAttendance(ctx context.Context) ([]PortalLesson, error) {
	if s.portal == nil {
		return nil, errors.New("moodle: no report portal configured")
	}
	s.attendance.Lock()
	defer s.attendance.Unlock()

	now := s.now()
	lessons, err := s.portal.Lessons(ctx, s.cfg.Username, s.cfg.Password, s.loc)
	if err != nil {
		return nil, err
	}
	records := make([]model.SchoolLesson, len(lessons))
	for i, l := range lessons {
		records[i] = model.SchoolLesson{
			StartsAt: l.Start.In(s.loc).Format(model.LocalDatetime),
			Group:    l.Group,
			Visited:  l.Visited,
			OnTime:   l.OnTime,
			ToEnd:    l.ToEnd,
			Minutes:  l.Minutes,
		}
	}
	fresh, err := s.store.ApplySchoolAttendance(records, now)
	if err != nil {
		return nil, err
	}
	if len(fresh) == 0 || s.attendanceNotify == nil {
		return lessons, nil
	}
	from, to := dayBounds(now)
	today, err := s.store.SchoolAttendanceBetween(from, to)
	if err != nil {
		return nil, err
	}
	if l, ok := firstAmissToday(today, fresh, from, to); ok {
		s.attendanceNotify(l)
	}
	return lessons, nil
}

// firstAmissToday is the lesson to announce: the earliest of today's fresh
// lessons that went wrong, unless one of today's lessons seen before already
// had.
func firstAmissToday(today, fresh []model.SchoolLesson, from, to string) (model.SchoolLesson, bool) {
	isFresh := map[[2]string]bool{}
	for _, l := range fresh {
		isFresh[[2]string{l.StartsAt, l.Group}] = true
	}
	for _, l := range today {
		if l.Amiss() && !isFresh[[2]string{l.StartsAt, l.Group}] {
			return model.SchoolLesson{}, false
		}
	}
	for _, l := range fresh { // oldest first
		if l.StartsAt >= from && l.StartsAt < to && l.Amiss() {
			return l, true
		}
	}
	return model.SchoolLesson{}, false
}

// dayBounds is the LocalDatetime range [from, to) of t's day.
func dayBounds(t time.Time) (from, to string) {
	day := time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, t.Location())
	return day.Format(model.LocalDatetime), day.AddDate(0, 0, 1).Format(model.LocalDatetime)
}

// DayLessons is a day's attendance for the evening summary: the lessons
// recorded so far, and how many the timetable holds that day (0 when it is
// not known), so a lesson not yet in the CRM is not mistaken for none.
type DayLessons struct {
	Day      time.Time
	Lessons  []model.SchoolLesson
	Expected int
}

// TodayAttendance reads the portal once more (announcing as CheckAttendance
// would) and returns today's lessons.
func (s *Service) TodayAttendance(ctx context.Context) (DayLessons, error) {
	lessons, err := s.checkAttendance(ctx)
	if err != nil {
		return DayLessons{}, err
	}
	now := s.now()
	from, to := dayBounds(now)
	today, err := s.store.SchoolAttendanceBetween(from, to)
	if err != nil {
		return DayLessons{}, err
	}
	day := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, s.loc)
	return DayLessons{Day: day, Lessons: today, Expected: len(timetableOf(lessons, day))}, nil
}
