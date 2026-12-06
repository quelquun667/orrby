package recur

import (
	"testing"
	"time"
)

func civil(t *testing.T, date, clock string) Civil {
	t.Helper()
	c, err := ParseCivil(date, clock)
	if err != nil {
		t.Fatalf("ParseCivil(%q, %q): %v", date, clock, err)
	}
	return c
}

func zone(t *testing.T, name string) *time.Location {
	t.Helper()
	loc, ok := LoadZone(name)
	if !ok {
		t.Fatalf("zone %q unknown", name)
	}
	return loc
}

func TestParseCivil(t *testing.T) {
	for _, bad := range [][2]string{
		{"2026-04-31", "09:00"}, {"2027-02-29", "09:00"}, {"2026-13-01", "09:00"}, {"1899-12-31", "09:00"},
		{"3000-01-01", "09:00"}, {"2026-01-01", "24:00"}, {"2026-01-01", "9:00"}, {"2026-1-1", "09:00"}, {"", ""},
	} {
		if _, err := ParseCivil(bad[0], bad[1]); err == nil {
			t.Errorf("ParseCivil(%q, %q) accepted", bad[0], bad[1])
		}
	}
	c := civil(t, "2028-02-29", "23:59")
	if c.String() != "2028-02-29T23:59" {
		t.Errorf("String = %q", c.String())
	}
	if back, err := ParseStored(c.String()); err != nil || back != c {
		t.Errorf("parseStored = %v, %v", back, err)
	}
}

// The next occurrence of each repeat, ends of months and leap years
// included: a series keeps the day it started on (its anchor) and falls on
// the last day of a shorter month.
func TestNextCivil(t *testing.T) {
	cases := []struct {
		name        string
		from        string
		repeat      Repeat
		anchorDay   int
		anchorMonth time.Month
		want        string
	}{
		{"daily", "2026-11-19T09:00", Daily, 19, 11, "2026-11-20T09:00"},
		{"daily over the year", "2026-12-31T07:30", Daily, 31, 12, "2027-01-01T07:30"},
		{"daily over 28 February of a leap year", "2028-02-28T09:00", Daily, 28, 2, "2028-02-29T09:00"},
		{"weekly", "2026-11-19T09:00", Weekly, 19, 11, "2026-11-26T09:00"},
		{"weekly over a month", "2026-02-26T18:00", Weekly, 26, 2, "2026-03-05T18:00"},
		{"monthly", "2026-01-15T09:00", Monthly, 15, 1, "2026-02-15T09:00"},
		{"monthly 31 to a 28-day February", "2026-01-31T09:00", Monthly, 31, 1, "2026-02-28T09:00"},
		{"monthly 31 to a 29-day February", "2028-01-31T09:00", Monthly, 31, 1, "2028-02-29T09:00"},
		{"monthly back to the 31st after February", "2026-02-28T09:00", Monthly, 31, 1, "2026-03-31T09:00"},
		{"monthly 31 to April", "2026-03-31T09:00", Monthly, 31, 1, "2026-04-30T09:00"},
		{"monthly 30 stays 30", "2026-04-30T09:00", Monthly, 30, 4, "2026-05-30T09:00"},
		{"monthly over the year", "2026-12-31T09:00", Monthly, 31, 12, "2027-01-31T09:00"},
		{"yearly", "2026-11-19T09:00", Yearly, 19, 11, "2027-11-19T09:00"},
		{"yearly 29 February to a common year", "2028-02-29T09:00", Yearly, 29, 2, "2029-02-28T09:00"},
		{"yearly back to 29 February in a leap year", "2031-02-28T09:00", Yearly, 29, 2, "2032-02-29T09:00"},
		{"yearly without an anchor keeps the date", "2026-06-10T09:00", Yearly, 0, 0, "2027-06-10T09:00"},
		{"once does not move", "2026-06-10T09:00", Once, 10, 6, "2026-06-10T09:00"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			from, err := ParseStored(c.from)
			if err != nil {
				t.Fatal(err)
			}
			if got := NextCivil(from, c.repeat, c.anchorDay, c.anchorMonth).String(); got != c.want {
				t.Errorf("NextCivil(%s) = %s, want %s", c.from, got, c.want)
			}
		})
	}
}

