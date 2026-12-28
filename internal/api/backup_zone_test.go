package api

import (
	"context"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/quelquun667/orrby/internal/serverzone"
)

// The automatic backup follows the server's time zone (#168). The tests
// that call serverzone.Set are never t.Parallel: the zone is global to the
// process; each puts it back with t.Cleanup.

// loadZone is the zone name, once per test: the timer compares pointers.
func loadZone(t *testing.T, name string) *time.Location {
	t.Helper()
	loc, err := time.LoadLocation(name)
	if err != nil {
		t.Skip("no time zone data:", err)
	}
	return loc
}

// utcAt is "2006-01-02 15:04" in UTC.
func utcAt(t *testing.T, s string) time.Time {
	t.Helper()
	v, err := time.Parse("2006-01-02 15:04", s)
	if err != nil {
		t.Fatal(err)
	}
	return v
}

// simulateBackups drives a timer the way the loop does, a look at the
// clock every 30 s from from to to, in the zone zoneAt gives at each look,
// and returns the instants (UTC) it started a backup at. The last
// successful backup is from: no catch-up.
func simulateBackups(s backupSchedule, from, to time.Time, zoneAt func(time.Time) *time.Location) []string {
	timer := newBackupTimer(s, from, from, zoneAt(from))
	var runs []string
	for now := from; now.Before(to); now = now.Add(30 * time.Second) {
		loc := zoneAt(now)
		if timer.due(s, now, loc) {
			runs = append(runs, now.UTC().Format("2006-01-02 15:04:05"))
			timer.started(now, loc)
		}
	}
	return runs
}

func TestBackupNextOnZone(t *testing.T) {
	paris := loadZone(t, "Europe/Paris")
	daily := backupSchedule{Enabled: true, Frequency: backupDaily, Time: "02:00", Keep: 7}
	now := utcAt(t, "2026-12-04 01:30")
	cases := []struct {
		name, old, want string
	}{
		// The study's example: 02:00 UTC announced, Paris's 02:00 of the
		// day is past (01:00 UTC): the announced one is kept.
		{"announced comes first", "2026-12-04 02:00", "2026-12-04 02:00"},
		// Paris's next (tomorrow 01:00 UTC) comes before the old one.
		{"new comes first", "2026-12-05 03:00", "2026-12-05 01:00"},
		// Past: never kept (the loop runs a due backup before it looks at
		// the zone).
		{"old past", "2026-12-04 01:00", "2026-12-05 01:00"},
		{"old now", "2026-12-04 01:30", "2026-12-05 01:00"},
		{"no old", "", "2026-12-05 01:00"},
	}
	for _, c := range cases {
		var old time.Time
		if c.old != "" {
			old = utcAt(t, c.old)
		}
		if got := backupNextOnZone(daily, old, now, paris); !got.Equal(utcAt(t, c.want)) {
			t.Errorf("%s: %s, want %s", c.name, got.UTC(), c.want)
		}
	}
	// An invalid schedule keeps an old start still to come, and has none
	// otherwise.
	bad := backupSchedule{Enabled: true, Frequency: "x", Time: "02:00", Keep: 1}
	if got := backupNextOnZone(bad, utcAt(t, "2026-12-04 02:00"), now, paris); !got.Equal(utcAt(t, "2026-12-04 02:00")) {
		t.Errorf("invalid schedule = %s", got)
	}
	if got := backupNextOnZone(bad, time.Time{}, now, paris); !got.IsZero() {
		t.Errorf("invalid schedule, no old = %s", got)
	}
}

