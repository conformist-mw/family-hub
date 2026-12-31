package app

import (
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"familyhub/internal/model"
	"familyhub/internal/store"
)

type fakeStore struct {
	lessonsFake
	addresses []model.Address
	utilities map[int64]model.Utility
	tariffs   map[int64]model.Tariff
	readings  map[int64]model.Reading
	nextID    int64
	paidOn    string
}

func f(v float64) *float64 { return &v }
func s(v string) *string   { return &v }

func newFake() *fakeStore {
	t1, t2 := int64(1), int64(2)
	return &fakeStore{
		addresses: []model.Address{{ID: 1, Name: "Дім", Currency: "UAH", Active: true}, {ID: 2, Name: "Тьоща", Currency: "UAH", Active: true}},
		utilities: map[int64]model.Utility{
			10: {ID: 10, AddressID: 1, Name: "Електрика", CurrentTariffID: &t1, Active: true},
			11: {ID: 11, AddressID: 1, Name: "Охорона", CurrentTariffID: &t2, Active: true},
			12: {ID: 12, AddressID: 2, Name: "Газ", Active: true},
		},
		tariffs: map[int64]model.Tariff{
			1: {ID: 1, Name: "Побут", Kind: model.KindMeter, Unit: s("кВт"), Rate1: 4.32},
			2: {ID: 2, Name: "Охорона", Kind: model.KindFlat, Rate1: 350},
		},
		readings: map[int64]model.Reading{
			1: {ID: 1, UtilityID: 10, TariffID: 1, Period: "2026-11", Prev1: f(4000), Curr1: f(4392), Consumed1: f(392), Amount: 1693.44},
		},
		nextID: 2,
	}
}

func (s *fakeStore) AddressesActive() ([]model.Address, error) { return s.addresses, nil }
func (s *fakeStore) AddressByID(id int64) (model.Address, error) {
	for _, a := range s.addresses {
		if a.ID == id {
			return a, nil
		}
	}
	return model.Address{}, sql.ErrNoRows
}
func (s *fakeStore) UtilityByID(id int64) (model.Utility, error) {
	u, ok := s.utilities[id]
	if !ok {
		return u, sql.ErrNoRows
	}
	return u, nil
}
func (s *fakeStore) TariffByID(id int64) (model.Tariff, error) {
	t, ok := s.tariffs[id]
	if !ok {
		return t, sql.ErrNoRows
	}
	return t, nil
}
func (s *fakeStore) CurrentMonthStatus(period string, addressID int64) ([]store.UtilityMonthlyStatus, error) {
	var out []store.UtilityMonthlyStatus
	for _, id := range []int64{10, 11, 12} {
		u := s.utilities[id]
		if u.AddressID != addressID {
			continue
		}
		row := store.UtilityMonthlyStatus{UtilityID: id, UtilityName: u.Name, AddressID: addressID, Currency: "UAH", Paid: true}
		for _, r := range s.readings {
			if r.UtilityID == id && r.Period == period {
				row.HasReading = true
				row.Amount += r.Amount
				row.ReadingCount++
				row.FirstReading = r.ID
				row.Curr1, row.Consumed1 = r.Curr1, r.Consumed1
				if u := s.tariffs[r.TariffID].Unit; u != nil {
					row.Unit = *u
				}
				row.Paid = row.Paid && r.PaidDate != nil
			}
		}
		if !row.HasReading {
			row.Paid = false
		}
		out = append(out, row)
	}
	return out, nil
}
func (s *fakeStore) ReadingByID(id int64) (store.ReadingView, error) {
	r, ok := s.readings[id]
	if !ok {
		return store.ReadingView{}, sql.ErrNoRows
	}
	return store.ReadingView{Reading: r}, nil
}
func (s *fakeStore) LatestReadingForUtility(utilityID int64) (store.ReadingView, error) {
	var best *model.Reading
	for _, r := range s.readings {
		if r.UtilityID == utilityID && (best == nil || r.Period > best.Period) {
			r := r
			best = &r
		}
	}
	if best == nil {
		return store.ReadingView{}, sql.ErrNoRows
	}
	return store.ReadingView{Reading: *best}, nil
}
func (s *fakeStore) CreateReading(r model.Reading) (int64, error) {
	for _, x := range s.readings {
		if x.UtilityID == r.UtilityID && x.Period == r.Period && x.TariffID == r.TariffID {
			return 0, store.ErrDuplicateReading
		}
	}
	r.ID = s.nextID
	s.nextID++
	s.readings[r.ID] = r
	return r.ID, nil
}
func (s *fakeStore) UpdateReading(r model.Reading) error { s.readings[r.ID] = r; return nil }
func (s *fakeStore) TogglePaid(id int64, today string) error {
	r, ok := s.readings[id]
	if !ok {
		return sql.ErrNoRows
	}
	if r.PaidDate == nil {
		r.PaidDate = &today
	} else {
		r.PaidDate = nil
	}
	s.paidOn = today
	s.readings[id] = r
	return nil
}
func (s *fakeStore) DeleteReading(id int64) error {
	if _, ok := s.readings[id]; !ok {
		return sql.ErrNoRows
	}
	delete(s.readings, id)
	return nil
}

