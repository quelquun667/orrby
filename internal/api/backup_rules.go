package api

// The decisions of the backup of the server (issue #23), pure functions
// tested without a database nor HTTP: the schedule's validation, the next
// start, the catch-up at start, the free space, the names of the folder.

import (
	"math"
	"net/http"
	"path/filepath"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/quelquun667/orrby/internal/serverbackup"
)

// The frequencies of the automatic backup.
const (
	backupDaily  = "daily"
	backupWeekly = "weekly"
)

const (
	// backupKeepMax bounds the backups kept.
	backupKeepMax = 90
	// backupSpaceMargin is added to the estimate × 1.05 before writing to
	// the folder.
	backupSpaceMargin = 64 << 20
	// backupTarHeader is what the archive adds for each object: a tar
	// header of 512 bytes and the padding of its last block, up to 511.
	backupTarHeader = 1 << 10
	// backupCatchUpDelay is how long after the start a missed backup runs
	// (the contract: within 10 minutes).
	backupCatchUpDelay = 2 * time.Minute
)

// backupSchedule is the automatic backup's settings (setting
// backupScheduleKey), off by default (owner's decision, 2026-12-04).
type backupSchedule struct {
	Enabled   bool   `json:"enabled"`
	Frequency string `json:"frequency"`
	Weekday   int    `json:"weekday"`
	Time      string `json:"time"`
	Keep      int    `json:"keep"`
	// NoPassphrase: the backups to the folder are written without a
	// passphrase (agecrypt's orrby-open). Absent from an older client's
	// request: false, so the schedule falls back to "with a passphrase".
	NoPassphrase bool `json:"no_passphrase"`
}

// defaultBackupSchedule is the schedule before any is saved.
var defaultBackupSchedule = backupSchedule{Frequency: backupDaily, Time: "03:00", Keep: 7}

var (
	errBackupInvalidKeep = &apiError{status: http.StatusBadRequest, code: "invalid_keep",
		message: "Keep between 1 and 90 backups."}
	errBackupInvalidSchedule = &apiError{status: http.StatusBadRequest, code: "invalid_schedule",
		message: "The frequency is daily or weekly, the day from 0 (Sunday) to 6, the time HH:MM."}
)

// errBackupPassphraseAndNone: a passphrase sent with no_passphrase.
var errBackupPassphraseAndNone = &apiError{status: http.StatusBadRequest, code: "bad_request",
	message: "Send a passphrase or no_passphrase, not both."}

// backupSchedulePlan decides PUT /admin/backup/schedule's passphrase (R6),
// given the saved schedule old, the request and whether a passphrase is
// saved (passSet: false when the vault is locked and nothing can be read).
// removePass: the saved passphrase goes, in the request's transaction; it
// is also true when old still had a passphrase and passSet is unknown (a
// locked vault), so that the caller refuses rather than keep one. Refusals,
// in this order: a passphrase with no_passphrase (400 bad_request); turned
// on with a passphrase and none saved nor sent (passphrase_required). Pure.
func backupSchedulePlan(old backupSchedule, req backupScheduleRequest, passSet bool) (removePass bool, err *apiError) {
	newPass := req.Passphrase != nil && *req.Passphrase != ""
	if req.NoPassphrase {
		if newPass {
			return false, errBackupPassphraseAndNone
		}
		return passSet || !old.NoPassphrase, nil
	}
	if req.Enabled && !passSet && !newPass {
		return false, errBackupPassphraseRequired
	}
	return false, nil
}

// validateBackupSchedule returns errBackupInvalidKeep or
// errBackupInvalidSchedule, or nil. Pure.
func validateBackupSchedule(s backupSchedule) error {
	if s.Keep < 1 || s.Keep > backupKeepMax {
		return errBackupInvalidKeep
	}
	if s.Frequency != backupDaily && s.Frequency != backupWeekly {
		return errBackupInvalidSchedule
	}
	if s.Weekday < 0 || s.Weekday > 6 {
		return errBackupInvalidSchedule
	}
	if _, _, ok := backupClock(s.Time); !ok {
		return errBackupInvalidSchedule
	}
	return nil
}

// backupClock reads "HH:MM" (two digits each, 00:00 to 23:59). Pure.
func backupClock(t string) (hour, minute int, ok bool) {
	if len(t) != 5 || t[2] != ':' {
		return 0, 0, false
	}
	digit := func(c byte) (int, bool) { return int(c - '0'), c >= '0' && c <= '9' }
	h1, ok1 := digit(t[0])
	h2, ok2 := digit(t[1])
	m1, ok3 := digit(t[3])
	m2, ok4 := digit(t[4])
	hour, minute = h1*10+h2, m1*10+m2
	if !ok1 || !ok2 || !ok3 || !ok4 || hour > 23 || minute > 59 {
		return 0, 0, false
	}
	return hour, minute, true
}

