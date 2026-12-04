package ical

import (
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"
)

// errValue: a value that does not read.
var errValue = errors.New("ical: invalid value")

// DateTime is a DATE or DATE-TIME value as written: a wall clock reading,
// in UTC ("Z"), in the zone TZID, or floating (neither).
type DateTime struct {
	Year                 int
	Month                time.Month
	Day                  int
	Hour, Minute, Second int
	// DateOnly is a DATE: a whole day, no time.
	DateOnly bool
	// UTC is a DATE-TIME that ends with "Z".
	UTC bool
	// TZID is the zone parameter of the property, "" when none.
	TZID string
}

// ParseDateTime reads the value of p (DTSTART, DUE, RECURRENCE-ID...): a
// DATE when VALUE=DATE or when it has 8 digits, a DATE-TIME otherwise.
func ParseDateTime(p Prop) (DateTime, error) {
	return parseDateTime(strings.TrimSpace(p.Value), strings.EqualFold(p.Param("VALUE"), "DATE"), p.Param("TZID"))
}

// ParseDateTimes reads a list of values (EXDATE:a,b,c).
func ParseDateTimes(p Prop) ([]DateTime, error) {
	var out []DateTime
	dateOnly := strings.EqualFold(p.Param("VALUE"), "DATE")
	for _, v := range strings.Split(p.Value, ",") {
		if v = strings.TrimSpace(v); v == "" {
			continue
		}
		d, err := parseDateTime(v, dateOnly, p.Param("TZID"))
		if err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, nil
}

func digits(s string) (int, bool) {
	if s == "" {
		return 0, false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return 0, false
		}
	}
	n, err := strconv.Atoi(s)
	return n, err == nil
}

func parseDateTime(v string, dateOnly bool, tzid string) (DateTime, error) {
	d := DateTime{TZID: tzid}
	if len(v) < 8 {
		return d, errValue
	}
	var ok1, ok2, ok3 bool
	var m int
	d.Year, ok1 = digits(v[0:4])
	m, ok2 = digits(v[4:6])
	d.Day, ok3 = digits(v[6:8])
	d.Month = time.Month(m)
	if !ok1 || !ok2 || !ok3 {
		return d, errValue
	}
	rest := v[8:]
	switch {
	case rest == "" && (dateOnly || len(v) == 8):
		d.DateOnly, d.TZID = true, ""
	case !dateOnly && (len(rest) == 7 || len(rest) == 8 && rest[7] == 'Z') && rest[0] == 'T':
		var ok4, ok5, ok6 bool
		d.Hour, ok4 = digits(rest[1:3])
		d.Minute, ok5 = digits(rest[3:5])
		d.Second, ok6 = digits(rest[5:7])
		if !ok4 || !ok5 || !ok6 || d.Hour > 23 || d.Minute > 59 || d.Second > 60 {
			return d, errValue
		}
		if len(rest) == 8 {
			d.UTC, d.TZID = true, ""
		}
	default:
		return d, errValue
	}
	t := time.Date(d.Year, d.Month, d.Day, 0, 0, 0, 0, time.UTC)
	if t.Year() != d.Year || t.Month() != d.Month || t.Day() != d.Day {
		return d, errValue
	}
	return d, nil
}

// Format is the value as written: "20261204", "20261204T090000" or
// "20261204T080000Z".
func (d DateTime) Format() string {
	s := fmt.Sprintf("%04d%02d%02d", d.Year, int(d.Month), d.Day)
	if d.DateOnly {
		return s
	}
	s += fmt.Sprintf("T%02d%02d%02d", d.Hour, d.Minute, d.Second)
	if d.UTC {
		s += "Z"
	}
	return s
}

// Date returns a DATE value.
func Date(year int, month time.Month, day int) DateTime {
	return DateTime{Year: year, Month: month, Day: day, DateOnly: true}
}

// Local returns a DATE-TIME value on the wall clock of the zone tzid.
func Local(year int, month time.Month, day, hour, minute int, tzid string) DateTime {
	return DateTime{Year: year, Month: month, Day: day, Hour: hour, Minute: minute, TZID: tzid}
}

// UTC returns the moment t as a DATE-TIME in UTC.
func UTC(t time.Time) DateTime {
	t = t.UTC()
	return DateTime{Year: t.Year(), Month: t.Month(), Day: t.Day(), Hour: t.Hour(), Minute: t.Minute(),
		Second: t.Second(), UTC: true}
}

