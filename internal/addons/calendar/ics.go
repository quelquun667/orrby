package calendar

import (
	"context"
	"io"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/quelquun667/orrby/internal/addon/dataport"
	"github.com/quelquun667/orrby/internal/addon/ical"
	"github.com/quelquun667/orrby/internal/addon/recur"
)

// The iCalendar mapping of events, both ways, without database nor HTTP:
// what writeICS writes, readICS reads back as the same events (the round
// trip of TestICSRoundTrip).

// prodID names Orrby in the files it writes.
const prodID = "-//Orrby//Calendar//EN"

// maxUID is the longest identifier kept, in bytes.
const maxUID = 255

// zoneProp keeps the zone of an event over whole days, which a DATE value
// does not carry; other applications ignore it.
const zoneProp = "X-ORRBY-TZ"

// zoneYears is how far past this year the zone of a series without end is
// written.
const zoneYears = 10

// colourCSS is the CSS colour name (RFC 7986 COLOR) of the colours whose
// name is not one.
var colourCSS = map[string]string{"amber": "orange"}

// colourOf is the Orrby colour of a COLOR value: the palette's names, a few
// near ones, "" (the calendar's) for none, and the first colour for
// anything else.
func colourOf(v string) string {
	v = strings.ToLower(strings.TrimSpace(v))
	switch v {
	case "":
		// No COLOR: the calendar's colour (1.9.0).
		return ""
	case "orange", "gold", "yellow":
		return "amber"
	case "gray", "silver":
		return "grey"
	case "purple":
		return "violet"
	}
	if validColour(v) {
		return v
	}
	return Colours[0]
}

func colourOut(c string) string {
	if css, ok := colourCSS[c]; ok {
		return css
	}
	return c
}

// exported is an event with its identifier as kept (uid, "" when none) and
// its occurrences changed or deleted on their own.
type exported struct {
	e   event
	uid string
	xs  []exception
}

// identity is the UID of an event: its own uid, or "<id>@orrby", stable on
// this server.
func identity(e event, uid string) string {
	if uid != "" {
		return uid
	}
	return strconv.FormatInt(e.id, 10) + "@orrby"
}

// value is c as a DATE (allDay) or a DATE-TIME on the wall clock of tz.
func value(c recur.Civil, allDay bool, tz string) ical.DateTime {
	if allDay {
		return ical.Date(c.Year, c.Month, c.Day)
	}
	return ical.Local(c.Year, c.Month, c.Day, c.Hour, c.Minute, tz)
}

func put(w *ical.Writer, name string, d ical.DateTime) { w.Line(name, d.Format(), d.Params()...) }

// writeICS writes the events of list as a VCALENDAR: a VTIMEZONE for every
// zone a time uses, over the years it is used, then a VEVENT per event,
// with its repeat (RRULE), its deleted occurrences (EXDATE), and a VEVENT
// per changed occurrence (RECURRENCE-ID).
func writeICS(out io.Writer, list []exported, now time.Time) error {
	w := ical.NewWriter(out)
	w.Begin("VCALENDAR")
	w.Line("VERSION", "2.0")
	w.Line("PRODID", prodID)
	w.Line("CALSCALE", "GREGORIAN")
	w.Line("METHOD", "PUBLISH")
	writeZones(w, list, now)
	for _, x := range list {
		writeEvent(w, x, now)
	}
	w.End("VCALENDAR")
	return w.Flush()
}

// writeZones writes a VTIMEZONE for every zone a time of list uses, over
// the years it is used; a series without end up to ten years past now (or
// its start when now is zero).
func writeZones(w *ical.Writer, list []exported, now time.Time) {
	years := map[string][2]int{}
	note := func(tz string, ys ...int) {
		r, ok := years[tz]
		for _, y := range ys {
			if !ok {
				r, ok = [2]int{y, y}, true
			}
			r[0], r[1] = min(r[0], y), max(r[1], y)
		}
		years[tz] = r
	}
	for _, x := range list {
		s := x.e.series()
		if !x.e.allDay {
			note(x.e.tz, x.e.start.Year, x.e.end.Year)
			switch {
			case s.repeats() && s.hasEnd():
				note(x.e.tz, s.until.Year)
			case s.repeats():
				note(x.e.tz, max(now.Year(), x.e.start.Year)+zoneYears)
			}
		}
		for _, xc := range x.xs {
			if !xc.cancelled && !xc.allDay {
				note(xc.tz, xc.start.Year, xc.end.Year)
			}
		}
	}
	names := make([]string, 0, len(years))
	for tz := range years {
		names = append(names, tz)
	}
	slices.Sort(names)
	for _, tz := range names {
		if loc, ok := recur.LoadZone(tz); ok {
			ical.WriteZone(w, loc, years[tz][0], min(years[tz][1], recur.MaxYear))
		}
	}
}

