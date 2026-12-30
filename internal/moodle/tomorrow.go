package moodle

import (
	"context"
	"errors"
	"regexp"
	"strings"
	"time"
)

// DayPlan is what the next school day holds, subject by subject: when its
// lessons are, what the week's lessons are about, and how the subject is
// going — so that a parent told "everything is handed in" knows what to ask
// about.
type DayPlan struct {
	// Date is the day; zero when no coming day has lessons.
	Date time.Time
	// Week is the school week of Date, whose topics are listed; Current is the
	// week of today, whose grades are.
	Week, Current Week
	// Subjects in the order of their first lesson.
	Subjects []SubjectPlan
}

// SubjectPlan is one subject of a DayPlan.
type SubjectPlan struct {
	Name     string
	CourseID int64 // 0 when no Moodle course has this name
	Times    []time.Time
	// Topics are the lessons in the subject's section of Week, without their
	// "Урок N." numbers. Moodle has more lesson pages than the timetable has
	// lessons, so these are the week's topics, not the day's.
	Topics []string
	// WeekGrade is the subject's total for Current, Quarter its quarter's
	// average so far; nil while there is none.
	WeekGrade, Quarter *float64
	// Unavailable: the course could not be read, so topics and grades are
	// unknown rather than empty.
	Unavailable bool
}

// dayPlanTimeout bounds the reads once the client is free: the portal, a
// login, and two pages per subject of the day.
const dayPlanTimeout = 5 * time.Minute

// HasPortal reports whether the school's report portal is configured, which
// the timetable comes from.
func (s *Service) HasPortal() bool { return s.portal != nil }

// NextSchoolDay plans the next school day: the timetable from the portal, past
// the days off the family entered, then
// per subject its week's topics and grades from Moodle. A subject Moodle has
// no course for keeps its times and nothing else; one whose course cannot be
// read is marked Unavailable rather than failing the plan. Failing to read
// the timetable or to log in fails it.
func (s *Service) NextSchoolDay(ctx context.Context) (DayPlan, error) {
	if s.portal == nil {
		return DayPlan{}, errors.New("moodle: no report portal configured")
	}
	s.site.Lock()
	defer s.site.Unlock()
	ctx, cancel := context.WithTimeout(ctx, dayPlanTimeout)
	defer cancel()

	now := s.now()
	lessons, err := s.portal.Lessons(ctx, s.cfg.Username, s.cfg.Password, s.loc)
	if err != nil {
		return DayPlan{}, err
	}
	daysOff, err := s.store.SchoolDaysOff(now)
	if err != nil {
		return DayPlan{}, err
	}
	off := make(map[string]bool, len(daysOff))
	for _, d := range daysOff {
		off[d] = true
	}
	day, sched, ok := nextSchoolDay(lessons, off, now)
	if !ok {
		return DayPlan{}, nil
	}
	plan := DayPlan{Date: day, Week: s.Week(day), Current: s.Week(now)}

	courses, err := s.store.SchoolSummary()
	if err != nil {
		return DayPlan{}, err
	}
	courseByName := make(map[string]int64, len(courses))
	for _, c := range courses {
		courseByName[c.Name] = c.ID
	}
	index := map[string]int{}
	for _, l := range sched {
		i, seen := index[l.Subject]
		if !seen {
			i = len(plan.Subjects)
			index[l.Subject] = i
			plan.Subjects = append(plan.Subjects, SubjectPlan{Name: l.Subject, CourseID: courseByName[l.Subject]})
		}
		plan.Subjects[i].Times = append(plan.Subjects[i].Times, l.Start)
	}

	if err := s.client.Login(ctx, s.cfg.Username, s.cfg.Password); err != nil {
		return DayPlan{}, err
	}
	info, err := s.client.SiteInfo(ctx)
	if err != nil {
		return DayPlan{}, err
	}
	for i := range plan.Subjects {
		p := &plan.Subjects[i]
		if p.CourseID == 0 {
			continue
		}
		if err := s.subjectPlan(ctx, p, info.UserID, plan.Week.N, plan.Current.N); err != nil {
			if ctx.Err() != nil {
				return DayPlan{}, ctx.Err()
			}
			s.log.Warn("moodle: day plan", "course", p.CourseID, "err", err)
			p.Unavailable = true
		}
	}
	return plan, nil
}