// Params are the parameters a property with this value needs: VALUE=DATE
// or TZID.
func (d DateTime) Params() []Param {
	switch {
	case d.DateOnly:
		return []Param{{"VALUE", "DATE"}}
	case d.TZID != "":
		return []Param{{"TZID", d.TZID}}
	}
	return nil
}

// Duration is a DURATION value: whole days (a week is 7) and a time.
type Duration struct {
	Days  int
	Clock time.Duration
}

// ParseDuration reads "P1D", "PT1H30M", "P2W", "-PT15M".
func ParseDuration(v string) (Duration, error) {
	v = strings.TrimSpace(v)
	neg := strings.HasPrefix(v, "-")
	v = strings.TrimLeft(v, "+-")
	if !strings.HasPrefix(v, "P") || len(v) < 3 {
		return Duration{}, errValue
	}
	var d Duration
	inTime := false
	num := ""
	for _, c := range v[1:] {
		switch {
		case c >= '0' && c <= '9':
			num += string(c)
			if len(num) > 6 {
				return Duration{}, errValue
			}
			continue
		case c == 'T' && num == "" && !inTime:
			inTime = true
			continue
		}
		n, ok := digits(num)
		if !ok {
			return Duration{}, errValue
		}
		num = ""
		switch {
		case c == 'W' && !inTime:
			d.Days += 7 * n
		case c == 'D' && !inTime:
			d.Days += n
		case c == 'H' && inTime:
			d.Clock += time.Duration(n) * time.Hour
		case c == 'M' && inTime:
			d.Clock += time.Duration(n) * time.Minute
		case c == 'S' && inTime:
			d.Clock += time.Duration(n) * time.Second
		default:
			return Duration{}, errValue
		}
	}
	if num != "" {
		return Duration{}, errValue
	}
	if neg {
		d.Days, d.Clock = -d.Days, -d.Clock
	}
	return d, nil
}

// Rule is an RRULE.
type Rule struct {
	// Freq is DAILY, WEEKLY, MONTHLY, YEARLY, or another frequency.
	Freq string
	// Interval is 0 when absent (every step).
	Interval int
	// Count is 0 when absent.
	Count int
	// Until is nil when absent.
	Until *DateTime
	// Parts are the other parts by upper-case name, values as written.
	Parts map[string]string
}

// ParseRule reads "FREQ=WEEKLY;UNTIL=20261231T225959Z;BYDAY=TH".
func ParseRule(v string) (Rule, error) {
	r := Rule{Parts: map[string]string{}}
	for _, part := range strings.Split(strings.TrimSpace(v), ";") {
		if part == "" {
			continue
		}
		name, val, ok := strings.Cut(part, "=")
		if !ok {
			return Rule{}, errValue
		}
		name = strings.ToUpper(name)
		switch name {
		case "FREQ":
			r.Freq = strings.ToUpper(val)
		case "INTERVAL", "COUNT":
			n, ok := digits(val)
			if !ok || n > 100000 {
				return Rule{}, errValue
			}
			if name == "COUNT" {
				r.Count = n
			} else {
				r.Interval = n
			}
		case "UNTIL":
			d, err := parseDateTime(val, false, "")
			if err != nil {
				return Rule{}, err
			}
			r.Until = &d
		default:
			r.Parts[name] = strings.ToUpper(val)
		}
	}
	if r.Freq == "" {
		return Rule{}, errValue
	}
	return r, nil
}

// weekdays are the two letter days of BYDAY, Sunday first as time.Weekday.
var weekdays = []string{"SU", "MO", "TU", "WE", "TH", "FR", "SA"}

// lastDayParts are the parts that make a monthly or yearly series fall on
// the last day of a month too short for its day, by the day it started on
// (29, 30, 31), as SimpleRule writes them.
func lastDayParts(day int) map[string]string {
	switch day {
	case 29:
		return map[string]string{"BYMONTHDAY": "28,29", "BYSETPOS": "-1"}
	case 30:
		return map[string]string{"BYMONTHDAY": "28,29,30", "BYSETPOS": "-1"}
	case 31:
		return map[string]string{"BYMONTHDAY": "-1"}
	}
	return nil
}

