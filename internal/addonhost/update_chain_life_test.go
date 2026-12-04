package addonhost

import (
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/quelquun667/orrby/internal/addon"
	"github.com/quelquun667/orrby/internal/api"
	"github.com/quelquun667/orrby/internal/db"
	"github.com/quelquun667/orrby/internal/scheduler"
)

// The life of the row of an unfinished update across starts, versions,
// removals and the core's own copy (owner's decision, 2026-12-04: a copy of
// the addons is only taken up by the same version of Orrby, from one start
// to the next).

// recordBoot counts a start of Orrby, as the server does before Boot.
func recordBoot(t *testing.T, database *sql.DB) int64 {
	t.Helper()
	n, err := db.RecordBoot(t.Context(), database)
	if err != nil {
		t.Fatal(err)
	}
	return n
}

// recordBootOf counts a start of Orrby version ver, as the server does before
// Boot: the version keeps the row of an unfinished update up to date.
func recordBootOf(t *testing.T, database *sql.DB, ver string) int64 {
	t.Helper()
	n, err := db.RecordBootOf(t.Context(), database, ver)
	if err != nil {
		t.Fatal(err)
	}
	return n
}

// lifeRegistry is a registry of version ver, booted over database, whose
// core took core before migrating at this start ("" when it did not).
func lifeRegistry(t *testing.T, database *sql.DB, backups, ver, core string, addons ...addon.Addon) (*Registry, func()) {
	t.Helper()
	sched := scheduler.New(scheduler.Options{MinBackoff: time.Millisecond, MaxBackoff: time.Millisecond})
	reg := New(Options{DB: database, Addons: addons, Scheduler: sched, StartTimeout: 2 * time.Second,
		BackupDir: backups, Version: ver, CoreCopy: core})
	if err := reg.Boot(t.Context(), fakeCore{}); err != nil {
		t.Fatal(err)
	}
	return reg, func() {
		reg.Stop()
		_ = sched.Stop(context.Background())
	}
}

// bootAs is a start and a stop of Orrby version ver: the boot counter, then
// the addons.
func bootAs(t *testing.T, database *sql.DB, backups, ver, core string, addons ...addon.Addon) map[string]api.AddonState {
	t.Helper()
	recordBootOf(t, database, ver)
	reg, stop := lifeRegistry(t, database, backups, ver, core, addons...)
	defer stop()
	states := map[string]api.AddonState{}
	for _, a := range addons {
		_, states[a.Manifest().ID] = reg.Route(a.Manifest().ID)
	}
	return states
}

func failedUpdate() []addon.Addon {
	return []addon.Addon{&fake{id: "one", migrations: upTo("one", 2, 0)}, &fake{id: "two", migrations: upTo("two", 2, 2)}}
}

// lifeStart: one and two at version 1 under 1.2.0, then 1.3.0 brings both to
// 2: one migrates, two fails. It returns the copy taken before that update.
func lifeStart(t *testing.T) (*sql.DB, string, string) {
	t.Helper()
	database := testDB(t)
	backups := filepath.Join(t.TempDir(), "backups")
	markAdded(t, database, "one", "two")
	bootAs(t, database, backups, "1.2.0", "", &fake{id: "one", migrations: upTo("one", 1, 0)}, &fake{id: "two", migrations: upTo("two", 1, 0)})
	bootAs(t, database, backups, "1.3.0", "", failedUpdate()...)
	c := updateCopies(t, backups)
	if len(c) != 1 || version(t, database, "one") != 2 || version(t, database, "two") != 1 {
		t.Fatalf("setup: copies %v, one %d, two %d", c, version(t, database, "one"), version(t, database, "two"))
	}
	return database, backups, c[0]
}