func at(day string) func() time.Time {
	t, _ := time.ParseInLocation("2006-01-02", day, time.UTC)
	return func() time.Time { return t.Add(10 * time.Hour) }
}

func call(t *testing.T, h http.Handler, method, path, body string, out any) int {
	t.Helper()
	var r *http.Request
	if body == "" {
		r = httptest.NewRequest(method, path, nil)
	} else {
		r = httptest.NewRequest(method, path, strings.NewReader(body))
	}
	if method != http.MethodGet {
		r.Header.Set("Sec-Fetch-Site", "same-origin")
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, r)
	if out != nil {
		if err := json.Unmarshal(rec.Body.Bytes(), out); err != nil {
			t.Fatalf("%s %s: %v: %s", method, path, err, rec.Body.String())
		}
	}
	return rec.Code
}

func newHandler(t *testing.T, fs *fakeStore, day string) http.Handler {
	h, err := New(Config{Store: fs, Logger: quiet(), Loc: time.UTC, Now: at(day)})
	if err != nil {
		t.Fatal(err)
	}
	return h
}

func TestMonth(t *testing.T) {
	h := newHandler(t, newFake(), "2026-12-17")
	var d monthDTO
	if code := call(t, h, "GET", "/app/api/meters/month?period=2026-11", "", &d); code != 200 {
		t.Fatalf("status %d", code)
	}
	if d.PeriodLabel != "листопад 2026" || d.Next != "2026-12" || d.Prev != "2026-10" {
		t.Errorf("period: %+v", d)
	}
	if d.AddressID != 1 || len(d.Rows) != 2 || d.Missing != 1 {
		t.Fatalf("rows: %+v", d)
	}
	if got := d.Rows[0]; got.Amount != "1\u202f693,44 ₴" || got.Detail != "4392 → спожито 392 кВт" || got.ReadingID != 1 {
		t.Errorf("row: %+v", got)
	}
	if d.Unpaid != d.Total {
		t.Errorf("unpaid %q total %q", d.Unpaid, d.Total)
	}

	// The current month has no next.
	call(t, h, "GET", "/app/api/meters/month?address=2", "", &d)
	if d.Period != "2026-12" || d.Next != "" || d.AddressID != 2 {
		t.Errorf("current: %+v", d)
	}
}

func TestDueWindow(t *testing.T) {
	for _, tc := range []struct {
		day, period string
		missing     int
	}{
		{"2026-12-17", "", 0},
		{"2026-12-25", "2026-12", 3},
		{"2027-01-04", "2026-12", 3},
		{"2026-12-03", "2026-11", 2}, // November's electricity is in
	} {
		h := newHandler(t, newFake(), tc.day)
		var d dueDTO
		call(t, h, "GET", "/app/api/meters/due", "", &d)
		if d.Period != tc.period || d.Missing != tc.missing {
			t.Errorf("%s: got %s/%d, want %s/%d", tc.day, d.Period, d.Missing, tc.period, tc.missing)
		}
	}
}

