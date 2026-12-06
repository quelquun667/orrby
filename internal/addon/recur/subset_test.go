package recur

import (
	"encoding/json"
	"errors"
	"fmt"
	"math/rand/v2"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
)

// civ reads "2006-01-02" or "2006-01-02T15:04".
func civ(t *testing.T, s string) Civil {
	t.Helper()
	if len(s) == 10 {
		s += "T00:00"
	}
	c, err := ParseStored(s)
	if err != nil {
		t.Fatalf("%q: %v", s, err)
	}
	return c
}

// untilIn reads an UNTIL value as the day of its moment on the wall clock
// of loc: a DATE as written, a UTC DATE-TIME moved to loc.
func untilIn(loc *time.Location) func(string) (Civil, error) {
	return func(raw string) (Civil, error) {
		if len(raw) == 8 {
			d, err := time.Parse("20060102", raw)
			if err != nil {
				return Civil{}, err
			}
			return Civil{Year: d.Year(), Month: d.Month(), Day: d.Day()}, nil
		}
		u, err := time.Parse("20060102T150405Z", raw)
		if err != nil {
			return Civil{}, err
		}
		l := u.In(loc)
		return Civil{Year: l.Year(), Month: l.Month(), Day: l.Day()}, nil
	}
}

// expand parses rule for a series that starts at start and lists the
// dates of its first n occurrences, walked by Next.
func expand(t *testing.T, rule, start string, n int) []string {
	t.Helper()
	s := series(t, rule, start, time.UTC)
	return walkDates(s, n)
}

func series(t *testing.T, rule, start string, loc *time.Location) Series {
	t.Helper()
	st := civ(t, start)
	r, err := ParseRRULE(rule, st, untilIn(loc))
	if err != nil {
		t.Fatalf("%s: %v", rule, err)
	}
	return Series{Start: st, Rule: r}
}

func walkDates(s Series, n int) []string {
	out := []string{s.Start.Date()}
	c := s.Start
	for len(out) < n {
		next, ok := s.Next(c)
		if !ok {
			break
		}
		out = append(out, next.Date())
		c = next
	}
	return out
}

// TestRFC5545Examples expands the examples of RFC 5545 (section 3.8.5.3)
// that fall in the subset, against the lists the RFC gives.
func TestRFC5545Examples(t *testing.T) {
	ny, _ := time.LoadLocation("America/New_York")
	for _, c := range []struct {
		rule, start string
		want        []string
	}{
		{"FREQ=DAILY;INTERVAL=10;COUNT=5", "1997-09-02T09:00",
			[]string{"1997-09-02", "1997-09-12", "1997-09-22", "1997-10-02", "1997-10-12"}},
		{"FREQ=WEEKLY;COUNT=10;WKST=SU;BYDAY=TU,TH", "1997-09-02T09:00",
			[]string{"1997-09-02", "1997-09-04", "1997-09-09", "1997-09-11", "1997-09-16", "1997-09-18",
				"1997-09-23", "1997-09-25", "1997-09-30", "1997-10-02"}},
		// UNTIL in UTC: 24 December 00:00Z is the 23rd in New York.
		{"FREQ=WEEKLY;INTERVAL=2;UNTIL=19971224T000000Z;WKST=SU;BYDAY=MO,WE,FR", "1997-09-01T09:00",
			[]string{"1997-09-01", "1997-09-03", "1997-09-05", "1997-09-15", "1997-09-17", "1997-09-19",
				"1997-09-29", "1997-10-01", "1997-10-03", "1997-10-13", "1997-10-15", "1997-10-17",
				"1997-10-27", "1997-10-29", "1997-10-31", "1997-11-10", "1997-11-12", "1997-11-14",
				"1997-11-24", "1997-11-26", "1997-11-28", "1997-12-08", "1997-12-10", "1997-12-12", "1997-12-22"}},
		{"FREQ=WEEKLY;INTERVAL=2;COUNT=4;BYDAY=TU,SU;WKST=MO", "1997-08-05T09:00",
			[]string{"1997-08-05", "1997-08-10", "1997-08-19", "1997-08-24"}},
		{"FREQ=WEEKLY;INTERVAL=2;COUNT=4;BYDAY=TU,SU;WKST=SU", "1997-08-05T09:00",
			[]string{"1997-08-05", "1997-08-17", "1997-08-19", "1997-08-31"}},
		{"FREQ=MONTHLY;COUNT=10;BYDAY=1FR", "1997-09-05T09:00",
			[]string{"1997-09-05", "1997-10-03", "1997-11-07", "1997-12-05", "1998-01-02", "1998-02-06",
				"1998-03-06", "1998-04-03", "1998-05-01", "1998-06-05"}},
		{"FREQ=MONTHLY;COUNT=6;BYDAY=-2MO", "1997-09-22T09:00",
			[]string{"1997-09-22", "1997-10-20", "1997-11-17", "1997-12-22", "1998-01-19", "1998-02-16"}},
	} {
		s := series(t, c.rule, c.start, ny)
		if got := walkDates(s, 100); !slices.Equal(got, c.want) {
			t.Errorf("%s:\n got %v\nwant %v", c.rule, got, c.want)
		}
		if last, ok := s.LastDay(); !ok || last.Date() != c.want[len(c.want)-1] {
			t.Errorf("%s: LastDay %v %v", c.rule, last, ok)
		}
	}
}