func TestBackupTimerZoneChange(t *testing.T) {
	utc, paris, newYork := time.UTC, loadZone(t, "Europe/Paris"), loadZone(t, "America/New_York")
	daily := backupSchedule{Enabled: true, Frequency: backupDaily, Time: "02:00", Keep: 7}

	// The study's example: 02:00 in UTC; at 01:30 UTC the server moves to
	// Paris, whose 02:00 of the day (01:00 UTC) is past. The 02:00 UTC
	// announced still runs; the next ones are at 02:00 in Paris.
	switchAt := utcAt(t, "2026-12-04 01:30")
	got := simulateBackups(daily, utcAt(t, "2026-12-04 00:00"), utcAt(t, "2026-12-06 12:00"), func(now time.Time) *time.Location {
		if now.Before(switchAt) {
			return utc
		}
		return paris
	})
	want := []string{"2026-12-04 02:00:00", "2026-12-05 01:00:00", "2026-12-06 01:00:00"}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Errorf("UTC to Paris at 01:30 UTC = %v, want %v", got, want)
	}

	// Paris, then New York at 00:30 UTC (the 01:00 UTC announced runs, then
	// 02:00 in New York, 07:00 UTC), then UTC at noon (tomorrow's 02:00 UTC
	// comes before New York's 07:00 UTC).
	toNY, toUTC := utcAt(t, "2026-12-04 00:30"), utcAt(t, "2026-12-04 12:00")
	got = simulateBackups(daily, utcAt(t, "2026-12-04 00:00"), utcAt(t, "2026-12-06 12:00"), func(now time.Time) *time.Location {
		switch {
		case now.Before(toNY):
			return paris
		case now.Before(toUTC):
			return newYork
		}
		return utc
	})
	want = []string{"2026-12-04 01:00:00", "2026-12-04 07:00:00", "2026-12-05 02:00:00", "2026-12-06 02:00:00"}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Errorf("Paris to New York to UTC = %v, want %v", got, want)
	}

	// The same zone Set again (another pointer, same rules) moves nothing.
	paris2 := loadZone(t, "Europe/Paris")
	again := utcAt(t, "2026-12-04 00:30")
	got = simulateBackups(daily, utcAt(t, "2026-12-04 00:00"), utcAt(t, "2026-12-05 12:00"), func(now time.Time) *time.Location {
		if now.Before(again) {
			return paris
		}
		return paris2
	})
	want = []string{"2026-12-04 01:00:00", "2026-12-05 01:00:00"}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Errorf("Paris Set again = %v, want %v", got, want)
	}
}

// TestServerBackupLoopFollowsZone: the loop computes in serverzone.Current
// (not time.Local) and sees a change of zone at its next look at the clock.
// Not parallel: serverzone.Set is global.
func TestServerBackupLoopFollowsZone(t *testing.T) {
	paris, newYork := loadZone(t, "Europe/Paris"), loadZone(t, "America/New_York")
	t.Cleanup(func() { serverzone.Set(nil) })
	serverzone.Set(newYork)
	b := newBackupEnv(t)
	// Saved and run at the env's clock (today), where the admin confirmed:
	// the last successful backup is then after the clock below, no
	// catch-up.
	sched := onSchedule()
	sched["time"] = "02:00"
	wantStatus(t, b.schedule(sched), 200)
	wantStatus(t, b.runNow(), 202)
	var clock atomic.Int64
	set := func(s string) { clock.Store(utcAt(t, s).UnixNano()) }
	set("2026-12-04 06:00") // 01:00 in New York
	b.srv.now = func() time.Time { return time.Unix(0, clock.Load()).UTC() }
	ctx := context.Background()
	timer := b.srv.backupLoopStart(ctx, b.srv.now())
	runs := b.fake.writes
	step := func(at string, want int) {
		t.Helper()
		set(at)
		b.srv.backupLoopStep(ctx, &timer)
		settle(b.srv)
		if b.fake.writes-runs != want {
			t.Fatalf("at %s: %d automatic backups, want %d", at, b.fake.writes-runs, want)
		}
	}
	step("2026-12-04 06:59", 0)
	step("2026-12-04 07:00", 1) // 02:00 in New York, not in the process's zone

	// To UTC: tomorrow's 02:00 UTC comes before New York's 07:00 UTC.
	serverzone.Set(time.UTC)
	step("2026-12-04 07:01", 1)
	step("2026-12-05 01:59", 1)
	step("2026-12-05 02:00", 2)

	// The study's example: to Paris at 01:30 UTC; the 02:00 UTC announced
	// still runs.
	step("2026-12-06 01:29", 2)
	serverzone.Set(paris)
	step("2026-12-06 01:30", 2)
	step("2026-12-06 02:00", 3)

	// Then Paris's 02:00 (01:00 UTC). A storage move then: an hour later,
	// the "next" of the log in the zone in effect.
	b.srv.backups.mu.Lock()
	b.srv.backups.moveStarting = true
	b.srv.backups.mu.Unlock()
	step("2026-12-07 01:00", 3)
	if !strings.Contains(b.logs.String(), `"next":"2026-12-07T03:00:00+01:00"`) {
		t.Errorf("the next of the log is not in Paris's time:\n%s", b.logs.String())
	}
	b.srv.backups.mu.Lock()
	b.srv.backups.moveStarting = false
	b.srv.backups.mu.Unlock()
	step("2026-12-07 01:59", 3)
	step("2026-12-07 02:00", 4)
}

