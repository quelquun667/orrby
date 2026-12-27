package calendar

import (
	"slices"
	"time"

	"github.com/quelquun667/orrby/internal/addon/recur"
)

// Colours are the colours an event may take; the web app draws each one
// from its own palette. The first is the default.
var Colours = []string{"teal", "blue", "green", "amber", "red", "violet", "grey"}

// validColour reports a known colour.
func validColour(c string) bool {
	for _, k := range Colours {
		if c == k {
			return true
		}
	}
	return false
}

// maxSpan is the longest an event lasts: a year and a day.
const maxSpan = 367 * 24 * time.Hour

// times is when an event happens, on the wall clock of the zone tz. An
// event over whole days (allDay) has its first and last days in start and
// end, at 00:00; another starts at start and ends at end.
type times struct {
	allDay     bool
	start, end recur.Civil
	tz         string
}

// naive is c as a time in UTC, a plain count of wall clock minutes.
func naive(c recur.Civil) time.Time {
	return time.Date(c.Year, c.Month, c.Day, c.Hour, c.Minute, 0, 0, time.UTC)
}

// civilOf is the wall clock reading of a naive time.
func civilOf(t time.Time) recur.Civil {
	return recur.Civil{Year: t.Year(), Month: t.Month(), Day: t.Day(), Hour: t.Hour(), Minute: t.Minute()}
}

// span is how long the event lasts on the wall clock: the 60 minutes of a
// meeting from 9:00 to 10:00 stay 60 on the night the clocks change, and
// days count whole.
func (t times) span() time.Duration { return naive(t.end).Sub(naive(t.start)) }

// checkTimes says what is wrong with t, as the field and the code of a
// validation error, or "" when nothing is.
func checkTimes(t times) (field, code string) {
	switch {
	case t.allDay && (t.start.Hour != 0 || t.start.Minute != 0 || t.end.Hour != 0 || t.end.Minute != 0):
		return "start", "invalid"
	case t.span() < 0:
		return "end", "before_start"
	case t.span() > maxSpan:
		return "end", "too_long"
	}
	return "", ""
}

// zone is the time zone of t, UTC when it is no longer known.
func (t times) zone() *time.Location {
	if loc, ok := recur.LoadZone(t.tz); ok {
		return loc
	}
	return time.UTC
}

// at is t moved to start at c, its span kept.
func (t times) at(c recur.Civil) times {
	t.end = civilOf(naive(c).Add(t.span()))
	t.start = c
	return t
}

// moments are the moments t starts and ends: an event over whole days runs
// from the midnight that starts its first day to the one that ends its
// last, on the wall clock of its zone.
func (t times) moments() (start, end time.Time) { return t.momentsIn(t.zone()) }

// momentsIn is moments with the zone of t already loaded.
func (t times) momentsIn(loc *time.Location) (start, end time.Time) {
	if t.allDay {
		return recur.Instant(t.start, loc), recur.Instant(t.end.AddDays(1), loc)
	}
	return recur.Instant(t.start, loc), recur.Instant(t.end, loc)
}

// meets reports whether an occurrence from start to end shows in the window
// [from, to): one that lasts no time shows when it starts within it.
func meets(start, end, from, to time.Time) bool {
	if !start.Before(to) {
		return false
	}
	if end.Equal(start) {
		return !start.Before(from)
	}
	return end.After(from)
}

// series is an event with its repeat.
type series struct {
	times
	repeat      recur.Repeat
	anchorDay   int
	anchorMonth time.Month
	// until is the last day the series comes back on, included, on the
	// wall clock of its zone (time 00:00); the zero Civil when it repeats
	// without end.
	until recur.Civil
	// rule is the repeat (#68); hasRule false: a row written before 1.6,
	// which repeats as recur.LegacyRule.
	rule    recur.Rule
	hasRule bool
}

// rs is the series as recur walks it: its rule (recur.LegacyRule for a
// row written before 1.6) up to its last day, without Count, so that each
// step costs the same.
func (s series) rs() recur.Series {
	r := s.rule
	if !s.hasRule {
		r = recur.LegacyRule(s.repeat, s.until)
	}
	r.Count, r.Until = 0, s.until
	return recur.Series{Start: s.start, Rule: r}
}

// pattern is the canonical rule of s without its end: two series with the
// same start and pattern make the same starts, so they share exceptions.
func (s series) pattern() recur.Rule {
	if !s.repeats() {
		return recur.Rule{}
	}
	r := s.rs().Canon()
	r.Count, r.Until = 0, recur.Civil{}
	return r
}