// SimpleRule is the RRULE of a series that comes back every day, week,
// month or year (freq DAILY, WEEKLY, MONTHLY, YEARLY), started on
// year-month-day, falling on the last day of a month too short for its day
// (31 January, then 28 February), until the date until when it is not
// nil, written by the caller as a value (DATE or UTC DATE-TIME).
func SimpleRule(freq string, month time.Month, day int, until *DateTime) string {
	parts := []string{"FREQ=" + freq}
	switch {
	case freq == "MONTHLY" && day > 28:
		p := lastDayParts(day)
		parts = append(parts, "BYMONTHDAY="+p["BYMONTHDAY"])
		if s := p["BYSETPOS"]; s != "" {
			parts = append(parts, "BYSETPOS="+s)
		}
	case freq == "YEARLY" && month == time.February && day == 29:
		parts = append(parts, "BYMONTH=2", "BYMONTHDAY=-1")
	}
	if until != nil {
		parts = append(parts, "UNTIL="+until.Format())
	}
	return strings.Join(parts, ";")
}

// Simple is the frequency r stands for when the series it repeats, started
// on the date start, comes back once every day, week, month or year as
// SimpleRule writes it (DAILY, WEEKLY, MONTHLY or YEARLY), its UNTIL and
// COUNT aside; "" for any other rule (every two weeks, on Mondays and
// Thursdays, the second Tuesday...). The parts that only restate the start
// (BYDAY=TH of a weekly series that starts on a Thursday, BYMONTHDAY=15 of
// one that starts on the 15th) are read as the plain frequency.
func (r Rule) Simple(start time.Time) string {
	if r.Interval > 1 {
		return ""
	}
	parts := map[string]string{}
	for k, v := range r.Parts {
		if k != "WKST" {
			parts[k] = v
		}
	}
	day, month := start.Day(), start.Month()
	same := func(want map[string]string) bool {
		if len(want) != len(parts) {
			return false
		}
		for k, v := range want {
			if parts[k] != v {
				return false
			}
		}
		return true
	}
	byDay := weekdays[start.Weekday()]
	md := strconv.Itoa(day)
	mo := strconv.Itoa(int(month))
	switch r.Freq {
	case "DAILY":
		if same(nil) {
			return r.Freq
		}
	case "WEEKLY":
		if same(nil) || same(map[string]string{"BYDAY": byDay}) {
			return r.Freq
		}
	case "MONTHLY":
		if same(nil) || same(map[string]string{"BYMONTHDAY": md}) {
			return r.Freq
		}
		if p := lastDayParts(day); p != nil && same(p) {
			return r.Freq
		}
	case "YEARLY":
		for _, want := range []map[string]string{nil, {"BYMONTH": mo}, {"BYMONTHDAY": md},
			{"BYMONTH": mo, "BYMONTHDAY": md}} {
			if same(want) {
				return r.Freq
			}
		}
		if month == time.February && day == 29 && same(map[string]string{"BYMONTH": "2", "BYMONTHDAY": "-1"}) {
			return r.Freq
		}
	}
	return ""
}

// SkipsShortMonths reports whether r, read by Simple as a monthly or
// yearly frequency from the date start, skips the months too short for its
// day: a monthly series on the 29th, 30th or 31st, or a yearly one on
// 29 February, not written with the last-day parts of SimpleRule. Orrby's
// series falls on the last day of those months instead, so the repeat it
// keeps is not quite the file's.
func (r Rule) SkipsShortMonths(start time.Time) bool {
	switch day := start.Day(); {
	case r.Freq == "MONTHLY" && day > 28:
		p := lastDayParts(day)
		return r.Parts["BYMONTHDAY"] != p["BYMONTHDAY"] || r.Parts["BYSETPOS"] != p["BYSETPOS"]
	case r.Freq == "YEARLY" && start.Month() == time.February && day == 29:
		return r.Parts["BYMONTHDAY"] != "-1"
	}
	return false
}

// Offset writes a UTC offset in seconds as "+0100" (or "+005328").
func Offset(sec int) string {
	sign := "+"
	if sec < 0 {
		sign, sec = "-", -sec
	}
	s := fmt.Sprintf("%s%02d%02d", sign, sec/3600, sec/60%60)
	if sec%60 != 0 {
		s += fmt.Sprintf("%02d", sec%60)
	}
	return s
}

