package ical

import (
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
)

// MatchZone guesses the IANA zone a VTIMEZONE describes when its TZID
// names none (Exchange's "Customized Time Zone"): the first zone whose
// offset when the year starts and whose changes of the clocks within the
// year (moment and offset) are those of the VTIMEZONE's STANDARD and
// DAYLIGHT observances, for the year the series starts. The zones whose
// name shares a word with hint come first, most words first: pass the
// TZID, and the collection's own zone after a space ("Customized Time
// Zone Europe/Paris"), so that a zone of the same city wins over another
// with the same clocks. Then come the zones of the Windows table, then the
// other canonical zones, by name.
//
// The work is bounded: some 450 zones, two offsets each before the few
// that pass are compared change by change, and at most 64 observances and
// 64 RDATE values read. A VTIMEZONE that does not read, or whose clocks no
// zone keeps, gives ok false. The caller keeps the answer for the request.
func MatchZone(vtz *Component, year int, hint string) (*time.Location, bool) {
	if vtz == nil || vtz.Name != "VTIMEZONE" || year < 1900 || year > 2999 {
		return nil, false
	}
	want, ok := vtzClocks(vtz, year)
	if !ok {
		return nil, false
	}
	jan := time.Date(year, time.January, 1, 0, 0, 0, 0, time.UTC)
	jul := time.Date(year, time.July, 1, 0, 0, 0, 0, time.UTC)
	for _, name := range zoneCandidates(hint) {
		loc, ok := cachedZone(name)
		if !ok {
			continue
		}
		if _, off := jan.In(loc).Zone(); off != want.at(jan.Unix()) {
			continue
		}
		if _, off := jul.In(loc).Zone(); off != want.at(jul.Unix()) {
			continue
		}
		if got := goClocks(loc, year); got.start == want.start && slices.Equal(got.changes, want.changes) {
			return loc, true
		}
	}
	return nil, false
}

// clocks is what a zone does in one year: the offset in force when it
// starts (1 January 00:00 UTC), then each change of the clocks.
type clocks struct {
	start   int
	changes []change
	onsets  []change // every onset read, sorted: for at
}

// change is a moment (Unix seconds) and the offset in force from it.
type change struct {
	at  int64
	off int
}

// at is the offset in force at the moment t.
func (c clocks) at(t int64) int {
	off, found := 0, false
	for _, o := range c.onsets {
		if o.at > t {
			break
		}
		off, found = o.off, true
	}
	if !found && len(c.onsets) > 0 {
		return c.onsets[0].off
	}
	return off
}

// cachedZones keeps the zones MatchZone loaded: at most the names of the
// lists below.
var cachedZones sync.Map // name -> *time.Location

func cachedZone(name string) (*time.Location, bool) {
	if loc, ok := cachedZones.Load(name); ok {
		return loc.(*time.Location), true
	}
	loc, ok := loadZone(name)
	if ok {
		cachedZones.Store(name, loc)
	}
	return loc, ok
}

// goClocks is clocks from Go's zone database.
func goClocks(loc *time.Location, year int) clocks {
	t := time.Date(year, time.January, 1, 0, 0, 0, 0, time.UTC)
	end := time.Date(year+1, time.January, 1, 0, 0, 0, 0, time.UTC)
	_, start := t.In(loc).Zone()
	c := clocks{start: start}
	prev := start
	for range 16 {
		_, next := t.In(loc).ZoneBounds()
		if next.IsZero() || !next.Before(end) || !next.After(t) {
			break
		}
		if _, off := next.In(loc).Zone(); off != prev {
			c.changes = append(c.changes, change{next.Unix(), off})
			prev = off
		}
		t = next
	}
	return c
}

// maxObservances bounds the observances and RDATE values read.
const maxObservances = 64