// TestSubsetForms checks each form of the subset against the dates Python's
// calendar module gives for the same months.
func TestSubsetForms(t *testing.T) {
	twoTU := []string{"2026-01-13", "2026-02-10", "2026-03-10", "2026-04-14", "2026-05-12", "2026-06-09", "2026-07-14", "2026-08-11"}
	lastFR := []string{"2026-01-30", "2026-02-27", "2026-03-27", "2026-04-24", "2026-05-29", "2026-06-26", "2026-07-31", "2026-08-28"}
	skip31 := []string{"2026-01-31", "2026-03-31", "2026-05-31", "2026-07-31", "2026-08-31", "2026-10-31", "2026-12-31", "2027-01-31"}
	clamp31 := []string{"2026-01-31", "2026-02-28", "2026-03-31", "2026-04-30", "2026-05-31", "2026-06-30", "2026-07-31", "2026-08-31"}
	for _, c := range []struct {
		rule, start string
		want        []string
	}{
		{"FREQ=MONTHLY;BYDAY=2TU", "2026-01-13T09:00", twoTU},
		{"FREQ=MONTHLY;BYDAY=TU;BYSETPOS=2", "2026-01-13T09:00", twoTU}, // Outlook
		{"FREQ=MONTHLY;BYDAY=-1FR", "2026-01-30T18:00", lastFR},
		{"FREQ=MONTHLY;BYDAY=FR;BYSETPOS=-1", "2026-01-30T18:00", lastFR},
		{"FREQ=MONTHLY;BYDAY=5FR", "2026-01-30T18:00", // no fifth Friday: skipped
			[]string{"2026-01-30", "2026-05-29", "2026-07-31", "2026-10-30", "2027-01-29", "2027-04-30"}},
		{"FREQ=MONTHLY;BYMONTHDAY=31", "2026-01-31T09:00", skip31},
		{"FREQ=MONTHLY", "2026-01-31T09:00", skip31},
		{"FREQ=MONTHLY;BYMONTHDAY=-1", "2026-01-31T09:00", clamp31},
		{"FREQ=MONTHLY;BYMONTHDAY=28,29,30;BYSETPOS=-1", "2026-01-30T09:00",
			[]string{"2026-01-30", "2026-02-28", "2026-03-30", "2026-04-30"}},
		{"FREQ=MONTHLY;BYMONTHDAY=15;INTERVAL=3", "2026-01-15T09:00",
			[]string{"2026-01-15", "2026-04-15", "2026-07-15"}},
		{"FREQ=WEEKLY;INTERVAL=2;BYDAY=MO,TH", "2026-01-05T10:00",
			[]string{"2026-01-05", "2026-01-08", "2026-01-19", "2026-01-22", "2026-02-02"}},
		{"FREQ=DAILY;BYDAY=MO,TU,WE,TH,FR", "2026-01-02T08:00",
			[]string{"2026-01-02", "2026-01-05", "2026-01-06", "2026-01-07", "2026-01-08", "2026-01-09", "2026-01-12"}},
		{"FREQ=WEEKLY;BYDAY=MO", "2026-01-07T08:00", // a start off the rule is the first occurrence
			[]string{"2026-01-07", "2026-01-12", "2026-01-19"}},
		{"FREQ=WEEKLY;COUNT=6;BYDAY=TU,TH", "2026-01-06T08:00",
			[]string{"2026-01-06", "2026-01-08", "2026-01-13", "2026-01-15", "2026-01-20", "2026-01-22"}},
		{"FREQ=WEEKLY;UNTIL=20260120", "2026-01-06T08:00",
			[]string{"2026-01-06", "2026-01-13", "2026-01-20"}},
		{"FREQ=YEARLY", "2024-02-29T09:00", []string{"2024-02-29", "2028-02-29", "2032-02-29"}},
		{"FREQ=YEARLY;BYMONTH=2;BYMONTHDAY=-1", "2024-02-29T09:00",
			[]string{"2024-02-29", "2025-02-28", "2026-02-28", "2027-02-28", "2028-02-29"}},
		{"FREQ=YEARLY;BYMONTH=3;BYMONTHDAY=15", "1980-03-15", []string{"1980-03-15", "1981-03-15"}},
		{"freq=daily;count=3", "2026-01-30T09:00", []string{"2026-01-30", "2026-01-31", "2026-02-01"}},
	} {
		if got := expand(t, c.rule, c.start, len(c.want)+2); !slices.Equal(got[:min(len(got), len(c.want))], c.want) {
			t.Errorf("%s from %s:\n got %v\nwant %v", c.rule, c.start, got, c.want)
		}
	}
	// The two equivalent forms read as the same rule.
	if a, b := series(t, "FREQ=MONTHLY;BYDAY=TU;BYSETPOS=2", "2026-01-13T09:00", time.UTC).Rule,
		series(t, "FREQ=MONTHLY;BYDAY=2TU", "2026-01-13T09:00", time.UTC).Rule; !reflect.DeepEqual(a, b) {
		t.Errorf("BYSETPOS form %+v, ranked %+v", a, b)
	}
	if r := series(t, "FREQ=DAILY;BYDAY=MO,TU,WE,TH,FR", "2026-01-02T08:00", time.UTC).Rule; r.Freq != Weekly || len(r.Days) != 5 {
		t.Errorf("DAILY;BYDAY read as %+v", r)
	}
	// COUNT counts the occurrences an EXDATE takes away: the series ends
	// on the sixth date whatever the exceptions.
	s := series(t, "FREQ=WEEKLY;COUNT=6;BYDAY=TU,TH", "2026-01-06T08:00", time.UTC)
	if last, _ := s.LastDay(); last.Date() != "2026-01-22" || s.IsOccurrence(civ(t, "2026-01-27T08:00")) {
		t.Errorf("COUNT=6 ends %v", last)
	}
}

