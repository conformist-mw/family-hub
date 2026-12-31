package app

import (
	"database/sql"
	"errors"
	"fmt"
	"math"
	"net/http"
	"strconv"
	"strings"
	"time"

	"familyhub/internal/model"
	"familyhub/internal/store"
)

// Дім on the phone: one month at one property, and the form that records one
// utility's reading. The same rules as the web's /meters, which this mirrors:
//
//   - a new reading's "previous" numbers are the last reading's "current", so
//     only the new ones are typed;
//   - it is priced at the utility's current tariff, and that tariff is stored
//     with it and never re-read: an edit is priced at what the month was
//     billed at, not at today's rate;
//   - a blank meter box is "not read yet", which is not a reading of zero.
//
// Every label the screen shows is written here. The client formats nothing
// but the live preview of an amount while the numbers are being typed.

func (h *handler) mountMeters(mux *http.ServeMux) {
	mux.HandleFunc("GET /app/api/meters/month", h.handleMonth)
	mux.HandleFunc("GET /app/api/meters/due", h.handleDue)
	mux.HandleFunc("GET /app/api/meters/new", h.handleReadingNew)
	mux.HandleFunc("GET /app/api/meters/readings/{id}", h.handleReadingGet)
	mux.HandleFunc("POST /app/api/meters/readings", h.handleReadingCreate)
	mux.HandleFunc("PUT /app/api/meters/readings/{id}", h.handleReadingUpdate)
	mux.HandleFunc("POST /app/api/meters/readings/{id}/paid", h.handleReadingPaid)
	mux.HandleFunc("DELETE /app/api/meters/readings/{id}", h.handleReadingDelete)
}

// ── the month ────────────────────────────────────────────────────────────────

type addressDTO struct {
	ID   int64  `json:"id"`
	Name string `json:"name"`
}

type monthRowDTO struct {
	UtilityID  int64  `json:"utilityId"`
	Name       string `json:"name"`
	Icon       string `json:"icon"`
	URL        string `json:"url"`
	HasReading bool   `json:"hasReading"`
	Paid       bool   `json:"paid"`
	Amount     string `json:"amount"` // "1 234 ₴"; empty while unread
	// ReadingID is the month's reading when there is exactly one. The month a
	// meter is replaced has two, and those are corrected on the web.
	ReadingID int64  `json:"readingId"`
	Count     int    `json:"count"`
	Detail    string `json:"detail"` // "4 512 → спожито 120 кВт"
}

type monthDTO struct {
	Addresses   []addressDTO  `json:"addresses"`
	AddressID   int64         `json:"addressId"`
	Period      string        `json:"period"`
	PeriodLabel string        `json:"periodLabel"`
	Prev        string        `json:"prev"`
	Next        string        `json:"next"` // empty for the current month
	Total       string        `json:"total"`
	Unpaid      string        `json:"unpaid"` // empty when everything entered is paid
	Missing     int           `json:"missing"`
	Rows        []monthRowDTO `json:"rows"`
}

func (h *handler) handleMonth(w http.ResponseWriter, r *http.Request) {
	addresses, err := h.store.AddressesActive()
	if err != nil {
		h.internal(w, "addresses", err)
		return
	}
	d := monthDTO{Addresses: []addressDTO{}, Rows: []monthRowDTO{}, Period: h.currentPeriod()}
	if p := r.URL.Query().Get("period"); isPeriod(p) {
		d.Period = p
	}
	d.PeriodLabel = periodLabel(d.Period)
	d.Prev = shiftPeriod(d.Period, -1)
	if d.Period < h.currentPeriod() {
		d.Next = shiftPeriod(d.Period, +1)
	}
	if len(addresses) == 0 {
		h.writeJSON(w, http.StatusOK, d)
		return
	}

	d.AddressID = addresses[0].ID
	want, _ := strconv.ParseInt(r.URL.Query().Get("address"), 10, 64)
	currency := addresses[0].Currency
	for _, a := range addresses {
		d.Addresses = append(d.Addresses, addressDTO{ID: a.ID, Name: a.Name})
		if a.ID == want {
			d.AddressID, currency = a.ID, a.Currency
		}
	}

	rows, err := h.store.CurrentMonthStatus(d.Period, d.AddressID)
	if err != nil {
		h.internal(w, "month", err)
		return
	}
	var total, unpaid float64
	for _, row := range rows {
		out := monthRowDTO{
			UtilityID: row.UtilityID, Name: row.UtilityName, Icon: row.UtilityIcon,
			URL: row.UtilityURL, HasReading: row.HasReading, Paid: row.Paid,
			ReadingID: row.FirstReading, Count: row.ReadingCount,
		}
		if row.HasReading {
			out.Amount = amountIn(row.Amount, row.Currency)
			total += row.Amount
			if !row.Paid {
				unpaid += row.Amount
			}
			if row.ReadingCount == 1 {
				out.Detail = readingDetail(row.Curr1, row.Curr2, row.Consumed1, row.Consumed2, row.Unit)
			} else {
				out.Detail = fmt.Sprintf("%d показання за місяць", row.ReadingCount)
			}
		} else {
			d.Missing++
		}
		d.Rows = append(d.Rows, out)
	}
	d.Total = amountIn(total, currency)
	if unpaid > 0 {
		d.Unpaid = amountIn(unpaid, currency)
	}
	h.writeJSON(w, http.StatusOK, d)
}

