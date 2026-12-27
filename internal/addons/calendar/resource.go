package calendar

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/quelquun667/orrby/internal/addon/calobj"
	"github.com/quelquun667/orrby/internal/addon/ical"
	"github.com/quelquun667/orrby/internal/addon/recur"
)

// The text of an event stays the truth (#68): an event a device or an
// import wrote keeps its text byte for byte, and its columns are drawn from
// it (deriveEvent); a change made in Orrby is first applied to the text
// (mergeEvent), and the columns are drawn again from the result. An event
// written in Orrby has no text: generate writes one from its columns, the
// same every time. All three are pure: no database, no HTTP.

// untitledTitle is the title column of an event whose text has no SUMMARY:
// the JSON says "" with untitled.
const untitledTitle = "—"

// nsCalDAV is the namespace of the preconditions, in Clark notation.
const nsCalDAV = "{urn:ietf:params:xml:ns:caldav}"

// outOfRange refuses a date before 1900 (min) or after 2999.
func outOfRange(before bool) *calobj.Refusal {
	el := "max-date-time"
	if before {
		el = "min-date-time"
	}
	return &calobj.Refusal{Status: 403, Code: "caldav_date_out_of_range", Element: nsCalDAV + el}
}

// invalidObject refuses a resource Orrby cannot read as an event.
func invalidObject() *calobj.Refusal {
	return &calobj.Refusal{Status: 403, Code: "caldav_invalid_object", Element: nsCalDAV + "valid-calendar-object-resource"}
}

// derived is what the columns of an event hold: drawn from its text
// (deriveEvent), or read from them (derivedOf). writeItem writes nothing
// else.
type derived struct {
	uid string
	f   fields
	// rule is the repeat in the subset, canonical (recur.Series.Canon),
	// with its Count; hasRule false: none, or foreign.
	rule    recur.Rule
	hasRule bool
	// foreign is the RRULE of a device outside the subset, as written.
	foreign string
	// foreignUntil is the last day a foreign rule names, zero when unknown.
	foreignUntil recur.Civil
	// until is the last day of the series (repeat_until), zero without end.
	until recur.Civil
	shape calobj.Shape
	// xs are the occurrences deleted or changed on their own, by key.
	xs []exception
	// sameXs: the exceptions do not change (a web change of the event); up
	// are then the ones to write (an occurrence changed on its own).
	sameXs bool
	up     []exception
	// created and updated in Unix ms; 0 when the text does not say.
	created, updated int64
	// home is the zone the text was read in (deriveEvent's), "" for
	// columns written in the web: the read_tz of the row.
	home string
}

// repeat is the repeat column of d.
func (d derived) repeat() recur.Repeat {
	if d.hasRule {
		return d.rule.Freq
	}
	return recur.Once
}

// series is the series d describes.
func (d derived) series() series {
	s := series{times: d.f.times, repeat: d.repeat(), anchorDay: d.f.start.Day, anchorMonth: d.f.start.Month,
		rule: d.rule, hasRule: d.hasRule}
	if s.repeats() {
		s.until = d.until
	}
	return s
}

// lastEnd is the end of the last occurrence, nil without a known end: an
// event alone ends with itself, a series on its last day, a foreign rule at
// the end of its UNTIL day; an occurrence moved later counts.
func (d derived) lastEnd() *int64 {
	var end time.Time
	switch {
	case d.hasRule && d.until == (recur.Civil{}):
		return nil
	case d.hasRule:
		last := d.until
		last.Hour, last.Minute = d.f.start.Hour, d.f.start.Minute
		_, end = d.f.at(last).moments()
	case d.foreign != "" && d.foreignUntil == (recur.Civil{}):
		return nil
	case d.foreign != "":
		last := d.foreignUntil
		last.Hour, last.Minute = 23, 59
		_, end = d.f.at(last).moments()
	default:
		_, end = d.f.moments()
	}
	for _, x := range d.xs {
		if !x.cancelled {
			if _, e := x.moments(); e.After(end) {
				end = e
			}
		}
	}
	ms := end.UnixMilli()
	return &ms
}

// derivedOf is what the columns of e and its exceptions xs hold. A row
// written before 1.6 (no rule column) gets its rule spelt out: the same
// occurrences (recur.LegacyRule), now written as a rule.
func derivedOf(e event, xs []exception) derived {
	d := derived{uid: e.uid, f: e.fields, rule: e.rule, hasRule: e.hasRule, foreign: e.foreign, until: e.until,
		shape: e.shape, xs: xs, created: e.created, updated: e.updated, home: e.readTZ}
	if !e.hasRule && e.series().repeats() {
		d.rule = recur.Series{Start: e.start, Rule: recur.LegacyRule(e.repeat, e.until)}.Canon()
		d.hasRule = true
	}
	if !d.hasRule {
		d.until = recur.Civil{}
	}
	return d
}