// newerCopy is the copy of copies that is not old.
func newerCopy(t *testing.T, copies []string, old string) string {
	t.Helper()
	if len(copies) != 2 {
		t.Fatalf("copies %v: want the one before the update and a new one", copies)
	}
	for _, c := range copies {
		if c != old {
			return c
		}
	}
	t.Fatalf("copies %v: no new copy", copies)
	return ""
}

func TestChainFresh(t *testing.T) {
	row := updateChain{Copy: "c.db", Version: "1.3.0", Boot: 7}
	for _, tc := range []struct {
		ver  string
		boot int64
		want bool
	}{
		{"1.3.0", 7, true},  // Apply after Boot, at the same start
		{"1.3.0", 8, true},  // the next start
		{"1.3.0", 9, false}, // another Orrby started in between
		{"1.3.0", 6, false}, // the counter went back: another database
		{"1.4.0", 8, false}, // another version
		{"1.2.0", 8, false}, // back to the version before
	} {
		if got := chainFresh(row, tc.ver, tc.boot); got != tc.want {
			t.Errorf("chainFresh(%s, %d) = %v, want %v", tc.ver, tc.boot, got, tc.want)
		}
	}
	if chainFresh(updateChain{Copy: "c.db", Boot: 8}, "1.3.0", 8) {
		t.Error("a row that does not say its version was taken up")
	}
}

func TestJoinChainKeepsVersionAndBoot(t *testing.T) {
	chain := updateChain{Copy: "c.db", From: map[string]int64{"one": 1}, To: map[string]int64{"one": 2}, Version: "1.3.0", Boot: 7}
	next, changed := joinChain(chain, []schemaVersion{{ID: "two", Current: 1, Known: 2}})
	if !changed || next.Version != "1.3.0" || next.Boot != 7 || next.From["two"] != 1 {
		t.Fatalf("joinChain = %+v, %v", next, changed)
	}
}

func TestChainDoneLeavesOutRemovedAddons(t *testing.T) {
	chain := updateChain{Copy: "c.db", From: map[string]int64{"one": 1, "two": 1}, To: map[string]int64{"one": 2, "two": 2}}
	one := schemaVersion{ID: "one", Current: 2, Known: 2}
	if !chainDone(chain, []schemaVersion{one, {ID: "two", Current: removedVersion}}) {
		t.Error("an addon removed with its data kept held the update open")
	}
	if chainDone(chain, []schemaVersion{one, {ID: "two", Current: 1, Known: 2}}) {
		t.Error("an added addon short of its version did not hold the update open")
	}
}

func TestCoreCopyFor(t *testing.T) {
	backups := filepath.Join(t.TempDir(), "backups")
	core := filepath.Join(backups, "orrby-36-to-37-20261204T100000Z.db")
	for _, tc := range []struct{ backups, core, want string }{
		{backups, core, core},
		{backups + "/", core, core},
		{backups, "", ""},
		{"", core, ""},
		{filepath.Join(t.TempDir(), "other"), core, ""},
		{backups, filepath.Join(backups, "orrby-before-addons-20261204T100000Z.db"), ""},
	} {
		if got := coreCopyFor(tc.backups, tc.core); got != tc.want {
			t.Errorf("coreCopyFor(%q, %q) = %q, want %q", tc.backups, tc.core, got, tc.want)
		}
	}
}

// Restarts of the same version take the same copy up, each writing its boot
// counter in the row.
func TestLifeRestartsOfTheSameVersionKeepTheCopy(t *testing.T) {
	database, backups, c1 := lifeStart(t)
	for range 2 {
		bootAs(t, database, backups, "1.3.0", "", failedUpdate()...)
		if c := updateCopies(t, backups); len(c) != 1 || c[0] != c1 {
			t.Fatalf("a restart of the same version took another copy: %v", c)
		}
		boot, err := db.BootCount(t.Context(), database)
		if err != nil {
			t.Fatal(err)
		}
		if row := readChain(t, database); row.Boot != boot || row.Version != "1.3.0" {
			t.Fatalf("row %+v after start %d", row, boot)
		}
	}
}