// repeats reports a series that comes back.
func (s series) repeats() bool { return s.repeat != recur.Once && s.repeat.Valid() }

// hasEnd reports a series with a last day.
func (s series) hasEnd() bool { return s.until != recur.Civil{} }

// ended reports whether the occurrence that starts at c, the key of "this
// one", falls after the last day of the series: such an occurrence does
// not exist, whatever was changed or deleted of it before the end was set.
// The end is a day on the wall clock, as the key is, so a change of the
// clocks never moves it.
func (s series) ended(c recur.Civil) bool {
	return s.repeats() && s.hasEnd() && c.Date() > s.until.Date()
}

// checkUntil says what is wrong with the last day of s, as the field and
// the code of a validation error, or "" when nothing is: a series cannot
// end before its first day.
func checkUntil(s series) (field, code string) {
	if s.hasEnd() && s.until.Date() < s.start.Date() {
		return "until", "before_start"
	}
	return "", ""
}

// next is the occurrence after c, past MaxYear when there is none.
func (s series) next(c recur.Civil) recur.Civil { return stepOf(s.rs(), c) }

// stepOf is the occurrence of rs after c, past MaxYear when there is none.
func stepOf(rs recur.Series, c recur.Civil) recur.Civil {
	if n, ok := rs.Next(c); ok {
		return n
	}
	return recur.Civil{Year: recur.MaxYear + 1}
}

// isOccurrence reports whether the series starts an occurrence at c, the
// key of "this one".
func (s series) isOccurrence(c recur.Civil) bool {
	if !s.repeats() {
		return c == s.start
	}
	if s.ended(c) {
		return false
	}
	return s.rs().IsOccurrence(c)
}

// occurrence is one time an event happens: key is its start on the wall
// clock as the series makes it, the key of an exception.
type occurrence struct {
	key        string
	t          times
	start, end time.Time
}

// maxSteps bounds the walk of one series in one window.
const maxSteps = 5000

// minuteKey is the key of an occurrence as a number, the minutes of its
// start on the wall clock: what a cursor compares with the occurrences it
// leaves out, without writing the key out.
func minuteKey(c recur.Civil) int64 { return naive(c).Unix() / 60 }

// cursor walks the occurrences of one series that show in [from, to), in
// order, one at a time: a view merges the cursors of every series and stops
// as soon as it has what it shows, so a series costs the occurrences taken
// from it, not all those of the window.
type cursor struct {
	s        series
	walk     recur.Series // s.rs(), built once
	loc      *time.Location
	from, to time.Time
	// skip are the minute keys (minuteKey) of the occurrences left out,
	// deleted or moved on their own, sorted.
	skip  []int64
	c     recur.Civil
	steps int
	done  bool
	// cur is the occurrence the cursor stands on, when not done, without
	// its key: at is its start, written out by current only for the
	// occurrences a view takes (a window walks thousands it never shows).
	cur occurrence
	at  recur.Civil
}

// current is the occurrence the cursor stands on, with its key.
func (k *cursor) current() occurrence {
	o := k.cur
	o.key = k.at.String()
	return o
}

// walk returns a cursor on the first occurrence of s that shows in
// [from, to) and is not in skip (sorted minute keys).
func (s series) walk(from, to time.Time, skip []int64) *cursor {
	k := &cursor{s: s, walk: s.rs(), loc: s.zone(), from: from, to: to, skip: skip}
	if !s.repeats() {
		start, end := s.momentsIn(k.loc)
		k.done = true
		if meets(start, end, from, to) && !k.skipped(s.start) {
			k.cur, k.at, k.done = occurrence{t: s.times, start: start, end: end}, s.start, false
		}
		k.steps = maxSteps // a single event has one occurrence
		return k
	}
	// An occurrence that starts more than its span before the window ends
	// before it: start the walk a day earlier still, for the zones.
	lo := from.In(k.loc).Add(-s.span())
	k.c = k.walk.SkipTo(recur.Civil{Year: lo.Year(), Month: lo.Month(), Day: lo.Day()}.AddDays(-1))
	k.next()
	return k
}

// skipped reports whether the occurrence that starts at c is left out.
func (k *cursor) skipped(c recur.Civil) bool {
	_, found := slices.BinarySearch(k.skip, minuteKey(c))
	return found
}