// zoneReader reads the times of one resource: its VTIMEZONEs, the zone of
// the collection (home) for floating times and whole days, and the worst
// zone met ("" known, "guessed", "unknown"). utcSeries: the main component
// is a series written in UTC (startsUTC and repeatsText), whose UTC times
// are all read on UTC's clock (#135).
type zoneReader struct {
	zones     ical.Zones
	vtz       map[string]*ical.Component
	home      *time.Location
	guess     map[string]*time.Location // MatchZone's answer by TZID, nil: none
	state     string
	utcSeries bool
	// toZone: writeTimes writes the main start, in UTC, in the zone of the
	// form: the text that comes out repeats but is no series written in UTC
	// (a repeat added to an event alone, another zone; #135). utcOn is the
	// zone that text reads its UTC times on ("": home), UTC's for a series
	// written in UTC.
	toZone bool
	utcOn  string
}

// newZoneReader reads the times of cal, whose main component is master
// (nil: none).
func newZoneReader(cal, master *ical.Component, home *time.Location) *zoneReader {
	// A calendar that names its own zone (X-WR-TIMEZONE, as Google writes
	// it) has its floating times and whole days read there, as the import
	// of 1.5.0 read them.
	if loc, ok := recur.LoadZone(cal.Text("X-WR-TIMEZONE")); ok {
		home = loc
	}
	z := &zoneReader{vtz: map[string]*ical.Component{}, home: home, guess: map[string]*time.Location{},
		utcSeries: master != nil && startsUTC(master) && repeatsText(master)}
	for _, c := range cal.Children {
		if c.Name != "VTIMEZONE" {
			continue
		}
		z.zones.Add(c)
		if id := c.Text("TZID"); id != "" && z.vtz[id] == nil {
			z.vtz[id] = c
		}
	}
	return z
}

// zoneOf is the zone a TZID names: by its name (IANA, Windows, X-LIC-
// LOCATION...), else guessed from its VTIMEZONE (ical.MatchZone, the
// collection's zone as a hint), else the collection's zone, unknown.
func (z *zoneReader) zoneOf(tzid string, year int) (*time.Location, string) {
	if loc, ok := z.zones.Resolve(tzid); ok {
		return loc, ""
	}
	loc, seen := z.guess[tzid]
	if !seen {
		var ok bool
		if loc, ok = ical.MatchZone(z.vtz[tzid], year, tzid+" "+z.home.String()); !ok {
			loc = nil
		}
		z.guess[tzid] = loc
	}
	if loc == nil {
		return z.home, "unknown"
	}
	return loc, "guessed"
}

func (z *zoneReader) note(state string) {
	if state == "unknown" || state != "" && z.state == "" {
		z.state = state
	}
}

// wall is the wall clock of d, its zone, and whether it floats: a UTC time
// of a series written in UTC is read on UTC's clock, as RFC 5545 repeats
// it (#135); another UTC time (a single event) on the collection's clock,
// the same moment; a floating one kept as written.
func (z *zoneReader) wall(d ical.DateTime) (recur.Civil, *time.Location, bool) {
	c := recur.Civil{Year: d.Year, Month: d.Month, Day: d.Day, Hour: d.Hour, Minute: d.Minute}
	switch {
	case d.UTC && z.utcSeries:
		return c, time.UTC, false
	case d.UTC:
		return wallOf(time.Date(d.Year, d.Month, d.Day, d.Hour, d.Minute, d.Second, 0, time.UTC).In(z.home)), z.home, false
	case d.TZID != "":
		loc, state := z.zoneOf(d.TZID, d.Year)
		z.note(state)
		return c, loc, false
	}
	return c, z.home, true
}

// in is d on the wall clock of loc: a DATE is its day at 00:00.
func (z *zoneReader) in(d ical.DateTime, loc *time.Location) recur.Civil {
	if d.DateOnly {
		return dayOf(d)
	}
	c, from, _ := z.wall(d)
	if from.String() == loc.String() {
		return c
	}
	return wallOf(recur.Instant(c, from).In(loc))
}

// key is the occurrence of a series on t that d names (EXDATE,
// RECURRENCE-ID), on the series' clock: a DATE names that day's (dateKey;
// utc: the series' DTSTART is a UTC time).
func (z *zoneReader) key(d ical.DateTime, t times, utc bool) recur.Civil {
	if d.DateOnly {
		if t.allDay {
			return dayOf(d)
		}
		return dateKey(d, t.start, t.zone(), utc)
	}
	c := z.in(d, t.zone())
	if t.allDay {
		c.Hour, c.Minute = 0, 0
	}
	return c
}

// untilDay turns an UNTIL value into the last day of a series on t: the
// day of the moment on its clock, the day before when that moment comes
// before the time of the series (Google's 125959Z).
func (z *zoneReader) untilDay(t times) func(string) (recur.Civil, error) {
	return func(raw string) (recur.Civil, error) {
		d, err := ical.ParseDateTime(ical.Prop{Value: raw})
		if err != nil {
			return recur.Civil{}, err
		}
		day := dayOf(d)
		if !d.DateOnly {
			c := z.in(d, t.zone())
			day = recur.Civil{Year: c.Year, Month: c.Month, Day: c.Day}
			if !t.allDay && c.Hour*60+c.Minute < t.start.Hour*60+t.start.Minute {
				day = day.AddDays(-1)
			}
		}
		if day.Year < recur.MinYear {
			return recur.Civil{}, recur.ErrCivil
		}
		return day, nil
	}
}

