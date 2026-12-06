package recur

import (
	"math"
	"slices"
	"time"
)

// Series is a series that repeats a Rule from its first occurrence, Start.
// The start is always the first occurrence, even off the rule, and COUNT
// counts it (RFC 5545). Every occurrence keeps the start's time of day on
// the wall clock; Instant reads its moment. An occurrence past MaxYear, past
// the day of Until or past the Count-th does not exist.
//
// The occurrences are found period by period (a day, a week, a month or a
// year, times Interval): each method jumps to the period it needs in
// constant time, and looks at most at a few hundred periods without an
// occurrence (a monthly series on the 31st every 12 months from April has
// none). With a Count, each call first walks the Count first occurrences
// (at most 100 000 steps): a caller that walks a series step by step gives
// it its LastDay as Until, and no Count.
type Series struct {
	Start Civil
	Rule  Rule
}

// maxEmpty bounds the periods without an occurrence a walk looks through:
// the longest gap of a rule of the subset is some forty periods (the fifth
// Friday of February, every 12 months).
const maxEmpty = 500

// noEnd is the last day of a series without one.
const noEnd = math.MaxInt

// Canon is the series' rule in the one form ParseRRULE gives back, so that
// ParseRRULE(s.Canon().RRULE(u), s.Start, ...) is s.Canon():
//   - Interval at least 1; WeekStart Monday unless weekly every few weeks;
//   - weekly: the days sorted from WeekStart, the start's day when none;
//   - monthly: the day of the month written (the start's when 0); Clamp
//     only on the 29th to the 31st; the 31st with Clamp and -1 are the same
//     rule, written -1 and read as the 31st with Clamp when the series
//     starts on a 31st;
//   - yearly: Clamp only from 29 February;
//   - the fields of other frequencies cleared, Until at 00:00.
func (s Series) Canon() Rule {
	r := s.Rule
	r.Interval = max(r.Interval, 1)
	if r.Freq != Weekly || r.Interval == 1 {
		r.WeekStart = time.Monday
	}
	if !r.Until.isZero() {
		r.Until.Hour, r.Until.Minute = 0, 0
	}
	switch r.Freq {
	case Weekly:
		days := r.Days
		if len(days) == 0 {
			days = []time.Weekday{s.Start.weekday()}
		}
		r.Days = sortDays(days, r.WeekStart)
		r.Nth, r.NthDay, r.MonthDay, r.Clamp = 0, 0, 0, false
	case Monthly:
		r.Days = nil
		if r.Nth != 0 {
			r.MonthDay, r.Clamp = 0, false
			break
		}
		r.NthDay = 0
		if r.MonthDay == 0 {
			r.MonthDay = s.Start.Day
		}
		switch {
		case r.MonthDay == -1 || r.MonthDay == 31 && r.Clamp:
			if s.Start.Day == 31 {
				r.MonthDay, r.Clamp = 31, true
			} else {
				r.MonthDay, r.Clamp = -1, false
			}
		case r.MonthDay < 29:
			r.Clamp = false
		}
	case Yearly:
		r.Days, r.Nth, r.NthDay, r.MonthDay = nil, 0, 0, 0
		r.Clamp = r.Clamp && s.Start.Month == time.February && s.Start.Day == 29
	default:
		r.Days, r.Nth, r.NthDay, r.MonthDay, r.Clamp = nil, 0, 0, 0, false
	}
	return r
}

// Next is the first occurrence after c (the start when c is before it);
// ok false when the series has none.
func (s Series) Next(c Civil) (Civil, bool) { return s.walker().next(c) }

// SkipTo returns an occurrence on or before the first one on day (its
// date), never before the start, in constant time: walking the series from
// it reaches day in a few steps whatever the years in between. It does not
// look at the end of the series (Until, Count): Next and IsOccurrence do.
func (s Series) SkipTo(day Civil) Civil { return s.walker().skipTo(day) }

// IsOccurrence reports whether the series has an occurrence at c, in
// constant time (with a Count, after walking it).
func (s Series) IsOccurrence(c Civil) bool { return s.walker().isOccurrence(c) }

// LastDay is the day of the last occurrence (time 00:00, as Until), ok
// false for a series without end (neither Count nor Until; it still stops
// at MaxYear). A COUNT is turned into it at each write: at most Count
// steps.
func (s Series) LastDay() (Civil, bool) {
	w := s.walker()
	if !w.repeats {
		return dateOf(s.Start), true
	}
	if s.Rule.Count <= 0 && s.Rule.Until.isZero() {
		return Civil{}, false
	}
	return dateOf(w.lastOnOrBefore(w.last)), true
}