// readingDetail is the line under a read utility: the meter as it stands and
// what was used. A flat tariff has neither, and says nothing.
func readingDetail(curr1, curr2, used1, used2 *float64, unit string) string {
	if curr1 == nil {
		return ""
	}
	meter := number(curr1)
	if curr2 != nil {
		meter += " · " + number(curr2)
	}
	if used1 == nil {
		return meter
	}
	used := number(used1)
	if used2 != nil {
		used += " + " + number(used2)
	}
	return strings.TrimSpace(meter + " → спожито " + used + " " + unit)
}

// ── what is due ──────────────────────────────────────────────────────────────

// The meters are read around the turn of the month. From the 25th the month
// that is ending is due; up to the 5th it still is, as last month. Outside that
// window nothing is due and the home screen says nothing about meters.
const (
	dueFromDay  = 25
	dueUntilDay = 5
)

type dueAddressDTO struct {
	ID      int64  `json:"id"`
	Name    string `json:"name"`
	Missing int    `json:"missing"`
}

type dueDTO struct {
	Period      string          `json:"period"`
	PeriodLabel string          `json:"periodLabel"` // "грудень"
	Missing     int             `json:"missing"`
	Addresses   []dueAddressDTO `json:"addresses"` // only those with something missing
}

// duePeriod is the month whose readings are due on day now, or "".
func duePeriod(now time.Time) string {
	switch {
	case now.Day() >= dueFromDay:
		return now.Format("2006-01")
	case now.Day() <= dueUntilDay:
		return now.AddDate(0, 0, -now.Day()).Format("2006-01")
	}
	return ""
}

func (h *handler) handleDue(w http.ResponseWriter, r *http.Request) {
	d := dueDTO{Addresses: []dueAddressDTO{}}
	d.Period = duePeriod(h.now().In(h.loc))
	if d.Period == "" {
		h.writeJSON(w, http.StatusOK, d)
		return
	}
	t, _ := time.Parse("2006-01", d.Period)
	d.PeriodLabel = model.MonthsNominative[t.Month()]

	addresses, err := h.store.AddressesActive()
	if err != nil {
		h.internal(w, "addresses", err)
		return
	}
	for _, a := range addresses {
		rows, err := h.store.CurrentMonthStatus(d.Period, a.ID)
		if err != nil {
			h.internal(w, "due", err)
			return
		}
		n := 0
		for _, row := range rows {
			if !row.HasReading {
				n++
			}
		}
		if n > 0 {
			d.Addresses = append(d.Addresses, dueAddressDTO{ID: a.ID, Name: a.Name, Missing: n})
			d.Missing += n
		}
	}
	h.writeJSON(w, http.StatusOK, d)
}

// ── the reading form ─────────────────────────────────────────────────────────

type tariffDTO struct {
	Name  string `json:"name"`
	Kind  string `json:"kind"` // meter | meter_zoned | flat
	Unit  string `json:"unit"`
	Rate1 string `json:"rate1"` // plain numbers, for the client's preview
	Rate2 string `json:"rate2"`
	Label string `json:"label"` // "4,32 ₴ за кВт" — what the form shows
}

