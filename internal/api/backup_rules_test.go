package api

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/quelquun667/orrby/internal/serverbackup"
)

func TestValidateBackupSchedule(t *testing.T) {
	ok := backupSchedule{Frequency: backupWeekly, Weekday: 6, Time: "23:59", Keep: 90}
	if err := validateBackupSchedule(ok); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		s    backupSchedule
		want error
	}{
		{backupSchedule{Frequency: backupDaily, Time: "00:00", Keep: 0}, errBackupInvalidKeep},
		{backupSchedule{Frequency: backupDaily, Time: "00:00", Keep: 91}, errBackupInvalidKeep},
		{backupSchedule{Frequency: "monthly", Time: "00:00", Keep: 1}, errBackupInvalidSchedule},
		{backupSchedule{Frequency: backupDaily, Weekday: -1, Time: "00:00", Keep: 1}, errBackupInvalidSchedule},
		{backupSchedule{Frequency: backupDaily, Time: "12:60", Keep: 1}, errBackupInvalidSchedule},
		{backupSchedule{Frequency: backupDaily, Time: "1:00", Keep: 1}, errBackupInvalidSchedule},
		{backupSchedule{Frequency: backupDaily, Time: "+1:00", Keep: 1}, errBackupInvalidSchedule},
	} {
		if got := validateBackupSchedule(c.s); !errors.Is(got, c.want) {
			t.Errorf("%+v: %v, want %v", c.s, got, c.want)
		}
	}
}

func TestNextBackupAt(t *testing.T) {
	paris, err := time.LoadLocation("Europe/Paris")
	if err != nil {
		t.Skip("no time zone data:", err)
	}
	daily := backupSchedule{Enabled: true, Frequency: backupDaily, Time: "03:00", Keep: 7}
	weekly := backupSchedule{Enabled: true, Frequency: backupWeekly, Weekday: 0, Time: "03:00", Keep: 7}
	at := func(s string) time.Time {
		v, err := time.ParseInLocation("2006-01-02 15:04", s, paris)
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	cases := []struct {
		s           backupSchedule
		after, want string
	}{
		{daily, "2026-12-04 02:59", "2026-12-04 03:00"},
		{daily, "2026-12-04 03:00", "2026-12-05 03:00"}, // strictly after
		{daily, "2026-12-31 23:00", "2027-01-01 03:00"},
		// Friday 4 December 2026: the next Sunday.
		{weekly, "2026-12-04 10:00", "2026-12-06 03:00"},
		{weekly, "2026-12-06 03:00", "2026-12-13 03:00"},
		{weekly, "2026-12-06 02:00", "2026-12-06 03:00"},
	}
	for _, c := range cases {
		if got := nextBackupAt(c.s, at(c.after), paris); !got.Equal(at(c.want)) {
			t.Errorf("%s after %s = %s, want %s", c.s.Frequency, c.after, got, c.want)
		}
	}
	// In the server's time zone: 03:00 in Paris is 02:00 UTC in winter.
	if got := nextBackupAt(daily, time.Date(2026, 12, 4, 1, 0, 0, 0, time.UTC), paris); !got.Equal(time.Date(2026, 12, 4, 2, 0, 0, 0, time.UTC)) {
		t.Errorf("Paris = %s", got.UTC())
	}
	if got := nextBackupAt(daily, time.Date(2026, 12, 4, 1, 0, 0, 0, time.UTC), time.UTC); !got.Equal(time.Date(2026, 12, 4, 3, 0, 0, 0, time.UTC)) {
		t.Errorf("UTC = %s", got)
	}
	// The spring change skips 02:30 in Paris: it runs that day all the same.
	spring := backupSchedule{Frequency: backupDaily, Time: "02:30", Keep: 1}
	if got := nextBackupAt(spring, at("2027-03-28 00:00"), paris); got.Day() != 28 {
		t.Errorf("spring = %s", got)
	}
	if !nextBackupAt(backupSchedule{Frequency: "x", Time: "03:00", Keep: 1}, at("2026-12-04 00:00"), paris).IsZero() {
		t.Error("an invalid schedule has a next start")
	}
}

func TestBackupCatchUp(t *testing.T) {
	now := time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC)
	daily := backupSchedule{Enabled: true, Frequency: backupDaily, Time: "03:00", Keep: 7}
	weekly := daily
	weekly.Frequency = backupWeekly
	cases := []struct {
		name   string
		s      backupSchedule
		lastOK time.Time
		want   bool
	}{
		{"never", daily, time.Time{}, true},
		{"daily, 25 h", daily, now.Add(-25 * time.Hour), true},
		{"daily, 23 h", daily, now.Add(-23 * time.Hour), false},
		{"weekly, 6 days", weekly, now.Add(-6 * 24 * time.Hour), false},
		{"weekly, 8 days", weekly, now.Add(-8 * 24 * time.Hour), true},
		{"off", backupSchedule{Frequency: backupDaily, Time: "03:00", Keep: 1}, time.Time{}, false},
	}
	for _, c := range cases {
		if got := backupCatchUp(c.s, c.lastOK, now); got != c.want {
			t.Errorf("%s: %v, want %v", c.name, got, c.want)
		}
	}
	if backupCatchUpDelay > 10*time.Minute {
		t.Error("the catch-up runs more than 10 minutes after the start")
	}
}