// A wall-clock time is the same time of day on both sides of a change of
// the clocks: 9:00 in Paris is 8:00 UTC in winter and 7:00 UTC in summer.
// A time skipped in spring reads as an hour later; a time that happens
// twice in autumn is the first of the two.
func TestInstantAcrossClockChanges(t *testing.T) {
	paris := zone(t, "Europe/Paris")
	ny := zone(t, "America/New_York")
	lordHowe := zone(t, "Australia/Lord_Howe") // a 30-minute change
	cases := []struct {
		name string
		at   string
		loc  *time.Location
		want string
	}{
		{"Paris winter", "2026-03-28T09:00", paris, "2026-03-28T08:00:00Z"},
		{"Paris summer", "2026-03-29T09:00", paris, "2026-03-29T07:00:00Z"},
		{"Paris skipped 02:30", "2026-03-29T02:30", paris, "2026-03-29T01:30:00Z"},
		{"Paris twice 02:30, the first", "2026-10-25T02:30", paris, "2026-10-25T00:30:00Z"},
		{"Paris after the autumn change", "2026-10-25T09:00", paris, "2026-10-25T08:00:00Z"},
		{"New York skipped 02:15", "2026-03-08T02:15", ny, "2026-03-08T07:15:00Z"},
		{"New York twice 01:30, the first", "2026-11-01T01:30", ny, "2026-11-01T05:30:00Z"},
		{"Lord Howe skipped 02:10", "2026-10-04T02:10", lordHowe, "2026-10-03T15:40:00Z"},
		{"UTC", "2026-06-01T12:00", time.UTC, "2026-06-01T12:00:00Z"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			at, err := ParseStored(c.at)
			if err != nil {
				t.Fatal(err)
			}
			if got := Instant(at, c.loc).Format(time.RFC3339); got != c.want {
				t.Errorf("Instant(%s) = %s, want %s", c.at, got, c.want)
			}
		})
	}
}

// "Every day at 9:00" in Paris stays at 9:00 on the wall clock through the
// spring and the autumn changes; its moment in UTC moves by an hour.
func TestDailySeriesAcrossClockChanges(t *testing.T) {
	paris := zone(t, "Europe/Paris")
	for _, c := range []struct {
		from, now, want, wantUTC string
	}{
		{"2026-03-28T09:00", "2026-03-28T08:30:00Z", "2026-03-29T09:00", "2026-03-29T07:00:00Z"},
		{"2026-10-24T09:00", "2026-10-24T07:30:00Z", "2026-10-25T09:00", "2026-10-25T08:00:00Z"},
	} {
		from, _ := ParseStored(c.from)
		now, _ := time.Parse(time.RFC3339, c.now)
		next, ok := NextAfter(from, Daily, from.Day, from.Month, paris, now)
		if !ok || next.String() != c.want {
			t.Errorf("NextAfter(%s) = %s %v, want %s", c.from, next, ok, c.want)
		}
		if got := Instant(next, paris).Format(time.RFC3339); got != c.wantUTC {
			t.Errorf("Instant(%s) = %s, want %s", next, got, c.wantUTC)
		}
	}
}

// Marking done a series missed for a while brings it to its next time to
// come, in one call and few steps; a time later today still counts.
func TestNextAfterSkipsWhatIsPast(t *testing.T) {
	paris := zone(t, "Europe/Paris")
	now := time.Date(2026, 11, 19, 10, 0, 0, 0, time.UTC) // 11:00 in Paris
	cases := []struct {
		from   string
		repeat Repeat
		want   string
	}{
		{"2026-11-12T09:00", Daily, "2026-11-20T09:00"},
		{"2026-11-12T18:00", Daily, "2026-11-19T18:00"},
		{"2001-01-01T09:00", Daily, "2026-11-20T09:00"},
		{"2001-01-01T09:00", Weekly, "2026-11-23T09:00"}, // 1 January 2001 was a Monday
		{"2026-11-19T11:30", Weekly, "2026-11-26T11:30"}, // the current one is done: the next
		{"2026-01-31T08:00", Monthly, "2026-11-30T08:00"},
		{"2020-02-29T08:00", Yearly, "2027-02-28T08:00"},
		{"2026-12-24T08:00", Daily, "2026-12-25T08:00"}, // done ahead of time: the one after
	}
	for _, c := range cases {
		from, _ := ParseStored(c.from)
		next, ok := NextAfter(from, c.repeat, from.Day, from.Month, paris, now)
		if !ok || next.String() != c.want {
			t.Errorf("NextAfter(%s, %s) = %s %v, want %s", c.from, c.repeat, next, ok, c.want)
		}
	}
	// Once has no next; nor has a series past the last year allowed.
	if _, ok := NextAfter(civil(t, "2026-11-12", "09:00"), Once, 12, 11, paris, now); ok {
		t.Error("Once has a next occurrence")
	}
	if _, ok := NextAfter(civil(t, "2999-12-31", "09:00"), Yearly, 31, 12, paris, now); ok {
		t.Error("a series went past 2999")
	}
}

