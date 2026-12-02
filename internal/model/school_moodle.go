package model

import (
	"regexp"
	"strconv"
	"strings"
)

// SchoolCourse is one subject from the child's Moodle enrolment list, with the
// course average the gradebook shows for it. Grades is filled by reads that
// return a course together with its grades (store.SchoolSummary) and ignored
// on write.
type SchoolCourse struct {
	ID       int64 // Moodle course id
	Name     string
	Position int
	// Average is nil while the course has no average yet (Moodle shows "-").
	Average     *float64
	AverageText string // Moodle's rendering ("5,5"), "" when there is none
	SyncedAt    string // LocalDatetime
	Grades      []SchoolGrade
}

// SchoolGrade is one graded item of a course. ItemID is Moodle's grade item
// id; it is what tells a new grade from one already seen.
//
// CourseName and CourseAverage are not stored on the grade: reads join them
// from the course so a notification or a weekly list can name the subject
// without a second lookup.
type SchoolGrade struct {
	ItemID       int64
	CourseID     int64
	ItemModule   string // quiz, lesson, assign... ("" if Moodle gave none)
	ItemInstance int64
	Name         string
	GradeRaw     float64
	GradeText    string // Moodle's rendering ("7,8")
	// GradedAt is a LocalDatetime. Left empty on write for a grade Moodle
	// gave no date for; store.ApplySchoolSync then dates it.
	GradedAt string

	CourseName    string
	CourseAverage string
	// Only on the grades a sync reports as new: the course average as a
	// number (for its level) and as Moodle wrote it before that sync.
	CourseAverageNum  *float64
	CoursePrevAverage string
	// Also only on new grades: the value before this sync (nil for a grade
	// seen for the first time), and for a teacher's grade the number of
	// lessons in its week (0 when it could not be read).
	PrevGradeRaw *float64
	WeekLessons  int
}

// WeekGradeMax is the most a week's teacher's grade can reach. Each lesson of
// the week is worth an equal share of it, so a lesson's grade is out of
// WeekGradeMax / lessons that week.
const WeekGradeMax = 12.0

var teacherGrade = regexp.MustCompile(`^Оцінка вчителя\s+(\d+)$`)

// TeacherGradeWeek reports whether a grade item is the teacher's grade of a
// school week ("Оцінка вчителя 13") and which week. That item is not one
// grade but the week's running total: the teacher adds each lesson's points
// to it, sometimes days late, and it is final only once the week's lessons
// are all graded.
func TeacherGradeWeek(name string) (int, bool) {
	m := teacherGrade.FindStringSubmatch(strings.TrimSpace(name))
	if m == nil {
		return 0, false
	}
	n, err := strconv.Atoi(m[1])
	return n, err == nil
}

var trailingGradeNumber = regexp.MustCompile(`\s+\d+$`)

// CourseName drops the class number Moodle appends to every subject
// ("Алгебра 9" → "Алгебра"): it is the same on every course and only takes
// room in a chat message. A name that is nothing but a number is kept as is.
func CourseName(full string) string {
	full = strings.TrimSpace(full)
	if short := trailingGradeNumber.ReplaceAllString(full, ""); short != "" {
		return short
	}
	return full
}

// maxItemName bounds a grade item's name in a chat line; longer ones are
// quiz titles that are whole sentences.
const maxItemName = 40

var itemAbbreviations = []struct{ long, short string }{
	{"Оцінка вчителя", "ОВ"},
	{"Контрольна робота", "КР"},
}

// ShortItemName abbreviates the two grade items that make up most of the
// gradebook ("Оцінка вчителя 12" → "ОВ 12", "Контрольна робота 3" → "КР 3")
// and cuts any other name to maxItemName characters.
func ShortItemName(name string) string {
	name = strings.TrimSpace(name)
	for _, a := range itemAbbreviations {
		if rest, ok := strings.CutPrefix(name, a.long); ok {
			name = a.short + rest
			break
		}
	}
	if r := []rune(name); len(r) > maxItemName {
		return strings.TrimSpace(string(r[:maxItemName-1])) + "…"
	}
	return name
}

// FormatGrade renders a grade or an average the way the school writes it: one
// decimal with a comma, and without a ",0" on a whole number (10, 7,8).
func FormatGrade(v float64) string {
	s := strconv.FormatFloat(v, 'f', 1, 64)
	s = strings.TrimSuffix(s, ".0")
	return strings.Replace(s, ".", ",", 1)
}

// SchoolLesson is one lesson as the school's CRM recorded it: when it
// started (a LocalDatetime), the class group, and the pupil's attendance.
type SchoolLesson struct {
	StartsAt string
	Group    string
	Visited  bool
	OnTime   bool
	ToEnd    bool
	Minutes  float64
}

// Missed reports a lesson the pupil was not at; Late and LeftEarly the two
// ways one he was at can go wrong.
func (l SchoolLesson) Missed() bool    { return !l.Visited }
func (l SchoolLesson) Late() bool      { return l.Visited && !l.OnTime }
func (l SchoolLesson) LeftEarly() bool { return l.Visited && !l.ToEnd }

// Amiss reports a lesson that went wrong in any of those ways.
func (l SchoolLesson) Amiss() bool { return l.Missed() || l.Late() || l.LeftEarly() }