func TestBackupArchiveFetchAllowed(t *testing.T) {
	for v, want := range map[string]bool{
		"": true, "none": true, "same-origin": true, "same-site": true,
		"cross-site": false, "Cross-Site": false, " cross-site ": false,
	} {
		if got := backupArchiveFetchAllowed(v); got != want {
			t.Errorf("backupArchiveFetchAllowed(%q) = %v, want %v", v, got, want)
		}
	}
}

func TestBackupAlertAfter(t *testing.T) {
	for _, c := range []struct {
		ok, auto, stopped, enabled bool
		want                       backupAlertChange
	}{
		{ok: true, auto: true, enabled: true, want: backupAlertClear},
		{ok: true, auto: false, enabled: false, want: backupAlertClear},
		{ok: false, auto: true, enabled: true, want: backupAlertSet},
		{ok: false, auto: true, stopped: true, enabled: true, want: backupAlertKeep},
		{ok: false, auto: true, enabled: false, want: backupAlertKeep},
		{ok: false, auto: false, enabled: true, want: backupAlertKeep},
	} {
		if got := backupAlertAfter(c.ok, c.auto, c.stopped, c.enabled); got != c.want {
			t.Errorf("backupAlertAfter(ok %v, auto %v, stopped %v, enabled %v) = %v, want %v",
				c.ok, c.auto, c.stopped, c.enabled, got, c.want)
		}
	}
}

func TestBackupZoneName(t *testing.T) {
	load := func(name string) *time.Location {
		loc, err := time.LoadLocation(name)
		if err != nil {
			t.Skipf("no zone %s: %v", name, err)
		}
		return loc
	}
	paris, newYork, kolkata := load("Europe/Paris"), load("America/New_York"), load("Asia/Kolkata")
	winter := time.Date(2026, 1, 15, 12, 0, 0, 0, time.UTC)
	summer := time.Date(2026, 7, 15, 12, 0, 0, 0, time.UTC)
	for _, c := range []struct {
		name string
		now  time.Time
		want string
	}{
		{"Europe/Paris", winter.In(paris), "Europe/Paris"},
		{"UTC", winter, "UTC"},
		{"/usr/share/zoneinfo/Europe/Paris", winter.In(paris), "Europe/Paris"},
		// No TZ: the system's zone, that Go calls "Local".
		{"Local", winter.In(paris), "CET (UTC+01:00)"},
		{"Local", summer.In(paris), "CEST (UTC+02:00)"},
		{"Local", winter.In(newYork), "EST (UTC-05:00)"},
		{"Local", winter.In(kolkata), "IST (UTC+05:30)"},
		{"Local", winter, "UTC (UTC+00:00)"},
	} {
		if got := backupZoneName(c.name, c.now); got != c.want {
			t.Errorf("backupZoneName(%q, %v) = %q, want %q", c.name, c.now, got, c.want)
		}
	}
	if got := backupZoneName(time.Local.String(), time.Now().In(time.Local)); got == "Local" || got == "" {
		t.Errorf("this machine's zone = %q", got)
	}
}