// TestOrrbyLastDayForms: the rules Orrby already writes (SimpleRule) and the
// rows before 1.6 (LegacyRule) keep "the last day of a shorter month".
func TestOrrbyLastDayForms(t *testing.T) {
	for _, c := range []struct {
		start string
		rep   Repeat
		rrule string
	}{
		{"2026-01-29T09:00", Monthly, "FREQ=MONTHLY;BYMONTHDAY=28,29;BYSETPOS=-1"},
		{"2026-01-30T09:00", Monthly, "FREQ=MONTHLY;BYMONTHDAY=28,29,30;BYSETPOS=-1"},
		{"2026-01-31T09:00", Monthly, "FREQ=MONTHLY;BYMONTHDAY=-1"},
		{"2026-01-15T09:00", Monthly, "FREQ=MONTHLY;BYMONTHDAY=15"},
		{"2024-02-29T09:00", Yearly, "FREQ=YEARLY;BYMONTH=2;BYMONTHDAY=-1"},
		{"2026-03-15T09:00", Yearly, "FREQ=YEARLY"},
		{"2026-01-08T09:00", Weekly, "FREQ=WEEKLY;BYDAY=TH"},
		{"2026-01-08T09:00", Daily, "FREQ=DAILY"},
	} {
		st := civ(t, c.start)
		legacy := Series{Start: st, Rule: LegacyRule(c.rep, Civil{})}
		if got := legacy.Canon().RRULE(""); got != c.rrule {
			t.Errorf("%s %s: RRULE %q, want %q", c.rep, c.start, got, c.rrule)
		}
		parsed, err := ParseRRULE(c.rrule, st, nil)
		if err != nil || !reflect.DeepEqual(parsed, legacy.Canon()) {
			t.Errorf("%s: parsed %+v %v, legacy %+v", c.rrule, parsed, err, legacy.Canon())
		}
		// The walk is NextCivil's, the walk of the rows before 1.6.
		o := st
		for i := range 40 {
			want := NextCivil(o, c.rep, st.Day, st.Month)
			got, ok := legacy.Next(o)
			if !ok || got != want {
				t.Fatalf("%s %s step %d: %v, NextCivil %v", c.rep, c.start, i, got, want)
			}
			o = got
		}
	}
}

