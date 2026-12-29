package model

import (
	"strconv"
	"time"
)

const (
	BillingPerLesson = "per_lesson"
	BillingMonthly   = "monthly"

	// AttendancePerSession expects a marked result for every scheduled day —
	// the bot asks in the evening. AttendanceExceptionsOnly treats a scheduled
	// day as simply "по розкладу" and asks nothing; a school with a fixed
	// monthly fee owes the same amount either way, so the daily question buys
	// nothing. It gates reminders only, never money.
	AttendancePerSession     = "per_session"
	AttendanceExceptionsOnly = "exceptions_only"

	StatusDone        = "done"
	StatusRescheduled = "rescheduled"
	StatusCancelled   = "cancelled"
	StatusSkipped     = "skipped"

	// PaymentKindCourse buys lessons or a month — the row the balance is made
	// of. PaymentKindExtra is money the course asked for that buys neither: a
	// kimono, a kit, a trip. It is named by Payment.Label and is deliberately
	// invisible to the balance, the coverage and the forecast.
	PaymentKindCourse = "course"
	PaymentKindExtra  = "extra"

	KindChild = "child"
	KindAdult = "adult"

	AbsenceVacation = "vacation"
	AbsenceSick     = "sick"
	AbsenceOther    = "other"
)

var StatusLabels = map[string]string{
	StatusDone:        "проведено",
	StatusRescheduled: "перенесено",
	StatusCancelled:   "скасовано",
	StatusSkipped:     "пропущено",
}

var AbsenceKindLabels = map[string]string{
	AbsenceVacation: "відпустка",
	AbsenceSick:     "хвороба",
	AbsenceOther:    "інше",
}

var AttendanceModeLabels = map[string]string{
	AttendancePerSession:     "відмічати кожне заняття",
	AttendanceExceptionsOnly: "без щоденних відміток",
}

var WeekdayLabels = [7]string{"Нд", "Пн", "Вт", "Ср", "Чт", "Пт", "Сб"}

// WeekdayFull is for a screen heading, where the two-letter form reads as an
// abbreviation of something rather than as the name of today.
var WeekdayFull = [7]string{
	"Неділя", "Понеділок", "Вівторок", "Середа", "Четвер", "П'ятниця", "Субота",
}

// MonthsGenitive is the "6 серпня" form, for day headers that have room for a
// whole word.
var MonthsGenitive = [13]string{
	"", "січня", "лютого", "березня", "квітня", "травня", "червня",
	"липня", "серпня", "вересня", "жовтня", "листопада", "грудня",
}

// MonthsShort is the compact "6 сер" form, for lists and cards where a whole
// word would push the line onto a second row.
var MonthsShort = [13]string{
	"", "січ", "лют", "бер", "кві", "тра", "чер",
	"лип", "сер", "вер", "жов", "лис", "гру",
}

// MonthsNominative names a month on its own — "за вересень" — rather than a
// day inside it, which is what the genitive form above is for.
var MonthsNominative = [13]string{
	"", "січень", "лютий", "березень", "квітень", "травень", "червень",
	"липень", "серпень", "вересень", "жовтень", "листопад", "грудень",
}

// Plural picks the Ukrainian form: 1 заняття, 2 заняття, 5 занять. The teens
// are the trap — 11 takes the same form as 5, not the same as 1.
func Plural(n int, one, few, many string) string {
	form := many
	switch mod100 := n % 100; {
	case mod100 >= 11 && mod100 <= 14:
	default:
		switch n % 10 {
		case 1:
			form = one
		case 2, 3, 4:
			form = few
		}
	}
	return strconv.Itoa(n) + " " + form
}

type Person struct {
	ID     int64
	Name   string
	Kind   string
	Active bool
	Notes  string
}

