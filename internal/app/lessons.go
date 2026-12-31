package app

import (
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"familyhub/internal/model"
	"familyhub/internal/store"
)

// Заняття on the phone: the journal of visits, with its form, and the list of
// payments. The payment form itself is the Mini App's, under /app/api/courses
// and /app/api/payments, and is not repeated here.
//
// The lists page by "show more" rather than by numbered pages: on a phone the
// next rows belong under the last ones, not on a page of their own.

const lessonsPageSize = 30

func (h *handler) mountLessons(mux *http.ServeMux) {
	mux.HandleFunc("GET /app/api/lessons/visits", h.handleVisits)
	mux.HandleFunc("GET /app/api/lessons/visit-form", h.handleVisitForm)
	mux.HandleFunc("POST /app/api/lessons/visits", h.handleVisitCreate)
	mux.HandleFunc("PUT /app/api/lessons/visits/{id}", h.handleVisitUpdate)
	mux.HandleFunc("DELETE /app/api/lessons/visits/{id}", h.handleVisitDelete)
	mux.HandleFunc("GET /app/api/lessons/payments", h.handlePayments)
}

type personDTO struct {
	ID   int64  `json:"id"`
	Name string `json:"name"`
}

type statusDTO struct {
	Code  string `json:"code"`
	Label string `json:"label"`
}

// The order a status is offered in: the usual answer first.
var visitStatuses = []string{model.StatusDone, model.StatusSkipped, model.StatusCancelled, model.StatusRescheduled}

func statusList() []statusDTO {
	out := make([]statusDTO, 0, len(visitStatuses))
	for _, s := range visitStatuses {
		out = append(out, statusDTO{Code: s, Label: model.StatusLabels[s]})
	}
	return out
}

func validStatus(s string) bool {
	for _, x := range visitStatuses {
		if x == s {
			return true
		}
	}
	return false
}

// classLabel is the course as the web names it: "Англійська (група)".
func classLabel(name, desc string) string {
	if desc == "" {
		return name
	}
	return name + " (" + desc + ")"
}

// people are the family members who have courses, for the filter chips: the
// person table also holds people nobody files visits for.
func (h *handler) people() ([]personDTO, error) {
	es, err := h.store.ListEnrollments(false)
	if err != nil {
		return nil, err
	}
	seen := map[int64]bool{}
	out := []personDTO{}
	for _, e := range es {
		if !seen[e.PersonID] {
			seen[e.PersonID] = true
			out = append(out, personDTO{ID: e.PersonID, Name: e.Person})
		}
	}
	return out, nil
}

func offsetOf(r *http.Request) int {
	n, _ := strconv.Atoi(r.URL.Query().Get("offset"))
	if n < 0 {
		return 0
	}
	return n
}

// dayLabel is "Сьогодні, 6 серпня", "Вчора, …" or "Чт, 13 серпня".
func (h *handler) dayLabel(date string) string {
	t, err := time.ParseInLocation("2006-01-02", date, h.loc)
	if err != nil {
		return date
	}
	label := model.DayLabel(t, h.now().In(h.loc))
	if t.Year() != h.now().In(h.loc).Year() {
		label += " " + strconv.Itoa(t.Year())
	}
	return label
}

// ── visits ───────────────────────────────────────────────────────────────────

type visitDTO struct {
	ID           int64  `json:"id"`
	EnrollmentID int64  `json:"enrollmentId"`
	Date         string `json:"date"`
	DayLabel     string `json:"dayLabel"`
	Person       string `json:"person"`
	Course       string `json:"course"`
	Status       string `json:"status"`
	StatusLabel  string `json:"statusLabel"`
	Comment      string `json:"comment"`
}

func (h *handler) visitRow(v model.Visit) visitDTO {
	return visitDTO{
		ID: v.ID, EnrollmentID: v.EnrollmentID, Date: v.Date, DayLabel: h.dayLabel(v.Date),
		Person: v.Person, Course: classLabel(v.Class, v.ClassDesc),
		Status: v.Status, StatusLabel: model.StatusLabels[v.Status], Comment: v.Comment,
	}
}

type visitsDTO struct {
	Persons  []personDTO `json:"persons"`
	Statuses []statusDTO `json:"statuses"`
	Items    []visitDTO  `json:"items"`
	More     bool        `json:"more"`
}