// backupPeriod is the time between two backups of s.
func backupPeriod(s backupSchedule) time.Duration {
	if s.Frequency == backupWeekly {
		return 7 * 24 * time.Hour
	}
	return 24 * time.Hour
}

// nextBackupAt is the first start of s strictly after after, at its time in
// loc (the server's time zone), on its weekday when weekly. On the days the
// clock changes, the start of a day is backupStartAt: a time the clock
// skips (spring) runs once, just after the jump, shifted by its length;
// one it repeats (autumn) runs once, the first time. The zero time for an
// invalid s. Pure.
func nextBackupAt(s backupSchedule, after time.Time, loc *time.Location) time.Time {
	hour, minute, ok := backupClock(s.Time)
	if !ok || validateBackupSchedule(s) != nil {
		return time.Time{}
	}
	y, m, d := after.In(loc).Date()
	for i := 0; i <= 8; i++ {
		// A calendar day, in UTC so that no change of clock moves it.
		day := time.Date(y, m, d+i, 0, 0, 0, 0, time.UTC)
		if s.Frequency == backupWeekly && int(day.Weekday()) != s.Weekday {
			continue
		}
		if at := backupStartAt(day.Year(), day.Month(), day.Day(), hour, minute, loc); at.After(after) {
			return at
		}
	}
	return time.Time{}
}

// backupStartAt is when the automatic backup set at hour:minute starts on
// the day y-m-d in loc, with the same rule in every zone: the first instant
// loc's clock reads hour:minute (a time a change of clock repeats, in
// autumn, runs at its first one); for a time the clock skips, in spring,
// the instant just after the jump, shifted by its length (02:30 skipped
// from 02:00 to 03:00 runs at 03:30), never before the time set. That is
// the rule of RFC 5545, which reads a time in a gap with the offset from
// before the gap, as the Calendar does; cron, which runs it at the jump
// itself (03:00), is not the model.
// It reads loc's offsets itself: what time.Date picks there depends on
// the sign of the offset (Paris and New York differ). Pure.
func backupStartAt(y int, m time.Month, d, hour, minute int, loc *time.Location) time.Time {
	wall := time.Date(y, m, d, hour, minute, 0, 0, time.UTC)
	var first, skipped, prevCand time.Time
	prevEnded := false
	// Offsets run from -12:00 to +14:00: an instant whose clock reads wall
	// lies less than 15 hours from it. Walk loc's periods over that span.
	for at := wall.Add(-15 * time.Hour); at.Before(wall.Add(15 * time.Hour)); {
		local := at.In(loc)
		_, offset := local.Zone()
		start, end := local.ZoneBounds()
		cand := wall.Add(-time.Duration(offset) * time.Second)
		inPeriod := (start.IsZero() || !cand.Before(start)) && (end.IsZero() || cand.Before(end))
		if inPeriod && (first.IsZero() || cand.Before(first)) {
			first = cand
		}
		// wall comes after the end of the period before and before the
		// start of this one: the jump between them skips it. At the
		// offset before the jump, it lands just after it, shifted by
		// the jump's length.
		if prevEnded && cand.Before(start) && skipped.IsZero() {
			skipped = prevCand
		}
		if end.IsZero() {
			break
		}
		prevCand, prevEnded = cand, !cand.Before(end)
		at = end
	}
	switch {
	case !first.IsZero():
		return first.In(loc)
	case !skipped.IsZero():
		return skipped.In(loc)
	}
	return time.Date(y, m, d, hour, minute, 0, 0, loc)
}

// backupCatchUp reports whether an automatic backup must run soon after the
// start: s is on and the last successful one (zero: never) is older than
// one period. Pure.
func backupCatchUp(s backupSchedule, lastOK, now time.Time) bool {
	if !s.Enabled {
		return false
	}
	return lastOK.IsZero() || now.Sub(lastOK) > backupPeriod(s)
}

// backupNextOnZone is the next automatic backup when the server's time
// zone has just become loc: the next start of s in loc, or old, the start
// announced before, when old is still to come and comes first. A change of
// zone never loses the backup already announced (at worst two backups less
// than a day apart), and the ones after it follow the new zone: "02:00"
// stays "02:00" in the new zone (owner's decision, 2026-12-27). Pure.
func backupNextOnZone(s backupSchedule, old, now time.Time, loc *time.Location) time.Time {
	next := nextBackupAt(s, now, loc)
	if old.After(now) && (next.IsZero() || old.Before(next)) {
		return old
	}
	return next
}