// ruleValue is the RRULE of a repeating event: its rule, canonical, its
// last day written as UNTIL (a DATE over whole days, else the end of the
// day in UTC).
func ruleValue(e event) string {
	r := recur.Series{Start: e.start, Rule: e.rule}.Canon()
	if !e.hasRule {
		r = recur.Series{Start: e.start, Rule: recur.LegacyRule(e.repeat, e.until)}.Canon()
	}
	simple := recur.Series{Start: e.start, Rule: recur.LegacyRule(r.Freq, r.Until)}.Canon()
	if sameRule(r, simple) {
		// A rule the pages before 1.6 could write keeps the line Orrby
		// wrote for it then (ical.SimpleRule): the same text, read back as
		// the same rule.
		var until *ical.DateTime
		if s := e.series(); s.hasEnd() {
			u := ical.Date(s.until.Year, s.until.Month, s.until.Day)
			if !e.allDay {
				last := recur.Civil{Year: s.until.Year, Month: s.until.Month, Day: s.until.Day, Hour: 23, Minute: 59}
				u = ical.UTC(recur.Instant(last, e.zone()).Add(59 * time.Second))
			}
			until = &u
		}
		return ical.SimpleRule(strings.ToUpper(string(r.Freq)), e.start.Month, e.start.Day, until)
	}
	u := ""
	if r.Until != (recur.Civil{}) {
		u = untilValue(e.times, r.Until, false)
	}
	return r.RRULE(u)
}

func writeICSFields(w *ical.Writer, f fields) {
	w.Text("SUMMARY", f.title)
	w.Text("LOCATION", f.place)
	w.Text("DESCRIPTION", f.description)
	if f.colour != "" {
		// "": the calendar's colour (1.9.0).
		w.Line("COLOR", colourOut(f.colour))
	}
}

func writeTimes(w *ical.Writer, t times) {
	if t.allDay {
		put(w, "DTSTART", value(t.start, true, ""))
		put(w, "DTEND", value(t.end.AddDays(1), true, ""))
		w.Text(zoneProp, t.tz)
		return
	}
	put(w, "DTSTART", value(t.start, false, t.tz))
	put(w, "DTEND", value(t.end, false, t.tz))
}

func writeEvent(w *ical.Writer, x exported, now time.Time) {
	e, s := x.e, x.e.series()
	uid := identity(e, x.uid)
	w.Begin("VEVENT")
	w.Text("UID", uid)
	put(w, "DTSTAMP", ical.UTC(now))
	put(w, "CREATED", ical.UTC(time.UnixMilli(e.created)))
	put(w, "LAST-MODIFIED", ical.UTC(time.UnixMilli(e.updated)))
	writeTimes(w, e.times)
	if s.repeats() {
		w.Line("RRULE", ruleValue(e))
	}
	writeICSFields(w, e.fields)
	var moved []exception
	for _, xc := range x.xs {
		key, err := recur.ParseStored(xc.occurrence)
		if err != nil || !s.repeats() || s.ended(key) {
			continue
		}
		if xc.cancelled {
			put(w, "EXDATE", value(key, e.allDay, e.tz))
			continue
		}
		moved = append(moved, xc)
	}
	w.End("VEVENT")
	for _, xc := range moved {
		key, _ := recur.ParseStored(xc.occurrence)
		w.Begin("VEVENT")
		w.Text("UID", uid)
		put(w, "DTSTAMP", ical.UTC(now))
		put(w, "LAST-MODIFIED", ical.UTC(time.UnixMilli(xc.updated)))
		put(w, "RECURRENCE-ID", value(key, e.allDay, e.tz))
		writeTimes(w, xc.times)
		writeICSFields(w, xc.fields)
		w.End("VEVENT")
	}
}

