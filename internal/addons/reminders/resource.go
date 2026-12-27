package reminders

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"maps"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/quelquun667/orrby/internal/addon/calobj"
	"github.com/quelquun667/orrby/internal/addon/ical"
	"github.com/quelquun667/orrby/internal/addon/recur"
)

// The text of a reminder is the source of truth (#68): a device's text is
// kept byte for byte, the columns are read from it (deriveTodo), a change
// made in the web is applied to it line by line (mergeTodo), and the text
// of a reminder written in Orrby is generated from its columns (generate).

// untitledTitle is the title column of a to-do without SUMMARY.
const untitledTitle = "—"

// maxOpenSteps bounds the walk of openDue and nextOpen.
const maxOpenSteps = 1001

// nsC is the CalDAV namespace of the preconditions, in Clark notation.
const nsC = "{urn:ietf:params:xml:ns:caldav}"

// outOfRange refuses a date out of 1900 to 2999 (RFC 4791 min-date-time,
// max-date-time).
func outOfRange(year int) *calobj.Refusal {
	el := "max-date-time"
	if year < recur.MinYear {
		el = "min-date-time"
	}
	return &calobj.Refusal{Status: 403, Code: "caldav_date_out_of_range", Element: nsC + el}
}

// invalidData refuses a value Orrby cannot read.
func invalidData() *calobj.Refusal {
	return &calobj.Refusal{Status: 403, Code: "caldav_invalid_data", Element: nsC + "valid-calendar-data"}
}

// derived is what Orrby reads of a to-do: its columns, and what a change
// in the web needs of its series.
type derived struct {
	reminder
	// start is the first occurrence (the master's DUE, or its DTSTART when
	// it has no DUE); the due column is the first one still open.
	start Civil
	// loc is the zone of the due date.
	loc *time.Location
	// closed are the occurrences an EXDATE or a done RECURRENCE-ID closes,
	// on the series' clock.
	closed map[Civil]bool
	// dueProp is the property the due date is read from: "DUE", "DTSTART",
	// or "" without one.
	dueProp string
}

func civilOf(t time.Time) Civil {
	return Civil{Year: t.Year(), Month: t.Month(), Day: t.Day(), Hour: t.Hour(), Minute: t.Minute()}
}

func inRange(c Civil) bool { return c.Year >= recur.MinYear && c.Year <= recur.MaxYear }

// zoneOf is the zone a DATE-TIME with a TZID names: the zones of the text,
// else the IANA zone whose clocks match its VTIMEZONE (guessed), else home
// (unknown).
func zoneOf(tzid string, year int, cal *ical.Component, zones *ical.Zones, home *time.Location) (*time.Location, string) {
	if z, ok := zones.Resolve(tzid); ok {
		return z, ""
	}
	for _, c := range cal.Children {
		if c.Name == "VTIMEZONE" && c.Text("TZID") == tzid {
			if z, ok := ical.MatchZone(c, year, tzid+" "+home.String()); ok {
				return z, "guessed"
			}
		}
	}
	return home, "unknown"
}

// timeOf reads a DATE or DATE-TIME property on its own wall clock: a date
// at dateOnlyClock in home, a UTC time on home's clock (on UTC's in a
// series written in UTC, utcSeries), a TZID in its zone, a floating time
// in home.
func timeOf(p ical.Prop, cal *ical.Component, zones *ical.Zones, home *time.Location, utcSeries bool) (c Civil, loc *time.Location, zone string, floating bool, err error) {
	d, err := ical.ParseDateTime(p)
	if err != nil {
		return Civil{}, nil, "", false, invalidData()
	}
	if d.Year < recur.MinYear || d.Year > recur.MaxYear {
		return Civil{}, nil, "", false, outOfRange(d.Year)
	}
	c, loc = Civil{Year: d.Year, Month: d.Month, Day: d.Day, Hour: d.Hour, Minute: d.Minute}, home
	switch {
	case d.DateOnly:
		c.Hour, c.Minute = dateOnlyClock[0], dateOnlyClock[1]
	case d.UTC && utcSeries:
		// RFC 5545 (3.3.5, 3.8.5.3): a series whose start is a UTC time
		// repeats on UTC's clock, the same UTC time all year (#135).
		loc = time.UTC
	case d.UTC:
		c = civilOf(time.Date(d.Year, d.Month, d.Day, d.Hour, d.Minute, d.Second, 0, time.UTC).In(home))
	case d.TZID != "":
		loc, zone = zoneOf(d.TZID, d.Year, cal, zones, home)
	default:
		floating = true
	}
	if !inRange(c) {
		return Civil{}, nil, "", false, outOfRange(c.Year)
	}
	return c, loc, zone, floating, nil
}