// The rules alone, without HTTP nor a database: those of the Reminders
// tests, through the exported names, and the skip-ahead of NextAfter
// compared with a walk one step at a time.

func TestLoadZone(t *testing.T) {
	for _, bad := range []string{"", "Local", "Mars/Olympus", "../../etc/passwd", "Europe/Paris\x00"} {
		if _, ok := LoadZone(bad); ok {
			t.Errorf("LoadZone(%q) accepted", bad)
		}
	}
	if loc, ok := LoadZone("Asia/Kolkata"); !ok || loc.String() != "Asia/Kolkata" {
		t.Errorf("LoadZone(Asia/Kolkata) = %v, %v", loc, ok)
	}
	// Read once, then from the cache; a refused name is not kept.
	a, _ := LoadZone("Europe/Lisbon")
	b, _ := LoadZone("Europe/Lisbon")
	if a != b {
		t.Error("the zone was read twice")
	}
	if _, kept := zones.Load("Mars/Olympus"); kept {
		t.Error("a refused name is in the cache")
	}
}

// walk is NextAfter without its skip-ahead: one occurrence at a time.
func walk(c Civil, r Repeat, anchorDay int, anchorMonth time.Month, loc *time.Location, now time.Time) (Civil, bool) {
	for {
		c = NextCivil(c, r, anchorDay, anchorMonth)
		if c.Year > MaxYear {
			return c, false
		}
		if Instant(c, loc).After(now) {
			return c, true
		}
	}
}

// The skip-ahead of NextAfter lands where walking one step at a time does,
// for every repeat, across changes of the clocks, ends of months and 29
// February, from starts days to decades before now.
func TestNextAfterSkipEqualsTheWalk(t *testing.T) {
	zonesTried := []*time.Location{zone(t, "Europe/Paris"), zone(t, "America/New_York"), zone(t, "Pacific/Auckland"), time.UTC}
	starts := []string{"2001-01-31T02:30", "2012-02-29T23:30", "2025-10-26T02:30", "2026-03-29T02:30",
		"2026-10-25T01:30", "2026-11-18T09:00", "2026-11-19T10:59", "2026-11-19T11:00", "2026-11-19T23:59"}
	nows := []time.Time{
		time.Date(2026, 11, 19, 10, 0, 0, 0, time.UTC),
		time.Date(2027, 3, 28, 1, 30, 0, 0, time.UTC),
		time.Date(2026, 10, 25, 0, 30, 0, 0, time.UTC),
	}
	for _, loc := range zonesTried {
		for _, s := range starts {
			from, err := ParseStored(s)
			if err != nil {
				t.Fatal(err)
			}
			for _, now := range nows {
				for _, r := range []Repeat{Daily, Weekly, Monthly, Yearly} {
					got, ok := NextAfter(from, r, from.Day, from.Month, loc, now)
					want, wantOK := walk(from, r, from.Day, from.Month, loc, now)
					if got != want || ok != wantOK {
						t.Errorf("%s %s from %s at %s: skip %s %v, walk %s %v", loc, r, s, now.Format(time.RFC3339), got, ok, want, wantOK)
					}
				}
			}
		}
	}
}

func TestDaysInAndAddDays(t *testing.T) {
	for _, c := range []struct {
		year  int
		month time.Month
		want  int
	}{{2026, 2, 28}, {2028, 2, 29}, {2100, 2, 28}, {2000, 2, 29}, {2026, 4, 30}, {2026, 12, 31}} {
		if got := DaysIn(c.year, c.month); got != c.want {
			t.Errorf("DaysIn(%d, %d) = %d, want %d", c.year, c.month, got, c.want)
		}
	}
	if got := civil(t, "2028-02-28", "23:30").AddDays(1).String(); got != "2028-02-29T23:30" {
		t.Errorf("AddDays over 28 February = %s", got)
	}
	if got := civil(t, "2026-12-31", "08:00").AddDays(-365).String(); got != "2025-12-31T08:00" {
		t.Errorf("AddDays back a year = %s", got)
	}
}