// incoming is an event read from a file.
type incoming struct {
	uid, name string
	f         fields
	repeat    recur.Repeat
	until     recur.Civil
	// xs are its occurrences deleted or changed on their own, by key.
	xs               map[string]exception
	created, updated int64 // Unix ms, 0 when the file does not say
	lost             []string
	// utc reports a series whose DTSTART is a UTC time (dateKey).
	utc bool
}

// series is the repeat of in on its times.
func (in *incoming) series() series {
	return series{times: in.f.times, repeat: in.repeat, anchorDay: in.f.start.Day, anchorMonth: in.f.start.Month,
		until: in.until}
}

func (in *incoming) lose(what string) {
	if !slices.Contains(in.lost, what) {
		in.lost = append(in.lost, what)
	}
}

// icsFile is what readICS found: the events in the order of the file, one
// per identifier, and those skipped. total counts the distinct events past
// those kept (keepAtMost).
type icsFile struct {
	items   []*incoming
	skipped []dataport.Skipped
	// more counts the skipped elements past dataport.MaxListed.
	more  int
	total int
}

// skip lists an element not imported: past dataport.MaxListed it is only
// counted, so a file of small broken events costs no memory per event.
func (f *icsFile) skip(name, reason string) {
	if len(f.skipped) >= dataport.MaxListed {
		f.more++
		return
	}
	f.skipped = append(f.skipped, dataport.Skipped{Name: dataport.Name(name), Reason: reason})
}

// zoneCtx reads the times of a file: its VTIMEZONEs by TZID and the zone of
// a time without one (X-WR-TIMEZONE, else UTC).
type zoneCtx struct {
	zones    *ical.Zones
	fallback *time.Location
}

// wallOf is the wall clock reading of t in its own zone.
func wallOf(t time.Time) recur.Civil {
	return recur.Civil{Year: t.Year(), Month: t.Month(), Day: t.Day(), Hour: t.Hour(), Minute: t.Minute()}
}

func dayOf(d ical.DateTime) recur.Civil { return recur.Civil{Year: d.Year, Month: d.Month, Day: d.Day} }

// wall is the wall clock of d in the zone it names, and that zone; known
// is false for a TZID no zone answers to, read in the fallback zone.
func (z zoneCtx) wall(d ical.DateTime) (c recur.Civil, loc *time.Location, known bool) {
	c = recur.Civil{Year: d.Year, Month: d.Month, Day: d.Day, Hour: d.Hour, Minute: d.Minute}
	switch {
	case d.UTC:
		return wallOf(time.Date(d.Year, d.Month, d.Day, d.Hour, d.Minute, 0, 0, time.UTC).In(z.fallback)), z.fallback, true
	case d.TZID != "":
		if loc, ok := z.zones.Resolve(d.TZID); ok {
			return c, loc, true
		}
		return c, z.fallback, false
	}
	return c, z.fallback, true
}

// in is d on the wall clock of loc: a DATE is its day at 00:00.
func (z zoneCtx) in(d ical.DateTime, loc *time.Location) recur.Civil {
	if d.DateOnly {
		return dayOf(d)
	}
	c, from, _ := z.wall(d)
	if from.String() == loc.String() {
		return c
	}
	return wallOf(recur.Instant(c, from).In(loc))
}

// key is the occurrence of the series of in that d names (EXDATE,
// RECURRENCE-ID): a DATE names the occurrence of that day (dateKey).
func (z zoneCtx) key(d ical.DateTime, in *incoming) recur.Civil {
	t := in.f.times
	if d.DateOnly {
		if t.allDay {
			return dayOf(d)
		}
		return dateKey(d, t.start, t.zone(), in.utc)
	}
	c := z.in(d, t.zone())
	if t.allDay {
		c.Hour, c.Minute = 0, 0
	}
	return c
}

// startsUTC reports a VEVENT whose DTSTART is a UTC time.
func startsUTC(c *ical.Component) bool {
	p, ok := c.Get("DTSTART")
	if !ok {
		return false
	}
	d, err := ical.ParseDateTime(p)
	return err == nil && d.UTC
}

// repeatsText reports a component that repeats by its text: an RRULE, an
// RDATE or an EXRULE. A series whose DTSTART is a UTC time and that
// repeats so (startsUTC) repeats on UTC's clock (RFC 5545, 3.3.5 and
// 3.8.5.3): the same UTC time all year.
func repeatsText(c *ical.Component) bool {
	return c.Has("RRULE") || c.Has("RDATE") || c.Has("EXRULE")
}

