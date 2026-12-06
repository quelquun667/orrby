// Package recur holds the rules of a repeating series on a wall clock,
// shared by the addons that repeat things (Reminders, Calendar): a date and
// a time as the person wrote them (Civil), the next one of a series that
// repeats every day, week, month or year (NextCivil, NextAfter), and the
// moment a wall clock of a time zone reads it (Instant). A series keeps the
// same local time when the clocks change. Everything here is pure.
package recur

import (
	"errors"
	"fmt"
	"sync"
	"time"

	// The time zones of the people (IANA names from their browser) must
	// be known even where the system has none, as in the Docker image.
	_ "time/tzdata"
)

// Repeat is how a series comes back: a reminder once done, an event on
// the calendar.
type Repeat string

// The repeats of a series.
const (
	// Once does not come back.
	Once Repeat = "none"
	// Daily comes back the next day, at the same time of day.
	Daily Repeat = "daily"
	// Weekly comes back seven days later, at the same time of day.
	Weekly Repeat = "weekly"
	// Monthly comes back the next month, on the day of the month it started
	// on, or the last day of a month that is shorter.
	Monthly Repeat = "monthly"
	// Yearly comes back the next year, on the day it started on; 29
	// February falls on 28 February of a year that is not a leap year.
	Yearly Repeat = "yearly"
)

// Valid reports a known repeat.
func (r Repeat) Valid() bool {
	switch r {
	case Once, Daily, Weekly, Monthly, Yearly:
		return true
	}
	return false
}

// The years a date may fall in: they bound the work of NextAfter and
// keep every date a plain four-digit year.
const (
	MinYear = 1900 // birthdays from phones start the year of birth (#68)
	MaxYear = 2999
)

// Civil is a date and a time of day on a wall clock, without a time zone:
// "9:00 on 30 March" as the person wrote it.
type Civil struct {
	Year   int
	Month  time.Month
	Day    int
	Hour   int
	Minute int
}

// ErrCivil: a date or time that is not one.
var ErrCivil = errors.New("recur: invalid date or time")

// ParseCivil reads a date "2006-01-02" and a time "15:04". The date must
// exist (no 31 April) and its year be within 1900 to 2999.
func ParseCivil(date, clock string) (Civil, error) {
	if len(date) != 10 || len(clock) != 5 {
		return Civil{}, ErrCivil
	}
	d, err := time.Parse("2006-01-02", date)
	if err != nil {
		return Civil{}, ErrCivil
	}
	t, err := time.Parse("15:04", clock)
	if err != nil {
		return Civil{}, ErrCivil
	}
	if d.Year() < MinYear || d.Year() > MaxYear {
		return Civil{}, ErrCivil
	}
	return Civil{Year: d.Year(), Month: d.Month(), Day: d.Day(), Hour: t.Hour(), Minute: t.Minute()}, nil
}

// Date is the date part, "2006-01-02".
func (c Civil) Date() string { return fmt.Sprintf("%04d-%02d-%02d", c.Year, int(c.Month), c.Day) }

// Clock is the time of day, "15:04".
func (c Civil) Clock() string { return fmt.Sprintf("%02d:%02d", c.Hour, c.Minute) }

// String is "2006-01-02T15:04", the form kept in the database.
func (c Civil) String() string { return c.Date() + "T" + c.Clock() }

// ParseStored reads String's form back.
func ParseStored(s string) (Civil, error) {
	if len(s) != 16 || s[10] != 'T' {
		return Civil{}, ErrCivil
	}
	return ParseCivil(s[:10], s[11:])
}

// DaysIn is the number of days of a month.
func DaysIn(year int, month time.Month) int {
	return time.Date(year, month+1, 0, 0, 0, 0, 0, time.UTC).Day()
}

// AddDays moves the date by n days, the time of day unchanged.
func (c Civil) AddDays(n int) Civil {
	d := time.Date(c.Year, c.Month, c.Day+n, 0, 0, 0, 0, time.UTC)
	c.Year, c.Month, c.Day = d.Year(), d.Month(), d.Day()
	return c
}