// onClock is a RECURRENCE-ID or EXDATE value on the clock of a series in
// loc, the key of closed. A DATE names the occurrence of its day: at the
// time of day of start, an occurrence of the series (#74: a device may
// write EXDATE;VALUE=DATE on a series with a time; a series of whole days
// starts at dateOnlyClock). On a series written in UTC (utc), the day is
// UTC's, as the device counts it, while the series is walked on loc's
// clock: 23:30Z on 4 January is 00:30 on the 5th in Paris, so there the
// DATE 20270104 names the occurrence of the 5th.
func onClock(d ical.DateTime, cal *ical.Component, zones *ical.Zones, loc, home *time.Location, start Civil, utc bool) Civil {
	switch {
	case d.DateOnly:
		c := Civil{Year: d.Year, Month: d.Month, Day: d.Day, Hour: start.Hour, Minute: start.Minute}
		if utc {
			c = c.AddDays(utcDayShift(start, loc))
		}
		return c
	case d.UTC:
		return civilOf(time.Date(d.Year, d.Month, d.Day, d.Hour, d.Minute, d.Second, 0, time.UTC).In(loc))
	case d.TZID != "":
		z, _ := zoneOf(d.TZID, d.Year, cal, zones, home)
		return civilOf(time.Date(d.Year, d.Month, d.Day, d.Hour, d.Minute, d.Second, 0, z).In(loc))
	}
	return Civil{Year: d.Year, Month: d.Month, Day: d.Day, Hour: d.Hour, Minute: d.Minute}
}

// utcDayShift is how many days the date of start on loc's clock is past
// its date in UTC: 1 for 00:30 in Paris (23:30Z the day before), -1 for
// 21:30 in Los Angeles (05:30Z the day after).
func utcDayShift(start Civil, loc *time.Location) int {
	u := Instant(start, loc).UTC()
	return int(time.Date(start.Year, start.Month, start.Day, 0, 0, 0, 0, time.UTC).
		Sub(time.Date(u.Year(), u.Month(), u.Day(), 0, 0, 0, 0, time.UTC)) / (24 * time.Hour))
}

// repeatsText reports a component that repeats by its text: an RRULE, an
// RDATE or an EXRULE, whether Orrby understands it or not.
func repeatsText(m *ical.Component) bool {
	return m.Has("RRULE") || m.Has("RDATE") || m.Has("EXRULE")
}

// dueUTC reports a to-do whose due date (DUE, else DTSTART) is a UTC time.
func dueUTC(m *ical.Component) bool {
	p, ok := m.Get("DUE")
	if !ok {
		p, ok = m.Get("DTSTART")
	}
	if !ok {
		return false
	}
	d, err := ical.ParseDateTime(p)
	return err == nil && d.UTC
}

// untilReader turns an UNTIL value into the last day of a series that
// starts at start in loc: a UTC (or zoned) UNTIL earlier in its day than
// the series' time ends it the day before (Google's 125959Z).
func untilReader(start Civil, loc *time.Location) func(string) (Civil, error) {
	return func(raw string) (Civil, error) {
		d, err := ical.ParseDateTime(ical.Prop{Name: "UNTIL", Value: raw})
		if err != nil {
			return Civil{}, err
		}
		if d.Year < recur.MinYear {
			return Civil{}, recur.ErrCivil
		}
		if d.DateOnly {
			return Civil{Year: d.Year, Month: d.Month, Day: d.Day}, nil
		}
		z := loc
		if d.UTC {
			z = time.UTC
		}
		l := civilOf(time.Date(d.Year, d.Month, d.Day, d.Hour, d.Minute, d.Second, 0, z).In(loc))
		c := Civil{Year: l.Year, Month: l.Month, Day: l.Day}
		if l.Hour*60+l.Minute < start.Hour*60+start.Minute {
			c = c.AddDays(-1)
		}
		return c, nil
	}
}

// todoDone reports a to-do done: STATUS COMPLETED or CANCELLED, or a
// COMPLETED time.
func todoDone(c *ical.Component) bool {
	s := strings.ToUpper(strings.TrimSpace(c.Text("STATUS")))
	return s == "COMPLETED" || s == "CANCELLED" || c.Has("COMPLETED")
}

// shownProps are the properties of a to-do Orrby shows or needs not show.
var shownProps = map[string]bool{
	"UID": true, "DTSTAMP": true, "CREATED": true, "LAST-MODIFIED": true, "SEQUENCE": true,
	"SUMMARY": true, "DESCRIPTION": true, "DUE": true, "DTSTART": true, "RRULE": true, "EXDATE": true,
	"STATUS": true, "COMPLETED": true, "PERCENT-COMPLETE": true, "X-ORRBY-TZ": true,
	"ATTENDEE": true, "ORGANIZER": true, "ATTACH": true, "PRIORITY": true, "RELATED-TO": true,
}

// keptOf lists what the text holds that Orrby keeps without showing it.
func keptOf(res *calobj.Resource) []string {
	m := res.Master
	has := map[string]bool{
		"alarms":      m.HasChild("VALARM"),
		"attendees":   m.Has("ATTENDEE") || m.Has("ORGANIZER"),
		"attachments": m.Has("ATTACH"),
		"subtasks":    m.Has("RELATED-TO"),
	}
	if p := strings.TrimSpace(m.Text("PRIORITY")); p != "" && p != "0" {
		has["priority"] = true
	}
	for _, p := range m.Props {
		has["other"] = has["other"] || !shownProps[p.Name]
	}
	for _, c := range m.Children {
		has["other"] = has["other"] || c.Name != "VALARM"
	}
	for _, p := range res.Cal.Props {
		switch {
		case p.Name == "VERSION", p.Name == "PRODID", p.Name == "CALSCALE", strings.HasPrefix(p.Name, "X-WR-"):
		default:
			has["other"] = true
		}
	}
	for _, c := range res.Cal.Children {
		if c.Name != "VTIMEZONE" && c != m && !slices.Contains(res.Overrides, c) {
			has["other"] = true
		}
	}
	var out []string
	for _, k := range []string{"alarms", "attendees", "attachments", "priority", "subtasks", "other"} {
		if has[k] {
			out = append(out, k)
		}
	}
	return out
}