// clip is a one-line text as Orrby shows it: control and hidden format
// characters turned into spaces, trimmed, cut to n characters with "…".
func clip(s string, n int) (string, bool) {
	s = strings.TrimSpace(strings.Map(func(r rune) rune {
		if isHiddenOrControl(r) {
			return ' '
		}
		return r
	}, s))
	if utf8.RuneCountInString(s) <= n {
		return s, false
	}
	return strings.TrimSpace(string([]rune(s)[:n-1])) + "…", true
}

// cutBytes cuts s to at most n bytes, on a character.
func cutBytes(s string, n int) string {
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n]
}

// readFields reads the fields of a VEVENT. A changed occurrence (base set)
// takes the series' title when it has none. sh, for the main component,
// takes what is cut or missing.
func (z *zoneReader) readFields(c *ical.Component, base *fields, sh *calobj.Shape) (fields, error) {
	var f fields
	cut := func(name string, on bool) {
		if on && sh != nil {
			sh.Truncated = append(sh.Truncated, name)
		}
	}
	var was bool
	summary, has := c.Get("SUMMARY")
	f.title, was = clip(summary.Text(), maxTitle)
	cut("title", was && has)
	if f.title == "" {
		switch {
		case base != nil:
			f.title = base.title
		default:
			f.title = untitledTitle
			if sh != nil {
				sh.Untitled = true
			}
		}
	}
	f.place, was = clip(c.Text("LOCATION"), maxPlace)
	cut("place", was)
	f.description = c.Text("DESCRIPTION")
	if !utf8.ValidString(f.description) {
		return f, &calobj.Refusal{Status: 403, Code: "caldav_invalid_data", Element: nsCalDAV + "valid-calendar-data"}
	}
	if len(f.description) > MaxDescription {
		f.description = cutBytes(f.description, MaxDescription)
		cut("description", true)
	}
	f.colour = colourOf(c.Text("COLOR"))
	var err error
	f.times, err = z.readTimes(c, sh)
	return f, err
}

// readTimes reads DTSTART, DTEND or DURATION, as fieldsOf does for an
// import, the zones read as "Fuseaux" of the contract says.
func (z *zoneReader) readTimes(c *ical.Component, sh *calobj.Shape) (times, error) {
	sp, ok := c.Get("DTSTART")
	if !ok {
		return times{}, invalidObject()
	}
	sd, err := ical.ParseDateTime(sp)
	if err != nil {
		return times{}, invalidObject()
	}
	var t times
	loc := z.home
	if sd.DateOnly {
		t.allDay, t.start = true, dayOf(sd)
		if l, ok := recur.LoadZone(c.Text(zoneProp)); ok {
			loc = l
		}
	} else {
		var floating bool
		t.start, loc, floating = z.wall(sd)
		if floating && sh != nil {
			sh.Floating = true
		}
	}
	t.tz = loc.String()
	t.end = t.start
	if ep, ok := c.Get("DTEND"); ok {
		ed, err := ical.ParseDateTime(ep)
		if err != nil {
			return times{}, invalidObject()
		}
		t.end = z.in(ed, loc)
		if t.allDay {
			t.end = recur.Civil{Year: t.end.Year, Month: t.end.Month, Day: t.end.Day}.AddDays(-1)
		}
	} else if dp, ok := c.Get("DURATION"); ok {
		d, err := ical.ParseDuration(dp.Value)
		if err != nil {
			return times{}, invalidObject()
		}
		if t.allDay {
			t.end = t.start.AddDays(max(d.Days, 1) - 1)
		} else {
			t.end = civilOf(naive(t.start).Add(time.Duration(d.Days)*24*time.Hour + d.Clock.Truncate(time.Minute)))
		}
	}
	if naive(t.end).Before(naive(t.start)) {
		t.end = t.start // DTEND on or before the start, as some write it
	}
	for _, c := range []recur.Civil{t.start, t.end} {
		if !inYears(c) {
			return times{}, outOfRange(c.Year < recur.MinYear)
		}
	}
	return t, nil
}

// readRule reads the repeat of the main component m into d: a rule of the
// subset, or the device's rule (foreign) kept as written.
func (z *zoneReader) readRule(m *ical.Component, d *derived) error {
	rules := m.All("RRULE")
	extra := m.Has("RDATE") || m.Has("EXRULE")
	if len(rules) == 0 && !extra {
		return nil
	}
	if len(rules) == 1 && !extra {
		r, err := recur.ParseRRULE(rules[0].Value, d.f.start, z.untilDay(d.f.times))
		switch {
		case err == nil:
			d.rule, d.hasRule = r, true
			d.until = lastDayOf(d.f.start, r)
			return nil
		case errors.Is(err, recur.ErrCivil):
			return outOfRange(true)
		}
	}
	d.foreign = "RDATE"
	if len(rules) > 0 {
		d.foreign = orDefault(rules[0].Value, "RRULE")
		for _, part := range strings.Split(rules[0].Value, ";") {
			if k, v, ok := strings.Cut(part, "="); ok && strings.EqualFold(strings.TrimSpace(k), "UNTIL") {
				if day, err := z.untilDay(d.f.times)(strings.TrimSpace(v)); err == nil {
					d.foreignUntil = day
				}
			}
		}
	}
	return nil
}