// subjectPlan fills one subject's topics (from the section of week topicWeek)
// and grades (of week gradeWeek and its quarter).
func (s *Service) subjectPlan(ctx context.Context, p *SubjectPlan, userID int64, topicWeek, gradeWeek int) error {
	items, err := s.client.GradeItems(ctx, p.CourseID, userID)
	if err != nil {
		return err
	}
	p.WeekGrade, p.Quarter = weekTotals(items, gradeWeek)
	sections, err := s.client.Contents(ctx, p.CourseID)
	if err != nil {
		return err
	}
	p.Topics = weekTopics(sections, topicWeek)
	return nil
}

// quarterCategory matches the gradebook category of a school quarter
// ("Чверть II").
var quarterCategory = regexp.MustCompile(`(?i)^[\s\p{Zs}]*Чверть`)

// Quarter is one school quarter of a course's gradebook: its average so far
// and its weeks, with the totals of those graded. Moodle averages the graded
// weeks, so an ungraded one does not count yet.
type Quarter struct {
	Name    string
	Average *float64 // nil while no week is graded
	Weeks   []int    // every week of the quarter, in order
	Graded  map[int]float64
}

// quarterOf finds the quarter week n is in. Moodle lists a quarter's category
// right before the weeks in it («Чверть II», «Тиждень 9» … «Тиждень 16»,
// «Семестрова» …), and the API gives no other way to tell which quarter a
// week is in, so a quarter's weeks are the ones listed after it up to the next
// category that is not a week.
func quarterOf(items []GradeItem, n int) (Quarter, bool) {
	var cur *Quarter
	found := false
	var out Quarter
	for _, it := range items {
		if it.ItemType != "category" {
			continue
		}
		if num, ok := sectionWeek(it.ItemName); ok {
			if cur == nil {
				continue
			}
			cur.Weeks = append(cur.Weeks, num)
			if it.GradeRaw != nil {
				cur.Graded[num] = *it.GradeRaw
			}
			if num == n {
				found = true
			}
			continue
		}
		if found {
			break
		}
		cur = nil
		if quarterCategory.MatchString(it.ItemName) {
			out = Quarter{Name: strings.TrimSpace(it.ItemName), Average: it.GradeRaw, Graded: map[int]float64{}}
			cur = &out
		}
	}
	return out, found
}

// weekTotals reads week n's total and its quarter's average off a course's
// gradebook; nil for either that has none.
func weekTotals(items []GradeItem, n int) (week, quarter *float64) {
	for _, it := range items {
		if num, ok := sectionWeek(it.ItemName); ok && num == n && it.ItemType == "category" {
			week = it.GradeRaw
			break
		}
	}
	if q, ok := quarterOf(items, n); ok {
		quarter = q.Average
	}
	return week, quarter
}

// lessonNumber is the "Урок 21." a lesson page's title starts with.
var lessonNumber = regexp.MustCompile(`^[\s\p{Zs}]*Урок[\s\p{Zs}]*\d+[.:)]?[\s\p{Zs}]*`)

// weekTopics lists the lesson pages of week n's section, by title without the
// lesson number, each once: two lessons on one topic are titled alike.
func weekTopics(sections []Section, n int) []string {
	var topics []string
	seen := map[string]bool{}
	for _, sec := range sections {
		if num, ok := sectionWeek(sec.Name); !ok || num != n {
			continue
		}
		for _, m := range sec.Modules {
			if m.ModName != lessonModule {
				continue
			}
			t := strings.TrimSpace(lessonNumber.ReplaceAllString(m.Name, ""))
			if t == "" {
				t = strings.TrimSpace(m.Name)
			}
			if t != "" && !seen[t] {
				seen[t] = true
				topics = append(topics, t)
			}
		}
	}
	return topics
}