// Back to 1.2.0 (which does not know the row) without putting the copy back,
// then 1.3.0 again: the row is closed and a new copy taken, which holds the
// database as 1.2.0 left it; the first one stays among the copies.
func TestLifeAnOlderReleaseInBetweenTakesANewCopy(t *testing.T) {
	database, backups, c1 := lifeStart(t)
	recordBoot(t, database) // 1.2.0 runs
	bootAs(t, database, backups, "1.3.0", "", failedUpdate()...)
	c2 := newerCopy(t, updateCopies(t, backups), c1)
	if row := readChain(t, database); row.Copy != filepath.Base(c2) {
		t.Fatalf("the row names %s, want the new copy %s", row.Copy, filepath.Base(c2))
	}
	if !strings.Contains(lastError(t, database, "two").String, c2) {
		t.Fatalf("the error names another copy: %q", lastError(t, database, "two").String)
	}
	c := openCopy(t, c2)
	if version(t, c, "one") != 2 || version(t, c, "two") != 1 {
		t.Fatalf("the new copy holds one %d, two %d", version(t, c, "one"), version(t, c, "two"))
	}
}

// 1.3.0 left two in error; 1.5.0 fixes it and brings one to 3: the row of
// 1.3.0 is closed and a new copy taken, the one 1.3.0 can go back to.
func TestLifeAVersionJumpTakesANewCopy(t *testing.T) {
	database, backups, c1 := lifeStart(t)
	states := bootAs(t, database, backups, "1.5.0", "",
		&fake{id: "one", migrations: upTo("one", 3, 0)}, &fake{id: "two", migrations: upTo("two", 2, 0)})
	if states["one"] != api.AddonRunning || states["two"] != api.AddonRunning {
		t.Fatalf("states %v", states)
	}
	c2 := newerCopy(t, updateCopies(t, backups), c1)
	c := openCopy(t, c2)
	if version(t, c, "one") != 2 || version(t, c, "two") != 1 {
		t.Fatalf("the new copy holds one %d, two %d, want what 1.3.0 left", version(t, c, "one"), version(t, c, "two"))
	}
	if n := chainRows(t, database); n != 0 {
		t.Fatalf("the update finished and its row stayed (%d)", n)
	}
}

// An add by the administrator at the same start takes the same copy up.
func TestLifeApplyAtTheSameStartKeepsTheCopy(t *testing.T) {
	database := testDB(t)
	backups := filepath.Join(t.TempDir(), "backups")
	markAdded(t, database, "one", "two", "three")
	bootAs(t, database, backups, "1.2.0", "", &fake{id: "one", migrations: upTo("one", 1, 0)},
		&fake{id: "two", migrations: upTo("two", 1, 0)}, &fake{id: "three", migrations: upTo("three", 1, 0)})
	removeAddons(t, database, "three")
	three := &fake{id: "three", migrations: upTo("three", 2, 0)}
	bootAs(t, database, backups, "1.3.0", "", append(failedUpdate(), three)...)
	c1 := updateCopies(t, backups)
	if len(c1) != 1 {
		t.Fatalf("copies %v", c1)
	}
	recordBoot(t, database)
	reg, stop := lifeRegistry(t, database, backups, "1.3.0", "", append(failedUpdate(), three)...)
	defer stop()
	out := mustApply(t, reg, Change{ID: "three"})
	if out.Backup != c1[0] {
		t.Fatalf("the add at the same start took %s, want %s", out.Backup, c1[0])
	}
	if row := readChain(t, database); row.From["three"] != 1 {
		t.Fatalf("three did not join the update: %+v", row)
	}
}

