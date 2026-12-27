package calendar

import (
	"testing"
	"time"

	"github.com/quelquun667/orrby/internal/addon/recur"
)

// TestKeptKeysOfAUTCSeries (#135): a series on UTC's clock moved to Paris at
// the same moment of its start keeps its exceptions, keyed again by the
// offset of its first moment, when its days move exactly with it; another
// moment, or days that do not move so, lose them.
func TestKeptKeysOfAUTCSeries(t *testing.T) {
	at := func(tz string, y int, mo time.Month, d, h, mi int, r recur.Rule) derived {
		var e derived
		c := recur.Civil{Year: y, Month: mo, Day: d, Hour: h, Minute: mi}
		e.f.times = times{start: c, end: c, tz: tz}
		e.rule, e.hasRule = r, true
		return e
	}
	weekly := func(days ...time.Weekday) recur.Rule {
		return recur.Rule{Freq: recur.Weekly, Interval: 1, Days: days, WeekStart: time.Monday}
	}
	monthly := func(day int) recur.Rule {
		return recur.Rule{Freq: recur.Monthly, Interval: 1, MonthDay: day, WeekStart: time.Monday}
	}
	// A rule only a device understands, as written.
	device := func(tz string, y int, mo time.Month, d, h, mi int, text string) derived {
		e := at(tz, y, mo, d, h, mi, recur.Rule{})
		e.rule, e.hasRule, e.foreign = recur.Rule{}, false, text
		return e
	}
	const firstFriday, secondFriday = "FREQ=MONTHLY;BYDAY=FR;BYSETPOS=1", "FREQ=MONTHLY;BYDAY=FR;BYSETPOS=2"
	// 3 January 2027 is a Sunday: 23:30Z is Monday 00:30 in Paris.
	for _, c := range []struct {
		name          string
		before, after derived
		shift         time.Duration
		ok            bool
	}{
		{"weekly, Sunday to Monday", at("UTC", 2027, 1, 3, 23, 30, weekly(time.Sunday)),
			at("Europe/Paris", 2027, 1, 4, 0, 30, weekly(time.Monday)), time.Hour, true},
		{"weekly, two days across the week start", at("UTC", 2027, 1, 3, 23, 30, weekly(time.Monday, time.Sunday)),
			at("Europe/Paris", 2027, 1, 4, 0, 30, weekly(time.Monday, time.Tuesday)), time.Hour, true},
		{"weekly, days not moved", at("UTC", 2027, 1, 3, 23, 30, weekly(time.Sunday)),
			at("Europe/Paris", 2027, 1, 4, 0, 30, weekly(time.Sunday)), 0, false},
		{"daily across midnight", at("UTC", 2027, 1, 3, 23, 30, recur.Rule{Freq: recur.Daily, Interval: 1}),
			at("Europe/Paris", 2027, 1, 4, 0, 30, recur.Rule{Freq: recur.Daily, Interval: 1}), time.Hour, true},
		{"monthly across midnight", at("UTC", 2027, 1, 3, 23, 30, monthly(3)),
			at("Europe/Paris", 2027, 1, 4, 0, 30, monthly(4)), 0, false},
		{"monthly on the same day", at("UTC", 2027, 1, 15, 10, 0, monthly(15)),
			at("Europe/Paris", 2027, 1, 15, 11, 0, monthly(15)), time.Hour, true},
		{"another moment", at("UTC", 2027, 1, 3, 23, 30, weekly(time.Sunday)),
			at("Europe/Paris", 2027, 1, 4, 7, 0, weekly(time.Monday)), 0, false},
		{"another interval", at("UTC", 2027, 1, 3, 23, 30, recur.Rule{Freq: recur.Daily, Interval: 1}),
			at("Europe/Paris", 2027, 1, 4, 0, 30, recur.Rule{Freq: recur.Daily, Interval: 2}), 0, false},
		{"summer offset", at("UTC", 2027, 7, 4, 23, 30, weekly(time.Sunday)),
			at("Europe/Paris", 2027, 7, 5, 1, 30, weekly(time.Monday)), 2 * time.Hour, true},
		// 1 January 2027 is a Friday: 23:30Z is Saturday 00:30 in Paris, and the
		// first Friday is not a rank of Saturday.
		{"a device's monthly rule across midnight", device("UTC", 2027, 1, 1, 23, 30, firstFriday),
			device("Europe/Paris", 2027, 1, 2, 0, 30, firstFriday), 0, false},
		{"a device's rule on the same day", device("UTC", 2027, 1, 15, 10, 0, firstFriday),
			device("Europe/Paris", 2027, 1, 15, 11, 0, firstFriday), time.Hour, true},
		{"a device's rule written again", device("UTC", 2027, 1, 15, 10, 0, firstFriday),
			device("Europe/Paris", 2027, 1, 15, 11, 0, secondFriday), 0, false},
		{"another repeat", at("UTC", 2027, 1, 3, 23, 30, weekly(time.Sunday)),
			at("Europe/Paris", 2027, 1, 4, 0, 30, recur.Rule{Freq: recur.Daily, Interval: 1}), 0, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			shift, ok := keptKeys(c.before, c.after)
			if shift != c.shift || ok != c.ok {
				t.Errorf("keptKeys = %v, %v; want %v, %v", shift, ok, c.shift, c.ok)
			}
		})
	}
	if got := movedKey("2027-07-12T23:30", 2*time.Hour); got != "2027-07-13T01:30" {
		t.Errorf("movedKey = %q", got)
	}
}