// TestBackupTimerClockChanges: a daily backup at a time a change of clock
// skips or repeats runs once that day. What Go's time.Date makes of such a
// time is not promised by its documentation; this test pins it: in Paris,
// the skipped 02:30 of 29/03 is 03:30 CEST and the repeated 02:30 of 25/10
// is the second one (CET); in New York, the skipped 02:30 of 08/03 is 01:30
// EST and the repeated 01:30 of 01/11 is the first one (EDT).
func TestBackupTimerClockChanges(t *testing.T) {
	// One rule in every zone, as cron: a time the clock skips runs once,
	// just after the jump, shifted by its length (never before the time
	// set); a time it repeats runs once, the first time. time.Date alone
	// picks by the sign of the offset (New York's skipped 02:30 at 01:30
	// EST, Paris's repeated 02:30 the second time).
	paris, newYork, sydney := loadZone(t, "Europe/Paris"), loadZone(t, "America/New_York"), loadZone(t, "Australia/Sydney")
	cases := []struct {
		name     string
		loc      *time.Location
		at       string
		from, to string
		want     []string
	}{
		// 29/03/2026: Paris goes from 02:00 CET to 03:00 CEST (01:00 UTC):
		// 02:30 runs at 03:30 CEST.
		{"Paris spring 02:30", paris, "02:30", "2026-03-28 12:00", "2026-03-30 12:00",
			[]string{"2026-03-29 01:30:00", "2026-03-30 00:30:00"}},
		{"Paris spring 01:30", paris, "01:30", "2026-03-28 12:00", "2026-03-30 12:00",
			[]string{"2026-03-29 00:30:00", "2026-03-29 23:30:00"}},
		// 25/10/2026: Paris goes from 03:00 CEST back to 02:00 CET (01:00
		// UTC): 02:30 is at 00:30 UTC and again at 01:30 UTC; it runs at
		// the first.
		{"Paris autumn 02:30", paris, "02:30", "2026-10-24 12:00", "2026-10-26 12:00",
			[]string{"2026-10-25 00:30:00", "2026-10-26 01:30:00"}},
		{"Paris autumn 01:30", paris, "01:30", "2026-10-24 12:00", "2026-10-26 12:00",
			[]string{"2026-10-24 23:30:00", "2026-10-26 00:30:00"}},
		// 08/03/2026: New York goes from 02:00 EST to 03:00 EDT (07:00
		// UTC): 02:30 runs at 03:30 EDT, not at 01:30 EST.
		{"New York spring 02:30", newYork, "02:30", "2026-03-07 12:00", "2026-03-09 12:00",
			[]string{"2026-03-08 07:30:00", "2026-03-09 06:30:00"}},
		// 01/11/2026: New York goes from 02:00 EDT back to 01:00 EST (06:00
		// UTC): 01:30 is at 05:30 UTC and again at 06:30 UTC; it runs at
		// the first.
		{"New York autumn 01:30", newYork, "01:30", "2026-10-31 12:00", "2026-11-02 12:00",
			[]string{"2026-11-01 05:30:00", "2026-11-02 06:30:00"}},
		// Southern hemisphere. 04/10/2026: Sydney goes from 02:00 AEST to
		// 03:00 AEDT (16:00 UTC the day before): 02:30 runs at 03:30 AEDT.
		{"Sydney spring 02:30", sydney, "02:30", "2026-10-03 12:00", "2026-10-05 12:00",
			[]string{"2026-10-03 16:30:00", "2026-10-04 15:30:00"}},
		// 05/04/2026: Sydney goes from 03:00 AEDT back to 02:00 AEST (16:00
		// UTC the day before): 02:30 is at 15:30 UTC and again at 16:30
		// UTC; it runs at the first (time.Date picks the second).
		{"Sydney autumn 02:30", sydney, "02:30", "2026-04-04 06:00", "2026-04-06 06:00",
			[]string{"2026-04-04 15:30:00", "2026-04-05 16:30:00"}},
	}
	for _, c := range cases {
		daily := backupSchedule{Enabled: true, Frequency: backupDaily, Time: c.at, Keep: 7}
		got := simulateBackups(daily, utcAt(t, c.from), utcAt(t, c.to), func(time.Time) *time.Location { return c.loc })
		if strings.Join(got, ",") != strings.Join(c.want, ",") {
			t.Errorf("%s = %v, want %v", c.name, got, c.want)
		}
	}
}

