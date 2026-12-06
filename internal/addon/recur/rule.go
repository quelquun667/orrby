package recur

import (
	"encoding/json"
	"errors"
	"slices"
	"strconv"
	"time"
)

// Rule is a repeat of the common subset Orrby reads, writes and lets
// people change (#68): every Interval days, weeks, months or years; on
// chosen weekdays; on a day of the month or the n-th weekday of it; until
// a day or for a number of times. A rule outside the subset stays the
// device's (ErrForeign): Orrby keeps its text and shows its first date.
//
// The same rule can be written several ways (no BYDAY or BYDAY=TH for a
// weekly series that starts on a Thursday). ParseRRULE always gives the
// canonical one, Series.Canon: compare two rules after Canon, and write
// one with RRULE after Canon.
type Rule struct {
	Freq     Repeat         // Daily, Weekly, Monthly, Yearly
	Interval int            // 1 to 1000
	Days     []time.Weekday // weekly: sorted from WeekStart; empty: the start's day
	Nth      int            // monthly on a weekday: 1..5, -1..-5; 0 otherwise
	NthDay   time.Weekday
	MonthDay int // monthly on a day: 1..31, -1; 0: the start's day
	// Clamp is Orrby's own "the last day of a shorter month": a monthly
	// series on the 29th to the 31st, or a yearly one on 29 February.
	// False: those months or years are skipped, as RFC 5545 says.
	Clamp     bool
	Count     int          // 0: none
	Until     Civil        // the last day, time 00:00; zero: none
	WeekStart time.Weekday // Monday when absent
}

// ErrForeign: a rule outside the subset, kept for the devices.
var ErrForeign = errors.New("recur: a rule outside the subset")

// The bounds of a rule read from a device. The web allows less
// (CheckRule): 999 for both.
const (
	maxInterval = 1000
	maxCount    = 100000
	maxRuleLen  = 1024
	webMax      = 999
)

// dayCodes are the two letter weekdays of RFC 5545, Sunday first as
// time.Weekday.
var dayCodes = [7]string{"SU", "MO", "TU", "WE", "TH", "FR", "SA"}

// dayCode is the code of d, "" for a value that is not a weekday.
func dayCode(d time.Weekday) string {
	if d < time.Sunday || d > time.Saturday {
		return ""
	}
	return dayCodes[d]
}

// parseDay reads a two letter weekday.
func parseDay(s string) (time.Weekday, bool) {
	for i, c := range dayCodes {
		if s == c {
			return time.Weekday(i), true
		}
	}
	return 0, false
}

// sortDays is days sorted from the weekday ws, without repeats.
func sortDays(days []time.Weekday, ws time.Weekday) []time.Weekday {
	out := slices.Clone(days)
	slices.SortStableFunc(out, func(a, b time.Weekday) int {
		return int((a-ws+7)%7) - int((b-ws+7)%7)
	})
	return slices.Compact(out)
}

// weekday is the day of the week of c's date.
func (c Civil) weekday() time.Weekday {
	return time.Date(c.Year, c.Month, c.Day, 0, 0, 0, 0, time.UTC).Weekday()
}

// isZero reports the zero Civil, "no end".
func (c Civil) isZero() bool { return c == Civil{} }

// LegacyRule is the rule of a row written before 1.6, which keeps only
// its repeat and its last day: every day, week, month or year, on the
// last day of a shorter month (Clamp), as NextCivil walks it. Its days
// are the start's: take Series.Canon before writing it with RRULE.
func LegacyRule(rep Repeat, until Civil) Rule {
	until.Hour, until.Minute = 0, 0
	return Rule{Freq: rep, Interval: 1, WeekStart: time.Monday, Until: until,
		Clamp: rep == Monthly || rep == Yearly}
}

// ruleJSON is the RepeatRule of the JSON routes.
type ruleJSON struct {
	Freq     string       `json:"freq"`
	Interval *int         `json:"interval,omitempty"`
	Days     []string     `json:"days"`
	Monthly  *monthlyJSON `json:"monthly"`
	Until    *string      `json:"until"`
	Count    *int         `json:"count"`
}

type monthlyJSON struct {
	Day     *int    `json:"day,omitempty"`
	Clamp   *bool   `json:"clamp,omitempty"`
	Nth     *int    `json:"nth,omitempty"`
	Weekday *string `json:"weekday,omitempty"`
}

// MarshalJSON writes the RepeatRule of the JSON routes:
// {"freq": "weekly", "interval": 2, "days": ["MO", "TH"], "monthly": null,
// "until": null, "count": 10}. WeekStart is not written: the server keeps
// the one of the rule in place.
func (r Rule) MarshalJSON() ([]byte, error) {
	interval := max(r.Interval, 1)
	j := ruleJSON{Freq: string(r.Freq), Interval: &interval, Days: []string{}}
	if r.Freq == Weekly {
		for _, d := range sortDays(r.Days, r.WeekStart) {
			j.Days = append(j.Days, dayCode(d))
		}
	}
	if r.Freq == Monthly {
		if r.Nth != 0 {
			n, wd := r.Nth, dayCode(r.NthDay)
			j.Monthly = &monthlyJSON{Nth: &n, Weekday: &wd}
		} else {
			d, c := r.MonthDay, r.Clamp
			j.Monthly = &monthlyJSON{Day: &d, Clamp: &c}
		}
	}
	if !r.Until.isZero() {
		u := r.Until.Date()
		j.Until = &u
	}
	if r.Count > 0 {
		n := r.Count
		j.Count = &n
	}
	return json.Marshal(j)
}

// badDay stands for a weekday code that is none: CheckRule refuses it.
const badDay = time.Weekday(7)