func TestForeignRules(t *testing.T) {
	start := Civil{Year: 2026, Month: time.January, Day: 13, Hour: 9}
	for _, rule := range []string{
		"FREQ=HOURLY;INTERVAL=4", "FREQ=MINUTELY", "FREQ=SECONDLY", "INTERVAL=2", "",
		"FREQ=MONTHLY;BYDAY=MO,TU,WE,TH,FR;BYSETPOS=-1", "FREQ=MONTHLY;BYDAY=TU;BYSETPOS=2,4",
		"FREQ=MONTHLY;BYDAY=TU", "FREQ=MONTHLY;BYDAY=6TU", "FREQ=MONTHLY;BYDAY=1TU,3TU",
		"FREQ=MONTHLY;BYMONTHDAY=1,15", "FREQ=MONTHLY;BYMONTHDAY=-3", "FREQ=MONTHLY;BYMONTHDAY=13;BYSETPOS=1",
		"FREQ=MONTHLY;BYMONTHDAY=28,29,30;BYSETPOS=1", "FREQ=MONTHLY;BYMONTH=1",
		"FREQ=YEARLY;BYDAY=1MO", "FREQ=YEARLY;BYWEEKNO=20", "FREQ=YEARLY;BYYEARDAY=100", "FREQ=YEARLY;BYMONTH=3",
		"FREQ=YEARLY;BYMONTHDAY=13", "FREQ=YEARLY;BYMONTH=1;BYMONTHDAY=-1",
		"FREQ=DAILY;BYHOUR=9,17", "FREQ=DAILY;BYMINUTE=30", "FREQ=DAILY;BYSECOND=1", "FREQ=DAILY;INTERVAL=2;BYDAY=MO",
		"FREQ=WEEKLY;BYDAY=1MO", "FREQ=WEEKLY;BYMONTHDAY=3", "FREQ=WEEKLY;INTERVAL=0", "FREQ=WEEKLY;INTERVAL=1001",
		"FREQ=DAILY;COUNT=2;UNTIL=20260201", "FREQ=DAILY;COUNT=0", "FREQ=DAILY;COUNT=100001", "FREQ=DAILY;X-NAME=1",
		"FREQ=DAILY;FREQ=DAILY", "FREQ=DAILY;RSCALE=GREGORIAN", "FREQ=DAILY;WKST=XX", "FREQ=DAILY;garbage",
		"FREQ=DAILY;UNTIL=20260201", // no untilDay given
	} {
		if _, err := ParseRRULE(rule, start, nil); !errors.Is(err, ErrForeign) {
			t.Errorf("%q: %v, want ErrForeign", rule, err)
		}
	}
	// An UNTIL before 1900 is a date out of range; after 2999, the end.
	if _, err := ParseRRULE("FREQ=YEARLY;UNTIL=18991231", start, untilIn(time.UTC)); !errors.Is(err, ErrCivil) {
		t.Errorf("UNTIL 1899: %v", err)
	}
	r, err := ParseRRULE("FREQ=YEARLY;UNTIL=30500101", start, untilIn(time.UTC))
	if err != nil || r.Until.Date() != "2999-12-31" {
		t.Errorf("UNTIL 3050: %+v %v", r.Until, err)
	}
}