// WriteZone writes the VTIMEZONE of loc for the years from fromYear to
// toYear, included, from Go's time zone database: the offset in force on
// 1 January of fromYear, then every change of the clocks until the end of
// toYear, each at the wall clock time it happens (TZOFFSETFROM in force).
func WriteZone(w *Writer, loc *time.Location, fromYear, toYear int) {
	w.Begin("VTIMEZONE")
	w.Line("TZID", loc.String())
	start := time.Date(fromYear, time.January, 1, 0, 0, 0, 0, loc)
	limit := time.Date(toYear+1, time.January, 1, 0, 0, 0, 0, loc)
	name, off := start.Zone()
	observance(w, start.IsDST(), local(start.UTC().Add(time.Duration(off)*time.Second)), off, off, name)
	t := start
	for range 8 * (toYear - fromYear + 1) {
		_, end := t.ZoneBounds()
		if end.IsZero() || !end.Before(limit) {
			break
		}
		end = end.In(loc)
		_, from := end.Add(-time.Second).Zone()
		name, to := end.Zone()
		observance(w, end.IsDST(), local(end.UTC().Add(time.Duration(from)*time.Second)), from, to, name)
		t = end
	}
	w.End("VTIMEZONE")
}

// local is the wall clock reading of a naive UTC time as a floating value.
func local(t time.Time) DateTime {
	return DateTime{Year: t.Year(), Month: t.Month(), Day: t.Day(), Hour: t.Hour(), Minute: t.Minute(),
		Second: t.Second()}
}

func observance(w *Writer, dst bool, at DateTime, from, to int, name string) {
	kind := "STANDARD"
	if dst {
		kind = "DAYLIGHT"
	}
	w.Begin(kind)
	w.Line("DTSTART", at.Format())
	w.Line("TZOFFSETFROM", Offset(from))
	w.Line("TZOFFSETTO", Offset(to))
	if name != "" && !strings.HasPrefix(name, "+") && !strings.HasPrefix(name, "-") {
		w.Text("TZNAME", name)
	}
	w.End(kind)
}

// loadZone reads an IANA name; "Local" and "" are refused.
func loadZone(name string) (*time.Location, bool) {
	if name == "" || name == "Local" || len(name) > 64 {
		return nil, false
	}
	loc, err := time.LoadLocation(name)
	return loc, err == nil
}

// ResolveZone finds the IANA zone a TZID names: an IANA name itself, a
// Windows name (Outlook's "Romance Standard Time"), a name with a prefix
// ("/mozilla.org/20050126_1/Europe/Paris"), or the X-LIC-LOCATION of the
// file's own VTIMEZONE of that TZID (zones, by TZID). ok is false when none
// is known: the caller keeps the wall clock in another zone and says so.
// An import resolves through Zones, which reads each TZID once.
func ResolveZone(tzid string, zones map[string]*Component) (*time.Location, bool) {
	return resolve(tzid, func(id string) []string {
		c, ok := zones[id]
		if !ok {
			return nil
		}
		return []string{c.Text("X-LIC-LOCATION"), c.Text("X-MICROSOFT-CDO-TZID")}
	})
}

// maxTZID is the longest TZID resolved, in bytes: the longest names met
// carry a prefix of some 30 bytes before an IANA name of at most 30.
const maxTZID = 255

// resolve is ResolveZone with the zone names of the file's VTIMEZONE of a
// TZID given by names. It loads at most six names, whatever the TZID: one
// load for each "/" of a hostile TZID cost 192 µs a date.
func resolve(tzid string, names func(string) []string) (*time.Location, bool) {
	tzid = strings.TrimSpace(strings.Trim(tzid, `"`))
	if len(tzid) > maxTZID {
		return nil, false
	}
	if loc, ok := loadZone(tzid); ok {
		return loc, true
	}
	if name, ok := windowsZones[tzid]; ok {
		if loc, ok := loadZone(name); ok {
			return loc, true
		}
	}
	// A prefix before an IANA name of three or two parts
	// ("America/Argentina/Buenos_Aires", "Europe/Paris").
	parts := strings.Split(tzid, "/")
	for _, n := range []int{3, 2} {
		if len(parts) > n {
			if loc, ok := loadZone(strings.Join(parts[len(parts)-n:], "/")); ok {
				return loc, true
			}
		}
	}
	for _, name := range names(tzid) {
		if loc, ok := loadZone(name); ok {
			return loc, true
		}
	}
	return nil, false
}

// MaxZones bounds the VTIMEZONEs a Zones keeps, and the TZIDs it resolves.
const MaxZones = 1000

