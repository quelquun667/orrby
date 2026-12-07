package recur

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"
)

// foreign is ErrForeign with what made the rule so.
func foreign(what string) error { return fmt.Errorf("%w: %s", ErrForeign, what) }

// ParseRRULE reads an RRULE value for a series that starts at start, and
// gives the rule in its canonical form (Series.Canon). untilDay turns an
// UNTIL value into the last day on the series' wall clock: the caller
// knows the zones. Its error is returned as is; an UNTIL before MinYear
// is ErrCivil (the caller refuses the date), one after MaxYear ends the
// series on 31 December 2999.
//
// Read as the subset (anything else is ErrForeign):
//   - FREQ DAILY, WEEKLY, MONTHLY, YEARLY; INTERVAL 1 to 1000; WKST;
//   - COUNT 1 to 100 000 or UNTIL, not both;
//   - WEEKLY: BYDAY, a list of days without rank;
//   - DAILY: BYDAY, a list of days, every day: read as weekly on them;
//   - MONTHLY: BYDAY with one ranked day (2TU, -1FR), or one day and
//     BYSETPOS (Outlook's BYDAY=TU;BYSETPOS=2); BYMONTHDAY with one day
//     (1 to 31, -1), or Orrby's last-day forms (28,29;BYSETPOS=-1...);
//   - YEARLY: BYMONTH that restates the start, with or without BYMONTHDAY
//     that restates it, and BYMONTH=2;BYMONTHDAY=-1 from 29 February.
func ParseRRULE(value string, start Civil, untilDay func(raw string) (Civil, error)) (Rule, error) {
	if len(value) > maxRuleLen {
		return Rule{}, foreign("too long")
	}
	parts := map[string]string{}
	rawUntil := ""
	for _, part := range strings.Split(strings.TrimSpace(value), ";") {
		if part == "" {
			continue
		}
		name, val, ok := strings.Cut(part, "=")
		name = strings.ToUpper(strings.TrimSpace(name))
		if !ok || name == "" {
			return Rule{}, foreign(part)
		}
		if _, dup := parts[name]; dup {
			return Rule{}, foreign("two " + name)
		}
		if name == "UNTIL" {
			rawUntil = strings.TrimSpace(val)
		}
		parts[name] = strings.ToUpper(strings.TrimSpace(val))
	}
	r := Rule{Interval: 1, WeekStart: time.Monday}
	switch parts["FREQ"] {
	case "DAILY":
		r.Freq = Daily
	case "WEEKLY":
		r.Freq = Weekly
	case "MONTHLY":
		r.Freq = Monthly
	case "YEARLY":
		r.Freq = Yearly
	default:
		return Rule{}, foreign("FREQ=" + parts["FREQ"])
	}
	for name := range parts {
		switch name {
		case "FREQ", "INTERVAL", "WKST", "COUNT", "UNTIL", "BYDAY", "BYMONTHDAY", "BYMONTH", "BYSETPOS":
		default:
			return Rule{}, foreign(name)
		}
	}
	if v, ok := parts["INTERVAL"]; ok {
		n, ok := number(v)
		if !ok || n < 1 || n > maxInterval {
			return Rule{}, foreign("INTERVAL=" + v)
		}
		r.Interval = n
	}
	if v, ok := parts["WKST"]; ok {
		d, ok := parseDay(v)
		if !ok {
			return Rule{}, foreign("WKST=" + v)
		}
		r.WeekStart = d
	}
	_, hasCount := parts["COUNT"]
	_, hasUntil := parts["UNTIL"]
	switch {
	case hasCount && hasUntil:
		return Rule{}, foreign("COUNT and UNTIL")
	case hasCount:
		n, ok := number(parts["COUNT"])
		if !ok || n < 1 || n > maxCount {
			return Rule{}, foreign("COUNT=" + parts["COUNT"])
		}
		r.Count = n
	case hasUntil:
		if untilDay == nil {
			return Rule{}, foreign("UNTIL")
		}
		u, err := untilDay(rawUntil)
		if err != nil {
			return Rule{}, err
		}
		u.Hour, u.Minute = 0, 0
		if t := time.Date(u.Year, u.Month, u.Day, 0, 0, 0, 0, time.UTC); t.Year() != u.Year || t.Month() != u.Month || t.Day() != u.Day {
			return Rule{}, ErrCivil
		}
		switch {
		case u.Year < MinYear:
			return Rule{}, ErrCivil
		case u.Year > MaxYear:
			u = Civil{Year: MaxYear, Month: time.December, Day: 31}
		}
		r.Until = u
	}
	if err := r.readParts(parts, start); err != nil {
		return Rule{}, err
	}
	return Series{Start: start, Rule: r}.Canon(), nil
}