// vtzClocks is clocks from the observances of a VTIMEZONE.
func vtzClocks(vtz *Component, year int) (clocks, bool) {
	var onsets []change
	firstFrom, firstAt := 0, int64(0)
	seen := 0
	for _, o := range vtz.Children {
		if o.Name != "STANDARD" && o.Name != "DAYLIGHT" {
			continue
		}
		if seen++; seen > maxObservances {
			return clocks{}, false
		}
		dp, ok := o.Get("DTSTART")
		if !ok {
			return clocks{}, false
		}
		start, err := ParseDateTime(dp)
		if err != nil || start.UTC {
			return clocks{}, false
		}
		from, ok1 := parseOffset(o.Text("TZOFFSETFROM"))
		to, ok2 := parseOffset(o.Text("TZOFFSETTO"))
		if !ok1 || !ok2 {
			return clocks{}, false
		}
		var walls []DateTime
		if rp, ok := o.Get("RRULE"); ok {
			for _, y := range []int{year - 1, year} {
				if y < start.Year {
					continue
				}
				d, ok := yearlyOnset(rp.Value, start, y)
				if !ok {
					return clocks{}, false
				}
				if d.Year != 0 {
					walls = append(walls, d)
				}
			}
		} else {
			walls = append(walls, start)
		}
		n := 0
		for _, rd := range o.All("RDATE") {
			ds, err := ParseDateTimes(rd)
			if err != nil {
				return clocks{}, false
			}
			for _, d := range ds {
				if n++; n > maxObservances {
					return clocks{}, false
				}
				if d.DateOnly {
					d.DateOnly, d.Hour, d.Minute, d.Second = false, start.Hour, start.Minute, start.Second
				}
				walls = append(walls, d)
			}
		}
		for _, d := range walls {
			at := time.Date(d.Year, d.Month, d.Day, d.Hour, d.Minute, d.Second, 0, time.UTC).Unix() - int64(from)
			if d.UTC {
				at += int64(from)
			}
			onsets = append(onsets, change{at, to})
			if len(onsets) == 1 || at < firstAt {
				firstAt, firstFrom = at, from
			}
		}
	}
	if len(onsets) == 0 {
		return clocks{}, false
	}
	slices.SortStableFunc(onsets, func(a, b change) int {
		switch {
		case a.at < b.at:
			return -1
		case a.at > b.at:
			return 1
		}
		return 0
	})
	c := clocks{onsets: append([]change{{firstAt - 1, firstFrom}}, onsets...)}
	jan := time.Date(year, time.January, 1, 0, 0, 0, 0, time.UTC).Unix()
	end := time.Date(year+1, time.January, 1, 0, 0, 0, 0, time.UTC).Unix()
	c.start = c.at(jan)
	prev := c.start
	for _, o := range onsets {
		if o.at < jan || o.at >= end {
			continue
		}
		if off := c.at(o.at); off != prev {
			c.changes = append(c.changes, change{o.at, off})
			prev = off
		}
	}
	return c, true
}

// yearlyOnset is the wall clock time a yearly RRULE of an observance
// starting at start falls on in year y: BYMONTH (one month), and BYDAY with
// a rank (-1SU), or BYDAY without one among BYMONTHDAY days (the Friday
// between the 23rd and the 29th), or one BYMONTHDAY. A zero DateTime when
// the rule has ended (UNTIL); ok false for a rule this does not read.
func yearlyOnset(value string, start DateTime, y int) (DateTime, bool) {
	r, err := ParseRule(value)
	if err != nil || r.Freq != "YEARLY" || r.Interval > 1 {
		return DateTime{}, false
	}
	month := start.Month
	if v, ok := r.Parts["BYMONTH"]; ok {
		m, ok := digits(v)
		if !ok || m < 1 || m > 12 {
			return DateTime{}, false
		}
		month = time.Month(m)
	}
	days := time.Date(y, month+1, 0, 0, 0, 0, 0, time.UTC).Day()
	day := start.Day
	byday, hasDay := r.Parts["BYDAY"]
	bymd, hasMD := r.Parts["BYMONTHDAY"]
	switch {
	case hasDay && len(byday) >= 2:
		wd := slices.Index(weekdays, byday[len(byday)-2:])
		if wd < 0 {
			return DateTime{}, false
		}
		if rank := byday[:len(byday)-2]; rank != "" {
			n, err := strconv.Atoi(rank)
			if err != nil || n == 0 || n < -5 || n > 5 || hasMD {
				return DateTime{}, false
			}
			day = nthWeekday(y, month, n, time.Weekday(wd))
		} else {
			day = 0
			for _, v := range strings.Split(bymd, ",") {
				d, ok := digits(v)
				if ok && d <= days && time.Date(y, month, d, 0, 0, 0, 0, time.UTC).Weekday() == time.Weekday(wd) {
					day = d
					break
				}
			}
		}
	case hasMD:
		n, err := strconv.Atoi(bymd)
		if err != nil || n == 0 || n > 31 || n < -31 {
			return DateTime{}, false
		}
		day = n
		if n < 0 {
			day = days + n + 1
		}
	}
	if day < 1 || day > days {
		return DateTime{}, false
	}
	d := DateTime{Year: y, Month: month, Day: day, Hour: start.Hour, Minute: start.Minute, Second: start.Second}
	if u := r.Until; u != nil && d.Format() > strings.TrimSuffix(u.Format(), "Z") && !u.DateOnly {
		return DateTime{}, true
	}
	return d, true
}