// NextAfter is the first occurrence after the start whose moment on the
// wall clock of loc is later than now: a reminder done after a week away
// comes back at its next time to come, not the day after the one missed.
// It jumps to the day before now, then takes a few steps; ok false when
// the series ends before.
func (s Series) NextAfter(loc *time.Location, now time.Time) (Civil, bool) {
	w := s.walker()
	if !w.repeats {
		return Civil{}, false
	}
	nl := now.In(loc)
	o := w.skipTo(Civil{Year: nl.Year(), Month: nl.Month(), Day: nl.Day()}.AddDays(-1))
	for range 64 {
		if dayNum(o) > w.last {
			return Civil{}, false
		}
		if less(w.start, o) && Instant(o, loc).After(now) {
			return o, true
		}
		n, ok := w.next(o)
		if !ok {
			return Civil{}, false
		}
		o = n
	}
	return Civil{}, false
}

// walker is a series ready to walk: its canonical rule and its bounds.
type walker struct {
	start   Civil
	r       Rule
	sd      int // the start's day number
	sw      int // the day number of the first day of the start's week
	last    int // the day number of the last day an occurrence may fall on
	repeats bool
	visits  int // the periods looked at: for the tests of cost
	buf     [7]Civil
}

func (s Series) walker() *walker {
	w := &walker{start: s.Start, r: s.Canon(), last: noEnd}
	switch w.r.Freq {
	case Daily, Weekly, Monthly, Yearly:
		w.repeats = true
	}
	w.sd = dayNum(s.Start)
	w.sw = w.sd - int((weekdayOf(w.sd)-w.r.WeekStart+7)%7)
	w.last = dayNum(Civil{Year: MaxYear, Month: time.December, Day: 31})
	if !w.r.Until.isZero() {
		w.last = min(w.last, dayNum(w.r.Until))
	}
	if w.repeats && w.r.Count > 0 {
		o, ok := w.start, true
		for n := 1; n < w.r.Count && ok; n++ {
			var next Civil
			if next, ok = w.next(o); ok {
				o = next
			}
		}
		w.last = min(w.last, dayNum(o))
	}
	return w
}

// dayNum is the number of days from 1 January 1970 to c's date.
func dayNum(c Civil) int {
	return int(time.Date(c.Year, c.Month, c.Day, 0, 0, 0, 0, time.UTC).Unix() / 86400)
}

// weekdayOf is the day of the week of a day number (1970-01-01 was a
// Thursday).
func weekdayOf(n int) time.Weekday { return time.Weekday(((n%7)+7+4) % 7) }

// fromDay is the date of a day number at the time of day of clock.
func fromDay(n int, clock Civil) Civil {
	t := time.Unix(int64(n)*86400, 0).UTC()
	return Civil{Year: t.Year(), Month: t.Month(), Day: t.Day(), Hour: clock.Hour, Minute: clock.Minute}
}

// dateOf is c at 00:00.
func dateOf(c Civil) Civil { return Civil{Year: c.Year, Month: c.Month, Day: c.Day} }

// less reports whether a comes before b on the wall clock.
func less(a, b Civil) bool {
	if a.Year != b.Year {
		return a.Year < b.Year
	}
	if a.Month != b.Month {
		return a.Month < b.Month
	}
	if a.Day != b.Day {
		return a.Day < b.Day
	}
	if a.Hour != b.Hour {
		return a.Hour < b.Hour
	}
	return a.Minute < b.Minute
}

// period is the index of the period of the day c, from the start's.
func (w *walker) period(c Civil) int {
	switch w.r.Freq {
	case Daily:
		return dayNum(c) - w.sd
	case Weekly:
		d := dayNum(c)
		return (d - int((weekdayOf(d)-w.r.WeekStart+7)%7) - w.sw) / 7
	case Monthly:
		return (c.Year-w.start.Year)*12 + int(c.Month) - int(w.start.Month)
	}
	return c.Year - w.start.Year
}