// readParts reads the BY parts of the rule r for the series that starts at
// start.
func (r *Rule) readParts(parts map[string]string, start Civil) error {
	byday, hasDay := parts["BYDAY"]
	bymd, hasMD := parts["BYMONTHDAY"]
	bymonth, hasMonth := parts["BYMONTH"]
	setpos, hasPos := parts["BYSETPOS"]
	switch r.Freq {
	case Daily, Weekly:
		if hasMD || hasMonth || hasPos {
			return foreign("BYMONTHDAY, BYMONTH or BYSETPOS of a daily or weekly rule")
		}
		if !hasDay {
			return nil
		}
		if r.Freq == Daily && r.Interval != 1 {
			return foreign("BYDAY every few days")
		}
		days, ok := dayList(byday)
		if !ok {
			return foreign("BYDAY=" + byday)
		}
		r.Freq, r.Days = Weekly, days
	case Monthly:
		if hasMonth {
			return foreign("BYMONTH of a monthly rule")
		}
		switch {
		case hasDay && hasMD:
			return foreign("BYDAY and BYMONTHDAY")
		case hasDay:
			n, d, ok := rankedDay(byday)
			if !ok {
				return foreign("BYDAY=" + byday)
			}
			if hasPos {
				p, ok := signed(setpos)
				if n != 0 || !ok {
					return foreign("BYSETPOS=" + setpos)
				}
				n = p
			}
			if n == 0 || n < -5 || n > 5 {
				return foreign("BYDAY=" + byday)
			}
			r.Nth, r.NthDay = n, d
		case hasMD:
			days, ok := intList(bymd)
			if !ok {
				return foreign("BYMONTHDAY=" + bymd)
			}
			if hasPos {
				// Orrby's "the 29th, or the last day of a shorter month".
				switch {
				case setpos != "-1":
					return foreign("BYSETPOS=" + setpos)
				case slices.Equal(days, []int{28, 29}):
					r.MonthDay = 29
				case slices.Equal(days, []int{28, 29, 30}):
					r.MonthDay = 30
				case slices.Equal(days, []int{28, 29, 30, 31}):
					r.MonthDay = 31
				default:
					return foreign("BYMONTHDAY=" + bymd)
				}
				r.Clamp = true
				return nil
			}
			if len(days) != 1 || days[0] != -1 && (days[0] < 1 || days[0] > 31) {
				return foreign("BYMONTHDAY=" + bymd)
			}
			r.MonthDay = days[0]
		case hasPos:
			return foreign("BYSETPOS alone")
		}
	case Yearly:
		if hasDay || hasPos {
			return foreign("BYDAY or BYSETPOS of a yearly rule")
		}
		if !hasMonth {
			if hasMD {
				// Without BYMONTH, YEARLY;BYMONTHDAY=15 is the 15th of
				// every month of the year (RFC 5545).
				return foreign("BYMONTHDAY of every month")
			}
			return nil
		}
		if m, ok := number(bymonth); !ok || time.Month(m) != start.Month {
			return foreign("BYMONTH=" + bymonth)
		}
		if hasMD {
			d, ok := signed(bymd)
			switch {
			case ok && d == start.Day:
			case ok && d == -1 && start.Month == time.February && start.Day == 29:
				r.Clamp = true
			default:
				return foreign("BYMONTHDAY=" + bymd)
			}
		}
	}
	return nil
}

