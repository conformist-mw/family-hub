package app

import (
	"database/sql"
	"net/http"
	"testing"

	"familyhub/internal/model"
	"familyhub/internal/store"
)

// lessonsFake is the visits and payments half of fakeStore.
type lessonsFake struct {
	enrollments []model.Enrollment
	visits      []model.Visit
	payments    []model.Payment
	lastFilter  store.VisitFilter
}

func (l *lessonsFake) seedLessons() {
	l.enrollments = []model.Enrollment{
		{ID: 1, PersonID: 7, Person: "Демид", Name: "Карате", Active: true},
		{ID: 2, PersonID: 8, Person: "Єгор", Name: "Англійська", Description: "група", Active: true},
		{ID: 3, PersonID: 8, Person: "Єгор", Name: "Шахи", Active: false},
	}
	l.visits = []model.Visit{
		{ID: 1, EnrollmentID: 1, Person: "Демид", Class: "Карате", Date: "2026-12-16", Status: model.StatusDone},
		{ID: 2, EnrollmentID: 2, Person: "Єгор", Class: "Англійська", ClassDesc: "група", Date: "2025-12-01", Status: model.StatusSkipped, Comment: "хворів"},
	}
	n := int64(10)
	until := "2026-12-31"
	l.payments = []model.Payment{
		{ID: 1, Person: "Демид", Class: "Карате", Kind: model.PaymentKindCourse, Date: "2026-12-12", Amount: 5000, LessonsPaid: &n},
		{ID: 2, Person: "Єгор", Class: "Англійська", Kind: model.PaymentKindCourse, Date: "2026-12-01", Amount: 1800.5, CoversUntil: &until},
		{ID: 3, Person: "Демид", Class: "Карате", Kind: model.PaymentKindExtra, Label: "Кімоно", Date: "2026-11-28", Amount: 650},
	}
}

func (l *lessonsFake) ListEnrollments(activeOnly bool) ([]model.Enrollment, error) {
	var out []model.Enrollment
	for _, e := range l.enrollments {
		if e.Active || !activeOnly {
			out = append(out, e)
		}
	}
	return out, nil
}
func (l *lessonsFake) FrequentActiveEnrollments(limit int) ([]model.Enrollment, error) {
	return l.enrollments[:1], nil
}
func (l *lessonsFake) FrequentComments(limit int) ([]string, error) {
	return []string{"хворів"}, nil
}
func (l *lessonsFake) ListVisits(f store.VisitFilter) ([]model.Visit, error) {
	l.lastFilter = f
	var out []model.Visit
	for _, v := range l.visits {
		if f.Status == "" || v.Status == f.Status {
			out = append(out, v)
		}
	}
	return out, nil
}
func (l *lessonsFake) GetVisit(id int64) (model.Visit, error) {
	for _, v := range l.visits {
		if v.ID == id {
			return v, nil
		}
	}
	return model.Visit{}, sql.ErrNoRows
}
func (l *lessonsFake) CreateVisit(eid int64, date, status, comment string) (int64, error) {
	for _, v := range l.visits {
		if v.EnrollmentID == eid && v.Date == date {
			return 0, store.ErrVisitExists
		}
	}
	id := int64(len(l.visits) + 1)
	l.visits = append(l.visits, model.Visit{ID: id, EnrollmentID: eid, Date: date, Status: status, Comment: comment})
	return id, nil
}
func (l *lessonsFake) UpdateVisit(id, eid int64, date, status, comment string) error {
	for i, v := range l.visits {
		if v.ID == id {
			l.visits[i] = model.Visit{ID: id, EnrollmentID: eid, Date: date, Status: status, Comment: comment}
		}
	}
	return nil
}
func (l *lessonsFake) DeleteVisit(id int64) error {
	for i, v := range l.visits {
		if v.ID == id {
			l.visits = append(l.visits[:i], l.visits[i+1:]...)
			return nil
		}
	}
	return sql.ErrNoRows
}
func (l *lessonsFake) ListPayments(f store.PaymentFilter) ([]model.Payment, error) {
	return l.payments, nil
}
func (l *lessonsFake) TotalPaid(personID int64) (float64, error) { return 7450.5, nil }

func lessonsFixture(t *testing.T) (*fakeStore, http.Handler) {
	fs := newFake()
	fs.seedLessons()
	return fs, newHandler(t, fs, "2026-12-17")
}