// lastDayOf is the last day of a series (repeat_until): its UNTIL day as
// written, or the day of the COUNT-th occurrence (recur.Series.LastDay);
// zero without end.
func lastDayOf(start recur.Civil, r recur.Rule) recur.Civil {
	if r.Count == 0 {
		return r.Until
	}
	last, _ := recur.Series{Start: start, Rule: r}.LastDay()
	return last
}

// orDefault is s, or or when s is empty.
func orDefault(s, or string) string {
	if s == "" {
		return or
	}
	return s
}

// shownProps are the properties of a VEVENT Orrby reads or that carry
// nothing to show: any other is "kept" (other).
var shownProps = map[string]bool{"SUMMARY": true, "LOCATION": true, "DESCRIPTION": true, "COLOR": true,
	"DTSTART": true, "DTEND": true, "DURATION": true, "RRULE": true, "EXDATE": true, "RECURRENCE-ID": true,
	"STATUS": true, zoneProp: true, "UID": true, "DTSTAMP": true, "CREATED": true, "LAST-MODIFIED": true,
	"SEQUENCE": true}

// keptOf lists what the text keeps that Orrby does not show: alarms,
// attendees, attachments, other.
func keptOf(res *calobj.Resource) []string {
	var alarms, attendees, attach, other bool
	for _, c := range res.Cal.Children {
		switch c.Name {
		case "VTIMEZONE":
			continue
		case "VEVENT":
		default:
			other = true
			continue
		}
		for _, p := range c.Props {
			switch {
			case p.Name == "ATTENDEE" || p.Name == "ORGANIZER":
				attendees = true
			case p.Name == "ATTACH":
				attach = true
			case shownProps[p.Name] || strings.HasPrefix(p.Name, "X-WR-"):
			default:
				other = true
			}
		}
		for _, k := range c.Children {
			if k.Name == "VALARM" {
				alarms = true
			} else {
				other = true
			}
		}
	}
	var out []string
	for _, k := range []struct {
		on   bool
		name string
	}{{alarms, "alarms"}, {attendees, "attendees"}, {attach, "attachments"}, {other, "other"}} {
		if k.on {
			out = append(out, k.name)
		}
	}
	return out
}

// deriveEvent draws the columns of an event from its text: its fields, its
// repeat, its exceptions (EXDATE on an occurrence, every RECURRENCE-ID),
// and what Orrby does not show (shape). home is the collection's zone.
// A date out of 1900 to 2999 or a VEVENT without a readable start is a
// *calobj.Refusal; more than MaxExceptionsPerEvent exceptions is
// errTooManyExceptions.
func deriveEvent(res *calobj.Resource, home *time.Location) (derived, error) {
	return deriveEventAs(res, home, false)
}

// deriveEventAs is deriveEvent; legacy reads a series written in UTC as
// 1.13 did, on the collection's clock (home), to find the occurrences
// Orrby keyed then: only the reading again of the rows of 1.13 and of its
// exports uses it (#135).
func deriveEventAs(res *calobj.Resource, home *time.Location, legacy bool) (derived, error) {
	z := newZoneReader(res.Cal, res.Master, home)
	if legacy {
		z.utcSeries = false
	}
	d := derived{uid: res.UID, home: home.String()}
	var err error
	if d.f, err = z.readFields(res.Master, nil, &d.shape); err != nil {
		return derived{}, err
	}
	if err := z.readRule(res.Master, &d); err != nil {
		return derived{}, err
	}
	xs := map[string]exception{}
	add := func(x exception) error {
		if _, ok := xs[x.occurrence]; !ok && len(xs) >= MaxExceptionsPerEvent {
			return errTooManyExceptions
		}
		xs[x.occurrence] = x
		return nil
	}
	utc := startsUTC(res.Master)
	if d.hasRule {
		walk := d.series().rs()
		for _, p := range res.Master.All("EXDATE") {
			list, err := ical.ParseDateTimes(p)
			if err != nil {
				continue
			}
			for _, dt := range list {
				key := z.key(dt, d.f.times, utc)
				if !inYears(key) {
					return derived{}, outOfRange(key.Year < recur.MinYear)
				}
				if !walk.IsOccurrence(key) {
					continue
				}
				if err := add(exception{occurrence: key.String(), cancelled: true, fields: fields{colour: Colours[0]}}); err != nil {
					return derived{}, err
				}
			}
		}
	}
	for _, o := range res.Overrides {
		rp, _ := o.Get("RECURRENCE-ID")
		dt, err := ical.ParseDateTime(rp)
		if err != nil {
			return derived{}, invalidObject()
		}
		key := z.key(dt, d.f.times, utc)
		if !inYears(key) {
			return derived{}, outOfRange(key.Year < recur.MinYear)
		}
		x := exception{occurrence: key.String(), fields: fields{colour: Colours[0]}, updated: stampOf(o, "LAST-MODIFIED")}
		if strings.EqualFold(strings.TrimSpace(o.Text("STATUS")), "CANCELLED") {
			x.cancelled = true
		} else if x.fields, err = z.readFields(o, &d.f, nil); err != nil {
			return derived{}, err
		}
		if err := add(x); err != nil {
			return derived{}, err
		}
	}
	d.xs = sortedExceptions(xs)
	d.shape.Kept = keptOf(res)
	d.shape.Zone = z.state
	d.created, d.updated = stampOf(res.Master, "CREATED"), stampOf(res.Master, "LAST-MODIFIED")
	return d, nil
}

