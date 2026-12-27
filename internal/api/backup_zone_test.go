package api

import (
	"context"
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
	paris, newYork := loadZone(t, "Europe/Paris"), loadZone(t, "America/New_York")
	cases := []struct {
		name     string
		loc      *time.Location
		at       string
		from, to string
		want     []string
	}{
		// 29/03/2026: Paris goes from 02:00 CET to 03:00 CEST (01:00 UTC).
		{"Paris spring 02:30", paris, "02:30", "2026-03-28 12:00", "2026-03-30 12:00",
			[]string{"2026-03-29 01:30:00", "2026-03-30 00:30:00"}},
		{"Paris spring 01:30", paris, "01:30", "2026-03-28 12:00", "2026-03-30 12:00",
			[]string{"2026-03-29 00:30:00", "2026-03-29 23:30:00"}},
		// 25/10/2026: Paris goes from 03:00 CEST back to 02:00 CET (01:00
		// UTC): 02:30 is at 00:30 UTC and again at 01:30 UTC.
		{"Paris autumn 02:30", paris, "02:30", "2026-10-24 12:00", "2026-10-26 12:00",
			[]string{"2026-10-25 01:30:00", "2026-10-26 01:30:00"}},
		{"Paris autumn 01:30", paris, "01:30", "2026-10-24 12:00", "2026-10-26 12:00",
			[]string{"2026-10-24 23:30:00", "2026-10-26 00:30:00"}},
		// 08/03/2026: New York goes from 02:00 EST to 03:00 EDT (07:00 UTC).
		{"New York spring 02:30", newYork, "02:30", "2026-03-07 12:00", "2026-03-09 12:00",
			[]string{"2026-03-08 06:30:00", "2026-03-09 06:30:00"}},
		// 01/11/2026: New York goes from 02:00 EDT back to 01:00 EST (06:00
		// UTC): 01:30 is at 05:30 UTC and again at 06:30 UTC.
		{"New York autumn 01:30", newYork, "01:30", "2026-10-31 12:00", "2026-11-02 12:00",
			[]string{"2026-11-01 05:30:00", "2026-11-02 06:30:00"}},
	}
	for _, c := range cases {
		daily := backupSchedule{Enabled: true, Frequency: backupDaily, Time: c.at, Keep: 7}
		got := simulateBackups(daily, utcAt(t, c.from), utcAt(t, c.to), func(time.Time) *time.Location { return c.loc })
		if strings.Join(got, ",") != strings.Join(c.want, ",") {
			t.Errorf("%s = %v, want %v", c.name, got, c.want)
		}
	}
}