// backupTimer is when the automatic backup starts next, as its loop keeps
// it: next, for the schedule sched, computed in the server's zone zone.
type backupTimer struct {
	sched backupSchedule
	next  time.Time
	zone  *time.Location
}

// newBackupTimer is the timer at the loop's start at now, in the server's
// zone loc: the next start of s, or the catch-up soon after now when it
// comes first (backupCatchUp). Pure.
func newBackupTimer(s backupSchedule, lastOK, now time.Time, loc *time.Location) backupTimer {
	t := backupTimer{sched: s, next: nextBackupAt(s, now, loc), zone: loc}
	if backupCatchUp(s, lastOK, now) {
		if catchUp := now.Add(backupCatchUpDelay); t.next.IsZero() || catchUp.Before(t.next) {
			t.next = catchUp
		}
	}
	return t
}

// due is the loop's look at the clock at now, with the schedule s and the
// server's zone loc (serverzone.Current): whether the automatic backup is
// due. A changed schedule starts again from its next start in loc. A
// backup due runs whatever the zone, so a change of zone at that very
// moment does not lose it (started then counts the next one in loc). Else
// a zone that is not the one next was computed in (another pointer: the
// zone was Set again) moves next by backupNextOnZone. Pure.
func (t *backupTimer) due(s backupSchedule, now time.Time, loc *time.Location) bool {
	if s != t.sched {
		t.sched, t.next, t.zone = s, nextBackupAt(s, now, loc), loc
	}
	if t.sched.Enabled && !t.next.IsZero() && !now.Before(t.next) {
		return true
	}
	if loc != t.zone {
		t.next, t.zone = backupNextOnZone(t.sched, t.next, now, loc), loc
	}
	return false
}

// started is the timer once the automatic backup started at now: its next
// start in the server's zone loc.
func (t *backupTimer) started(now time.Time, loc *time.Location) {
	t.next, t.zone = nextBackupAt(t.sched, now, loc), loc
}

// backupPlannedAt is GET /admin/backup's next_at: when the automatic
// backup of s starts next, in the zone loc, from plan, the loop's timer at
// its last look at the clock (nil before the loop starts). It is what the
// loop does at its next look: a schedule it has not seen yet starts from
// its next start in loc; a backup due runs then (now); a zone it does not
// use yet moves next by backupNextOnZone, so a zone asked by ?zone= shows
// where the next backup would be were the zone set now. Nil when s is off
// or has no start. Pure.
func backupPlannedAt(s backupSchedule, plan *backupTimer, now time.Time, loc *time.Location) *time.Time {
	if !s.Enabled {
		return nil
	}
	next := nextBackupAt(s, now, loc)
	if plan != nil && plan.sched == s {
		switch {
		case !plan.next.IsZero() && !now.Before(plan.next):
			next = now
		case plan.zone == loc:
			next = plan.next
		default:
			next = backupNextOnZone(s, plan.next, now, loc)
		}
	}
	if next.IsZero() {
		return nil
	}
	next = next.UTC()
	return &next
}

// backupArchiveFetchAllowed reports whether a download of a file of the
// backup folder may go, from the browser's Sec-Fetch-Site: refused only
// when another site started it ("cross-site"). Orrby's own pages send
// "same-origin"; an address typed or opened from a bookmark sends "none";
// a client that is not a browser sends nothing. Pure.
func backupArchiveFetchAllowed(secFetchSite string) bool {
	return !strings.EqualFold(strings.TrimSpace(secFetchSite), "cross-site")
}

// What a backup to the folder does to backup_alert.
type backupAlertChange int

const (
	backupAlertKeep backupAlertChange = iota
	backupAlertSet
	backupAlertClear
)

// backupAlertAfter is what the outcome of a backup to the folder does to
// backup_alert. Its whole life: it is set (or replaced) by an automatic
// backup that failed while the automatic backup is still on; it is
// cleared by any backup to the folder that succeeds, and by turning the
// automatic backup off (PUT /admin/backup/schedule). A backup stopped
// because Orrby stops (stopped) is not a failure to warn about, and a
// failed "Run now" leaves it as it is. Pure.
func backupAlertAfter(ok, auto, stopped, enabled bool) backupAlertChange {
	switch {
	case ok:
		return backupAlertClear
	case auto && !stopped && enabled:
		return backupAlertSet
	default:
		return backupAlertKeep
	}
}