// UnmarshalJSON reads a RepeatRule. It is lenient: CheckRule says what is
// wrong with what it read. Only a value of the wrong JSON type, or an
// until that is not a date, is an error. A clamp on a day that every month
// has is dropped.
func (r *Rule) UnmarshalJSON(b []byte) error {
	var j ruleJSON
	if err := json.Unmarshal(b, &j); err != nil {
		return err
	}
	out := Rule{Freq: Repeat(j.Freq), Interval: 1, WeekStart: time.Monday}
	if j.Interval != nil {
		out.Interval = *j.Interval
	}
	for _, s := range j.Days {
		d, ok := parseDay(s)
		if !ok {
			d = badDay
		}
		out.Days = append(out.Days, d)
	}
	if len(out.Days) > 0 {
		out.Days = sortDays(out.Days, time.Monday)
	}
	if m := j.Monthly; m != nil {
		switch {
		case m.Nth != nil:
			out.Nth = *m.Nth
			out.NthDay = badDay
			if m.Weekday != nil {
				if d, ok := parseDay(*m.Weekday); ok {
					out.NthDay = d
				}
			}
		case m.Day != nil:
			out.MonthDay = *m.Day
			out.Clamp = m.Clamp != nil && *m.Clamp && out.MonthDay >= 29
		}
	}
	if j.Until != nil {
		t, err := time.Parse("2006-01-02", *j.Until)
		if err != nil {
			return ErrCivil
		}
		out.Until = Civil{Year: t.Year(), Month: t.Month(), Day: t.Day()}
	}
	if j.Count != nil {
		out.Count = *j.Count
	}
	*r = out
	return nil
}

// CheckRule says what is wrong with a rule sent by the web for a series
// that starts at start, as field -> code for a 422; nil when nothing is:
//   - rule.freq invalid; rule.interval invalid (1 to 999);
//   - rule.days required (weekly without a day) or invalid;
//   - rule.monthly invalid (a rank of 1 to 5 or -1, a day of 1 to 31 or -1);
//   - rule.count invalid (1 to 999); rule.until invalid or before_start;
//   - rule both (until and count), or start_not_occurrence: the start must
//     fall on the rule (a chosen weekday, the right rank, the right day).
func CheckRule(r Rule, start Civil) map[string]string {
	out := map[string]string{}
	switch r.Freq {
	case Daily, Weekly, Monthly, Yearly:
	default:
		return map[string]string{"rule.freq": "invalid"}
	}
	if r.Interval < 1 || r.Interval > webMax {
		out["rule.interval"] = "invalid"
	}
	switch {
	case r.Freq == Weekly && len(r.Days) == 0:
		out["rule.days"] = "required"
	case r.Freq != Weekly && len(r.Days) > 0:
		out["rule.days"] = "invalid"
	}
	for _, d := range r.Days {
		if dayCode(d) == "" {
			out["rule.days"] = "invalid"
		}
	}
	if r.Freq == Monthly {
		switch {
		case r.Nth != 0 && (r.MonthDay != 0 || dayCode(r.NthDay) == "" || r.Nth < -1 || r.Nth > 5):
			out["rule.monthly"] = "invalid"
		case r.Nth == 0 && (r.MonthDay < -1 || r.MonthDay > 31):
			out["rule.monthly"] = "invalid"
		}
	} else if r.Nth != 0 || r.MonthDay != 0 {
		out["rule.monthly"] = "invalid"
	}
	if r.Count < 0 || r.Count > webMax {
		out["rule.count"] = "invalid"
	}
	if !r.Until.isZero() {
		switch _, err := ParseCivil(r.Until.Date(), "00:00"); {
		case err != nil:
			out["rule.until"] = "invalid"
		case r.Until.Date() < start.Date():
			out["rule.until"] = "before_start"
		}
	}
	switch {
	case r.Count > 0 && !r.Until.isZero():
		out["rule"] = "both"
	case len(out) == 0 && !startFalls(r, start):
		out["rule"] = "start_not_occurrence"
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// startFalls reports whether the start falls on the rule r.
func startFalls(r Rule, start Civil) bool {
	n := DaysIn(start.Year, start.Month)
	switch r.Freq {
	case Weekly:
		return slices.Contains(r.Days, start.weekday())
	case Monthly:
		switch {
		case r.Nth != 0:
			return nthDay(start.Year, start.Month, r.Nth, r.NthDay) == start.Day
		case r.MonthDay == -1:
			return start.Day == n
		case r.MonthDay == 0:
			return true
		}
		return start.Day == r.MonthDay || r.Clamp && r.MonthDay > n && start.Day == n
	}
	return true
}

// nthDay is the day of the month of the n-th weekday wd (the last when n
// is -1, the second to last when -2...), 0 when the month has none.
func nthDay(year int, month time.Month, n int, wd time.Weekday) int {
	days := DaysIn(year, month)
	if n > 0 {
		first := time.Date(year, month, 1, 0, 0, 0, 0, time.UTC).Weekday()
		d := 1 + int((wd-first+7)%7) + 7*(n-1)
		if d > days {
			return 0
		}
		return d
	}
	last := time.Date(year, month, days, 0, 0, 0, 0, time.UTC).Weekday()
	d := days - int((last-wd+7)%7) + 7*(n+1)
	if d < 1 {
		return 0
	}
	return d
}

// number reads a decimal without a sign.
func number(s string) (int, bool) {
	if s == "" || len(s) > 7 {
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

// signed reads a decimal with an optional + or - sign.
func signed(s string) (int, bool) {
	neg := false
	if s != "" && (s[0] == '+' || s[0] == '-') {
		neg, s = s[0] == '-', s[1:]
	}
	n, ok := number(s)
	if neg {
		n = -n
	}
	return n, ok
}
