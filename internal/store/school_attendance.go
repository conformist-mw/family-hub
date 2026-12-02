package store

import (
	"cmp"
	"slices"
	"time"

	"familyhub/internal/model"
)

// ApplySchoolAttendance stores the lessons not seen before and returns them,
// oldest first. A lesson is stored once: a later change in the CRM is not news
// the bot announces. An empty table is seeded silently — nothing comes back —
// because what happened before the bot first looked is history.
func (s *Store) ApplySchoolAttendance(lessons []model.SchoolLesson, now time.Time) ([]model.SchoolLesson, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()

	var known int
	if err := tx.QueryRow(`SELECT COUNT(*) FROM school_attendance`).Scan(&known); err != nil {
		return nil, err
	}
	seen := now.Format(model.LocalDatetime)
	var fresh []model.SchoolLesson
	for _, l := range lessons {
		res, err := tx.Exec(`INSERT INTO school_attendance
			(starts_at, grp, visited, on_time, to_end, minutes, seen_at)
			VALUES (?, ?, ?, ?, ?, ?, ?) ON CONFLICT (starts_at, grp) DO NOTHING`,
			l.StartsAt, l.Group, l.Visited, l.OnTime, l.ToEnd, l.Minutes, seen)
		if err != nil {
			return nil, err
		}
		if n, err := res.RowsAffected(); err != nil {
			return nil, err
		} else if n > 0 {
			fresh = append(fresh, l)
		}
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	if known == 0 {
		return nil, nil
	}
	sortLessons(fresh)
	return fresh, nil
}

// SchoolAttendanceBetween returns the stored lessons that started in
// [from, to) (LocalDatetimes), oldest first.
func (s *Store) SchoolAttendanceBetween(from, to string) ([]model.SchoolLesson, error) {
	rows, err := s.db.Query(`SELECT starts_at, grp, visited, on_time, to_end, minutes
		FROM school_attendance WHERE starts_at >= ? AND starts_at < ?
		ORDER BY starts_at, grp`, from, to)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []model.SchoolLesson
	for rows.Next() {
		var l model.SchoolLesson
		if err := rows.Scan(&l.StartsAt, &l.Group, &l.Visited, &l.OnTime, &l.ToEnd, &l.Minutes); err != nil {
			return nil, err
		}
		out = append(out, l)
	}
	return out, rows.Err()
}

func sortLessons(ls []model.SchoolLesson) {
	slices.SortFunc(ls, func(a, b model.SchoolLesson) int {
		return cmp.Or(cmp.Compare(a.StartsAt, b.StartsAt), cmp.Compare(a.Group, b.Group))
	})
}