// TestYearsAndClocks: 1900 and 2999, and the clocks that change.
func TestYearsAndClocks(t *testing.T) {
	if _, err := ParseCivil("1900-01-01", "00:00"); err != nil {
		t.Errorf("1900: %v", err)
	}
	birthday := series(t, "FREQ=YEARLY", "1900-03-15", time.UTC)
	if !birthday.IsOccurrence(civ(t, "2999-03-15")) || birthday.IsOccurrence(civ(t, "2999-03-16")) {
		t.Error("a yearly series from 1900 misses 2999")
	}
	if _, ok := birthday.Next(civ(t, "2999-03-15")); ok {
		t.Error("an occurrence past 2999")
	}
	if got := expand(t, "FREQ=DAILY", "2999-12-30T23:59", 5); !slices.Equal(got, []string{"2999-12-30", "2999-12-31"}) {
		t.Errorf("past 2999: %v", got)
	}
	// A series at 9:00 in Paris stays at 9:00 when the clocks go forward.
	paris, _ := time.LoadLocation("Europe/Paris")
	s := series(t, "FREQ=WEEKLY", "2026-03-23T09:00", paris)
	second, _ := s.Next(s.Start)
	if a, b := Instant(s.Start, paris), Instant(second, paris); a.Hour() != 8 || b.Hour() != 7 || second.Hour != 9 {
		t.Errorf("9:00 Paris across the change: %v then %v (%v)", a, b, second)
	}
}

func TestNextAfterSeries(t *testing.T) {
	paris, _ := time.LoadLocation("Europe/Paris")
	at := func(s string) time.Time { return Instant(civ(t, s), paris) }
	for _, c := range []struct {
		rule, start, now, want string
	}{
		{"FREQ=DAILY", "2026-01-01T09:00", "2026-03-10T10:00", "2026-03-11"},
		{"FREQ=DAILY", "2026-01-01T09:00", "2026-03-10T08:00", "2026-03-10"},
		{"FREQ=WEEKLY;BYDAY=MO,TH", "2026-01-05T09:00", "2026-03-10T10:00", "2026-03-12"},
		{"FREQ=MONTHLY;BYDAY=-1FR", "2026-01-30T18:00", "2026-03-28T10:00", "2026-04-24"},
		{"FREQ=DAILY", "2026-05-01T09:00", "2026-01-01T10:00", "2026-05-02"}, // after the start
		{"FREQ=DAILY;COUNT=3", "2026-01-01T09:00", "2026-06-01T10:00", ""},
		{"FREQ=YEARLY", "1900-01-01T09:00", "2999-06-01T10:00", ""},
	} {
		s := series(t, c.rule, c.start, paris)
		got, ok := s.NextAfter(paris, at(c.now))
		if c.want == "" && ok || c.want != "" && (!ok || got.Date() != c.want) {
			t.Errorf("%s from %s at %s: %v %v, want %q", c.rule, c.start, c.now, got, ok, c.want)
		}
	}
}