func (h *handler) handleVisits(w http.ResponseWriter, r *http.Request) {
	person, _ := strconv.ParseInt(r.URL.Query().Get("person"), 10, 64)
	status := r.URL.Query().Get("status")
	if !validStatus(status) {
		status = ""
	}
	visits, err := h.store.ListVisits(store.VisitFilter{
		PersonID: person, Status: status,
		Limit: lessonsPageSize + 1, Offset: offsetOf(r),
	})
	if err != nil {
		h.internal(w, "visits", err)
		return
	}
	d := visitsDTO{Statuses: statusList(), Items: []visitDTO{}}
	if len(visits) > lessonsPageSize {
		d.More, visits = true, visits[:lessonsPageSize]
	}
	for _, v := range visits {
		d.Items = append(d.Items, h.visitRow(v))
	}
	if d.Persons, err = h.people(); err != nil {
		h.internal(w, "persons", err)
		return
	}
	h.writeJSON(w, http.StatusOK, d)
}

type enrollmentDTO struct {
	ID     int64  `json:"id"`
	Label  string `json:"label"` // "Демид · Карате"
	Active bool   `json:"active"`
}

type quickDateDTO struct {
	Date  string `json:"date"`
	Label string `json:"label"`
}

type visitFormDTO struct {
	Visit       visitDTO        `json:"visit"` // id 0: a new one, prefilled
	Enrollments []enrollmentDTO `json:"enrollments"`
	Frequent    []int64         `json:"frequent"` // the courses visits are filed for most
	Reasons     []string        `json:"reasons"`  // the comments written most
	Statuses    []statusDTO     `json:"statuses"`
	Dates       []quickDateDTO  `json:"dates"` // сьогодні, вчора, позавчора
}

func (h *handler) handleVisitForm(w http.ResponseWriter, r *http.Request) {
	now := h.now().In(h.loc)
	d := visitFormDTO{Statuses: statusList(), Enrollments: []enrollmentDTO{}, Frequent: []int64{}, Reasons: []string{}}
	for i, label := range []string{"сьогодні", "вчора", "позавчора"} {
		d.Dates = append(d.Dates, quickDateDTO{Date: now.AddDate(0, 0, -i).Format("2006-01-02"), Label: label})
	}

	// An edit may be of a course that has since ended, so the archive is
	// offered there; a new visit is for a running course.
	editing := r.URL.Query().Get("id") != ""
	if editing {
		id, _ := strconv.ParseInt(r.URL.Query().Get("id"), 10, 64)
		v, err := h.store.GetVisit(id)
		if err != nil {
			h.fail(w, &apiError{status: http.StatusNotFound, code: "not_found", message: "Не знайдено"})
			return
		}
		d.Visit = h.visitRow(v)
	} else {
		d.Visit = visitDTO{Date: d.Dates[0].Date, Status: model.StatusDone}
	}

	es, err := h.store.ListEnrollments(!editing)
	if err != nil {
		h.internal(w, "enrollments", err)
		return
	}
	for _, e := range es {
		d.Enrollments = append(d.Enrollments, enrollmentDTO{ID: e.ID, Label: e.Person + " · " + classLabel(e.Name, e.Description), Active: e.Active})
	}
	// Both quick-pick rows are conveniences; without them the form still works.
	if fe, err := h.store.FrequentActiveEnrollments(6); err == nil {
		for _, e := range fe {
			d.Frequent = append(d.Frequent, e.ID)
		}
	} else {
		h.log.Error("app: frequent enrollments", "err", err)
	}
	if rs, err := h.store.FrequentComments(6); err == nil {
		d.Reasons = append(d.Reasons, rs...)
	} else {
		h.log.Error("app: frequent comments", "err", err)
	}
	h.writeJSON(w, http.StatusOK, d)
}

type visitBody struct {
	EnrollmentID int64  `json:"enrollmentId"`
	Date         string `json:"date"`
	Status       string `json:"status"`
	Comment      string `json:"comment"`
}

func (b *visitBody) check() *apiError {
	b.Comment = strings.TrimSpace(b.Comment)
	switch {
	case b.EnrollmentID == 0:
		return &apiError{status: http.StatusBadRequest, code: "invalid", field: "enrollmentId", message: "Вибери курс"}
	case !validDate(b.Date):
		return &apiError{status: http.StatusBadRequest, code: "invalid", field: "date", message: "Вкажи дату"}
	case !validStatus(b.Status):
		return &apiError{status: http.StatusBadRequest, code: "invalid", field: "status", message: "Вибери статус"}
	}
	return nil
}

func validDate(s string) bool {
	_, err := time.Parse("2006-01-02", s)
	return err == nil
}

func (h *handler) visitError(w http.ResponseWriter, err error) {
	if errors.Is(err, store.ErrVisitExists) {
		h.fail(w, &apiError{status: http.StatusConflict, code: "duplicate", message: err.Error()})
		return
	}
	h.internal(w, "visit", err)
}