func TestVisitsList(t *testing.T) {
	fs, h := lessonsFixture(t)
	var d visitsDTO
	if code := call(t, h, "GET", "/app/api/lessons/visits?person=7&status=nonsense&offset=30", "", &d); code != 200 {
		t.Fatalf("status %d", code)
	}
	if fs.lastFilter.PersonID != 7 || fs.lastFilter.Status != "" || fs.lastFilter.Offset != 30 || fs.lastFilter.Limit != lessonsPageSize+1 {
		t.Errorf("filter %+v", fs.lastFilter)
	}
	if len(d.Persons) != 2 || d.Persons[1].Name != "Єгор" {
		t.Errorf("persons %+v", d.Persons)
	}
	if d.Items[0].DayLabel != "Вчора, 16 грудня" || d.Items[0].StatusLabel != "проведено" {
		t.Errorf("row %+v", d.Items[0])
	}
	// Another year says which.
	if d.Items[1].DayLabel != "Пн, 1 грудня 2025" || d.Items[1].Course != "Англійська (група)" {
		t.Errorf("row %+v", d.Items[1])
	}
}

func TestVisitForm(t *testing.T) {
	_, h := lessonsFixture(t)
	var d visitFormDTO
	call(t, h, "GET", "/app/api/lessons/visit-form", "", &d)
	if d.Visit.Date != "2026-12-17" || d.Visit.Status != model.StatusDone || len(d.Enrollments) != 2 {
		t.Errorf("new: %+v", d)
	}
	if len(d.Dates) != 3 || d.Dates[1].Date != "2026-12-16" || len(d.Frequent) != 1 || d.Reasons[0] != "хворів" {
		t.Errorf("quick picks: %+v", d)
	}
	call(t, h, "GET", "/app/api/lessons/visit-form?id=2", "", &d)
	if d.Visit.ID != 2 || len(d.Enrollments) != 3 {
		t.Errorf("edit offers the archive: %+v", d)
	}
	if code := call(t, h, "GET", "/app/api/lessons/visit-form?id=99", "", nil); code != 404 {
		t.Errorf("missing: %d", code)
	}
}

func TestVisitWrites(t *testing.T) {
	fs, h := lessonsFixture(t)
	if code := call(t, h, "POST", "/app/api/lessons/visits", `{"enrollmentId":1,"date":"2026-12-17","status":"done","comment":"  "}`, nil); code != 201 {
		t.Fatalf("create %d", code)
	}
	var e struct {
		Error struct{ Code, Field string }
	}
	if code := call(t, h, "POST", "/app/api/lessons/visits", `{"enrollmentId":1,"date":"2026-12-17","status":"done"}`, &e); code != 409 || e.Error.Code != "duplicate" {
		t.Errorf("duplicate %d %+v", code, e)
	}
	if code := call(t, h, "POST", "/app/api/lessons/visits", `{"enrollmentId":0,"date":"2026-12-17","status":"done"}`, &e); code != 400 || e.Error.Field != "enrollmentId" {
		t.Errorf("no course %d %+v", code, e)
	}
	if code := call(t, h, "POST", "/app/api/lessons/visits", `{"enrollmentId":1,"date":"2026-12-18","status":"maybe"}`, &e); code != 400 || e.Error.Field != "status" {
		t.Errorf("bad status %d %+v", code, e)
	}
	if code := call(t, h, "PUT", "/app/api/lessons/visits/1", `{"enrollmentId":1,"date":"2026-12-15","status":"skipped","comment":"хворів"}`, nil); code != 200 || fs.visits[0].Status != "skipped" {
		t.Errorf("update %d %+v", code, fs.visits[0])
	}
	if code := call(t, h, "DELETE", "/app/api/lessons/visits/1", "", nil); code != 200 || len(fs.visits) != 2 {
		t.Errorf("delete %d", code)
	}
}

func TestPaymentsList(t *testing.T) {
	_, h := lessonsFixture(t)
	var d paymentsDTO
	call(t, h, "GET", "/app/api/lessons/payments", "", &d)
	if d.Total != "7\u202f450,50 ₴" || len(d.Items) != 3 {
		t.Fatalf("list %+v", d)
	}
	want := []string{"10 занять", "до 31.12", "Кімоно"}
	for i, p := range d.Items {
		if p.Detail != want[i] {
			t.Errorf("row %d detail %q, want %q", i, p.Detail, want[i])
		}
	}
	if p := d.Items[0]; p.Lessons != "10" || p.Value != "5000" || p.DateISO != "2026-12-12" || p.Amount != "5\u202f000 ₴" {
		t.Errorf("edit fields %+v", p)
	}
}
