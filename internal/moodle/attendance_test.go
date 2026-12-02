package moodle

import (
	"context"
	"slices"
	"strconv"
	"testing"
	"time"

	"familyhub/internal/model"
)

// attendanceFixture is a synced service on Wed 25 Nov 10:00 with a portal
// whose lessons the test swaps, and the lessons announced.
type attendanceFixture struct {
	*syncFixture
	portal *fakePortal
	told   []model.SchoolLesson
}

func newAttendanceFixture(t *testing.T, lessons string) *attendanceFixture {
	t.Helper()
	f := &attendanceFixture{syncFixture: newSyncFixture(t, day), portal: newFakePortal(t, lessons)}
	f.svc.portal = newPortal(f.portal.url, portalPage)
	f.svc.SetAttendanceNotify(func(l model.SchoolLesson) { f.told = append(f.told, l) })
	return f
}

func (f *attendanceFixture) check(t *testing.T, lessons string) {
	t.Helper()
	f.portal.mu.Lock()
	f.portal.lessons = lessons
	f.portal.mu.Unlock()
	if err := f.svc.CheckAttendance(context.Background()); err != nil {
		t.Fatalf("check attendance: %v", err)
	}
}

func lessonRow(start, group string, visited, onTime, toEnd bool, minutes float64) string {
	return `{"start":"` + start + `","group":"` + group + `","visited":` + boolJSON(visited) +
		`,"on_time":` + boolJSON(onTime) + `,"to_end":` + boolJSON(toEnd) + `,"minutes":` +
		strconv.FormatFloat(minutes, 'f', -1, 64) + `}`
}

func boolJSON(b bool) string {
	if b {
		return "true"
	}
	return "false"
}

func rowsJSON(rows ...string) string {
	out := `{"rows":[`
	for i, r := range rows {
		if i > 0 {
			out += ","
		}
		out += r
	}
	return out + "]}"
}

var (
	yesterdayOK   = lessonRow("2026-11-24 09:00", "Алгебра 9-А", true, true, true, 45)
	todayOK       = lessonRow("2026-11-25 09:00", "Фізика 9-А", true, true, true, 45)
	todayLeft     = lessonRow("2026-11-25 11:00", "Хімія 9-А", true, true, false, 40)
	todayLate     = lessonRow("2026-11-25 12:00", "Алгебра 9-А", true, false, true, 43)
	yesterdayLate = lessonRow("2026-11-24 13:00", "Геометрія 9-А", true, false, true, 42)
)

// The day's first lesson that went wrong is announced once; the rest of the
// day waits for the evening, and a late record of yesterday is not news.
func TestCheckAttendanceAnnouncesTheDaysFirstAmiss(t *testing.T) {
	f := newAttendanceFixture(t, rowsJSON(yesterdayOK))
	f.check(t, rowsJSON(yesterdayOK)) // seeds silently

	f.check(t, rowsJSON(todayOK, yesterdayOK))
	if len(f.told) != 0 {
		t.Fatalf("a good lesson was announced: %+v", f.told)
	}
	// Two that went wrong in one batch, and yesterday's late one: only the
	// earlier of today's.
	f.check(t, rowsJSON(todayLate, todayLeft, todayOK, yesterdayLate, yesterdayOK))
	if len(f.told) != 1 || f.told[0].Group != "Хімія 9-А" || f.told[0].StartsAt != "2026-11-25T11:00" {
		t.Fatalf("told %+v, want only chemistry at 11:00", f.told)
	}
	// A later one the same day is the evening's.
	later := lessonRow("2026-11-25 14:00", "Геометрія 9-А", false, false, false, 0)
	f.check(t, rowsJSON(later, todayLate, todayLeft, todayOK, yesterdayLate, yesterdayOK))
	if len(f.told) != 1 {
		t.Fatalf("told %d times, want once a day", len(f.told))
	}
}

func TestCheckAttendanceSeedsSilently(t *testing.T) {
	f := newAttendanceFixture(t, "")
	f.check(t, rowsJSON(todayLate, todayOK))
	if len(f.told) != 0 {
		t.Fatalf("the first sight announced %+v", f.told)
	}
}

func TestTodayAttendance(t *testing.T) {
	// Last Wednesday held three lessons; today two are recorded so far.
	lastWed := []string{
		lessonRow("2026-11-18 09:00", "Фізика 9-А", true, true, true, 45),
		lessonRow("2026-11-18 11:00", "Хімія 9-А", true, true, true, 45),
		lessonRow("2026-11-18 12:00", "Алгебра 9-А", true, true, true, 45),
	}
	f := newAttendanceFixture(t, "")
	f.check(t, rowsJSON(lastWed...))
	f.portal.lessons = rowsJSON(append([]string{todayLeft, todayOK}, lastWed...)...)

	got, err := f.svc.TodayAttendance(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if got.Day.Format("02.01") != "25.11" || got.Expected != 3 {
		t.Errorf("day %s expected %d, want 25.11 and 3", got.Day.Format("02.01"), got.Expected)
	}
	var groups []string
	for _, l := range got.Lessons {
		groups = append(groups, l.Group)
	}
	if want := []string{"Фізика 9-А", "Хімія 9-А"}; !slices.Equal(groups, want) {
		t.Errorf("lessons = %v, want %v", groups, want)
	}
	if len(f.told) != 1 || f.told[0].Group != "Хімія 9-А" {
		t.Errorf("told %+v, want chemistry announced on the way", f.told)
	}
}

func TestTimetableOf(t *testing.T) {
	lessons := lessonsAt("2026-11-18 12:00 | Алгебра", "2026-11-18 09:00 | Фізика",
		"2026-11-11 10:00 | Біологія", "2026-11-25 09:00 | Хімія")
	wed := time.Date(2026, 11, 25, 0, 0, 0, 0, syncLoc)
	if got, want := scheduleText(timetableOf(lessons, wed)), []string{"25.11 09:00 Фізика", "25.11 12:00 Алгебра"}; !slices.Equal(got, want) {
		t.Errorf("timetable = %v, want %v", got, want)
	}
	if got := timetableOf(lessons, wed.AddDate(0, 0, 1)); len(got) != 0 {
		t.Errorf("Thursday = %v, want none", scheduleText(got))
	}
}