// plannedString is a next_at as "2006-01-02 15:04" in UTC, "null" for nil.
func plannedString(p *time.Time) string {
	if p == nil {
		return "null"
	}
	return p.UTC().Format("2006-01-02 15:04")
}

func TestBackupPlannedAt(t *testing.T) {
	paris, helsinki, newYork := loadZone(t, "Europe/Paris"), loadZone(t, "Europe/Helsinki"), loadZone(t, "America/New_York")
	daily := backupSchedule{Enabled: true, Frequency: backupDaily, Time: "02:00", Keep: 7}
	other := daily
	other.Time = "03:00"
	off := daily
	off.Enabled = false
	bad := backupSchedule{Enabled: true, Frequency: "x", Time: "02:00", Keep: 1}
	now := utcAt(t, "2026-12-03 22:00")
	timer := func(s backupSchedule, next string, zone *time.Location) *backupTimer {
		return &backupTimer{sched: s, next: utcAt(t, next), zone: zone}
	}
	cases := []struct {
		name string
		s    backupSchedule
		plan *backupTimer
		loc  *time.Location
		want string
	}{
		{"off", off, timer(off, "2026-12-04 01:00", paris), paris, "null"},
		{"invalid", bad, nil, paris, "null"},
		{"before the loop", daily, nil, paris, "2026-12-04 01:00"},
		{"schedule not seen yet", daily, timer(other, "2026-12-04 02:00", paris), paris, "2026-12-04 01:00"},
		// The catch-up the loop planned, not the next start of the day.
		{"loop's next", daily, timer(daily, "2026-12-03 22:05", paris), paris, "2026-12-03 22:05"},
		{"due", daily, timer(daily, "2026-12-03 21:59", paris), paris, "2026-12-03 22:00"},
		{"due now", daily, timer(daily, "2026-12-03 22:00", paris), newYork, "2026-12-03 22:00"},
		// Another zone: Helsinki's 02:00 (00:00 UTC) comes before the
		// 01:00 UTC announced; New York's (07:00 UTC) does not.
		{"zone first", daily, timer(daily, "2026-12-04 01:00", paris), helsinki, "2026-12-04 00:00"},
		{"announced first", daily, timer(daily, "2026-12-04 01:00", paris), newYork, "2026-12-04 01:00"},
	}
	for _, c := range cases {
		got := backupPlannedAt(c.s, c.plan, now, c.loc)
		if plannedString(got) != c.want {
			t.Errorf("%s = %s, want %s", c.name, plannedString(got), c.want)
		}
		if got != nil && got.Location() != time.UTC {
			t.Errorf("%s: next_at in %s, not UTC", c.name, got.Location())
		}
	}
}