type readingDTO struct {
	ID          int64     `json:"id"` // 0 for a new one
	UtilityID   int64     `json:"utilityId"`
	Utility     string    `json:"utility"`
	Address     string    `json:"address"`
	AddressID   int64     `json:"addressId"`
	Period      string    `json:"period"`
	PeriodLabel string    `json:"periodLabel"`
	Tariff      tariffDTO `json:"tariff"`
	Currency    string    `json:"currency"` // the symbol
	ReadingDate string    `json:"readingDate"`
	Prev1       string    `json:"prev1"`
	Curr1       string    `json:"curr1"`
	Prev2       string    `json:"prev2"`
	Curr2       string    `json:"curr2"`
	Paid        bool      `json:"paid"`
	Comment     string    `json:"comment"`
	Amount      string    `json:"amount"` // as stored, for an edit
}

// readingForm assembles what the form needs from the stored pieces.
func (h *handler) readingForm(rd model.Reading, u model.Utility, t model.Tariff, a model.Address) readingDTO {
	sym := model.CurrencySymbol(a.Currency)
	unit := ""
	if t.Unit != nil {
		unit = *t.Unit
	}
	tr := tariffDTO{Name: t.Name, Kind: t.Kind, Unit: unit, Rate1: plain(t.Rate1)}
	if t.Rate2 != nil {
		tr.Rate2 = plain(*t.Rate2)
	}
	switch t.Kind {
	case model.KindFlat:
		tr.Label = amountIn(t.Rate1, a.Currency) + " щомісяця"
	case model.KindMeterZoned:
		tr.Label = rate(t.Rate1, sym, unit)
		if t.Rate2 != nil {
			tr.Label = "день " + tr.Label + " · ніч " + rate(*t.Rate2, sym, unit)
		}
	default:
		tr.Label = rate(t.Rate1, sym, unit)
	}
	out := readingDTO{
		ID: rd.ID, UtilityID: u.ID, Utility: u.Name, Address: a.Name, AddressID: a.ID,
		Period: rd.Period, PeriodLabel: periodLabel(rd.Period), Tariff: tr, Currency: sym,
		Prev1: number(rd.Prev1), Curr1: number(rd.Curr1),
		Prev2: number(rd.Prev2), Curr2: number(rd.Curr2),
		Paid: rd.PaidDate != nil, Comment: rd.Comment,
	}
	if rd.ReadingDate != nil {
		out.ReadingDate = *rd.ReadingDate
	}
	if rd.ID != 0 {
		out.Amount = amountIn(rd.Amount, a.Currency)
	}
	return out
}

// newReading is a blank reading for one utility at its current tariff, with
// last month's numbers carried forward.
func (h *handler) newReading(utilityID int64, period string) (model.Reading, model.Utility, model.Tariff, model.Address, error) {
	var (
		rd model.Reading
		t  model.Tariff
		a  model.Address
	)
	u, err := h.store.UtilityByID(utilityID)
	if err != nil {
		return rd, u, t, a, err
	}
	if a, err = h.store.AddressByID(u.AddressID); err != nil {
		return rd, u, t, a, err
	}
	if u.CurrentTariffID == nil {
		return rd, u, t, a, errNoTariff
	}
	if t, err = h.store.TariffByID(*u.CurrentTariffID); err != nil {
		return rd, u, t, a, err
	}
	if !isPeriod(period) {
		period = h.currentPeriod()
	}
	day := h.today()
	rd = model.Reading{UtilityID: utilityID, TariffID: t.ID, Period: period, ReadingDate: &day}
	if last, err := h.store.LatestReadingForUtility(utilityID); err == nil {
		rd.Prev1, rd.Prev2 = last.Curr1, last.Curr2
	} else if !errors.Is(err, sql.ErrNoRows) {
		return rd, u, t, a, err
	}
	return rd, u, t, a, nil
}

var errNoTariff = errors.New("у сервісу немає тарифу — задай його у вебі")

// storedReading loads a reading with the tariff it was billed at.
func (h *handler) storedReading(rawID string) (model.Reading, model.Utility, model.Tariff, model.Address, error) {
	var (
		u model.Utility
		t model.Tariff
		a model.Address
	)
	id, err := strconv.ParseInt(rawID, 10, 64)
	if err != nil {
		return model.Reading{}, u, t, a, sql.ErrNoRows
	}
	rv, err := h.store.ReadingByID(id)
	if err != nil {
		return model.Reading{}, u, t, a, err
	}
	if u, err = h.store.UtilityByID(rv.UtilityID); err != nil {
		return rv.Reading, u, t, a, err
	}
	if a, err = h.store.AddressByID(u.AddressID); err != nil {
		return rv.Reading, u, t, a, err
	}
	t, err = h.store.TariffByID(rv.TariffID)
	return rv.Reading, u, t, a, err
}