// dayList reads a list of weekdays without rank.
func dayList(s string) ([]time.Weekday, bool) {
	var out []time.Weekday
	for _, v := range strings.Split(s, ",") {
		d, ok := parseDay(strings.TrimSpace(v))
		if !ok {
			return nil, false
		}
		out = append(out, d)
	}
	return out, len(out) > 0
}

// rankedDay reads one BYDAY value, "TU", "2TU", "+2TU" or "-1FR": the
// rank (0 without one) and the day.
func rankedDay(s string) (int, time.Weekday, bool) {
	if len(s) < 2 || strings.Contains(s, ",") {
		return 0, 0, false
	}
	d, ok := parseDay(s[len(s)-2:])
	if !ok {
		return 0, 0, false
	}
	if len(s) == 2 {
		return 0, d, true
	}
	n, ok := signed(s[:len(s)-2])
	return n, d, ok && n != 0
}

// intList reads a list of signed integers, sorted.
func intList(s string) ([]int, bool) {
	var out []int
	for _, v := range strings.Split(s, ",") {
		n, ok := signed(strings.TrimSpace(v))
		if !ok {
			return nil, false
		}
		out = append(out, n)
	}
	slices.Sort(out)
	return out, len(out) > 0
}

// RRULE writes r as an RRULE value, in a fixed order: FREQ, INTERVAL,
// BYDAY, BYMONTH, BYMONTHDAY, BYSETPOS, WKST, then COUNT or UNTIL. The
// UNTIL value is written as given (DATE or UTC DATE-TIME: the caller knows
// the zones), and only when r has an Until. WKST is written only where it
// changes the occurrences (weekly, every few weeks). Write a rule after
// Series.Canon: a yearly Clamp is 29 February, and a monthly one needs its
// day.
func (r Rule) RRULE(untilValue string) string {
	var b strings.Builder
	b.WriteString("FREQ=")
	b.WriteString(strings.ToUpper(string(r.Freq)))
	if r.Interval > 1 {
		b.WriteString(";INTERVAL=" + strconv.Itoa(r.Interval))
	}
	switch r.Freq {
	case Weekly:
		if len(r.Days) > 0 {
			codes := make([]string, 0, len(r.Days))
			for _, d := range sortDays(r.Days, r.WeekStart) {
				codes = append(codes, dayCode(d))
			}
			b.WriteString(";BYDAY=" + strings.Join(codes, ","))
		}
	case Monthly:
		switch {
		case r.Nth != 0:
			b.WriteString(";BYDAY=" + strconv.Itoa(r.Nth) + dayCode(r.NthDay))
		case r.Clamp && r.MonthDay == 29:
			b.WriteString(";BYMONTHDAY=28,29;BYSETPOS=-1")
		case r.Clamp && r.MonthDay == 30:
			b.WriteString(";BYMONTHDAY=28,29,30;BYSETPOS=-1")
		case r.Clamp && r.MonthDay == 31, r.MonthDay == -1:
			b.WriteString(";BYMONTHDAY=-1")
		case r.MonthDay > 0:
			b.WriteString(";BYMONTHDAY=" + strconv.Itoa(r.MonthDay))
		}
	case Yearly:
		if r.Clamp {
			b.WriteString(";BYMONTH=2;BYMONTHDAY=-1")
		}
	}
	if r.Freq == Weekly && r.Interval > 1 && r.WeekStart != time.Monday {
		b.WriteString(";WKST=" + dayCode(r.WeekStart))
	}
	switch {
	case r.Count > 0:
		b.WriteString(";COUNT=" + strconv.Itoa(r.Count))
	case !r.Until.isZero() && untilValue != "":
		b.WriteString(";UNTIL=" + untilValue)
	}
	return b.String()
}