// sortedExceptions are the exceptions of a map, in order of key.
func sortedExceptions(m map[string]exception) []exception {
	out := make([]exception, 0, len(m))
	for _, x := range m {
		out = append(out, x)
	}
	slices.SortFunc(out, func(a, b exception) int { return strings.Compare(a.occurrence, b.occurrence) })
	return out
}

// sameException compares what an exception shows.
func sameException(a, b exception) bool {
	return a.occurrence == b.occurrence && a.cancelled == b.cancelled && (a.cancelled || a.fields == b.fields)
}

// sameRule compares two canonical rules.
func sameRule(a, b recur.Rule) bool {
	return a.Freq == b.Freq && a.Interval == b.Interval && slices.Equal(a.Days, b.Days) && a.Nth == b.Nth &&
		a.NthDay == b.NthDay && a.MonthDay == b.MonthDay && a.Clamp == b.Clamp && a.Count == b.Count &&
		a.Until == b.Until && a.WeekStart == b.WeekStart
}

// sameRepeat compares the repeats of two derived events.
func sameRepeat(a, b derived) bool {
	if a.hasRule != b.hasRule || a.foreign != b.foreign {
		return false
	}
	return !a.hasRule || sameRule(recur.Series{Start: a.f.start, Rule: a.rule}.Canon(),
		recur.Series{Start: b.f.start, Rule: b.rule}.Canon())
}

// setProp writes the property name with value, at the place of the first
// one (added at the end when none): its other parameters kept, those of
// set written, those of drop taken away. The line is written again (Raw
// cleared).
func setProp(c *ical.Component, name, value string, set map[string]string, drop ...string) {
	i := slices.IndexFunc(c.Props, func(p ical.Prop) bool { return p.Name == name })
	p := ical.Prop{Name: name}
	if i >= 0 {
		p = c.Props[i]
	}
	params := map[string][]string{}
	for k, v := range p.Params {
		if _, over := set[k]; !over && !slices.Contains(drop, k) {
			params[k] = v
		}
	}
	for k, v := range set {
		params[k] = []string{v}
	}
	p.Params = params
	if len(params) == 0 {
		p.Params = nil
	}
	p.Value, p.Raw = value, ""
	if i >= 0 {
		c.Props[i] = p
		return
	}
	c.Props = append(c.Props, p)
}

// removeProps takes away every property of these names.
func removeProps(c *ical.Component, names ...string) bool {
	n := len(c.Props)
	c.Props = slices.DeleteFunc(c.Props, func(p ical.Prop) bool { return slices.Contains(names, p.Name) })
	return len(c.Props) != n
}

// setText writes a TEXT property, or takes it away when v is empty.
func setText(c *ical.Component, name, v string, drop ...string) {
	if v == "" {
		removeProps(c, name)
		return
	}
	setProp(c, name, ical.Escape(v), nil, drop...)
}

// form writes a date of the series the way the main DTSTART sp is written:
// a DATE, a UTC moment, its TZID, or floating.
type form struct {
	dateOnly, utc bool
	tzid          string
	loc           *time.Location
}

func formOf(sp ical.Prop, t times) form {
	sd, err := ical.ParseDateTime(sp)
	if err != nil {
		return form{tzid: t.tz, loc: t.zone()}
	}
	return form{dateOnly: sd.DateOnly, utc: sd.UTC, tzid: sd.TZID, loc: t.zone()}
}

// value is c in form f: its value and the parameters to set and drop.
func (f form) value(c recur.Civil) (string, map[string]string, []string) {
	switch {
	case f.dateOnly:
		return ical.Date(c.Year, c.Month, c.Day).Format(), map[string]string{"VALUE": "DATE"}, []string{"TZID"}
	case f.utc:
		return ical.UTC(recur.Instant(c, f.loc)).Format(), nil, []string{"TZID", "VALUE"}
	case f.tzid != "":
		return ical.Local(c.Year, c.Month, c.Day, c.Hour, c.Minute, "").Format(), map[string]string{"TZID": f.tzid},
			[]string{"VALUE"}
	}
	return ical.Local(c.Year, c.Month, c.Day, c.Hour, c.Minute, "").Format(), nil, []string{"TZID", "VALUE"}
}

// durationOf is the DURATION of t.
func durationOf(t times) string {
	if t.allDay {
		return "P" + strconv.Itoa(int(t.span().Hours()/24)+1) + "D"
	}
	m := int(t.span().Minutes())
	switch {
	case m == 0:
		return "PT0S"
	case m%60 == 0:
		return "PT" + strconv.Itoa(m/60) + "H"
	}
	return "PT" + strconv.Itoa(m) + "M"
}