func (h *handler) handleReadingNew(w http.ResponseWriter, r *http.Request) {
	id, _ := strconv.ParseInt(r.URL.Query().Get("utility"), 10, 64)
	rd, u, t, a, err := h.newReading(id, r.URL.Query().Get("period"))
	if err != nil {
		h.readingError(w, err)
		return
	}
	h.writeJSON(w, http.StatusOK, h.readingForm(rd, u, t, a))
}

func (h *handler) handleReadingGet(w http.ResponseWriter, r *http.Request) {
	rd, u, t, a, err := h.storedReading(r.PathValue("id"))
	if err != nil {
		h.readingError(w, err)
		return
	}
	h.writeJSON(w, http.StatusOK, h.readingForm(rd, u, t, a))
}

// readingBody is what the form sends. Meter numbers are strings so that an
// empty box stays empty and a comma works as a decimal point.
type readingBody struct {
	UtilityID   int64  `json:"utilityId"`
	Period      string `json:"period"`
	ReadingDate string `json:"readingDate"`
	Prev1       string `json:"prev1"`
	Curr1       string `json:"curr1"`
	Prev2       string `json:"prev2"`
	Curr2       string `json:"curr2"`
	Paid        bool   `json:"paid"`
	Comment     string `json:"comment"`
}

// apply writes the body onto base, which carries what the form may not change
// (the id, the utility, the tariff). A box that holds something that is not a
// number is refused rather than read as empty.
func (h *handler) apply(b readingBody, base model.Reading, t model.Tariff) (model.Reading, *apiError) {
	out := base
	if isPeriod(b.Period) {
		out.Period = b.Period
	}
	out.ReadingDate = optionalText(b.ReadingDate)
	out.Comment = strings.TrimSpace(b.Comment)
	fields := []struct {
		raw, name string
		dst       **float64
	}{
		{b.Prev1, "prev1", &out.Prev1}, {b.Curr1, "curr1", &out.Curr1},
		{b.Prev2, "prev2", &out.Prev2}, {b.Curr2, "curr2", &out.Curr2},
	}
	for _, f := range fields {
		v, ok := optionalFloat(f.raw)
		if !ok {
			return out, &apiError{status: http.StatusBadRequest, code: "invalid", field: f.name, message: "Тут має бути число"}
		}
		*f.dst = v
	}
	if t.Kind != model.KindFlat && out.Curr1 != nil && out.Prev1 != nil && *out.Curr1 < *out.Prev1 {
		return out, &apiError{status: http.StatusBadRequest, code: "invalid", field: "curr1", message: "Менше за попереднє — перевір цифри"}
	}
	if t.Kind == model.KindMeterZoned && out.Curr2 != nil && out.Prev2 != nil && *out.Curr2 < *out.Prev2 {
		return out, &apiError{status: http.StatusBadRequest, code: "invalid", field: "curr2", message: "Менше за попереднє — перевір цифри"}
	}
	switch {
	case !b.Paid:
		out.PaidDate = nil
	case out.PaidDate == nil:
		day := h.today()
		out.PaidDate = &day
	}
	out.ComputeAmount(t)
	return out, nil
}

func (h *handler) handleReadingCreate(w http.ResponseWriter, r *http.Request) {
	var b readingBody
	if !h.readJSON(w, r, &b) {
		return
	}
	base, u, t, a, err := h.newReading(b.UtilityID, b.Period)
	if err != nil {
		h.readingError(w, err)
		return
	}
	rd, bad := h.apply(b, base, t)
	if bad != nil {
		h.fail(w, bad)
		return
	}
	id, err := h.store.CreateReading(rd)
	if err != nil {
		h.readingError(w, err)
		return
	}
	rd.ID = id
	h.writeJSON(w, http.StatusCreated, h.readingForm(rd, u, t, a))
}

