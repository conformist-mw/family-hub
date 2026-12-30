package store_test

import (
	"slices"
	"testing"
	"time"
)

func TestSchoolDaysOff(t *testing.T) {
	st := testStore(t)
	d := func(month time.Month, day int) time.Time {
		year := 2026
		if month == time.January {
			year = 2027
		}
		return time.Date(year, month, day, 0, 0, 0, 0, time.UTC)
	}
	// Overlapping breaks merge, across the year's end.
	for _, r := range [][2]time.Time{{d(12, 30), d(1, 1)}, {d(12, 31), d(1, 3)}} {
		if err := st.AddSchoolDaysOff(r[0], r[1]); err != nil {
			t.Fatal(err)
		}
	}
	// Cancelling reaches past the marked days and counts only those.
	if n, err := st.RemoveSchoolDaysOff(d(1, 2), d(1, 9)); err != nil || n != 2 {
		t.Fatalf("removed %d, err %v, want 2", n, err)
	}
	got, err := st.SchoolDaysOff(d(12, 31))
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"2026-12-31", "2027-01-01"}; !slices.Equal(got, want) {
		t.Errorf("days off = %v, want %v", got, want)
	}
}