// titleOf is the title column of a SUMMARY: controls and hidden formats
// made spaces, cut to maxTitle characters; "—" without one.
func titleOf(s string) (title string, untitled, cut bool) {
	s = strings.TrimSpace(strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || isHiddenFormat(r) {
			return ' '
		}
		return r
	}, s))
	if s == "" {
		return untitledTitle, true, false
	}
	if utf8.RuneCountInString(s) > maxTitle {
		r := []rune(s)
		return strings.TrimSpace(string(r[:maxTitle-1])) + "…", false, true
	}
	return s, false, false
}

// noteOf is the note column of a DESCRIPTION: cut to MaxNote bytes on a
// character.
func noteOf(s string) (string, bool) {
	if len(s) <= MaxNote {
		return s, false
	}
	n := MaxNote - len("…")
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n] + "…", true
}

// foreignOf is the rule of a device Orrby does not understand, as written.
func foreignOf(m *ical.Component) string {
	if p, ok := m.Get("RRULE"); ok {
		return p.Value
	}
	for _, name := range []string{"RDATE", "EXRULE"} {
		if p, ok := m.Get(name); ok {
			return name + ":" + p.Value
		}
	}
	return ""
}

// deriveTodo reads the columns of a reminder from its text. home is the
// zone of floating times, dates and UTC times (the collection's, unless
// the calendar names its own in X-WR-TIMEZONE); a series written in UTC
// (its due date a UTC time, and an RRULE, RDATE or EXRULE) is read on UTC's
// clock instead, tz "UTC", as RFC 5545 says (#135). A date out of 1900 to
// 2999 or a value it cannot read is a *calobj.Refusal. Pure.
func deriveTodo(res *calobj.Resource, home *time.Location) (derived, error) {
	m := res.Master
	if loc, ok := loadZone(res.Cal.Text("X-WR-TIMEZONE")); ok {
		home = loc
	}
	if home == nil {
		home = time.UTC
	}
	zones := &ical.Zones{}
	for _, c := range res.Cal.Children {
		if c.Name == "VTIMEZONE" {
			zones.Add(c)
		}
	}
	d := derived{reminder: reminder{uid: res.UID, repeat: Once}, loc: home}
	var cut bool
	d.title, d.shape.Untitled, cut = titleOf(m.Text("SUMMARY"))
	if cut {
		d.shape.Truncated = append(d.shape.Truncated, "title")
	}
	if d.note, cut = noteOf(m.Text("DESCRIPTION")); cut {
		d.shape.Truncated = append(d.shape.Truncated, "description")
	}
	if !utf8.ValidString(d.note) || !utf8.ValidString(d.title) {
		return derived{}, invalidData()
	}
	dueP, hasDue := m.Get("DUE")
	startP, hasStart := m.Get("DTSTART")
	utcSeries := dueUTC(m) && repeatsText(m)
	if hasStart {
		if _, _, _, _, err := timeOf(startP, res.Cal, zones, home, utcSeries); err != nil {
			return derived{}, err
		}
	}
	if hasDue || hasStart {
		p := dueP
		d.dueProp = "DUE"
		if !hasDue {
			p, d.dueProp, d.shape.DueFrom = startP, "DTSTART", "DTSTART"
		}
		c, loc, zone, floating, err := timeOf(p, res.Cal, zones, home, utcSeries)
		if err != nil {
			return derived{}, err
		}
		d.start, d.loc, d.shape.Zone, d.shape.Floating = c, loc, zone, floating
		if dt, err := ical.ParseDateTime(p); err == nil {
			d.dateOnly = dt.DateOnly
		}
		due := c
		d.due, d.tz, d.aDay, d.aMonth = &due, loc.String(), c.Day, int(c.Month)
	}
	rrules := m.All("RRULE")
	switch {
	case len(rrules) == 0 && !m.Has("RDATE") && !m.Has("EXRULE"):
	case d.due == nil || len(rrules) != 1 || m.Has("RDATE") || m.Has("EXRULE"):
		d.ruleForeign = foreignOf(m)
	default:
		r, err := recur.ParseRRULE(rrules[0].Value, d.start, untilReader(d.start, d.loc))
		switch {
		case err == nil && r.Until != (Civil{}) && r.Until.Date() < d.start.Date():
			// An UNTIL before the due date leaves the first occurrence
			// alone: once in the columns (the web would refuse such a
			// rule, before_start), the text keeps it, as 1.5.0 read it.
		case err == nil:
			d.rule, d.repeat = &r, r.Freq
		case errors.Is(err, recur.ErrCivil):
			return derived{}, outOfRange(recur.MinYear - 1)
		default:
			d.ruleForeign = rrules[0].Value
		}
	}
	d.closed = map[Civil]bool{}
	utc := dueUTC(m)
	for _, o := range res.Overrides {
		p, _ := o.Get("RECURRENCE-ID")
		dt, err := ical.ParseDateTime(p)
		if err != nil {
			return derived{}, invalidData()
		}
		if dt.Year < recur.MinYear || dt.Year > recur.MaxYear {
			return derived{}, outOfRange(dt.Year)
		}
		if todoDone(o) {
			d.closed[onClock(dt, res.Cal, zones, d.loc, home, d.start, utc)] = true
		}
	}
	for _, p := range m.All("EXDATE") {
		dts, err := ical.ParseDateTimes(p)
		if err != nil {
			return derived{}, invalidData()
		}
		for _, dt := range dts {
			if dt.Year < recur.MinYear || dt.Year > recur.MaxYear {
				return derived{}, outOfRange(dt.Year)
			}
			d.closed[onClock(dt, res.Cal, zones, d.loc, home, d.start, utc)] = true
		}
	}
	if d.rule != nil && len(d.closed) > 0 {
		open := openDue(walkable(recur.Series{Start: d.start, Rule: *d.rule}), d.closed)
		d.due = &open
	}
	if d.due != nil {
		d.dueAt = sql.NullInt64{Int64: msOf(Instant(*d.due, d.loc)), Valid: true}
	}
	if todoDone(m) {
		// When: COMPLETED, else the last change, else the stamp; 0 when the
		// text says none (the write keeps the time it had, or takes now).
		d.doneAt = sql.NullInt64{Valid: true}
		for _, name := range []string{"COMPLETED", "LAST-MODIFIED", "DTSTAMP"} {
			if at := stampOf(m, name); at != 0 {
				d.doneAt.Int64 = at
				break
			}
		}
	}
	d.created, d.updated = stampOf(m, "CREATED"), stampOf(m, "LAST-MODIFIED")
	d.shape.Kept = keptOf(res)
	return d, nil
}