func (h *handler) handleVisitCreate(w http.ResponseWriter, r *http.Request) {
	var b visitBody
	if !h.readJSON(w, r, &b) {
		return
	}
	if bad := b.check(); bad != nil {
		h.fail(w, bad)
		return
	}
	id, err := h.store.CreateVisit(b.EnrollmentID, b.Date, b.Status, b.Comment)
	if err != nil {
		h.visitError(w, err)
		return
	}
	h.writeJSON(w, http.StatusCreated, map[string]int64{"id": id})
}

func (h *handler) handleVisitUpdate(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		h.fail(w, &apiError{status: http.StatusNotFound, code: "not_found", message: "Не знайдено"})
		return
	}
	var b visitBody
	if !h.readJSON(w, r, &b) {
		return
	}
	if bad := b.check(); bad != nil {
		h.fail(w, bad)
		return
	}
	if err := h.store.UpdateVisit(id, b.EnrollmentID, b.Date, b.Status, b.Comment); err != nil {
		h.visitError(w, err)
		return
	}
	h.writeJSON(w, http.StatusOK, map[string]int64{"id": id})
}

func (h *handler) handleVisitDelete(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		h.fail(w, &apiError{status: http.StatusNotFound, code: "not_found", message: "Не знайдено"})
		return
	}
	if err := h.store.DeleteVisit(id); err != nil {
		h.internal(w, "visit delete", err)
		return
	}
	h.writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

// ── payments ─────────────────────────────────────────────────────────────────

// paymentDTO carries what the list shows and what the Mini App's payment form
// needs to edit the row, in the same field names its home screen uses.
type paymentDTO struct {
	ID       int64  `json:"id"`
	Date     string `json:"date"` // "12.12"
	DayLabel string `json:"dayLabel"`
	Amount   string `json:"amount"`
	Course   string `json:"course"`
	Person   string `json:"person"`
	Detail   string `json:"detail"` // "10 занять", "до 31.12" or an extra's label
	Kind     string `json:"kind"`
	Label    string `json:"label"`
	Billing  string `json:"billing"`
	DateISO  string `json:"dateISO"`
	Value    string `json:"value"`
	Lessons  string `json:"lessons"`
	Month    string `json:"month"`
	Comment  string `json:"comment"`
}

type paymentsDTO struct {
	Persons []personDTO  `json:"persons"`
	Total   string       `json:"total"`
	Items   []paymentDTO `json:"items"`
	More    bool         `json:"more"`
}

func shortDate(s string) string {
	t, err := time.Parse("2006-01-02", s)
	if err != nil {
		return s
	}
	return t.Format("02.01")
}

func (h *handler) paymentRow(p model.Payment) paymentDTO {
	row := paymentDTO{
		ID: p.ID, Date: shortDate(p.Date), DayLabel: h.dayLabel(p.Date),
		Amount: amountIn(p.Amount, ""), Course: classLabel(p.Class, p.ClassDesc), Person: p.Person,
		Kind: p.Kind, Label: p.Label, Billing: p.Billing, DateISO: p.Date,
		Value: plain(p.Amount), Month: p.CoversMonth(), Comment: p.Comment,
	}
	switch {
	case p.IsExtra():
		row.Detail = p.Label
	case p.LessonsPaid != nil && *p.LessonsPaid > 0:
		n := int(*p.LessonsPaid)
		row.Detail = model.Plural(n, "заняття", "заняття", "занять")
		row.Lessons = strconv.Itoa(n)
	case p.CoversUntil != nil && *p.CoversUntil != "":
		row.Detail = "до " + shortDate(*p.CoversUntil)
	}
	return row
}

func (h *handler) handlePayments(w http.ResponseWriter, r *http.Request) {
	person, _ := strconv.ParseInt(r.URL.Query().Get("person"), 10, 64)
	ps, err := h.store.ListPayments(store.PaymentFilter{PersonID: person, Limit: lessonsPageSize + 1, Offset: offsetOf(r)})
	if err != nil {
		h.internal(w, "payments", err)
		return
	}
	d := paymentsDTO{Items: []paymentDTO{}}
	if len(ps) > lessonsPageSize {
		d.More, ps = true, ps[:lessonsPageSize]
	}
	for _, p := range ps {
		d.Items = append(d.Items, h.paymentRow(p))
	}
	total, err := h.store.TotalPaid(person)
	if err != nil {
		h.internal(w, "total paid", err)
		return
	}
	d.Total = amountIn(total, "")
	if d.Persons, err = h.people(); err != nil {
		h.internal(w, "persons", err)
		return
	}
	h.writeJSON(w, http.StatusOK, d)
}