// Zones resolves the TZIDs of one file. Add takes its VTIMEZONEs, keeping
// only the names that tell their zone; Resolve reads each TZID once and
// remembers the answer, known or not: a file names the same TZID on each
// of its dates, and time.LoadLocation reads the zone database at every
// call. Past MaxZones TZIDs, a new one is not resolved. The zero Zones is
// ready.
type Zones struct {
	names map[string][]string       // TZID -> X-LIC-LOCATION, X-MICROSOFT-CDO-TZID
	seen  map[string]*time.Location // TZID -> its zone, nil when unknown
	loads int                       // the TZIDs resolved: for a test
}

// Add takes a VTIMEZONE of the file.
func (z *Zones) Add(c *Component) {
	id := c.Text("TZID")
	if id == "" || len(id) > maxTZID || len(z.names) >= MaxZones {
		return
	}
	var names []string
	for _, p := range []string{"X-LIC-LOCATION", "X-MICROSOFT-CDO-TZID"} {
		if v := c.Text(p); v != "" && len(v) <= 64 {
			names = append(names, strings.Clone(v))
		}
	}
	if z.names == nil {
		z.names = map[string][]string{}
	}
	id = strings.Clone(id)
	z.names[id] = names
	delete(z.seen, id) // a date read before its VTIMEZONE
}

// Resolve is ResolveZone for a TZID of the file.
func (z *Zones) Resolve(tzid string) (*time.Location, bool) {
	if loc, ok := z.seen[tzid]; ok {
		return loc, loc != nil
	}
	if len(z.seen) >= MaxZones || len(tzid) > maxTZID+2 {
		return nil, false
	}
	z.loads++
	loc, ok := resolve(tzid, func(id string) []string { return z.names[id] })
	if z.seen == nil {
		z.seen = map[string]*time.Location{}
	}
	z.seen[strings.Clone(tzid)] = loc
	return loc, ok
}

// windowsZones are the Windows names of the zones most met in Outlook
// exports, with the IANA zone of their main region (CLDR windowsZones).
var windowsZones = map[string]string{
	"UTC":                             "UTC",
	"GMT Standard Time":               "Europe/London",
	"Greenwich Standard Time":         "Atlantic/Reykjavik",
	"W. Europe Standard Time":         "Europe/Berlin",
	"Romance Standard Time":           "Europe/Paris",
	"Central Europe Standard Time":    "Europe/Budapest",
	"Central European Standard Time":  "Europe/Warsaw",
	"E. Europe Standard Time":         "Europe/Chisinau",
	"FLE Standard Time":               "Europe/Kyiv",
	"GTB Standard Time":               "Europe/Bucharest",
	"Russian Standard Time":           "Europe/Moscow",
	"Turkey Standard Time":            "Europe/Istanbul",
	"Israel Standard Time":            "Asia/Jerusalem",
	"South Africa Standard Time":      "Africa/Johannesburg",
	"Morocco Standard Time":           "Africa/Casablanca",
	"W. Central Africa Standard Time": "Africa/Lagos",
	"Arabian Standard Time":           "Asia/Dubai",
	"India Standard Time":             "Asia/Kolkata",
	"China Standard Time":             "Asia/Shanghai",
	"Singapore Standard Time":         "Asia/Singapore",
	"Tokyo Standard Time":             "Asia/Tokyo",
	"Korea Standard Time":             "Asia/Seoul",
	"AUS Eastern Standard Time":       "Australia/Sydney",
	"New Zealand Standard Time":       "Pacific/Auckland",
	"Eastern Standard Time":           "America/New_York",
	"Central Standard Time":           "America/Chicago",
	"Mountain Standard Time":          "America/Denver",
	"US Mountain Standard Time":       "America/Phoenix",
	"Pacific Standard Time":           "America/Los_Angeles",
	"Alaskan Standard Time":           "America/Anchorage",
	"Hawaiian Standard Time":          "Pacific/Honolulu",
	"Atlantic Standard Time":          "America/Halifax",
	"Canada Central Standard Time":    "America/Regina",
	"E. South America Standard Time":  "America/Sao_Paulo",
	"Argentina Standard Time":         "America/Argentina/Buenos_Aires",
	"SA Pacific Standard Time":        "America/Bogota",
	"Central Standard Time (Mexico)":  "America/Mexico_City",
	"Mauritius Standard Time":         "Indian/Mauritius",
	"West Pacific Standard Time":      "Pacific/Port_Moresby",
}

// windowsNames returns the Windows names known, sorted: for a test.
func windowsNames() []string {
	out := make([]string, 0, len(windowsZones))
	for k := range windowsZones {
		out = append(out, k)
	}
	slices.Sort(out)
	return out
}
