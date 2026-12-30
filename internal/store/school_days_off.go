package store

import "time"

// AddSchoolDaysOff marks every day from from to to, both inclusive, as one
// without lessons. Days already marked stay marked.
func (s *Store) AddSchoolDaysOff(from, to time.Time) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for d := from; !d.After(to); d = d.AddDate(0, 0, 1) {
		if _, err := tx.Exec(`INSERT INTO school_days_off (day) VALUES (?) ON CONFLICT (day) DO NOTHING`,
			d.Format(time.DateOnly)); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// RemoveSchoolDaysOff makes the days from from to to, both inclusive, ordinary
// again and says how many of them were marked.
func (s *Store) RemoveSchoolDaysOff(from, to time.Time) (int, error) {
	res, err := s.db.Exec(`DELETE FROM school_days_off WHERE day BETWEEN ? AND ?`,
		from.Format(time.DateOnly), to.Format(time.DateOnly))
	if err != nil {
		return 0, err
	}
	n, err := res.RowsAffected()
	return int(n), err
}

// SchoolDaysOff returns the marked days (YYYY-MM-DD) from from on, in order.
func (s *Store) SchoolDaysOff(from time.Time) ([]string, error) {
	rows, err := s.db.Query(`SELECT day FROM school_days_off WHERE day >= ? ORDER BY day`,
		from.Format(time.DateOnly))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var days []string
	for rows.Next() {
		var d string
		if err := rows.Scan(&d); err != nil {
			return nil, err
		}
		days = append(days, d)
	}
	return days, rows.Err()
}
