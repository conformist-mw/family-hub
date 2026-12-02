package moodle

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"regexp"
	"strings"
	"time"
)

// The school also runs a report portal next to Moodle, and it holds what
// Moodle does not: the lessons that actually took place, from the school's
// CRM. Moodle's course pages are topics, not a timetable — a subject with one
// lesson a week has two "Урок N" modules — so the timetable is read from here.
//
// There is no API for it. A Moodle page embeds the portal in an iframe whose
// address carries a short-lived token; the portal trades that token for a
// session, and its reports are JSON behind that session. The portal reads
// exactly what the pupil sees on that page, logged in as the pupil. It is the
// school's internal interface and may change without notice, so every caller
// treats a failure here as "unknown", never as "no lessons".

// PortalLesson is one lesson the school's CRM recorded: when it started, the
// class group ("Алгебра 9-А"), and the pupil's attendance of it.
type PortalLesson struct {
	Start   time.Time
	Group   string
	Visited bool
	OnTime  bool
	ToEnd   bool
	Minutes float64
}

// Portal reads the school's report portal through the pupil's Moodle login.
// page is the Moodle path that embeds it (with its query string).
type Portal struct {
	siteURL string
	page    string
	timeout time.Duration
}

func newPortal(siteURL, page string) *Portal {
	return &Portal{siteURL: strings.TrimRight(siteURL, "/"), page: page, timeout: 30 * time.Second}
}

// portalFrame finds the embedded portal's address on the Moodle page.
var portalFrame = regexp.MustCompile(`<iframe[^>]*\sdata-src="([^"]+)"`)

// loginToken is the CSRF token Moodle's login form must be posted back with.
var loginToken = regexp.MustCompile(`name="logintoken"\s+value="([^"]*)"`)

// portalSession is one logged-in session: the Moodle cookies and the portal's
// own session. A fresh one per read — a read is a few requests every few
// hours, and there is then no expiry to track.
type portalSession struct {
	http    *http.Client
	base    string // the portal's API root, ".../portal/api"
	session string
}

// Lessons returns every lesson the portal lists for the pupil, newest first
// as the portal sends them. Start times are read in loc, the school's zone.
func (p *Portal) Lessons(ctx context.Context, username, password string, loc *time.Location) ([]PortalLesson, error) {
	s, err := p.open(ctx, username, password)
	if err != nil {
		return nil, err
	}
	var resp struct {
		Rows []struct {
			Start   string  `json:"start"`
			Group   string  `json:"group"`
			Visited bool    `json:"visited"`
			OnTime  bool    `json:"on_time"`
			ToEnd   bool    `json:"to_end"`
			Minutes float64 `json:"minutes"`
		} `json:"rows"`
	}
	if err := s.report(ctx, "student-lessons", &resp); err != nil {
		return nil, err
	}
	out := make([]PortalLesson, 0, len(resp.Rows))
	for _, r := range resp.Rows {
		start, err := time.ParseInLocation("2006-01-02 15:04", strings.TrimSpace(r.Start), loc)
		if err != nil {
			return nil, fmt.Errorf("portal: lesson start %q: %w", r.Start, err)
		}
		out = append(out, PortalLesson{
			Start:   start,
			Group:   strings.TrimSpace(r.Group),
			Visited: r.Visited,
			OnTime:  r.OnTime,
			ToEnd:   r.ToEnd,
			Minutes: r.Minutes,
		})
	}
	return out, nil
}

// open logs into Moodle's web pages, reads the portal's token off the page
// that embeds it, and trades the token for a portal session. The password
// travels only in the login form's body; the token only in a request body.
func (p *Portal) open(ctx context.Context, username, password string) (*portalSession, error) {
	jar, err := cookiejar.New(nil)
	if err != nil {
		return nil, fmt.Errorf("portal: %w", err)
	}
	client := &http.Client{Timeout: p.timeout, Jar: jar}

	form, err := p.get(ctx, client, p.siteURL+"/login/index.php", "login page")
	if err != nil {
		return nil, err
	}
	m := loginToken.FindSubmatch(form)
	if m == nil {
		return nil, errors.New("portal: login page carried no login form")
	}
	creds := url.Values{
		"username":   {username},
		"password":   {password},
		"logintoken": {html.UnescapeString(string(m[1]))},
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, p.siteURL+"/login/index.php",
		strings.NewReader(creds.Encode()))
	if err != nil {
		return nil, fmt.Errorf("portal: login: %w", err)
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	if _, err := fetch(client, req, "login"); err != nil {
		return nil, err
	}

	page, err := p.get(ctx, client, p.siteURL+p.page, "report page")
	if err != nil {
		return nil, err
	}
	m = portalFrame.FindSubmatch(page)
	if m == nil {
		// Moodle answers a failed login with the login page again, which
		// has no frame: the likeliest cause, but not the only one.
		return nil, errors.New("portal: report page has no portal frame (login refused?)")
	}
	frame, err := url.Parse(html.UnescapeString(string(m[1])))
	if err != nil || frame.Scheme == "" || frame.Host == "" {
		return nil, errors.New("portal: portal frame address is not a URL")
	}
	token := frame.Query().Get("t")
	if token == "" {
		return nil, errors.New("portal: portal frame carries no token")
	}
	s := &portalSession{
		http: client,
		base: frame.Scheme + "://" + frame.Host + strings.TrimRight(frame.Path, "/") + "/api",
	}
	body, err := json.Marshal(map[string]string{"token": token})
	if err != nil {
		return nil, fmt.Errorf("portal: %w", err)
	}
	req, err = http.NewRequestWithContext(ctx, http.MethodPost, s.base+"/login", bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("portal: session: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	answer, err := fetch(client, req, "session")
	if err != nil {
		return nil, err
	}
	var login struct {
		Session string `json:"session"`
	}
	if err := json.Unmarshal(answer, &login); err != nil || login.Session == "" {
		return nil, errors.New("portal: session: answer carried no session")
	}
	s.session = login.Session
	return s, nil
}

// report reads one of the portal's reports into out.
func (s *portalSession) report(ctx context.Context, id string, out any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, s.base+"/report/"+url.PathEscape(id), nil)
	if err != nil {
		return fmt.Errorf("portal: %s: %w", id, err)
	}
	req.Header.Set("X-BI-Session", s.session)
	req.Header.Set("Accept", "application/json")
	body, err := fetch(s.http, req, id)
	if err != nil {
		return err
	}
	if err := json.Unmarshal(body, out); err != nil {
		return fmt.Errorf("portal: %s: decode: %w", id, err)
	}
	return nil
}

func (p *Portal) get(ctx context.Context, client *http.Client, address, label string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
	if err != nil {
		return nil, fmt.Errorf("portal: %s: %w", label, err)
	}
	return fetch(client, req, label)
}

// fetch sends req and returns the body of a 200 answer. Errors name the step,
// never the request body.
func fetch(client *http.Client, req *http.Request, label string) ([]byte, error) {
	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("portal: %s: %w", label, err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxBody))
	if err != nil {
		return nil, fmt.Errorf("portal: %s: read: %w", label, err)
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("portal: %s: HTTP %d", label, resp.StatusCode)
	}
	return body, nil
}