// walkable is s with its COUNT turned into its last day, so that a walk
// costs a few steps and not the whole COUNT at each one.
func walkable(s recur.Series) recur.Series {
	if s.Rule.Count > 0 {
		if last, ok := s.LastDay(); ok {
			s.Rule.Until, s.Rule.Count = last, 0
		}
	}
	return s
}

// openDue is the due date a repeating reminder shows: its first occurrence
// that neither an EXDATE nor a done RECURRENCE-ID closes (Thunderbird ticks
// one occurrence so), at most maxOpenSteps steps; past them, or when none
// is open, the start. Pure.
func openDue(s recur.Series, closed map[Civil]bool) Civil {
	o := s.Start
	for range maxOpenSteps {
		if !closed[o] {
			return o
		}
		n, ok := s.Next(o)
		if !ok {
			return s.Start
		}
		o = n
	}
	return s.Start
}

// nextOpen is where a repeating reminder ticked in the web goes: the first
// occurrence of s after the one shown (open) and after now that closed
// does not hold; ok false when the series ends first. Pure.
func nextOpen(s recur.Series, closed map[Civil]bool, open Civil, loc *time.Location, now time.Time) (Civil, bool) {
	after := now
	if t := Instant(open, loc); t.After(after) {
		after = t
	}
	o, ok := s.NextAfter(loc, after)
	for i := 0; ok && closed[o] && i < maxOpenSteps; i++ {
		o, ok = s.Next(o)
	}
	return o, ok && !closed[o]
}

// effectiveRule is the rule a row repeats by, in its canonical form for
// its due date: its rule, or for a row written before 1.6 the one of its
// repeat (the 31st of a month stays the last day of shorter ones); nil
// when it does not repeat.
func (r reminder) effectiveRule() *recur.Rule {
	if r.due == nil {
		return nil
	}
	var rule recur.Rule
	switch {
	case r.rule != nil:
		rule = *r.rule
	case r.repeat != Once && r.repeat != "" && r.ruleForeign == "":
		rule = recur.LegacyRule(r.repeat, Civil{})
		if r.repeat == Monthly && r.aDay > 0 {
			rule.MonthDay = r.aDay
		}
	default:
		return nil
	}
	c := recur.Series{Start: *r.due, Rule: rule}.Canon()
	return &c
}

// sameRule reports two rules the same for a series starting at start.
func sameRule(a, b *recur.Rule, start Civil) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return reflect.DeepEqual(recur.Series{Start: start, Rule: *a}.Canon(), recur.Series{Start: start, Rule: *b}.Canon())
}

// untilUTC is the UNTIL of a series on loc's clock: the end of its last
// day, in UTC.
func untilUTC(u Civil, loc *time.Location) string {
	return ical.UTC(time.Date(u.Year, u.Month, u.Day, 23, 59, 59, 0, loc)).Format()
}

// rule0 is *r, or the zero rule.
func rule0(r *recur.Rule) recur.Rule {
	if r == nil {
		return recur.Rule{}
	}
	return *r
}