// TestCostBounded: a jump in constant time, and a rule that never comes
// back looks at a bounded number of periods.
func TestCostBounded(t *testing.T) {
	daily := Series{Start: civ(t, "1900-01-01T09:00"), Rule: Rule{Freq: Daily}}
	w := daily.walker()
	if !w.isOccurrence(civ(t, "2999-12-31T09:00")) || w.visits != 1 {
		t.Errorf("IsOccurrence in 2999: visits %d", w.visits)
	}
	w = daily.walker()
	if got := w.skipTo(civ(t, "2999-06-01")); got.Date() != "2999-05-31" || w.visits != 1 {
		t.Errorf("SkipTo 2999: %v, visits %d", got, w.visits)
	}
	weekly := Series{Start: civ(t, "1900-01-01T09:00"), Rule: Rule{Freq: Weekly, Interval: 3, Days: []time.Weekday{time.Monday, time.Friday}}}
	w = weekly.walker()
	if got := w.skipTo(civ(t, "2026-06-01")); less(civ(t, "2026-06-01"), got) || !weekly.IsOccurrence(got) || w.visits > 2 {
		t.Errorf("weekly SkipTo: %v, visits %d", got, w.visits)
	}
	never := Series{Start: civ(t, "2026-04-30T09:00"), Rule: Rule{Freq: Monthly, Interval: 12, MonthDay: 31}}
	w = never.walker()
	if _, ok := w.next(never.Start); ok || w.visits > maxEmpty+2 {
		t.Errorf("a rule without a second occurrence: visits %d", w.visits)
	}
	if _, ok := never.NextAfter(time.UTC, time.Now()); ok {
		t.Error("NextAfter of a rule that never comes back")
	}
	count := Series{Start: civ(t, "1900-01-01T09:00"), Rule: Rule{Freq: Daily, Count: maxCount}}
	if last, ok := count.LastDay(); !ok || last != civ(t, "1900-01-01").AddDays(maxCount-1) {
		t.Errorf("COUNT=100000: %v", last)
	}
	start := time.Now()
	for range 1000 {
		s := Series{Start: civ(t, "1900-01-01T09:00"), Rule: Rule{Freq: Weekly, Interval: 2, Days: []time.Weekday{time.Tuesday, time.Thursday}}}
		s.IsOccurrence(civ(t, "2999-12-31T09:00"))
		s.SkipTo(civ(t, "2999-12-31"))
	}
	if d := time.Since(start); d > time.Second {
		t.Errorf("1000 jumps over 1100 years took %v", d)
	}
}

// randomRule is a rule of the subset, and a start, drawn from rng.
func randomRule(rng *rand.Rand) (Civil, Rule) {
	start := Civil{Year: 1990 + rng.IntN(50), Month: time.Month(1 + rng.IntN(12)), Hour: rng.IntN(24), Minute: rng.IntN(60)}
	start.Day = 1 + rng.IntN(DaysIn(start.Year, start.Month))
	r := Rule{Interval: 1 + rng.IntN(3), WeekStart: time.Weekday(rng.IntN(7))}
	if rng.IntN(10) == 0 {
		r.Interval = 1 + rng.IntN(maxInterval)
	}
	switch rng.IntN(4) {
	case 0:
		r.Freq = Daily
	case 1:
		r.Freq = Weekly
		for d := range 7 {
			if rng.IntN(3) == 0 {
				r.Days = append(r.Days, time.Weekday(d))
			}
		}
	case 2:
		r.Freq = Monthly
		if rng.IntN(2) == 0 {
			r.Nth, r.NthDay = []int{1, 2, 3, 4, 5, -1, -2, -5}[rng.IntN(8)], time.Weekday(rng.IntN(7))
		} else {
			r.MonthDay, r.Clamp = []int{0, 1, 15, 28, 29, 30, 31, -1}[rng.IntN(8)], rng.IntN(2) == 0
		}
	default:
		r.Freq = Yearly
		r.Clamp = rng.IntN(2) == 0
		if rng.IntN(3) == 0 {
			start.Year, start.Month, start.Day = 1992+4*rng.IntN(10), time.February, 29
		}
	}
	switch rng.IntN(3) {
	case 0:
		r.Count = 1 + rng.IntN(60)
	case 1:
		r.Until = dateOf(start.AddDays(rng.IntN(4000)))
	}
	return start, r
}