// yearOf is the year period p starts in.
func (w *walker) yearOf(p int) int {
	switch w.r.Freq {
	case Daily: // never more than the year: a walk stops on its last day
		return w.start.Year + p/366
	case Weekly:
		return w.start.Year + p*7/366
	case Monthly:
		return w.start.Year + (int(w.start.Month)-1+p)/12
	}
	return w.start.Year + p
}

// occIn returns the occurrences the rule puts in period p (p >= 0, a
// multiple of Interval), in order, at the start's time of day; those of
// the start's period before the start are not occurrences, the caller
// drops them.
func (w *walker) occIn(p int) []Civil {
	w.visits++
	out := w.buf[:0]
	switch w.r.Freq {
	case Daily:
		out = append(out, fromDay(w.sd+p, w.start))
	case Weekly:
		base := w.sw + 7*p
		for _, d := range w.r.Days {
			out = append(out, fromDay(base+int((d-w.r.WeekStart+7)%7), w.start))
		}
	case Monthly:
		total := int(w.start.Month) - 1 + p
		y, m := w.start.Year+total/12, time.Month(total%12+1)
		if d := w.monthDay(y, m); d > 0 {
			out = append(out, Civil{Year: y, Month: m, Day: d, Hour: w.start.Hour, Minute: w.start.Minute})
		}
	case Yearly:
		y, m, d := w.start.Year+p, w.start.Month, w.start.Day
		if n := DaysIn(y, m); d > n {
			if !w.r.Clamp {
				return out
			}
			d = n
		}
		out = append(out, Civil{Year: y, Month: m, Day: d, Hour: w.start.Hour, Minute: w.start.Minute})
	}
	return out
}

// monthDay is the day of the month the rule falls on in year-month, 0
// when it skips that month.
func (w *walker) monthDay(y int, m time.Month) int {
	if w.r.Nth != 0 {
		return nthDay(y, m, w.r.Nth, w.r.NthDay)
	}
	n := DaysIn(y, m)
	d := w.r.MonthDay
	switch {
	case d == -1:
		return n
	case d == 0:
		d = w.start.Day
	}
	if d > n {
		if w.r.Clamp {
			return n
		}
		return 0
	}
	return d
}

// next is Series.Next.
func (w *walker) next(c Civil) (Civil, bool) {
	if !w.repeats {
		return Civil{}, false
	}
	if less(c, w.start) {
		return w.start, true
	}
	in := w.r.Interval
	p := w.period(c)
	p -= p % in
	for empty := 0; empty <= maxEmpty; p += in {
		if w.yearOf(p) > MaxYear+1 {
			return Civil{}, false
		}
		occ := w.occIn(p)
		if len(occ) == 0 {
			empty++
			continue
		}
		for _, o := range occ {
			if less(c, o) && less(w.start, o) {
				if dayNum(o) > w.last {
					return Civil{}, false
				}
				return o, true
			}
		}
	}
	return Civil{}, false
}

// skipTo is Series.SkipTo: the first occurrence of the period one Interval
// before day's, or of the next period that has one.
func (w *walker) skipTo(day Civil) Civil {
	if !w.repeats || dayNum(day) <= w.sd {
		return w.start
	}
	in := w.r.Interval
	p := w.period(day)
	p -= p%in + in
	for range maxEmpty {
		if p <= 0 || w.yearOf(p) > MaxYear+1 {
			break
		}
		if occ := w.occIn(p); len(occ) > 0 {
			return occ[0]
		}
		p += in
	}
	return w.start
}

// isOccurrence is Series.IsOccurrence.
func (w *walker) isOccurrence(c Civil) bool {
	if c == w.start {
		return true
	}
	if !w.repeats || !less(w.start, c) || dayNum(c) > w.last {
		return false
	}
	p := w.period(c)
	if p%w.r.Interval != 0 {
		return false
	}
	return slices.Contains(w.occIn(p), c)
}

// lastOnOrBefore is the last occurrence on or before the day number day,
// the start when there is none after it.
func (w *walker) lastOnOrBefore(day int) Civil {
	if day <= w.sd {
		return w.start
	}
	in := w.r.Interval
	p := w.period(fromDay(day, Civil{}))
	p -= p % in
	for range maxEmpty + 1 {
		if p < 0 {
			break
		}
		occ := w.occIn(p)
		for i := len(occ) - 1; i >= 0; i-- {
			if dayNum(occ[i]) <= day && less(w.start, occ[i]) {
				return occ[i]
			}
		}
		p -= in
	}
	return w.start
}