func TestNewReadingCarriesForward(t *testing.T) {
	h := newHandler(t, newFake(), "2026-12-17")
	var d readingDTO
	call(t, h, "GET", "/app/api/meters/new?utility=10&period=2026-12", "", &d)
	if d.Prev1 != "4392" || d.Curr1 != "" || d.ReadingDate != "2026-12-17" || d.Tariff.Label != "4,32 ₴ за кВт" {
		t.Errorf("form: %+v", d)
	}
	var e struct{ Error apiError }
	if code := call(t, h, "GET", "/app/api/meters/new?utility=12", "", nil); code != http.StatusConflict {
		t.Errorf("no tariff: %d %+v", code, e)
	}
}

func TestCreatePricesAndRefuses(t *testing.T) {
	fs := newFake()
	h := newHandler(t, fs, "2026-12-17")
	var d readingDTO
	code := call(t, h, "POST", "/app/api/meters/readings",
		`{"utilityId":10,"period":"2026-12","prev1":"4392","curr1":"4500,5","paid":true}`, &d)
	if code != http.StatusCreated {
		t.Fatalf("status %d", code)
	}
	got := fs.readings[d.ID]
	if got.Amount != 108.5*4.32 || got.PaidDate == nil || *got.PaidDate != "2026-12-17" || got.TariffID != 1 {
		t.Errorf("stored: %+v", got)
	}

	var e struct {
		Error struct{ Code, Field string }
	}
	if code := call(t, h, "POST", "/app/api/meters/readings",
		`{"utilityId":10,"period":"2026-12","prev1":"4392","curr1":"4500"}`, &e); code != http.StatusConflict || e.Error.Code != "duplicate" {
		t.Errorf("duplicate: %d %+v", code, e)
	}
	if code := call(t, h, "POST", "/app/api/meters/readings",
		`{"utilityId":10,"period":"2027-01","prev1":"4500","curr1":"44o0"}`, &e); code != 400 || e.Error.Field != "curr1" {
		t.Errorf("not a number: %d %+v", code, e)
	}
	if code := call(t, h, "POST", "/app/api/meters/readings",
		`{"utilityId":10,"period":"2027-01","prev1":"4500","curr1":"4400"}`, &e); code != 400 || e.Error.Field != "curr1" {
		t.Errorf("backwards: %d %+v", code, e)
	}

	// A flat tariff is its rate, whatever the boxes hold.
	call(t, h, "POST", "/app/api/meters/readings", `{"utilityId":11,"period":"2026-12"}`, &d)
	if fs.readings[d.ID].Amount != 350 {
		t.Errorf("flat: %+v", fs.readings[d.ID])
	}
}

func TestUpdateKeepsTariffPaidAndDelete(t *testing.T) {
	fs := newFake()
	fs.tariffs[1] = model.Tariff{ID: 1, Name: "Побут", Kind: model.KindMeter, Unit: s("кВт"), Rate1: 4.32}
	h := newHandler(t, fs, "2026-12-17")
	call(t, h, "PUT", "/app/api/meters/readings/1", `{"period":"2026-11","prev1":"4000","curr1":"4100"}`, nil)
	if got := fs.readings[1]; got.Amount != 100*4.32 || got.TariffID != 1 {
		t.Errorf("update: %+v", got)
	}
	if code := call(t, h, "POST", "/app/api/meters/readings/1/paid", "", nil); code != 200 || fs.readings[1].PaidDate == nil {
		t.Errorf("paid: %d", code)
	}
	if code := call(t, h, "DELETE", "/app/api/meters/readings/1", "", nil); code != 200 || len(fs.readings) != 0 {
		t.Errorf("delete: %d", code)
	}
	if code := call(t, h, "DELETE", "/app/api/meters/readings/1", "", nil); code != 404 {
		t.Errorf("delete again: %d", code)
	}
}

func TestCrossSiteWriteRefused(t *testing.T) {
	h := newHandler(t, newFake(), "2026-12-17")
	r := httptest.NewRequest("DELETE", "/app/api/meters/readings/1", nil)
	r.Header.Set("Sec-Fetch-Site", "cross-site")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, r)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("status %d", rec.Code)
	}
}