// writeTimes writes the times a on c, whose times were b: a floating time
// stays floating, a TZID that names the zone of a is kept, a UTC time on
// the collection's clock stays UTC; otherwise the IANA name, with its
// VTIMEZONE added to res when missing. A DURATION stays a DURATION.
func (z *zoneReader) writeTimes(res *calobj.Resource, c *ical.Component, b, a times, floating bool) {
	sp, _ := c.Get("DTSTART")
	sd, _ := ical.ParseDateTime(sp)
	home := z.home.String()
	utcOn := home
	if z.utcOn != "" {
		utcOn = z.utcOn
	}
	var f form
	switch {
	case a.allDay:
		f = form{dateOnly: true}
	case floating && !b.allDay && a.tz == home && sd.TZID == "" && !sd.UTC:
		f = form{loc: z.home}
	case !sd.DateOnly && sd.TZID != "" && z.sameZone(sd.TZID, sd.Year, a.tz):
		f = form{tzid: sd.TZID, loc: a.zone()}
	case !sd.DateOnly && sd.UTC && (!z.toZone || c != res.Master) && a.tz == utcOn:
		// A UTC time on the clock it is read on stays UTC: the collection's
		// for an event alone, UTC's for a series written in UTC (#135), not
		// TZID=UTC.
		f = form{utc: true, loc: a.zone()}
	default:
		f = form{tzid: a.tz, loc: a.zone()}
		addZone(res, a)
	}
	v, set, drop := f.value(a.start)
	setProp(c, "DTSTART", v, set, drop...)
	hasEnd := c.Has("DTEND")
	switch {
	case !hasEnd && c.Has("DURATION"):
		setProp(c, "DURATION", durationOf(a), nil)
	case !hasEnd && a.end == a.start:
	default:
		end := a.end
		if a.allDay {
			end = end.AddDays(1)
		}
		v, set, drop := f.value(end)
		setProp(c, "DTEND", v, set, drop...)
	}
	if a.allDay {
		read := home
		if l, ok := recur.LoadZone(c.Text(zoneProp)); ok {
			read = l.String()
		}
		if read != a.tz {
			setText(c, zoneProp, a.tz)
		}
	}
}

// sameZone reports a TZID read as the zone tz.
func (z *zoneReader) sameZone(tzid string, year int, tz string) bool {
	loc, _ := z.zoneOf(tzid, year)
	return loc.String() == tz
}

// addZone adds the VTIMEZONE of the zone of t to res when none bears its
// name.
func addZone(res *calobj.Resource, t times) {
	for _, c := range res.Cal.Children {
		if c.Name == "VTIMEZONE" && c.Text("TZID") == t.tz {
			return
		}
	}
	loc, ok := recur.LoadZone(t.tz)
	if !ok || t.tz == "UTC" {
		return
	}
	var b bytes.Buffer
	w := ical.NewWriter(&b)
	w.Begin("VCALENDAR")
	ical.WriteZone(w, loc, t.start.Year, min(t.start.Year+zoneYears, recur.MaxYear))
	w.End("VCALENDAR")
	if w.Flush() != nil {
		return
	}
	cal, err := ical.Parse(context.Background(), &b)
	if err != nil || len(cal.Children) != 1 {
		return
	}
	res.Cal.Children = slices.Insert(res.Cal.Children, 0, cal.Children[0])
}

// touch marks c as written again now: LAST-MODIFIED and DTSTAMP, and
// SEQUENCE one higher when the times or the repeat changed (never added).
func touch(c *ical.Component, stamp string, timing bool) {
	setProp(c, "LAST-MODIFIED", stamp, nil)
	setProp(c, "DTSTAMP", stamp, nil)
	if p, ok := c.Get("SEQUENCE"); ok && timing {
		n, err := strconv.Atoi(strings.TrimSpace(p.Value))
		if err == nil {
			setProp(c, "SEQUENCE", strconv.Itoa(n+1), nil)
		}
	}
}

// mergeFields writes on c the fields of a that differ from b, and reports
// whether it wrote and whether the times changed.
func (z *zoneReader) mergeFields(res *calobj.Resource, c *ical.Component, b, a fields, floating bool) (bool, bool) {
	changed, timing := false, false
	if a.title != b.title {
		setText(c, "SUMMARY", a.title)
		changed = true
	}
	if a.place != b.place {
		setText(c, "LOCATION", a.place)
		changed = true
	}
	if a.description != b.description {
		// Outlook shows X-ALT-DESC (HTML) over DESCRIPTION: the old one
		// would stay on its screen.
		setText(c, "DESCRIPTION", a.description, "ALTREP")
		removeProps(c, "X-ALT-DESC")
		changed = true
	}
	if a.colour != b.colour {
		setColour(c, a.colour)
		changed = true
	}
	if a.times != b.times {
		z.writeTimes(res, c, b.times, a.times, floating)
		changed, timing = true, true
	}
	return changed, timing
}

// untilValue is the UNTIL of a series on t that ends on day: a DATE over
// whole days, the end of the day on a floating clock, or that moment in
// UTC as the RFC asks of a start with a zone.
func untilValue(t times, day recur.Civil, floating bool) string {
	last := recur.Civil{Year: day.Year, Month: day.Month, Day: day.Day, Hour: 23, Minute: 59}
	switch {
	case t.allDay:
		return ical.Date(day.Year, day.Month, day.Day).Format()
	case floating:
		return fmt.Sprintf("%04d%02d%02dT235959", day.Year, int(day.Month), day.Day)
	}
	return ical.UTC(recur.Instant(last, t.zone()).Add(59 * time.Second)).Format()
}