// generate writes the text of a reminder written in Orrby (ical NULL),
// from its columns alone: the same columns give the same bytes. DTSTAMP is
// its last change; its zone runs from the year of its due date to that of
// its last occurrence (or ten years on), never from now.
func generate(r reminder) []byte {
	var b bytes.Buffer
	w := ical.NewWriter(&b)
	w.Begin("VCALENDAR")
	w.Line("VERSION", "2.0")
	w.Line("PRODID", prodID)
	w.Line("CALSCALE", "GREGORIAN")
	rule := r.effectiveRule()
	loc := time.UTC
	if r.due != nil && !r.dateOnly { // a date needs no zone
		if z, ok := loadZone(r.tz); ok {
			loc = z
			from, to := r.due.Year, r.due.Year+zoneYears
			if rule != nil {
				if last, ok := (recur.Series{Start: *r.due, Rule: *rule}).LastDay(); ok {
					to = last.Year
				}
			}
			ical.WriteZone(w, loc, from, min(max(to, from), recur.MaxYear))
		}
	}
	w.Begin("VTODO")
	w.Text("UID", r.uid)
	put(w, "DTSTAMP", ical.UTC(time.UnixMilli(r.updated)))
	put(w, "CREATED", ical.UTC(time.UnixMilli(r.created)))
	put(w, "LAST-MODIFIED", ical.UTC(time.UnixMilli(r.updated)))
	w.Text("SUMMARY", r.title)
	w.Text("DESCRIPTION", r.note)
	if r.due != nil {
		d := ical.Local(r.due.Year, r.due.Month, r.due.Day, r.due.Hour, r.due.Minute, r.tz)
		until := untilUTC(rule0(rule).Until, loc)
		if r.dateOnly {
			// DUE;VALUE=DATE, and a DTSTART and an UNTIL of the same type
			// (RFC 5545).
			d = ical.Date(r.due.Year, r.due.Month, r.due.Day)
			if u := rule0(rule).Until; u != (Civil{}) {
				until = ical.Date(u.Year, u.Month, u.Day).Format()
			}
		}
		if rule != nil {
			put(w, "DTSTART", d)
			w.Line("RRULE", rule.RRULE(until))
		}
		put(w, "DUE", d)
	}
	if r.doneAt.Valid {
		w.Line("STATUS", "COMPLETED")
		put(w, "COMPLETED", ical.UTC(time.UnixMilli(r.doneAt.Int64)))
	} else {
		w.Line("STATUS", "NEEDS-ACTION")
	}
	w.End("VTODO")
	w.End("VCALENDAR")
	_ = w.Flush() // a bytes.Buffer does not fail
	return b.Bytes()
}

// The edits of mergeTodo on a component: a property changed keeps its
// place and the parameters Orrby does not set; its line is written anew
// (Raw cleared).

func propIndex(c *ical.Component, name string) int {
	return slices.IndexFunc(c.Props, func(p ical.Prop) bool { return p.Name == name })
}

// setValue sets the value of the first name of c, or adds it at the end.
func setValue(c *ical.Component, name, value string, drop ...string) {
	if i := propIndex(c, name); i >= 0 {
		p := &c.Props[i]
		p.Params = maps.Clone(p.Params)
		for _, k := range drop {
			delete(p.Params, k)
		}
		p.Value, p.Raw = value, ""
		return
	}
	c.Props = append(c.Props, ical.Prop{Name: name, Value: value})
}

func removeProps(c *ical.Component, names ...string) {
	c.Props = slices.DeleteFunc(c.Props, func(p ical.Prop) bool { return slices.Contains(names, p.Name) })
}

// dropOverrides removes the RECURRENCE-ID components gone tells.
func dropOverrides(res *calobj.Resource, gone func(*ical.Component) bool) {
	res.Cal.Children = slices.DeleteFunc(res.Cal.Children, func(c *ical.Component) bool {
		return slices.Contains(res.Overrides, c) && gone(c)
	})
	res.Overrides = slices.DeleteFunc(res.Overrides, gone)
}

// ensureZone adds a VTIMEZONE for loc when the text has none of its name.
func ensureZone(res *calobj.Resource, loc *time.Location, year int) {
	for _, c := range res.Cal.Children {
		if c.Name == "VTIMEZONE" && c.Text("TZID") == loc.String() {
			return
		}
	}
	var b bytes.Buffer
	w := ical.NewWriter(&b)
	w.Begin("VCALENDAR")
	ical.WriteZone(w, loc, year, min(year+zoneYears, recur.MaxYear))
	w.End("VCALENDAR")
	_ = w.Flush()
	if cal, err := ical.Parse(context.Background(), &b); err == nil && len(cal.Children) == 1 {
		res.Cal.Children = append(res.Cal.Children, cal.Children[0])
	}
}