// dateKey is the occurrence a DATE (EXDATE, RECURRENCE-ID) names on a
// series with a time that starts at start on loc's clock: the occurrence of
// that day, at the time of the series (#74). On a series written in UTC
// (utc), the day is UTC's, as the device counts it, while the series is
// read on loc's clock: 23:30Z on 4 January is 00:30 on the 5th in Paris,
// so there the DATE 20270104 names the occurrence of the 5th. Since #135
// such a series with a rule is read on UTC's clock (loc is UTC): the shift
// is nil, the DATE names the UTC day's occurrence as before.
func dateKey(d ical.DateTime, start recur.Civil, loc *time.Location, utc bool) recur.Civil {
	c := recur.Civil{Year: d.Year, Month: d.Month, Day: d.Day, Hour: start.Hour, Minute: start.Minute}
	if utc {
		u := recur.Instant(start, loc).UTC()
		shift := time.Date(start.Year, start.Month, start.Day, 0, 0, 0, 0, time.UTC).
			Sub(time.Date(u.Year(), u.Month(), u.Day(), 0, 0, 0, 0, time.UTC))
		c = c.AddDays(int(shift / (24 * time.Hour)))
	}
	return c
}

// isHiddenOrControl reports a character a one-line field does not keep.
func isHiddenOrControl(r rune) bool { return unicode.IsControl(r) || isHiddenFormat(r) }

// cleanLine is a one-line text of a file as Orrby keeps it: line breaks
// and tabs become spaces, invisible format characters go, and the result is
// trimmed; why is the reason to skip the event ("" when it is kept).
func cleanLine(s string, n int, required bool) (string, string) {
	if !utf8.ValidString(s) {
		return "", dataport.Invalid
	}
	s = strings.TrimSpace(strings.Map(func(r rune) rune {
		switch {
		case unicode.IsControl(r):
			return ' '
		case isHiddenOrControl(r):
			return -1
		}
		return r
	}, s))
	switch {
	case s == "" && required:
		return "", dataport.Empty
	case utf8.RuneCountInString(s) > n:
		return "", dataport.TooLarge
	}
	return s, ""
}

// stampOf is a CREATED or LAST-MODIFIED value in Unix ms, 0 when absent.
func stampOf(c *ical.Component, name string) int64 {
	p, ok := c.Get(name)
	if !ok {
		return 0
	}
	d, err := ical.ParseDateTime(p)
	if err != nil || d.DateOnly {
		return 0
	}
	return time.Date(d.Year, d.Month, d.Day, d.Hour, d.Minute, d.Second, 0, time.UTC).UnixMilli()
}

// inYears reports a time whose years Orrby takes.
func inYears(c recur.Civil) bool { return c.Year >= recur.MinYear && c.Year <= recur.MaxYear }