// nthWeekday is the day of the n-th weekday wd of a month (from the end
// when n < 0), 0 when there is none.
func nthWeekday(y int, m time.Month, n int, wd time.Weekday) int {
	days := time.Date(y, m+1, 0, 0, 0, 0, 0, time.UTC).Day()
	if n > 0 {
		first := time.Date(y, m, 1, 0, 0, 0, 0, time.UTC).Weekday()
		if d := 1 + int((wd-first+7)%7) + 7*(n-1); d <= days {
			return d
		}
		return 0
	}
	last := time.Date(y, m, days, 0, 0, 0, 0, time.UTC).Weekday()
	if d := days - int((last-wd+7)%7) + 7*(n+1); d >= 1 {
		return d
	}
	return 0
}

// parseOffset reads a UTC offset, "+0100", "-0330" or "+005328".
func parseOffset(s string) (int, bool) {
	s = strings.TrimSpace(s)
	if len(s) != 5 && len(s) != 7 || s[0] != '+' && s[0] != '-' {
		return 0, false
	}
	h, ok1 := digits(s[1:3])
	m, ok2 := digits(s[3:5])
	sec := 0
	ok3 := true
	if len(s) == 7 {
		sec, ok3 = digits(s[5:7])
	}
	if !ok1 || !ok2 || !ok3 || h > 23 || m > 59 || sec > 59 {
		return 0, false
	}
	off := h*3600 + m*60 + sec
	if s[0] == '-' {
		off = -off
	}
	return off, true
}

// zoneCandidates lists the zones MatchZone tries, in order: those whose
// name shares a word with hint, most words first, then the zones of the
// Windows table, then the canonical zones.
func zoneCandidates(hint string) []string {
	words := hintWords(hint)
	type scored struct {
		name  string
		score int
	}
	var first []scored
	if len(words) > 0 {
		for _, z := range canonicalZones {
			n := 0
			for _, w := range strings.FieldsFunc(strings.ToLower(z), func(r rune) bool { return r == '/' || r == '_' || r == '-' }) {
				if slices.Contains(words, w) {
					n++
				}
			}
			if n > 0 {
				first = append(first, scored{z, n})
			}
		}
	}
	slices.SortStableFunc(first, func(a, b scored) int { return b.score - a.score })
	out := make([]string, 0, len(canonicalZones)+len(first))
	seen := map[string]bool{}
	add := func(name string) {
		if !seen[name] {
			seen[name] = true
			out = append(out, name)
		}
	}
	for _, s := range first {
		add(s.name)
	}
	for _, z := range goldenZones() {
		add(z)
	}
	for _, z := range canonicalZones {
		add(z)
	}
	return out
}

// hintWords are the words of hint, lower case, of three letters or more.
func hintWords(hint string) []string {
	if len(hint) > 512 {
		hint = hint[:512]
	}
	var out []string
	for _, w := range strings.FieldsFunc(strings.ToLower(hint), func(r rune) bool { return !unicode.IsLetter(r) }) {
		if len(w) >= 3 && len(out) < 16 && !slices.Contains(out, w) {
			out = append(out, w)
		}
	}
	return out
}

// goldenZones are the IANA zones of the Windows table, sorted.
var goldenZones = sync.OnceValue(func() []string {
	out := make([]string, 0, len(windowsZones))
	for _, z := range windowsZones {
		out = append(out, z)
	}
	slices.Sort(out)
	return slices.Compact(out)
})