// setRule writes the repeat of a on the main component m: one RRULE from
// the rule (RDATE and EXRULE of a device's rule replaced go), or none. keep,
// when set, is the UNTIL to write as it is (keptUntil).
func setRule(m *ical.Component, a derived, floating bool, keep string) {
	removeProps(m, "RDATE", "EXRULE")
	if !a.hasRule {
		removeProps(m, "RRULE")
		return
	}
	r := recur.Series{Start: a.f.start, Rule: a.rule}.Canon()
	u := ""
	if r.Until != (recur.Civil{}) {
		u = untilValue(a.f.times, r.Until, floating)
		if keep != "" {
			u = keep
		}
	}
	first := true
	m.Props = slices.DeleteFunc(m.Props, func(p ical.Prop) bool {
		if p.Name != "RRULE" {
			return false
		}
		keep := first
		first = false
		return !keep
	})
	setProp(m, "RRULE", r.RRULE(u), nil)
}

// overrideAt is the component of res changed on its own at key, nil when
// none.
func (z *zoneReader) overrideAt(res *calobj.Resource, t times, key recur.Civil) *ical.Component {
	for _, o := range res.Overrides {
		rp, _ := o.Get("RECURRENCE-ID")
		if dt, err := ical.ParseDateTime(rp); err == nil && z.key(dt, t, startsUTC(res.Master)) == key {
			return o
		}
	}
	return nil
}

// removeOverride takes the component o away from res.
func removeOverride(res *calobj.Resource, o *ical.Component) {
	res.Cal.Children = slices.DeleteFunc(res.Cal.Children, func(c *ical.Component) bool { return c == o })
	res.Overrides = slices.DeleteFunc(res.Overrides, func(c *ical.Component) bool { return c == o })
}

// mergeEvent applies a change made in Orrby to the text res: before is
// what the text gives (deriveEvent), after what the change asks. Only the
// properties whose drawn value changes are written again, at their place;
// every other line stays as written (VALARM, ATTENDEE, X-*, unknown
// properties and components). home is the collection's zone, now the
// moment of the change. res is changed in place and returned.
func mergeEvent(res *calobj.Resource, before, after derived, home *time.Location, now time.Time) (*calobj.Resource, error) {
	z := newZoneReader(res.Cal, res.Master, home)
	m := res.Master
	stamp := ical.UTC(now).Format()
	floating := before.shape.Floating
	// The form of the DTSTART the keys of the exceptions were read with:
	// mergeFields may write it again (a new zone is no longer UTC).
	wasUTC := startsUTC(m)
	// What it keeps of its UNTIL: the same instant (keptUntil).
	keepRaw := ""
	if day, raw, ok := keptUntil(res, before, after, home); ok && after.rule.Until == day {
		keepRaw = raw
	}
	// Orrby never writes a series in UTC on another zone's clock (#135): a
	// repeat added to an event alone written in UTC writes its times in the
	// zone of the form, with its VTIMEZONE, even when they do not change; so
	// does a series written in UTC moved to another zone. One that stays in
	// UTC reads its UTC times on UTC's clock; so does an event alone given a
	// repeat in a form whose zone is UTC (a calendar on UTC's clock): its Z
	// stays, since a TZID=UTC would need a VTIMEZONE (RFC 5545, 3.2.19) that
	// addZone does not write, and a Z is the same clock.
	repeats := after.series().repeats() || after.foreign != ""
	utcSeries := wasUTC && repeats && !after.f.allDay && after.f.tz == "UTC"
	z.toZone = wasUTC && repeats && !utcSeries
	if utcSeries {
		z.utcOn = "UTC"
	}
	changed, timing := z.mergeFields(res, m, before.f, after.f, floating)
	if z.toZone && !after.f.allDay && before.f.times == after.f.times {
		z.writeTimes(res, m, before.f.times, after.f.times, floating)
		changed, timing = true, true
	}
	z.toZone = false
	// A new zone, or whole days, moves what UNTIL and the exceptions name
	// as moments: they are written again in the new form.
	moved := before.f.tz != after.f.tz || before.f.allDay != after.f.allDay
	if !sameRepeat(before, after) || moved && after.hasRule && after.rule.Until != (recur.Civil{}) {
		setRule(m, after, floating && after.f.tz == z.home.String(), keepRaw)
		changed, timing = true, true
	}
	shift, keeps := keptKeys(before, after)
	if !keeps {
		// Another start, all day or rule: the exceptions keyed on the old
		// starts go, as their rows do.
		dropped := removeProps(m, "EXDATE")
		for _, o := range slices.Clone(res.Overrides) {
			removeOverride(res, o)
			dropped = true
		}
		if dropped {
			changed, timing = true, true
		}
	} else {
		if moved {
			z.rekey(res, before.f.times, after.f.times, wasUTC, shift)
		}
		sp, _ := m.Get("DTSTART")
		mainForm := formOf(sp, after.f.times)
		was := map[string]exception{}
		for _, x := range movedKeys(before.xs, shift) {
			was[x.occurrence] = x
		}
		for _, a := range after.xs {
			if b, ok := was[a.occurrence]; ok && sameException(a, b) {
				continue
			}
			key, err := recur.ParseStored(a.occurrence)
			if err != nil {
				return nil, err
			}
			// rekey wrote the RECURRENCE-IDs on the clock of after.
			keyed := before.f.times
			if moved {
				keyed = after.f.times
			}
			o := z.overrideAt(res, keyed, key)
			switch {
			case a.cancelled:
				if o != nil {
					removeOverride(res, o)
				}
				v, set, drop := mainForm.value(key)
				m.Props = append(m.Props, ical.Prop{Name: "EXDATE"})
				setPropAt(m, len(m.Props)-1, v, set, drop)
				changed, timing = true, true
			case o != nil:
				cur, err := z.readFields(o, &before.f, nil)
				if err != nil {
					return nil, err
				}
				if ch, tm := z.mergeFields(res, o, cur, a.fields, floating); ch {
					touch(o, stamp, tm)
				}
			default:
				res.Cal.Children = append(res.Cal.Children, z.newOverride(res, before, a, key, mainForm, stamp))
				res.Overrides = append(res.Overrides, res.Cal.Children[len(res.Cal.Children)-1])
			}
		}
	}
	if changed {
		touch(m, stamp, timing)
	}
	return res, nil
}