type Enrollment struct {
	ID           int64
	PersonID     int64
	Person       string
	Name         string
	Description  string
	BillingType  string
	CurrentPrice float64
	LowThreshold int
	Active       bool
	Notes        string
	SlotCount    int    // weekly reminder slots; only populated by ListEnrollments
	TrainerID    *int64 // nil — no trainer attached
	Trainer      string // joined trainer name, read-only

	// PaymentNoticeMin is how long before money is due to say so, in minutes.
	// What it counts down to depends on the billing type: the next lesson
	// nothing covers (per_lesson) or the last day of the paid period
	// (monthly). 0 means never. The form takes it as a number plus a unit;
	// minutes is just the storage.
	PaymentNoticeMin int

	// AttendanceMode is per_session | exceptions_only.
	AttendanceMode string
	// PaymentInstructions is free text shown in the payment reminder: payee,
	// IBAN, reference. Never rendered into the ICS feed.
	PaymentInstructions string
}

// SkipsDailyMarks reports whether the bot should stay silent about this
// enrollment's scheduled days. The schedule itself stays — the calendar and
// the forecast still need it.
func (e Enrollment) SkipsDailyMarks() bool {
	return e.AttendanceMode == AttendanceExceptionsOnly
}

type Trainer struct {
	ID     int64
	Name   string
	Notes  string
	Active bool
}

// TrainerAbsence is a date range (both ends inclusive) during which the
// trainer's enrollments get no bot reminders and their lessons drop out of
// the ICS feed. Kind is informational: vacation | sick | other.
type TrainerAbsence struct {
	ID        int64
	TrainerID int64
	Trainer   string // joined name, read-only
	DateFrom  string
	DateTo    string
	Kind      string
	Comment   string

	// Courses are the active courses the absence cancels, each as
	// "Person · Class". Only UpcomingAbsences fills it, for the calendar.
	Courses []string
}

// Slot is a course's weekly slot as it stands right now: the identity row plus
// whichever version is in force today, which is what every surface except the
// calendar feed wants. The feed reads SlotVersion directly, because rendering
// last September correctly means using last September's schedule.
type Slot struct {
	ID           int64
	EnrollmentID int64
	Weekday      int
	Time         string
	DurationMin  int
	Active       bool
}

// SlotVersion is when a weekly slot happened, and from when. Slots are
// versioned for the same reason reminder rules are: editing one row in place
// rewrites the past, so "what was the schedule in September" would answer with
// today's timetable.
//
// ValidFromAt is inclusive, and a datetime rather than a date on purpose — a
// change made at 10:00 must not claim this morning's 08:00 lesson.
type SlotVersion struct {
	ID          int64
	SlotID      int64
	ValidFromAt string // LocalDatetime
	Weekday     int
	Time        string
	DurationMin int
}

// Starts parses ValidFromAt in loc.
func (v SlotVersion) Starts(loc *time.Location) (time.Time, error) {
	return time.ParseInLocation(LocalDatetime, v.ValidFromAt, loc)
}

type Visit struct {
	ID           int64
	EnrollmentID int64
	Person       string
	Class        string
	ClassDesc    string
	Date         string
	Status       string
	Comment      string
	Created      string
}

type Payment struct {
	ID           int64
	EnrollmentID int64
	Person       string
	Class        string
	ClassDesc    string
	// Kind is what this row is: PaymentKindCourse or PaymentKindExtra. It is
	// read before Billing, because it decides whether Billing means anything
	// at all — an extra has neither a lesson count nor a coverage range, only
	// a date, an amount and a Label.
	Kind string
	// Billing is the course's billing type, joined in on read. For a course
	// payment it says which half of this row is meaningful — LessonsPaid or
	// the coverage range — and therefore which field an edit form has to
	// offer. For an extra neither half is, and Billing says nothing.
	Billing string
	// Label names what an extra was for ("Кімоно", "Поїздка в Черкаси"). It is
	// what every list shows in the "за що" column, and it is empty on a course
	// payment. Not to be confused with Comment, which is a note beside the
	// payment that no list renders.
	Label       string
	Date        string
	Amount      float64
	LessonsPaid *int64
	CoversFrom  *string
	CoversUntil *string
	Comment     string
}