// TestRuleProperties, with a fixed seed: Canon then RRULE then ParseRRULE
// gives the same rule; the occurrences never come before the start nor
// after UNTIL or COUNT; Next, IsOccurrence, SkipTo and LastDay agree; the
// JSON goes and comes back.
func TestRuleProperties(t *testing.T) {
	rng := rand.New(rand.NewPCG(68, 2026)) //nolint:gosec // G404: a fixed seed, on purpose
	cases := 3000
	if testing.Short() {
		cases = 300 // under -race in the CI; the long tests take them all
	}
	for i := range cases {
		start, raw := randomRule(rng)
		s := Series{Start: start, Rule: raw}
		c := s.Canon()
		name := fmt.Sprintf("#%d %+v from %v", i, raw, start)
		if again := (Series{Start: start, Rule: c}).Canon(); !reflect.DeepEqual(again, c) {
			t.Fatalf("%s: Canon not stable: %+v then %+v", name, c, again)
		}
		uv := ""
		if !c.Until.isZero() {
			uv = strings.ReplaceAll(c.Until.Date(), "-", "")
		}
		text := c.RRULE(uv)
		back, err := ParseRRULE(text, start, untilIn(time.UTC))
		if err != nil || !reflect.DeepEqual(back, c) {
			t.Fatalf("%s: %q read back as %+v (%v), want %+v", name, text, back, err, c)
		}
		s = Series{Start: start, Rule: c}
		var occ []Civil
		for o, ok := start, true; ok && len(occ) < 60; o, ok = s.Next(o) {
			occ = append(occ, o)
		}
		for k, o := range occ {
			switch {
			case k > 0 && !less(occ[k-1], o):
				t.Fatalf("%s: %v after %v", name, o, occ[k-1])
			case less(o, start):
				t.Fatalf("%s: %v before the start", name, o)
			case !c.Until.isZero() && o.Date() > c.Until.Date():
				t.Fatalf("%s: %v after UNTIL", name, o)
			case c.Count > 0 && k >= c.Count:
				t.Fatalf("%s: more than COUNT", name)
			case !s.IsOccurrence(o):
				t.Fatalf("%s: Next gives %v, IsOccurrence says no", name, o)
			case o.Hour != start.Hour || o.Minute != start.Minute:
				t.Fatalf("%s: %v off the start's time", name, o)
			}
			if k > 0 && dayNum(o)-dayNum(occ[k-1]) <= 400 {
				// Nothing between two occurrences.
				for d := dateOf(occ[k-1]).AddDays(1); d.Date() < o.Date(); d = d.AddDays(1) {
					d.Hour, d.Minute = start.Hour, start.Minute
					if s.IsOccurrence(d) {
						t.Fatalf("%s: %v skipped by Next", name, d)
					}
				}
				if sk := s.SkipTo(o); less(o, sk) || less(sk, start) || !s.IsOccurrence(sk) {
					t.Fatalf("%s: SkipTo(%v) = %v", name, o, sk)
				}
			}
		}
		if last, ok := s.LastDay(); (c.Count > 0 || !c.Until.isZero()) && len(occ) < 60 {
			if !ok || last.Date() != occ[len(occ)-1].Date() {
				t.Fatalf("%s: LastDay %v %v, last walked %v", name, last, ok, occ[len(occ)-1])
			}
		}
		// The JSON keeps all but WeekStart (the server keeps it) and a
		// yearly Clamp (29 February, kept the same way).
		b, err := json.Marshal(c)
		if err != nil {
			t.Fatal(err)
		}
		var j Rule
		if err := json.Unmarshal(b, &j); err != nil {
			t.Fatalf("%s: %s: %v", name, b, err)
		}
		j.WeekStart = c.WeekStart
		want := c
		if c.Freq == Yearly {
			want.Clamp = false
		}
		if got := (Series{Start: start, Rule: j}).Canon(); !reflect.DeepEqual(got, want) {
			t.Fatalf("%s: JSON %s read back as %+v", name, b, got)
		}
	}
}

func TestRuleJSON(t *testing.T) {
	r := Rule{Freq: Weekly, Interval: 2, Days: []time.Weekday{time.Thursday, time.Monday}, Count: 10, WeekStart: time.Monday}
	b, _ := json.Marshal(r)
	if want := `{"freq":"weekly","interval":2,"days":["MO","TH"],"monthly":null,"until":null,"count":10}`; string(b) != want {
		t.Errorf("JSON %s, want %s", b, want)
	}
	m := Rule{Freq: Monthly, Interval: 1, MonthDay: 31, Clamp: true, Until: Civil{Year: 2026, Month: 6, Day: 30}}
	b, _ = json.Marshal(m)
	if want := `{"freq":"monthly","interval":1,"days":[],"monthly":{"day":31,"clamp":true},"until":"2026-06-30","count":null}`; string(b) != want {
		t.Errorf("JSON %s, want %s", b, want)
	}
	n := Rule{Freq: Monthly, Interval: 1, Nth: -1, NthDay: time.Tuesday}
	b, _ = json.Marshal(n)
	if want := `{"freq":"monthly","interval":1,"days":[],"monthly":{"nth":-1,"weekday":"TU"},"until":null,"count":null}`; string(b) != want {
		t.Errorf("JSON %s, want %s", b, want)
	}
	var bad Rule
	if err := json.Unmarshal([]byte(`{"freq":"daily","until":"2026-02-30"}`), &bad); err == nil {
		t.Error("an until that is not a date")
	}
	if err := json.Unmarshal([]byte(`{"freq":"monthly","monthly":{"day":15,"clamp":true}}`), &bad); err != nil || bad.Clamp || bad.MonthDay != 15 {
		t.Errorf("a clamp on the 15th kept: %+v %v", bad, err)
	}
}