func TestBackupSpace(t *testing.T) {
	// 10 000 small objects: their tar headers (1 KiB each) are more than
	// their bytes, and more than the 5 % margin.
	est := serverbackup.Estimate{DatabaseBytes: 1_000_000, Objects: 10_000, ObjectBytes: 1_000_000}
	archive := uint64(float64(1_000_000+1_000_000+10_000*1024)*1.05) + 64<<20
	if got := backupSpaceNeeded(est, false); got != archive {
		t.Errorf("need on another disk = %d, want %d", got, archive)
	}
	// On the disk of the data, the copy of the database (× 1.1) is there too.
	withCopy := archive + 1_100_000
	if got := backupSpaceNeeded(est, true); got != withCopy {
		t.Errorf("need on the data disk = %d, want %d", got, withCopy)
	}
	if !backupSpaceOK(archive, est, false) || backupSpaceOK(archive-1, est, false) {
		t.Error("the bound on another disk is wrong")
	}
	if !backupSpaceOK(withCopy, est, true) || backupSpaceOK(withCopy-1, est, true) {
		t.Error("the bound on the data disk is wrong")
	}
	// A download: only the copy of the database.
	if got := backupDownloadSpaceNeeded(est); got != 1_100_000 {
		t.Errorf("download need = %d", got)
	}
	huge := serverbackup.Estimate{ObjectBytes: 1 << 62, DatabaseBytes: 1 << 62, Objects: 1 << 62}
	if backupSpaceNeeded(huge, true) < 1<<63 || backupDownloadSpaceNeeded(huge) < 1<<62 {
		t.Error("a huge estimate overflowed")
	}
	if backupSpaceNeeded(serverbackup.Estimate{DatabaseBytes: -1, Objects: -1, ObjectBytes: -1}, true) != 64<<20 {
		t.Error("a negative estimate counted")
	}
}

func TestBackupArchiveName(t *testing.T) {
	parse := (&fakeBackup{}).core().parseName
	good := "orrby-backup-20261205T030000Z.orrby"
	if !backupArchiveName(good, parse) {
		t.Fatal("refused")
	}
	for _, bad := range []string{"", ".", "..", "../" + good, "a/" + good, good + "/", `a\` + good, "." + good,
		good + ".tmp", "orrby-backup-x.orrby", "secret.key", good + "\x00"} {
		if backupArchiveName(bad, parse) {
			t.Errorf("%q passed", bad)
		}
	}
	if !backupLeftover(good+".tmp", parse) || backupLeftover(good, parse) || backupLeftover("x.tmp", parse) {
		t.Error("backupLeftover")
	}
}

func TestFolderArchiveTime(t *testing.T) {
	parse := (&fakeBackup{}).core().parseName
	mod := time.Date(2026, 12, 4, 23, 23, 31, 0, time.UTC)
	good := "orrby-backup-20261205T030000Z.orrby"
	if at, ok := folderArchiveTime(good, mod, parse); !ok || !at.Equal(time.Date(2026, 12, 5, 3, 0, 0, 0, time.UTC)) {
		t.Errorf("%s: %v %v, want the date of its name", good, at, ok)
	}
	for _, free := range []string{"manuelle.orrby", "orrby-backup-bad.orrby", "Sauvegarde du 4 décembre.orrby", "a.orrby"} {
		if at, ok := folderArchiveTime(free, mod, parse); !ok || !at.Equal(mod) {
			t.Errorf("%q: %v %v, want its modification time", free, at, ok)
		}
		if !folderArchiveName(free, parse) || backupArchiveName(free, parse) {
			t.Errorf("%q: offered, but never rotated", free)
		}
	}
	for _, bad := range []string{"", ".", "..", ".orrby", ".manuelle.orrby", "../manuelle.orrby", "a/manuelle.orrby",
		`a\manuelle.orrby`, "manuelle.orrby/", "manuelle.orrby.tmp", good + ".tmp", "manuelle.ORRBY", "secret.key",
		"orrby.db", "manuelle\x00.orrby", "manu\nelle.orrby", "manu\x7felle.orrby", "manu\xffelle.orrby"} {
		if folderArchiveName(bad, parse) {
			t.Errorf("%q passed", bad)
		}
	}
}

func TestDeleteHold(t *testing.T) {
	var h deleteHold
	end, ok := h.begin()
	if !ok {
		t.Fatal("refused without a hold")
	}
	got := make(chan func(), 1)
	go func() {
		release, err := h.hold(context.Background())
		if err != nil {
			t.Error(err)
		}
		got <- release
	}()
	select {
	case <-got:
		t.Fatal("the hold did not wait for the running delete")
	case <-time.After(50 * time.Millisecond):
	}
	if _, ok := h.begin(); ok {
		t.Error("a new delete began while a hold waits")
	}
	end()
	end() // once
	release := <-got
	if _, ok := h.begin(); ok {
		t.Error("a delete began during the hold")
	}
	release()
	release()
	if h.holding() {
		t.Error("still held")
	}
	if _, ok := h.begin(); !ok {
		t.Error("refused after the hold")
	}
	// A hold given up while waiting releases itself.
	var h2 deleteHold
	end2, _ := h2.begin()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := h2.hold(ctx); err == nil || h2.holding() {
		t.Errorf("hold on a cancelled context: %v, holding %v", err, h2.holding())
	}
	end2()
}