// IsExtra reports whether this row is money the course asked for that bought
// no lessons and no coverage. Kind is empty on rows read by code paths that
// predate it, and an empty Kind means a course payment.
func (p Payment) IsExtra() bool { return p.Kind == PaymentKindExtra }

// CoversMonth renders the coverage range as the "YYYY-MM" an <input type=month>
// wants, or "" when there is no coverage. The payment form only ever writes
// whole calendar months, so the start of the range identifies the month.
func (p Payment) CoversMonth() string {
	if p.CoversFrom == nil || len(*p.CoversFrom) < 7 {
		return ""
	}
	return (*p.CoversFrom)[:7]
}

// Balance is a per-enrollment rollup shown on the dashboard.
type Balance struct {
	Enrollment
	Paid          int    // sum of lessons_paid (per_lesson)
	Done          int    // count of done visits (all time)
	Remaining     int    // Paid - Done (per_lesson)
	DoneThisMonth int    // done visits since the start of the current month
	CoveredNow    bool   // monthly: is today within a paid period
	CoversUntil   string // monthly: end of the covering block, or of the prepaid one; "" if none
	DaysLeft      int    // monthly: days until CoversUntil; 0 while prepaid
	// PrepaidFrom is set when nothing covers today but a later period is
	// already paid — September settled on 28 August. Empty otherwise.
	PrepaidFrom string
}

// State returns one of: ok, low, empty — drives the dashboard badge.
func (b Balance) State() string {
	switch b.BillingType {
	case BillingMonthly:
		if !b.CoveredNow {
			// Paid ahead of the period it buys — the normal shape for a school
			// fee, and not a reason to ask for money.
			if b.PrepaidFrom != "" {
				return "ok"
			}
			return "empty"
		}
		// The same number the payment reminder fires on, so the badge and the
		// message cannot disagree about when it is time to pay.
		if b.NoticeDue() {
			return "low"
		}
		return "ok"
	default:
		if b.Remaining <= 0 {
			return "empty"
		}
		if b.Remaining <= b.LowThreshold {
			return "low"
		}
		return "ok"
	}
}

// MinutesPerDay converts between the form's units and the stored minutes.
const MinutesPerDay = 24 * 60

// NoticeDue reports whether a monthly pass is close enough to running out to
// say so. Coverage is measured in whole days, so the stored minutes are
// compared at that granularity: any notice under a day lands on the last day.
func (b Balance) NoticeDue() bool {
	return b.PaymentNoticeMin > 0 && b.CoveredNow && b.DaysLeft*MinutesPerDay <= b.PaymentNoticeMin
}

// ParseDate parses a stored "YYYY-MM-DD" into midnight in the local zone.
// Local matters: balance/coverage code compares these against local "today"
// (see store.coverageFromToday) — parsing in UTC made the first day of a paid
// period read as unpaid in any zone east of UTC.
func ParseDate(s string) (time.Time, error) {
	return time.ParseInLocation("2006-01-02", s, time.Local)
}

// DayLabel names a day relative to now: "Сьогодні, 6 серпня", "Завтра, …",
// "Вчора, …", otherwise "Чт, 13 серпня".
func DayLabel(day, now time.Time) string {
	switch day.Format(time.DateOnly) {
	case now.Format(time.DateOnly):
		return "Сьогодні, " + DayAndMonth(day)
	case now.AddDate(0, 0, 1).Format(time.DateOnly):
		return "Завтра, " + DayAndMonth(day)
	case now.AddDate(0, 0, -1).Format(time.DateOnly):
		return "Вчора, " + DayAndMonth(day)
	}
	return WeekdayLabels[int(day.Weekday())] + ", " + DayAndMonth(day)
}

// DayAndMonth is "6 серпня".
func DayAndMonth(t time.Time) string {
	return strconv.Itoa(t.Day()) + " " + MonthsGenitive[int(t.Month())]
}