// NextCivil returns the occurrence that follows c in a series that repeats
// r. anchorDay and anchorMonth are the day and month the series started
// on: a monthly series started on the 31st falls on 30 April, then on
// 31 May again, never drifting to the 30th. Once returns c.
func NextCivil(c Civil, r Repeat, anchorDay int, anchorMonth time.Month) Civil {
	if anchorDay < 1 || anchorDay > 31 {
		anchorDay = c.Day
	}
	if anchorMonth < time.January || anchorMonth > time.December {
		anchorMonth = c.Month
	}
	switch r {
	case Daily:
		return c.AddDays(1)
	case Weekly:
		return c.AddDays(7)
	case Monthly:
		y, m := c.Year, c.Month+1
		if m > time.December {
			y, m = y+1, time.January
		}
		c.Year, c.Month, c.Day = y, m, min(anchorDay, DaysIn(y, m))
		return c
	case Yearly:
		y := c.Year + 1
		c.Year, c.Month, c.Day = y, anchorMonth, min(anchorDay, DaysIn(y, anchorMonth))
		return c
	}
	return c
}

// Instant is the moment the wall clock of loc reads c.
//
// Twice a year a wall clock skips or repeats an hour. A time skipped when
// the clocks go forward (02:30 on the last Sunday of March in Paris) is read
// with the offset in force before the change: 02:30 +01:00, which the clock
// shows as 03:30. A time that happens twice when the clocks go back (02:30
// on the last Sunday of October) is the first of the two, the earlier
// moment, so a reminder never comes an hour late.
func Instant(c Civil, loc *time.Location) time.Time {
	wall := time.Date(c.Year, c.Month, c.Day, c.Hour, c.Minute, 0, 0, time.UTC)
	// The offsets in force a little before and a little after: a zone
	// changes its offset at most once within a day.
	_, early := wall.Add(-14 * time.Hour).In(loc).Zone()
	_, late := wall.Add(14 * time.Hour).In(loc).Zone()
	var best time.Time
	for _, off := range []int{early, late} {
		u := wall.Add(-time.Duration(off) * time.Second)
		l := u.In(loc)
		if l.Year() == c.Year && l.Month() == c.Month && l.Day() == c.Day && l.Hour() == c.Hour && l.Minute() == c.Minute {
			if best.IsZero() || u.Before(best) {
				best = u
			}
		}
	}
	if best.IsZero() {
		// Skipped: the offset of before the change.
		best = wall.Add(-time.Duration(early) * time.Second)
	}
	return best.In(time.UTC)
}

// NextAfter returns the first occurrence of the series after c whose moment
// in loc is later than now: marking a daily reminder done after a week away
// brings it to its next time to come, not to the day after the one missed.
// A date past MaxYear stops the series there (ok false).
func NextAfter(c Civil, r Repeat, anchorDay int, anchorMonth time.Month, loc *time.Location, now time.Time) (Civil, bool) {
	if r == Once || !r.Valid() {
		return c, false
	}
	// Daily and weekly jump over the whole steps already past, so a series
	// left alone for years costs a few steps, not one per day.
	if step := map[Repeat]int{Daily: 1, Weekly: 7}[r]; step > 0 {
		nl := now.In(loc)
		from := time.Date(c.Year, c.Month, c.Day, 0, 0, 0, 0, time.UTC)
		to := time.Date(nl.Year(), nl.Month(), nl.Day(), 0, 0, 0, 0, time.UTC)
		if days := int(to.Sub(from).Hours() / 24); days > 2*step {
			c = c.AddDays((days/step - 1) * step)
		}
	}
	for range 14000 { // a monthly series over the 1100 years allowed
		c = NextCivil(c, r, anchorDay, anchorMonth)
		if c.Year > MaxYear {
			return c, false
		}
		if Instant(c, loc).After(now) {
			return c, true
		}
	}
	return c, false
}

// zones keeps the zones LoadZone has read: time.LoadLocation reads and
// parses the embedded database at every call, and a calendar view reads the
// zone of every occurrence it shows. Only the zones found are kept, so the
// cache holds at most the few hundred names of the database, whatever the
// names people send.
var zones sync.Map // name -> *time.Location

// LoadZone reads an IANA time zone name sent by a browser. "Local" and
// anything that is not a zone of the embedded database are refused.
func LoadZone(name string) (*time.Location, bool) {
	if name == "" || name == "Local" || len(name) > 64 {
		return nil, false
	}
	if loc, ok := zones.Load(name); ok {
		return loc.(*time.Location), true
	}
	loc, err := time.LoadLocation(name)
	if err != nil {
		return nil, false
	}
	zones.Store(name, loc)
	return loc, true
}