// writeTime writes c (on loc's clock) into the property name, in its form:
// a date without a time (dateOnly) as a DATE, a UTC time stays UTC (unless
// zoned), a floating time floating, a TZID is kept when sameZone;
// otherwise TZID=<IANA> and its VTIMEZONE (a date given a time included).
func writeTime(res *calobj.Resource, m *ical.Component, name string, c Civil, loc *time.Location, sameZone, dateOnly, zoned bool) {
	i := propIndex(m, name)
	if i < 0 && dateOnly {
		m.Props = append(m.Props, ical.Prop{Name: name, Value: ical.Date(c.Year, c.Month, c.Day).Format(),
			Params: map[string][]string{"VALUE": {"DATE"}}})
		return
	}
	if i < 0 {
		v := ical.Local(c.Year, c.Month, c.Day, c.Hour, c.Minute, loc.String())
		m.Props = append(m.Props, ical.Prop{Name: name, Value: v.Format(), Params: map[string][]string{"TZID": {loc.String()}}})
		ensureZone(res, loc, c.Year)
		return
	}
	p := &m.Props[i]
	d, _ := ical.ParseDateTime(*p) // read by deriveTodo already
	params := maps.Clone(p.Params)
	if params == nil {
		params = map[string][]string{}
	}
	v := ical.DateTime{Year: c.Year, Month: c.Month, Day: c.Day, Hour: c.Hour, Minute: c.Minute}
	switch {
	case dateOnly:
		delete(params, "TZID")
		params["VALUE"] = []string{"DATE"}
		v = ical.Date(c.Year, c.Month, c.Day)
	case d.UTC && !zoned:
		v = ical.UTC(Instant(c, loc))
	case !d.DateOnly && d.TZID == "" && !d.UTC:
		// A floating time stays floating: read in the collection's zone.
	case d.TZID != "" && sameZone:
		v.TZID = d.TZID
	default:
		delete(params, "VALUE")
		params["TZID"] = []string{loc.String()}
		v.TZID = loc.String()
		ensureZone(res, loc, c.Year)
	}
	p.Value, p.Params, p.Raw = v.Format(), params, ""
}

// sameType gives the property name the value type of the due date (RFC
// 5545: DTSTART and DUE are both dates or both date-times): a date-time
// becomes its date; a date becomes the start of its day in loc.
func sameType(res *calobj.Resource, m *ical.Component, name string, dateOnly bool, loc *time.Location) {
	i := propIndex(m, name)
	if i < 0 {
		return
	}
	d, err := ical.ParseDateTime(m.Props[i])
	if err != nil || d.DateOnly == dateOnly {
		return
	}
	writeTime(res, m, name, Civil{Year: d.Year, Month: d.Month, Day: d.Day}, loc, false, dateOnly, false)
}

// zoneUTC writes the property name, when it is a UTC time, in loc's TZID
// at the same instant.
func zoneUTC(res *calobj.Resource, m *ical.Component, name string, loc *time.Location) {
	i := propIndex(m, name)
	if i < 0 {
		return
	}
	d, err := ical.ParseDateTime(m.Props[i])
	if err != nil || !d.UTC {
		return
	}
	at := time.Date(d.Year, d.Month, d.Day, d.Hour, d.Minute, d.Second, 0, time.UTC)
	writeTime(res, m, name, civilOf(at.In(loc)), loc, false, false, true)
}

// shiftTime moves the property name by delta, in its own form.
func shiftTime(m *ical.Component, name string, delta time.Duration, cal *ical.Component, zones *ical.Zones, home *time.Location) {
	i := propIndex(m, name)
	if i < 0 || delta == 0 {
		return
	}
	p := &m.Props[i]
	d, err := ical.ParseDateTime(*p)
	if err != nil {
		return
	}
	z := home
	switch {
	case d.UTC:
		z = time.UTC
	case d.TZID != "":
		z, _ = zoneOf(d.TZID, d.Year, cal, zones, home)
	}
	h, mi := d.Hour, d.Minute
	if d.DateOnly {
		h, mi = dateOnlyClock[0], dateOnlyClock[1]
	}
	t := time.Date(d.Year, d.Month, d.Day, h, mi, d.Second, 0, z).Add(delta).In(z)
	v := ical.DateTime{Year: t.Year(), Month: t.Month(), Day: t.Day(), Hour: t.Hour(), Minute: t.Minute(),
		Second: t.Second(), DateOnly: d.DateOnly, UTC: d.UTC, TZID: d.TZID}
	if d.DateOnly {
		v.Hour, v.Minute, v.Second = 0, 0, 0
	}
	p.Value, p.Raw = v.Format(), ""
}

// dropBefore removes the occurrences changed and the EXDATEs before next,
// on the series' clock: a repeating reminder ticked in the web.
func dropBefore(res *calobj.Resource, next Civil, loc, home *time.Location) {
	zones := &ical.Zones{}
	for _, c := range res.Cal.Children {
		if c.Name == "VTIMEZONE" {
			zones.Add(c)
		}
	}
	utc := dueUTC(res.Master)
	before := func(d ical.DateTime) bool {
		k := onClock(d, res.Cal, zones, loc, home, next, utc)
		return Instant(k, loc).Before(Instant(next, loc))
	}
	dropOverrides(res, func(c *ical.Component) bool {
		p, _ := c.Get("RECURRENCE-ID")
		d, err := ical.ParseDateTime(p)
		return err == nil && before(d)
	})
	m := res.Master
	for i := 0; i < len(m.Props); i++ {
		p := &m.Props[i]
		if p.Name != "EXDATE" {
			continue
		}
		dts, err := ical.ParseDateTimes(*p)
		raws := strings.Split(p.Value, ",")
		if err != nil || len(raws) != len(dts) {
			continue
		}
		var keep []string
		for j, d := range dts {
			if !before(d) {
				keep = append(keep, raws[j])
			}
		}
		switch {
		case len(keep) == 0:
			m.Props = slices.Delete(m.Props, i, i+1)
			i--
		case len(keep) < len(raws):
			p.Value, p.Raw = strings.Join(keep, ","), ""
		}
	}
}