// next moves the cursor to the following occurrence that shows, or ends it.
func (k *cursor) next() {
	for ; k.steps < maxSteps; k.steps++ {
		c := k.c
		if c.Year > recur.MaxYear || k.s.ended(c) {
			break
		}
		t := k.s.at(c)
		start, end := t.momentsIn(k.loc)
		if !start.Before(k.to) {
			break
		}
		k.c = stepOf(k.walk, c)
		if meets(start, end, k.from, k.to) && !k.skipped(c) {
			k.steps++
			k.cur, k.at = occurrence{t: t, start: start, end: end}, c
			return
		}
	}
	k.done = true
}

// sortedKeys turns a set of keys of occurrences into the sorted minute keys
// a cursor reads; a key that is not a wall clock start leaves nothing out.
func sortedKeys(keys map[string]bool) []int64 {
	out := make([]int64, 0, len(keys))
	for key, on := range keys {
		if c, err := recur.ParseStored(key); err == nil && on {
			out = append(out, minuteKey(c))
		}
	}
	slices.Sort(out)
	return out
}

// expand lists, in order, the occurrences of s that show in [from, to),
// leaving out those whose key is in skip (deleted or moved on their own),
// at most limit.
func (s series) expand(from, to time.Time, skip map[string]bool, limit int) []occurrence {
	out := []occurrence{}
	for k := s.walk(from, to, sortedKeys(skip)); !k.done && len(out) < limit; k.next() {
		out = append(out, k.current())
	}
	return out
}

// keepsExceptions reports whether the occurrences changed or deleted on
// their own still belong to a series changed from old to updated: their
// keys are the starts the series makes, so a series that starts at another
// day or time, or repeats otherwise, loses them. A new title, place or end
// keeps them, and so does a new last day: those past it no longer show,
// and show again if the series is made longer.
func keepsExceptions(old, updated series) bool {
	return old.start == updated.start && old.allDay == updated.allDay && old.repeat == updated.repeat &&
		sameRule(old.pattern(), updated.pattern())
}

// keptKeys is keepsExceptions on two derived events, with what the keys of
// the exceptions move by. A series on UTC's clock moved to another zone at
// the same moment of its start (#135: the web sends the browser's zone when
// a time field other than the start changes, the end or the last day) keeps
// them too: its occurrences are the same ones, read on the new clock with
// the offset of its first moment, so each key moves by that offset (shift),
// and the days of a weekly repeat by the days its start moved. A repeat
// whose days do not move so (monthly, yearly, or a device's rule) when the
// start changes day loses them, as any other start does; so does a series
// whose start moment changes.
func keptKeys(before, after derived) (shift time.Duration, ok bool) {
	if keepsExceptions(before.series(), after.series()) {
		return 0, true
	}
	b, a := before.f.times, after.f.times
	if b.tz != "UTC" || a.tz == "UTC" || b.allDay || a.allDay ||
		!recur.Instant(b.start, b.zone()).Equal(recur.Instant(a.start, a.zone())) {
		return 0, false
	}
	old, upd := before.series(), after.series()
	if old.repeat != upd.repeat || before.foreign != after.foreign {
		return 0, false
	}
	day := func(c recur.Civil) time.Time { return time.Date(c.Year, c.Month, c.Day, 0, 0, 0, 0, time.UTC) }
	by := int(day(a.start).Sub(day(b.start)) / (24 * time.Hour))
	p := old.pattern()
	if by != 0 {
		if before.foreign != "" || p.Freq != recur.Daily && p.Freq != recur.Weekly {
			return 0, false
		}
		days := make([]time.Weekday, len(p.Days))
		for i, d := range p.Days {
			days[i] = time.Weekday(((int(d)+by)%7 + 7) % 7)
		}
		from := func(d time.Weekday) int { return (int(d) - int(p.WeekStart) + 7) % 7 }
		slices.SortFunc(days, func(x, y time.Weekday) int { return from(x) - from(y) })
		p.Days = days
	}
	if !sameRule(p, upd.pattern()) {
		return 0, false
	}
	return naive(a.start).Sub(naive(b.start)), true
}

// movedKey is the key of an occurrence moved by shift on the wall clock.
func movedKey(key string, shift time.Duration) string {
	c, err := recur.ParseStored(key)
	if shift == 0 || err != nil {
		return key
	}
	return civilOf(naive(c).Add(shift)).String()
}

// movedKeys is xs keyed again by shift (keptKeys).
func movedKeys(xs []exception, shift time.Duration) []exception {
	if shift == 0 {
		return xs
	}
	out := make([]exception, len(xs))
	for i, x := range xs {
		x.occurrence = movedKey(x.occurrence, shift)
		out[i] = x
	}
	return out
}