// fieldsOf reads the fields of a VEVENT: its title (base's when it has
// none, for a changed occurrence), place, description, colour and times.
// allDayTZ is the zone of an event over whole days. why is the reason to
// skip it.
func (z zoneCtx) fieldsOf(c *ical.Component, base *fields, in *incoming) (f fields, why string) {
	summary, ok := c.Get("SUMMARY")
	if !ok && base != nil {
		f.title = base.title
	} else if f.title, why = cleanLine(summary.Text(), maxTitle, true); why != "" {
		return f, why
	}
	if f.place, why = cleanLine(c.Text("LOCATION"), maxPlace, false); why != "" {
		return f, why
	}
	f.description = c.Text("DESCRIPTION")
	switch {
	case !utf8.ValidString(f.description):
		return f, dataport.Invalid
	case len(f.description) > MaxDescription:
		return f, dataport.TooLarge
	}
	f.colour = colourOf(c.Text("COLOR"))
	sp, ok := c.Get("DTSTART")
	if !ok {
		return f, dataport.Invalid
	}
	sd, err := ical.ParseDateTime(sp)
	if err != nil {
		return f, dataport.Invalid
	}
	t := &f.times
	if sd.DateOnly {
		t.allDay, t.start, t.tz = true, dayOf(sd), z.fallback.String()
		if loc, ok := recur.LoadZone(c.Text(zoneProp)); ok {
			t.tz = loc.String()
		}
	} else {
		var loc *time.Location
		var known bool
		t.start, loc, known = z.wall(sd)
		t.tz = loc.String()
		if !known {
			in.lose(dataport.LostTimezone)
		}
	}
	loc := t.zone()
	t.end = t.start
	if ep, ok := c.Get("DTEND"); ok {
		ed, err := ical.ParseDateTime(ep)
		if err != nil {
			return f, dataport.Invalid
		}
		t.end = z.in(ed, loc)
		if t.allDay {
			t.end = recur.Civil{Year: t.end.Year, Month: t.end.Month, Day: t.end.Day}.AddDays(-1)
			if naive(t.end).Before(naive(t.start)) {
				t.end = t.start // DTEND on the start day, as some write it
			}
		}
	} else if dp, ok := c.Get("DURATION"); ok {
		d, err := ical.ParseDuration(dp.Value)
		if err != nil {
			return f, dataport.Invalid
		}
		if t.allDay {
			t.end = t.start.AddDays(max(d.Days, 1) - 1)
		} else {
			t.end = civilOf(naive(t.start).Add(time.Duration(d.Days)*24*time.Hour + d.Clock.Truncate(time.Minute)))
		}
	}
	if !inYears(t.start) || !inYears(t.end) {
		return f, dataport.Invalid
	}
	if field, _ := checkTimes(*t); field != "" {
		return f, dataport.Invalid
	}
	return f, ""
}

// lastOf is the day of the count-th occurrence of the series of in, the
// zero Civil when it falls past the years allowed.
func lastOf(in *incoming, count int) recur.Civil {
	s := in.f.start
	n := count - 1
	var c recur.Civil
	switch in.repeat {
	case recur.Daily:
		c = s.AddDays(n)
	case recur.Weekly:
		c = s.AddDays(7 * n)
	case recur.Monthly:
		m := int(s.Month) - 1 + n
		y, mon := s.Year+m/12, time.Month(m%12+1)
		if y > recur.MaxYear {
			return recur.Civil{}
		}
		c = recur.Civil{Year: y, Month: mon, Day: min(s.Day, recur.DaysIn(y, mon))}
	case recur.Yearly:
		y := s.Year + n
		if y > recur.MaxYear {
			return recur.Civil{}
		}
		c = recur.Civil{Year: y, Month: s.Month, Day: min(s.Day, recur.DaysIn(y, s.Month))}
	}
	if c.Year > recur.MaxYear {
		return recur.Civil{}
	}
	return recur.Civil{Year: c.Year, Month: c.Month, Day: c.Day}
}

// untilOf is the last day of the series of in that UNTIL names: the day of
// the moment on the wall clock of the event, the day before when that
// moment comes before the time of the occurrence of its day.
func (z zoneCtx) untilOf(u ical.DateTime, in *incoming) recur.Civil {
	if u.DateOnly {
		return dayOf(u)
	}
	t := in.f.times
	c := z.in(u, t.zone())
	day := recur.Civil{Year: c.Year, Month: c.Month, Day: c.Day}
	if !t.allDay && c.Hour*60+c.Minute < t.start.Hour*60+t.start.Minute {
		day = day.AddDays(-1)
	}
	return day
}