// leavesUTC reports a series written in UTC (a due date in UTC that
// repeats, or is given a rule) that the change moves to another zone: the
// web sends the browser's, which is not "UTC".
func leavesUTC(m *ical.Component, before, after derived) bool {
	added := after.rule != nil && !repeatsText(m)
	kept := repeatsText(m) && (after.rule != nil || after.ruleForeign != "" || before.rule == nil && before.ruleForeign == "")
	return before.due != nil && after.due != nil && (added || kept) && dueUTC(m) && after.tz != "UTC"
}

// keptUntil is, for a series written in UTC that leaves UTC's clock, the
// last day its UNTIL names read in its new zone (day) and the UNTIL as
// written (raw), when the change keeps that UNTIL: the day sent is the one
// the series had on UTC's clock, or the one its UNTIL falls on in the new
// zone (what the web shows). The UNTIL then stays the same moment, in UTC
// with its Z (RFC 5545, 3.3.10), so that the occurrences are the same: its
// day on UTC's clock would be the end of another day in the new zone. Any
// other day is the end of that day in the new zone. When the moment of the
// start changes, the moment is not kept (raw is empty): the last day is the
// one the form showed (the UNTIL read with the old start time, in the new
// zone) and the UNTIL is the end of that day in the new zone.
func keptUntil(m *ical.Component, before, after derived) (day Civil, raw string, ok bool) {
	if !leavesUTC(m, before, after) || after.dateOnly || before.rule == nil || after.rule == nil ||
		after.rule.Until == (Civil{}) || before.rule.Until == (Civil{}) {
		return Civil{}, "", false
	}
	p, found := m.Get("RRULE")
	if !found {
		return Civil{}, "", false
	}
	for _, part := range strings.Split(p.Value, ";") {
		if k, v, cut := strings.Cut(part, "="); cut && strings.EqualFold(strings.TrimSpace(k), "UNTIL") {
			raw = strings.TrimSpace(v)
		}
	}
	if d, err := ical.ParseDateTime(ical.Prop{Name: "UNTIL", Value: raw}); err != nil || !d.UTC {
		return Civil{}, "", false
	}
	loc := after.loc
	if l, found := loadZone(after.tz); found {
		loc = l
	}
	// The form showed the day of the old start's clock in the new zone: when
	// the moment of the start changes, the day is read with that clock.
	start := after.start
	oldStart := Instant(before.start, before.loc)
	moved := oldStart != Instant(after.start, loc)
	if moved {
		start = civilOf(oldStart.In(loc))
	}
	day, err := untilReader(start, loc)(raw)
	if err != nil || after.rule.Until != before.rule.Until && after.rule.Until != day {
		return Civil{}, "", false
	}
	if moved {
		raw = ""
	}
	return day, raw, true
}

// untilValueFor is the UNTIL of rule in the form of the due property: a
// date for a date, the end of the day in UTC otherwise.
func untilValueFor(m *ical.Component, dueProp string, rule recur.Rule, loc *time.Location) string {
	if rule.Until == (Civil{}) {
		return ""
	}
	if p, ok := m.Get(dueProp); ok {
		if d, err := ical.ParseDateTime(p); err == nil && d.DateOnly {
			return ical.Date(rule.Until.Year, rule.Until.Month, rule.Until.Day).Format()
		}
	}
	return untilUTC(rule.Until, loc)
}