// TestAdminBackupStateZone: GET /admin/backup's time_zone and next_at in
// the zone in effect, and ?zone= that shows them in another zone without
// moving anything. Not parallel: serverzone.Set is global.
func TestAdminBackupStateZone(t *testing.T) {
	paris := loadZone(t, "Europe/Paris")
	t.Cleanup(func() { serverzone.Set(nil) })
	serverzone.Set(paris)
	b := newBackupEnv(t)
	get := func(query string) *httptestRecorder {
		return b.do(http.MethodGet, "/api/v1/admin/backup"+query, nil, withCookie(b.admin))
	}
	// Off: next_at is sent, null.
	rec := get("")
	wantStatus(t, rec, http.StatusOK)
	if !strings.Contains(rec.Body.String(), `"next_at":null`) {
		t.Errorf("off: no next_at null in %s", rec.Body.String())
	}
	sched := onSchedule()
	sched["time"] = "02:00"
	wantStatus(t, b.schedule(sched), http.StatusOK)
	wantStatus(t, b.runNow(), http.StatusAccepted)
	var clock atomic.Int64
	set := func(s string) { clock.Store(utcAt(t, s).UnixNano()) }
	set("2026-12-03 22:00") // 23:00 in Paris
	b.srv.now = func() time.Time { return time.Unix(0, clock.Load()).UTC() }
	state := func(query string) (zone, next string) {
		t.Helper()
		rec := get(query)
		wantStatus(t, rec, http.StatusOK)
		st := decodeJSONBody[backupStateJSON](t, rec)
		return st.Schedule.TimeZone, plannedString(st.Schedule.NextAt)
	}
	check := func(query, wantZone, wantNext string) {
		t.Helper()
		if zone, next := state(query); zone != wantZone || next != wantNext {
			t.Errorf("GET%s: %s, %s; want %s, %s", query, zone, next, wantZone, wantNext)
		}
	}
	check("", "Europe/Paris", "2026-12-04 01:00")
	ctx := context.Background()
	timer := b.srv.backupLoopStart(ctx, b.srv.now())
	check("", "Europe/Paris", "2026-12-04 01:00")
	check("?zone=Europe/Helsinki", "Europe/Helsinki", "2026-12-04 00:00")
	check("?zone=America/New_York", "America/New_York", "2026-12-04 01:00")
	m := serverzone.ThisMachine(b.srv.now())
	if zone, next := state("?zone=machine"); zone != m.Label || next == "null" {
		t.Errorf("GET?zone=machine: %s, %s; want %s and a next_at", zone, next, m.Label)
	}
	for _, q := range []string{"?zone=", "?zone=Local", "?zone=Mars/Olympus", "?zone=europe/paris", "?zone=/etc/localtime"} {
		if d := wantError(t, get(q), http.StatusUnprocessableEntity, "validation"); d.Fields["zone"] != "invalid" {
			t.Errorf("GET%s: fields %v", q, d.Fields)
		}
	}

	// Nothing moved: the zone in effect, the loop's timer and what it
	// published; the 01:00 UTC announced runs, not Helsinki's 00:00 UTC.
	if serverzone.Current() != paris {
		t.Fatalf("?zone= set the zone to %s", serverzone.Current())
	}
	if p := b.srv.backups.plan.Load(); p == nil || p.zone != paris || !p.next.Equal(utcAt(t, "2026-12-04 01:00")) ||
		timer.zone != paris || !timer.next.Equal(p.next) {
		t.Fatalf("?zone= moved the loop: timer %v, published %v", timer, p)
	}
	runs := b.fake.writes
	step := func(at string, want int) {
		t.Helper()
		set(at)
		b.srv.backupLoopStep(ctx, &timer)
		settle(b.srv)
		if b.fake.writes-runs != want {
			t.Fatalf("at %s: %d automatic backups, want %d", at, b.fake.writes-runs, want)
		}
	}
	step("2026-12-04 00:00", 0)
	step("2026-12-04 01:00", 1)
	check("", "Europe/Paris", "2026-12-05 01:00")

	// A zone Set that the loop has not seen yet: next_at is what its next
	// look makes of it (UTC's 02:00 of today comes first).
	serverzone.Set(time.UTC)
	check("", "UTC", "2026-12-04 02:00")
	// The machine's own zone, which Go calls "Local": the machine's label.
	serverzone.Set(nil)
	if zone, _ := state(""); zone != m.Label || zone == "Local" {
		t.Errorf("machine's zone shown as %q, want %q", zone, m.Label)
	}
}

// TestBackupZoneLabelMachine: the machine's own zone, which Go calls
// "Local", shows the machine's label (its name when known), never "Local".
// A machine made by hand, because the real one is read once, from the
// environment of the test.
func TestBackupZoneLabelMachine(t *testing.T) {
	paris := loadZone(t, "Europe/Paris")
	now := utcAt(t, "2026-12-03 22:00")
	named := serverzone.Machine{Name: "Europe/Paris", Source: serverzone.SourceLink, Loc: paris}.At(now)
	if named.Label != "Europe/Paris" {
		t.Fatalf("machine label %q", named.Label)
	}
	// time.Local is not the machine's Loc here: only the Local clause sees
	// that it is the machine's zone.
	if named.Loc == time.Local {
		t.Fatal("the machine's zone is time.Local")
	}
	for _, c := range []struct {
		name string
		loc  *time.Location
		want string
	}{
		{"time.Local", time.Local, "Europe/Paris"},
		{"the machine's Loc", paris, "Europe/Paris"},
		{"another zone", loadZone(t, "America/New_York"), "America/New_York"},
	} {
		if got := backupZoneLabelOn(c.loc, now, named); got != c.want {
			t.Errorf("%s: label %q, want %q", c.name, got, c.want)
		}
	}
}