// eventOf reads a VEVENT that is not a changed occurrence; why is the
// reason to skip it.
func (z zoneCtx) eventOf(c *ical.Component) (*incoming, string) {
	in := &incoming{uid: strings.TrimSpace(c.Text("UID")), name: c.Text("SUMMARY"), xs: map[string]exception{}}
	if len(in.uid) > maxUID || !utf8.ValidString(in.uid) || strings.ContainsFunc(in.uid, unicode.IsControl) {
		return in, dataport.Invalid
	}
	var why string
	if in.f, why = z.fieldsOf(c, nil, in); why != "" {
		return in, why
	}
	in.utc = startsUTC(c)
	in.repeat = recur.Once
	if rules := c.All("RRULE"); len(rules) > 0 {
		r, err := ical.ParseRule(rules[0].Value)
		freq := ""
		if err == nil {
			freq = r.Simple(naive(in.f.start))
		}
		if freq == "" || len(rules) > 1 || r.SkipsShortMonths(naive(in.f.start)) {
			in.lose(dataport.LostRepeat)
		}
		if freq != "" {
			in.repeat = recur.Repeat(strings.ToLower(freq))
			switch {
			case r.Until != nil:
				in.until = z.untilOf(*r.Until, in)
				if in.until.Year > recur.MaxYear { // UNTIL=99991231: the series ends with the years Orrby takes
					in.until = recur.Civil{Year: recur.MaxYear, Month: time.December, Day: 31}
					in.lose(dataport.LostRepeat)
				}
			case r.Count > 0:
				in.until = lastOf(in, r.Count)
			}
			if in.until != (recur.Civil{}) && in.until.Date() < in.f.start.Date() {
				in.repeat, in.until = recur.Once, recur.Civil{}
			}
		}
	}
	if c.Has("RDATE") || c.Has("EXRULE") {
		in.lose(dataport.LostRepeat)
	}
	if s := in.series(); s.repeats() {
	exdates:
		for _, p := range c.All("EXDATE") {
			list, err := ical.ParseDateTimes(p)
			if err != nil {
				continue
			}
			for _, d := range list {
				if len(in.xs) > MaxExceptionsPerEvent {
					break exdates // the event is skipped (too_large): no need for more
				}
				if key := z.key(d, in); s.isOccurrence(key) {
					in.xs[key.String()] = exception{occurrence: key.String(), cancelled: true,
						fields: fields{colour: Colours[0]}}
				}
			}
		}
	}
	z.lostOf(c, in)
	in.created, in.updated = stampOf(c, "CREATED"), stampOf(c, "LAST-MODIFIED")
	return in, ""
}

// lostOf lists what Orrby does not keep of c: alarms, guests, attachments.
func (z zoneCtx) lostOf(c *ical.Component, in *incoming) {
	if c.HasChild("VALARM") {
		in.lose(dataport.LostAlarm)
	}
	if c.Has("ATTENDEE") || c.Has("ORGANIZER") {
		in.lose(dataport.LostAttendees)
	}
	if c.Has("ATTACH") {
		in.lose(dataport.LostAttachment)
	}
}

// movedOf reads a changed occurrence (a VEVENT with RECURRENCE-ID) of in
// into its exceptions; why is the reason to skip it.
func (z zoneCtx) movedOf(c *ical.Component, in *incoming) string {
	rp, _ := c.Get("RECURRENCE-ID")
	d, err := ical.ParseDateTime(rp)
	if err != nil {
		return dataport.Invalid
	}
	s := in.series()
	key := z.key(d, in)
	if !s.repeats() || !s.isOccurrence(key) {
		return dataport.Invalid
	}
	x := exception{occurrence: key.String(), fields: fields{colour: Colours[0]}}
	if strings.EqualFold(strings.TrimSpace(c.Text("STATUS")), "CANCELLED") {
		x.cancelled = true
	} else {
		var why string
		if x.fields, why = z.fieldsOf(c, &in.f, in); why != "" {
			return why
		}
		x.updated = stampOf(c, "LAST-MODIFIED")
	}
	z.lostOf(c, in)
	in.xs[x.occurrence] = x
	return ""
}

// readICS reads the events of an iCalendar file, keeping at most keep of
// them (the file's total counts them all); ical.ErrInvalid when it is not
// one. The changed occurrences join their series, wherever they stand in
// the file.
func readICS(r io.Reader, keep int) (*icsFile, error) {
	return readICSIn(context.Background(), r, keep, time.UTC)
}

// movedKept are the properties of a changed occurrence that movedOf,
// fieldsOf and lostOf read.
var movedKept = []string{"RECURRENCE-ID", "STATUS", "SUMMARY", "LOCATION", "DESCRIPTION", "COLOR",
	"DTSTART", "DTEND", "DURATION", "LAST-MODIFIED", zoneProp, "ATTENDEE", "ORGANIZER", "ATTACH"}

// slimMoved is c with only what its occurrence needs: one of each property
// of movedKept and a VALARM without content when it has one. A changed
// occurrence read before its series waits in this form.
func slimMoved(c *ical.Component) *ical.Component {
	out := &ical.Component{Name: c.Name}
	for _, name := range movedKept {
		if p, ok := c.Get(name); ok {
			params := p.Params
			p.Params = nil
			for _, k := range []string{"TZID", "VALUE"} {
				if v := params[k]; len(v) > 0 {
					if p.Params == nil {
						p.Params = map[string][]string{}
					}
					p.Params[k] = v[:1]
				}
			}
			out.Props = append(out.Props, p)
		}
	}
	if c.HasChild("VALARM") {
		out.Children = []*ical.Component{{Name: "VALARM"}}
	}
	return out
}