func (h *handler) handleReadingUpdate(w http.ResponseWriter, r *http.Request) {
	var b readingBody
	if !h.readJSON(w, r, &b) {
		return
	}
	base, u, t, a, err := h.storedReading(r.PathValue("id"))
	if err != nil {
		h.readingError(w, err)
		return
	}
	rd, bad := h.apply(b, base, t)
	if bad != nil {
		h.fail(w, bad)
		return
	}
	if err := h.store.UpdateReading(rd); err != nil {
		h.readingError(w, err)
		return
	}
	h.writeJSON(w, http.StatusOK, h.readingForm(rd, u, t, a))
}

func (h *handler) handleReadingPaid(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		h.readingError(w, sql.ErrNoRows)
		return
	}
	if err := h.store.TogglePaid(id, h.today()); err != nil {
		h.readingError(w, err)
		return
	}
	h.writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (h *handler) handleReadingDelete(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		h.readingError(w, sql.ErrNoRows)
		return
	}
	if err := h.store.DeleteReading(id); err != nil {
		h.readingError(w, err)
		return
	}
	h.writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

// readingError turns the store's answers into what the form can show.
func (h *handler) readingError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, sql.ErrNoRows):
		h.fail(w, &apiError{status: http.StatusNotFound, code: "not_found", message: "Не знайдено"})
	case errors.Is(err, errNoTariff):
		h.fail(w, &apiError{status: http.StatusConflict, code: "no_tariff", message: err.Error()})
	case errors.Is(err, store.ErrDuplicateReading):
		h.fail(w, &apiError{status: http.StatusConflict, code: "duplicate", message: err.Error()})
	default:
		h.internal(w, "reading", err)
	}
}

// ── formatting ───────────────────────────────────────────────────────────────

func (h *handler) currentPeriod() string { return h.now().In(h.loc).Format("2006-01") }
func (h *handler) today() string         { return h.now().In(h.loc).Format("2006-01-02") }

func isPeriod(p string) bool {
	if len(p) != 7 || p[4] != '-' {
		return false
	}
	_, err := time.Parse("2006-01", p)
	return err == nil
}

func shiftPeriod(period string, delta int) string {
	t, err := time.Parse("2006-01", period)
	if err != nil {
		return period
	}
	return t.AddDate(0, delta, 0).Format("2006-01")
}

// periodLabel is "грудень 2026".
func periodLabel(period string) string {
	t, err := time.Parse("2006-01", period)
	if err != nil {
		return period
	}
	return model.MonthsNominative[t.Month()] + " " + t.Format("2006")
}

// amountIn is "1 234 ₴" or "1 234,50 ₴": a thin space between thousands, a
// comma for the decimals, the way the family writes money.
func amountIn(v float64, currency string) string {
	sym := model.CurrencySymbol(currency)
	cents := int64(math.Round(math.Abs(v) * 100))
	whole, frac := cents/100, cents%100
	s := groupThousands(whole)
	if frac != 0 {
		s += fmt.Sprintf(",%02d", frac)
	}
	if v < 0 {
		s = "−" + s
	}
	return s + " " + sym
}

func groupThousands(n int64) string {
	digits := strconv.FormatInt(n, 10)
	var b strings.Builder
	for i, c := range digits {
		if i > 0 && (len(digits)-i)%3 == 0 {
			b.WriteString("\u202f")
		}
		b.WriteRune(c)
	}
	return b.String()
}

// rate is "4,32 ₴ за кВт".
func rate(v float64, sym, unit string) string {
	s := strings.Replace(plain(v), ".", ",", 1) + " " + sym
	if unit != "" {
		s += " за " + unit
	}
	return s
}

// plain is a number as typed: no trailing zeros, a point for the decimals.
func plain(v float64) string { return strconv.FormatFloat(v, 'f', -1, 64) }

// number is a meter value for a form box or a label; nil is empty.
func number(v *float64) string {
	if v == nil {
		return ""
	}
	return plain(*v)
}

// optionalFloat reads a meter box. Empty is (nil, true): not read yet, which
// is not zero. Anything else must parse.
func optionalFloat(raw string) (*float64, bool) {
	raw = strings.TrimSpace(strings.ReplaceAll(strings.ReplaceAll(raw, ",", "."), " ", ""))
	if raw == "" {
		return nil, true
	}
	v, err := strconv.ParseFloat(raw, 64)
	if err != nil || math.IsNaN(v) || math.IsInf(v, 0) {
		return nil, false
	}
	return &v, true
}

func optionalText(raw string) *string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil
	}
	return &raw
}