// mergeTodo applies a change made in the web, from before to after (both
// derived), to the text of res: a property Orrby knows (SUMMARY,
// DESCRIPTION, DUE, DTSTART, RRULE, STATUS, COMPLETED, PERCENT-COMPLETE)
// is rewritten only when what Orrby reads of it changes; every other line
// stays as written (VALARM, PRIORITY, RELATED-TO, X-...). advanced is a
// repeating reminder ticked in the web: its DUE (and DTSTART) moves to
// after.due, the occurrences changed and EXDATEs before it go, and a COUNT
// is written as the UNTIL of after.rule. Any rewrite sets LAST-MODIFIED and
// DTSTAMP to now, and adds 1 to a SEQUENCE when the dates or the rule
// change. Pure: it changes res and returns it.
func mergeTodo(res *calobj.Resource, before, after derived, now time.Time, advanced bool) *calobj.Resource {
	m := res.Master
	changed, timing := false, false
	if after.title != before.title {
		setValue(m, "SUMMARY", ical.Escape(after.title))
		changed = true
	}
	if after.note != before.note {
		if after.note == "" {
			removeProps(m, "DESCRIPTION")
		} else {
			setValue(m, "DESCRIPTION", ical.Escape(after.note), "ALTREP")
		}
		removeProps(m, "X-ALT-DESC")
		changed = true
	}
	moved := (before.due == nil) != (after.due == nil) ||
		after.due != nil && (*after.due != *before.due || after.dateOnly != before.dateOnly || after.tz != before.tz)
	// A reminder due at a UTC time given a rule: Orrby never makes a series
	// written in UTC (its times would follow UTC's clock, #135), so its due
	// date and its start move to the TZID of its zone, at the same instant.
	// So does a series written in UTC that keeps repeating but is given
	// another zone (the web sends the browser's): it leaves UTC's clock, as
	// the calendar's does (toZone); with "UTC" it stays as written.
	zoned := leavesUTC(m, before, after)
	// What it keeps of its UNTIL: the same instant (keptUntil).
	var keptRaw string
	if day, raw, ok := keptUntil(m, before, after); ok && after.rule.Until == day {
		keptRaw = raw
	}
	switch {
	case after.due == nil && before.due != nil:
		removeProps(m, "DUE", "DTSTART", "RRULE", "RDATE", "EXRULE", "EXDATE")
		dropOverrides(res, func(*ical.Component) bool { return true })
		changed, timing = true, true
	case after.due != nil && (moved || zoned):
		loc := after.loc
		if l, ok := loadZone(after.tz); ok {
			loc = l
		}
		if before.due == nil {
			writeTime(res, m, "DUE", *after.due, loc, false, after.dateOnly, false)
		} else {
			target := before.dueProp
			delta := Instant(*after.due, loc).Sub(Instant(before.start, before.loc))
			writeTime(res, m, target, *after.due, loc, after.tz == before.tz, after.dateOnly, zoned)
			if target == "DUE" {
				zones := &ical.Zones{}
				for _, c := range res.Cal.Children {
					if c.Name == "VTIMEZONE" {
						zones.Add(c)
					}
				}
				shiftTime(m, "DTSTART", delta, res.Cal, zones, before.loc)
				sameType(res, m, "DTSTART", after.dateOnly, loc)
				if zoned {
					zoneUTC(res, m, "DTSTART", loc)
				}
			}
		}
		if advanced {
			dropBefore(res, *after.due, loc, before.loc)
		} else {
			removeProps(m, "EXDATE")
			dropOverrides(res, func(*ical.Component) bool { return true })
		}
		changed, timing = true, true
	}
	// A rule is written again when the due date gains or loses its time:
	// its UNTIL takes the type of the due date (RFC 5545).
	// A series that leaves UTC's clock (zoned) writes its UNTIL again: the
	// last day it names is now a day of its zone.
	if after.due != nil && (!sameRule(before.rule, after.rule, after.start) || before.ruleForeign != after.ruleForeign ||
		after.dateOnly != before.dateOnly && after.rule != nil || zoned && after.rule != nil && after.rule.Until != (Civil{})) {
		loc := after.loc
		if l, ok := loadZone(after.tz); ok {
			loc = l
		}
		dueProp := after.dueProp
		if dueProp == "" {
			dueProp = "DUE"
		}
		if after.rule == nil {
			removeProps(m, "RRULE", "RDATE", "EXRULE", "EXDATE")
		} else {
			rule := recur.Series{Start: after.start, Rule: *after.rule}.Canon()
			until := untilValueFor(m, dueProp, rule, loc)
			if zoned && keptRaw != "" {
				until = keptRaw
			}
			setValue(m, "RRULE", rule.RRULE(until))
			removeProps(m, "RDATE", "EXRULE")
		}
		if !advanced {
			removeProps(m, "EXDATE")
			dropOverrides(res, func(*ical.Component) bool { return true })
		}
		changed, timing = true, true
	}
	if after.doneAt.Valid != before.doneAt.Valid {
		if after.doneAt.Valid {
			setValue(m, "STATUS", "COMPLETED")
			setValue(m, "COMPLETED", ical.UTC(now).Format(), "TZID", "VALUE")
			if m.Has("PERCENT-COMPLETE") {
				setValue(m, "PERCENT-COMPLETE", "100")
			}
		} else {
			setValue(m, "STATUS", "NEEDS-ACTION")
			removeProps(m, "COMPLETED")
			if m.Has("PERCENT-COMPLETE") {
				setValue(m, "PERCENT-COMPLETE", "0")
			}
		}
		changed = true
	}
	if changed {
		stamp := ical.UTC(now).Format()
		setValue(m, "LAST-MODIFIED", stamp, "TZID", "VALUE")
		setValue(m, "DTSTAMP", stamp, "TZID", "VALUE")
		if i := propIndex(m, "SEQUENCE"); i >= 0 && timing {
			if n, err := strconv.Atoi(strings.TrimSpace(m.Props[i].Value)); err == nil {
				m.Props[i].Value, m.Props[i].Raw = strconv.Itoa(n+1), ""
			}
		}
	}
	return res
}

// sameRequested reports whether the columns read back from the merged
// text (got) hold what the web asked (want); the write fails otherwise.
func sameRequested(want, got derived) bool {
	switch {
	case want.title != got.title, want.note != got.note, want.repeat != got.repeat,
		want.ruleForeign != got.ruleForeign, want.doneAt.Valid != got.doneAt.Valid,
		(want.due == nil) != (got.due == nil):
		return false
	case want.due == nil:
		return true
	}
	return *want.due == *got.due && want.tz == got.tz && sameRule(want.rule, got.rule, got.start)
}