// maxPending bounds the changed occurrences an import keeps while their
// series is not read yet: the applications write a series before its
// changed occurrences, and a file of only orphans would otherwise keep
// some 450 bytes for each of its 80. Past it, one is skipped too_large.
const maxPending = 20000

// readICSIn is readICS with the zone of the times without one when the
// file has no X-WR-TIMEZONE. It stops with ctx's error once ctx is done:
// a client gone stops the reading, and the import lock with it.
func readICSIn(ctx context.Context, r io.Reader, keep int, fallback *time.Location) (*icsFile, error) {
	file := &icsFile{}
	z := zoneCtx{zones: &ical.Zones{}, fallback: fallback}
	byUID := map[string]int{}
	// pending are the changed occurrences read before their series, by
	// UID, at most MaxExceptionsPerEvent+1 each (past it the series is
	// skipped too_large anyway) and maxPending in all.
	pending := map[string][]*ical.Component{}
	waiting := 0
	move := func(c *ical.Component, in *incoming) {
		if len(in.xs) > MaxExceptionsPerEvent {
			return
		}
		if why := z.movedOf(c, in); why != "" {
			file.skip(c.Text("SUMMARY"), why)
		}
	}
	_, err := ical.Decode(r, func(cal, c *ical.Component) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if loc, ok := recur.LoadZone(cal.Text("X-WR-TIMEZONE")); ok {
			z.fallback = loc
		}
		switch {
		case c.TooLarge:
			if c.Name == "VEVENT" {
				file.skip(c.Text("SUMMARY"), dataport.TooLarge)
			}
		case c.Name == "VTIMEZONE":
			z.zones.Add(c)
		case c.Name != "VEVENT":
		case c.Has("RECURRENCE-ID"):
			uid := strings.TrimSpace(c.Text("UID"))
			if i, ok := byUID[uid]; ok {
				move(c, file.items[i])
				return nil
			}
			if len(uid) > maxUID || len(pending[uid]) > MaxExceptionsPerEvent {
				file.skip(c.Text("SUMMARY"), dataport.Invalid)
				return nil
			}
			if waiting >= maxPending {
				file.skip(c.Text("SUMMARY"), dataport.TooLarge)
				return nil
			}
			waiting++
			uid = strings.Clone(uid)
			pending[uid] = append(pending[uid], slimMoved(c))
		default:
			in, why := z.eventOf(c)
			if why != "" {
				file.skip(in.name, why)
				return nil
			}
			if _, ok := byUID[in.uid]; ok && in.uid != "" {
				file.skip(in.name, dataport.Duplicate) // the first one of an identifier is kept
				return nil
			}
			file.total++
			if len(file.items) >= keep {
				return nil
			}
			if in.uid != "" {
				byUID[in.uid] = len(file.items)
				for _, m := range pending[in.uid] {
					move(m, in)
				}
				waiting -= len(pending[in.uid])
				delete(pending, in.uid)
			}
			file.items = append(file.items, in)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	for _, list := range pending {
		for _, c := range list {
			file.skip(c.Text("SUMMARY"), dataport.Invalid)
		}
	}
	return file, nil
}

// sameEvent reports whether in holds what cur holds: fields, repeat, last
// day, and the occurrences changed or deleted on their own that still
// belong to the series (those past its last day are not written out).
func sameEvent(cur exported, in *incoming) bool {
	e := cur.e
	if e.fields != in.f || e.repeat != in.repeat || untilText(e) != untilText(event{until: in.until}) {
		return false
	}
	s := e.series()
	n := 0
	for _, xc := range cur.xs {
		key, err := recur.ParseStored(xc.occurrence)
		if err != nil || !s.repeats() || s.ended(key) {
			continue
		}
		n++
		got, ok := in.xs[xc.occurrence]
		if !ok || got.cancelled != xc.cancelled || !xc.cancelled && got.fields != xc.fields {
			return false
		}
	}
	return n == len(in.xs)
}