func TestCheckRule(t *testing.T) {
	start := Civil{Year: 2026, Month: time.January, Day: 13, Hour: 9} // a Tuesday, the second of the month
	day := func(s string) Civil { return civ(t, s) }
	for _, c := range []struct {
		json  string
		start Civil
		want  map[string]string
	}{
		{`{"freq":"weekly","interval":2,"days":["TU","TH"],"count":10}`, start, nil},
		{`{"freq":"monthly","monthly":{"nth":2,"weekday":"TU"}}`, start, nil},
		{`{"freq":"monthly","monthly":{"day":13}}`, start, nil},
		{`{"freq":"monthly","monthly":{"day":31,"clamp":true}}`, day("2026-02-28"), nil},
		{`{"freq":"monthly","monthly":{"day":-1}}`, day("2026-02-28"), nil},
		{`{"freq":"yearly","until":"2030-01-13"}`, start, nil},
		{`{"freq":"hourly"}`, start, map[string]string{"rule.freq": "invalid"}},
		{`{"freq":"daily","interval":1000}`, start, map[string]string{"rule.interval": "invalid"}},
		{`{"freq":"daily","interval":0}`, start, map[string]string{"rule.interval": "invalid"}},
		{`{"freq":"weekly","days":[]}`, start, map[string]string{"rule.days": "required"}},
		{`{"freq":"weekly","days":["XX"]}`, start, map[string]string{"rule.days": "invalid"}},
		{`{"freq":"daily","days":["MO"]}`, start, map[string]string{"rule.days": "invalid"}},
		{`{"freq":"monthly","monthly":{"nth":-2,"weekday":"TU"}}`, start, map[string]string{"rule.monthly": "invalid"}},
		{`{"freq":"monthly","monthly":{"nth":2,"weekday":"XX"}}`, start, map[string]string{"rule.monthly": "invalid"}},
		{`{"freq":"monthly","monthly":{"day":32}}`, start, map[string]string{"rule.monthly": "invalid"}},
		{`{"freq":"yearly","monthly":{"day":13}}`, start, map[string]string{"rule.monthly": "invalid"}},
		{`{"freq":"daily","count":1000}`, start, map[string]string{"rule.count": "invalid"}},
		{`{"freq":"daily","until":"2026-01-12"}`, start, map[string]string{"rule.until": "before_start"}},
		{`{"freq":"daily","until":"1899-01-12"}`, start, map[string]string{"rule.until": "invalid"}},
		{`{"freq":"daily","until":"2027-01-12","count":3}`, start, map[string]string{"rule": "both"}},
		{`{"freq":"weekly","days":["MO"]}`, start, map[string]string{"rule": "start_not_occurrence"}},
		{`{"freq":"monthly","monthly":{"nth":3,"weekday":"TU"}}`, start, map[string]string{"rule": "start_not_occurrence"}},
		{`{"freq":"monthly","monthly":{"nth":-1,"weekday":"TU"}}`, start, map[string]string{"rule": "start_not_occurrence"}},
		{`{"freq":"monthly","monthly":{"day":15}}`, start, map[string]string{"rule": "start_not_occurrence"}},
		{`{"freq":"monthly","monthly":{"day":31}}`, day("2026-02-28"), map[string]string{"rule": "start_not_occurrence"}},
	} {
		var r Rule
		if err := json.Unmarshal([]byte(c.json), &r); err != nil {
			t.Fatalf("%s: %v", c.json, err)
		}
		if got := CheckRule(r, c.start); !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s: %v, want %v", c.json, got, c.want)
		}
	}
}