// rekey writes the EXDATE and RECURRENCE-ID of res, read on the clock of
// before, in the form of the main DTSTART on the clock of after: the same
// occurrences, keyed on the wall clock of the series. utc is whether the
// DTSTART was a UTC time before the change: it is the form the keys were
// read in (dateKey), while the DTSTART now holds the new one. shift moves
// each key on the wall clock (keptKeys): a series on UTC's clock moved to
// another zone keeps the same occurrences, read on the new clock.
func (z *zoneReader) rekey(res *calobj.Resource, before, after times, utc bool, shift time.Duration) {
	m := res.Master
	sp, _ := m.Get("DTSTART")
	f := formOf(sp, after)
	for i, p := range m.Props {
		if p.Name != "EXDATE" {
			continue
		}
		list, err := ical.ParseDateTimes(p)
		if err != nil || len(list) == 0 {
			continue
		}
		vals := make([]string, 0, len(list))
		var set map[string]string
		var drop []string
		for _, dt := range list {
			var v string
			v, set, drop = f.value(civilOf(naive(z.key(dt, before, utc)).Add(shift)))
			vals = append(vals, v)
		}
		setPropAt(m, i, strings.Join(vals, ","), set, drop)
	}
	for _, o := range res.Overrides {
		i := slices.IndexFunc(o.Props, func(p ical.Prop) bool { return p.Name == "RECURRENCE-ID" })
		if dt, err := ical.ParseDateTime(o.Props[i]); err == nil {
			v, set, drop := f.value(civilOf(naive(z.key(dt, before, utc)).Add(shift)))
			setPropAt(o, i, v, set, drop)
		}
	}
}

// setPropAt is setProp on the i-th property.
func setPropAt(c *ical.Component, i int, value string, set map[string]string, drop []string) {
	tmp := &ical.Component{Props: []ical.Prop{c.Props[i]}}
	setProp(tmp, c.Props[i].Name, value, set, drop...)
	c.Props[i] = tmp.Props[0]
}

// newOverride is the component of an occurrence changed on its own in
// Orrby: UID, RECURRENCE-ID in the form of the main DTSTART, DTSTAMP and
// its fields.
func (z *zoneReader) newOverride(res *calobj.Resource, before derived, a exception, key recur.Civil, f form, stamp string) *ical.Component {
	c := &ical.Component{Name: "VEVENT"}
	v, set, drop := f.value(key)
	c.Props = append(c.Props, ical.Prop{Name: "UID", Value: ical.Escape(res.UID)}, ical.Prop{Name: "DTSTAMP", Value: stamp},
		ical.Prop{Name: "RECURRENCE-ID"})
	setPropAt(c, 2, v, set, drop)
	for _, name := range []string{"DTSTART", "DTEND", "DURATION", zoneProp} {
		if p, ok := res.Master.Get(name); ok {
			p.Raw = ""
			c.Props = append(c.Props, p)
		}
	}
	z.writeTimes(res, c, before.f.at(key), a.times, before.shape.Floating)
	setText(c, "SUMMARY", a.title)
	setText(c, "LOCATION", a.place)
	setText(c, "DESCRIPTION", a.description)
	setColour(c, a.colour)
	setProp(c, "LAST-MODIFIED", stamp, nil)
	return c
}

// generate is the text of an event written in Orrby (no text kept), from
// its columns: one VCALENDAR, the same every time (DTSTAMP is its last
// change, its zone written from its first year to its last, or ten years
// on), so that its ETag, drawn from its revision, keeps meaning one text.
func generate(e event, xs []exception) []byte {
	var b bytes.Buffer
	w := ical.NewWriter(&b)
	w.Begin("VCALENDAR")
	w.Line("VERSION", "2.0")
	w.Line("PRODID", prodID)
	w.Line("CALSCALE", "GREGORIAN")
	x := exported{e: e, uid: e.uid, xs: xs}
	writeZones(w, []exported{x}, time.Time{})
	writeEvent(w, x, time.UnixMilli(e.updated))
	w.End("VCALENDAR")
	_ = w.Flush() // a bytes.Buffer does not fail
	return b.Bytes()
}

// setColour writes the COLOR of c, or takes it away for "" (the
// calendar's colour, 1.9.0).
func setColour(c *ical.Component, colour string) {
	if colour == "" {
		removeProps(c, "COLOR")
		return
	}
	setProp(c, "COLOR", colourOut(colour), nil)
}
