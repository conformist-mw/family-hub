package store_test

import (
	"slices"
	"testing"

	"familyhub/internal/model"
)

func lesson(at, group string, onTime bool) model.SchoolLesson {
	return model.SchoolLesson{StartsAt: at, Group: group, Visited: true, OnTime: onTime, ToEnd: true, Minutes: 45}
}

func startsOf(ls []model.SchoolLesson) []string {
	var out []string
	for _, l := range ls {
		out = append(out, l.StartsAt+" "+l.Group)
	}
	return out
}

func TestApplySchoolAttendance(t *testing.T) {
	st := testStore(t)
	first := []model.SchoolLesson{
		lesson("2026-11-24T10:00", "Фізика 9-А", true),
		lesson("2026-11-24T09:00", "Алгебра 9-А", false),
	}
	// The first sight is history: stored, not news.
	fresh, err := st.ApplySchoolAttendance(first, syncNow)
	if err != nil || len(fresh) != 0 {
		t.Fatalf("seed: fresh %v, err %v", startsOf(fresh), err)
	}

	// The same lessons again, one of them changed in the CRM, and two new
	// ones: only the new come back, oldest first.
	changed := lesson("2026-11-24T10:00", "Фізика 9-А", false)
	next := []model.SchoolLesson{
		lesson("2026-11-25T11:00", "Хімія 9-А", true),
		changed, first[1],
		lesson("2026-11-25T09:00", "Алгебра 9-А", false),
	}
	fresh, err = st.ApplySchoolAttendance(next, syncNow)
	if err != nil {
		t.Fatal(err)
	}
	if got, want := startsOf(fresh), []string{"2026-11-25T09:00 Алгебра 9-А", "2026-11-25T11:00 Хімія 9-А"}; !slices.Equal(got, want) {
		t.Fatalf("fresh = %v, want %v", got, want)
	}

	day, err := st.SchoolAttendanceBetween("2026-11-24T00:00", "2026-11-25T00:00")
	if err != nil {
		t.Fatal(err)
	}
	if len(day) != 2 || day[0].Group != "Алгебра 9-А" || day[0].OnTime || !day[1].OnTime {
		t.Fatalf("24.11 = %+v, want algebra late and physics as first seen", day)
	}
}