// backupCopyBytes is the free space the copy of the database takes while
// a backup is written: its size × 1.1, as db.CopyTo asks. Pure.
func backupCopyBytes(est serverbackup.Estimate) float64 {
	return float64(max(est.DatabaseBytes, 0)) * 1.1
}

// backupSpaceNeeded is the free space a backup of est needs in the folder:
// the database and the objects, plus a tar header for each object, × 1.05,
// plus backupSpaceMargin; plus the copy of the database when it is taken
// on the same disk (copyOnDisk), since both are there until the end. Pure.
func backupSpaceNeeded(est serverbackup.Estimate, copyOnDisk bool) uint64 {
	total := float64(max(est.DatabaseBytes, 0)) + float64(max(est.ObjectBytes, 0)) +
		float64(max(est.Objects, 0))*backupTarHeader
	need := total*1.05 + backupSpaceMargin
	if copyOnDisk {
		need += backupCopyBytes(est)
	}
	return clampUint64(need)
}

// backupDownloadSpaceNeeded is the free space a download needs where the
// copy of the database is taken: only the copy, as the archive goes to the
// browser. Pure.
func backupDownloadSpaceNeeded(est serverbackup.Estimate) uint64 {
	return clampUint64(backupCopyBytes(est))
}

// backupSpaceOK reports whether free bytes hold a backup of est. Pure.
func backupSpaceOK(free uint64, est serverbackup.Estimate, copyOnDisk bool) bool {
	return free >= backupSpaceNeeded(est, copyOnDisk)
}

func clampUint64(f float64) uint64 {
	if f >= math.MaxUint64 {
		return math.MaxUint64
	}
	return uint64(f)
}

// backupArchiveName reports whether name is a backup the automatic backup
// made in the backup folder: a single name, no path, that parse
// (serverbackup.ParseName) recognizes. Only these are counted and removed
// by the rotation. Pure.
func backupArchiveName(name string, parse func(string) (time.Time, bool)) bool {
	if !plainBackupFolderName(name) {
		return false
	}
	_, ok := parse(name)
	return ok
}

// plainBackupFolderName reports whether name is a single, visible name of
// the backup folder: no path, no folder above, not hidden, no control
// character, valid UTF-8. Pure.
func plainBackupFolderName(name string) bool {
	if name == "" || name == "." || name == ".." || strings.ContainsAny(name, `/\`) ||
		filepath.Base(name) != name || strings.HasPrefix(name, ".") || !utf8.ValidString(name) {
		return false
	}
	return !strings.ContainsFunc(name, unicode.IsControl)
}

// folderArchiveTime returns the date of an archive of the backup folder
// that may be listed, downloaded or restored, and false for any other name:
// a backup the automatic backup made (backupArchiveName), dated by its
// name, or any other plain name that ends in serverbackup.Ext (an archive
// named by hand, as orrby backup --out manual.orrby writes it), dated by
// modTime, the file's modification time. The rotation never uses it. Pure.
func folderArchiveTime(name string, modTime time.Time, parse func(string) (time.Time, bool)) (time.Time, bool) {
	if !plainBackupFolderName(name) {
		return time.Time{}, false
	}
	if at, ok := parse(name); ok {
		return at, true
	}
	// ".orrby" alone is hidden: plainBackupFolderName refused it above.
	if !strings.HasSuffix(name, serverbackup.Ext) {
		return time.Time{}, false
	}
	return modTime, true
}

// folderArchiveName reports whether folderArchiveTime takes name. Pure.
func folderArchiveName(name string, parse func(string) (time.Time, bool)) bool {
	_, ok := folderArchiveTime(name, time.Time{}, parse)
	return ok
}

// backupTmpSuffix ends the name of a backup being written.
const backupTmpSuffix = ".tmp"

// backupLeftover reports whether name is a backup left half-written by an
// earlier run (its name, then backupTmpSuffix): removed before the next
// one, as only one runs at a time. Pure.
func backupLeftover(name string, parse func(string) (time.Time, bool)) bool {
	base, ok := strings.CutSuffix(name, backupTmpSuffix)
	return ok && backupArchiveName(base, parse)
}

// backupDirOf is the backup folder: dir, or <dataDir>/server-backups.
func backupDirOf(dir, dataDir string) string {
	if dir != "" {
		return dir
	}
	if dataDir == "" {
		return ""
	}
	return filepath.Join(dataDir, "server-backups")
}