// The sonde of the review: two removed (data kept) closes the update once
// one finished; the next update of one takes a copy of its own.
func TestLifeARemovedAddonClosesTheUpdate(t *testing.T) {
	database, backups, c1 := lifeStart(t)
	removeAddons(t, database, "two")
	bootAs(t, database, backups, "1.3.0", "", failedUpdate()...)
	if n := chainRows(t, database); n != 0 {
		t.Fatalf("the update stayed open with two removed: %+v", readChain(t, database))
	}
	bootAs(t, database, backups, "1.3.0", "", &fake{id: "one", migrations: upTo("one", 3, 0)}, failedUpdate()[1])
	c2 := newerCopy(t, updateCopies(t, backups), c1)
	if c := openCopy(t, c2); version(t, c, "one") != 2 {
		t.Fatalf("the copy before one 2 -> 3 holds one %d", version(t, c, "one"))
	}
}

// Two removed, then added again: its add takes a copy of the database as it
// is (two at 1, one at 2), and the copy of the first update stays.
func TestLifeRemovedThenAddedAgain(t *testing.T) {
	database, backups, c1 := lifeStart(t)
	removeAddons(t, database, "two")
	bootAs(t, database, backups, "1.3.0", "", failedUpdate()...)
	fixed := []addon.Addon{&fake{id: "one", migrations: upTo("one", 2, 0)}, &fake{id: "two", migrations: upTo("two", 2, 0)}}
	recordBoot(t, database)
	reg, stop := lifeRegistry(t, database, backups, "1.3.0", "", fixed...)
	defer stop()
	out := mustApply(t, reg, Change{ID: "two"})
	if out.Backup == "" || out.Backup == c1 {
		t.Fatalf("the add took %q", out.Backup)
	}
	if c := openCopy(t, out.Backup); version(t, c, "one") != 2 || version(t, c, "two") != 1 {
		t.Fatalf("the add's copy holds one %d, two %d", version(t, c, "one"), version(t, c, "two"))
	}
	if version(t, database, "two") != 2 {
		t.Fatalf("two at %d", version(t, database, "two"))
	}
	if _, err := os.Stat(c1); err != nil {
		t.Fatalf("the copy of the first update is gone: %v", err)
	}
}

// The core migrated at this start and took its copy: the update of the
// addons at the same start records that copy instead of taking a second,
// names it in its errors, and the next start takes it up.
func TestLifeTheCoreCopyOfTheSameStartIsReused(t *testing.T) {
	database := testDB(t)
	backups := filepath.Join(t.TempDir(), "backups")
	markAdded(t, database, "one", "two")
	bootAs(t, database, backups, "1.2.0", "", &fake{id: "one", migrations: upTo("one", 1, 0)}, &fake{id: "two", migrations: upTo("two", 1, 0)})
	core := filepath.Join(backups, "orrby-36-to-37-20261204T100000Z.db")
	if err := os.MkdirAll(backups, 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := database.ExecContext(t.Context(), `VACUUM INTO ?`, core); err != nil {
		t.Fatal(err)
	}
	bootAs(t, database, backups, "1.3.0", core, failedUpdate()...)
	if c := updateCopies(t, backups); len(c) != 0 {
		t.Fatalf("a second copy was taken: %v", c)
	}
	if row := readChain(t, database); row.Copy != filepath.Base(core) {
		t.Fatalf("the row names %s, want the core's copy", row.Copy)
	}
	if !strings.Contains(lastError(t, database, "two").String, core) {
		t.Fatalf("the error does not name the core's copy: %q", lastError(t, database, "two").String)
	}
	bootAs(t, database, backups, "1.3.0", "", failedUpdate()...)
	if c := updateCopies(t, backups); len(c) != 0 || readChain(t, database).Copy != filepath.Base(core) {
		t.Fatalf("the next start did not take the core's copy up: copies %v, row %+v", c, readChain(t, database))
	}
	if c := openCopy(t, core); version(t, c, "one") != 1 || version(t, c, "two") != 1 {
		t.Fatalf("the core's copy holds one %d, two %d", version(t, c, "one"), version(t, c, "two"))
	}
}
