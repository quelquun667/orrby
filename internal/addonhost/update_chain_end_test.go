package addonhost

import (
	"database/sql"
	"encoding/json"
	"errors"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/quelquun667/orrby/internal/addon"
	"github.com/quelquun667/orrby/internal/api"
)

// The decision alone: the row of an unfinished update once the addons about
// to migrate join it.
func TestJoinChain(t *testing.T) {
	chain := updateChain{Copy: "c.db", From: map[string]int64{"a": 1, "b": 0}, To: map[string]int64{"a": 3, "b": 2}}
	for _, c := range []struct {
		name     string
		in       []schemaVersion
		from, to map[string]int64
		changed  bool
	}{
		{"nothing new", []schemaVersion{{"a", 2, 3}, {"b", 1, 2}}, chain.From, chain.To, false},
		{"an addon joins at its version now", []schemaVersion{{"a", 2, 3}, {"d", 1, 2}},
			map[string]int64{"a": 1, "b": 0, "d": 1}, map[string]int64{"a": 3, "b": 2, "d": 2}, true},
		{"a later build raises the target", []schemaVersion{{"a", 2, 4}},
			chain.From, map[string]int64{"a": 4, "b": 2}, true},
		{"one that awaits nothing does not join", []schemaVersion{{"e", 0, 2}, {"f", 2, 2}}, chain.From, chain.To, false},
	} {
		got, changed := joinChain(chain, c.in)
		if changed != c.changed || got.Copy != "c.db" || !reflect.DeepEqual(got.From, c.from) || !reflect.DeepEqual(got.To, c.to) {
			t.Errorf("%s: got %+v %v, want from %v to %v %v", c.name, got, changed, c.from, c.to, c.changed)
		}
	}
	if chain.From["d"] != 0 || chain.To["a"] != 3 {
		t.Fatalf("joinChain changed its argument: %+v", chain)
	}
}

// removeAddons marks addons removed, their tables kept.
func removeAddons(t *testing.T, database *sql.DB, ids ...string) {
	t.Helper()
	for _, id := range ids {
		if _, err := database.ExecContext(t.Context(), `UPDATE addons SET state = 'removed' WHERE id = ?`, id); err != nil {
			t.Fatal(err)
		}
	}
}

func readChain(t *testing.T, database *sql.DB) updateChain {
	t.Helper()
	var raw string
	if err := database.QueryRowContext(t.Context(), `SELECT value FROM settings WHERE key = ?`, chainKey).Scan(&raw); err != nil {
		t.Fatalf("the row of the update: %v", err)
	}
	var c updateChain
	if err := json.Unmarshal([]byte(raw), &c); err != nil {
		t.Fatal(err)
	}
	return c
}

// While an update of "up" has not finished (1 to 3, the 3 failing), three
// adds of addons installed at an older schema join that update: the row is
// never replaced, and the copy at version 1 is still there after the success.
func TestApplyAnAddDuringAnUnfinishedUpdateKeepsItsCopy(t *testing.T) {
	database := testDB(t)
	backups := filepath.Join(t.TempDir(), "backups")
	cs := []string{"ca", "cb", "cc"}
	markAdded(t, database, append([]string{"up"}, cs...)...)
	build := func(upFail int) []addon.Addon {
		l := []addon.Addon{&fake{id: "up", migrations: upTo("up", 3, upFail)}}
		for _, id := range cs {
			l = append(l, &fake{id: id, migrations: upTo(id, 2, 0)})
		}
		return l
	}
	old := []addon.Addon{&fake{id: "up", migrations: upTo("up", 1, 0)}}
	for _, id := range cs {
		old = append(old, &fake{id: id, migrations: upTo(id, 1, 0)})
	}
	bootOnce(t, database, backups, old...)
	removeAddons(t, database, cs...)
	var first string
	for _, c := range cs {
		reg := applyRegistry(t, database, backups, time.Second, build(3)...)
		if first == "" {
			first = filepath.Join(backups, readChain(t, database).Copy)
		}
		out := mustApply(t, reg, Change{ID: c})
		if out.Backup != first || stateOf(reg.byID[c]) != api.AddonRunning {
			t.Fatalf("add %s: copy %s, state %v; want the first copy %s", c, out.Backup, stateOf(reg.byID[c]), first)
		}
		if got := readChain(t, database); filepath.Join(backups, got.Copy) != first || got.From[c] != 1 || got.From["up"] != 1 {
			t.Fatalf("add %s: row %+v, want the first copy with %s from 1", c, got, c)
		}
		reg.Stop()
	}
	bootOnce(t, database, backups, build(3)...)
	namesCopy(t, database, "up", first, "start after the adds")
	if s := bootOnce(t, database, backups, build(0)...); s["up"] != api.AddonRunning {
		t.Fatalf("state %v", s)
	}
	if got := version(t, openCopy(t, first), "up"); got != 1 {
		t.Fatalf("the first copy holds up at %d, want 1", got)
	}
	if n := chainRows(t, database); n != 0 {
		t.Fatalf("%d rows after the success", n)
	}
}

// An addon first installed during the update (From 0) whose migration
// failed on the way: the next starts reuse the first copy, and take none.
func TestBootAnAddonFirstInstalledDuringTheUpdateTakesNoOtherCopy(t *testing.T) {
	database := testDB(t)
	backups := filepath.Join(t.TempDir(), "backups")
	markAdded(t, database, "up", "bb")
	bootOnce(t, database, backups, &fake{id: "up", migrations: upTo("up", 1, 0)}, &fake{id: "bb"})
	for i := range 4 {
		bootOnce(t, database, backups, &fake{id: "up", migrations: upTo("up", 3, 3)}, &fake{id: "bb", migrations: upTo("bb", 2, 2)})
		copies := updateCopies(t, backups)
		if len(copies) != 1 {
			t.Fatalf("failed start %d: copies %v, want one", i+1, copies)
		}
		namesCopy(t, database, "up", copies[0], "failed start")
	}
	if s := bootOnce(t, database, backups, &fake{id: "up", migrations: upTo("up", 3, 0)}, &fake{id: "bb", migrations: upTo("bb", 2, 0)}); s["up"] != api.AddonRunning || s["bb"] != api.AddonRunning {
		t.Fatalf("state %v", s)
	}
	copies := updateCopies(t, backups)
	if len(copies) != 1 || version(t, openCopy(t, copies[0]), "up") != 1 {
		t.Fatalf("copies %v, want the one at version 1", copies)
	}
}

// The row of an update that finished could not be dropped (a stale row):
// the next update (3 to 4) takes a new copy, at version 3, and names it.
func TestBootAStaleRowIsNotReusedForANewUpdate(t *testing.T) {
	database := testDB(t)
	backups := filepath.Join(t.TempDir(), "backups")
	markAdded(t, database, "up")
	bootOnce(t, database, backups, &fake{id: "up", migrations: upTo("up", 1, 0)})
	bootOnce(t, database, backups, &fake{id: "up", migrations: upTo("up", 3, 3)})
	keepChainRow(t, database, true)
	if s := bootOnce(t, database, backups, &fake{id: "up", migrations: upTo("up", 3, 0)}); s["up"] != api.AddonRunning {
		t.Fatalf("state %v", s)
	}
	if n := chainRows(t, database); n != 1 {
		t.Fatalf("%d rows, want the stale one", n)
	}
	keepChainRow(t, database, false)
	bootOnce(t, database, backups, &fake{id: "up", migrations: upTo("up", 4, 4)})
	named := filepath.Join(backups, readChain(t, database).Copy)
	namesCopy(t, database, "up", named, "new update")
	if got := version(t, openCopy(t, named), "up"); got != 3 {
		t.Fatalf("the copy named holds up at %d, want 3", got)
	}
}

// keepChainRow makes the row of the update impossible to drop or change
// (on), or possible again.
func keepChainRow(t *testing.T, database *sql.DB, on bool) {
	t.Helper()
	qs := []string{`DROP TRIGGER IF EXISTS keep_chain_del`, `DROP TRIGGER IF EXISTS keep_chain_upd`}
	if on {
		qs = []string{
			`CREATE TRIGGER keep_chain_del BEFORE DELETE ON settings WHEN OLD.key = '` + chainKey + `' BEGIN SELECT RAISE(ABORT, 'kept'); END`,
			`CREATE TRIGGER keep_chain_upd BEFORE UPDATE ON settings WHEN OLD.key = '` + chainKey + `' BEGIN SELECT RAISE(ABORT, 'kept'); END`,
		}
	}
	for _, q := range qs {
		if _, err := database.ExecContext(t.Context(), q); err != nil {
			t.Fatal(err)
		}
	}
}

// An add that joins the unfinished update, and whose row cannot be written:
// no copy, nothing migrated, the row and its copy left as they were.
func TestApplyJoinNotRecordedMigratesNothing(t *testing.T) {
	database := testDB(t)
	backups := filepath.Join(t.TempDir(), "backups")
	markAdded(t, database, "up", "ca")
	bootOnce(t, database, backups, &fake{id: "up", migrations: upTo("up", 1, 0)}, &fake{id: "ca", migrations: upTo("ca", 1, 0)})
	removeAddons(t, database, "ca")
	reg := applyRegistry(t, database, backups, time.Second,
		&fake{id: "up", migrations: upTo("up", 3, 3)}, &fake{id: "ca", migrations: upTo("ca", 2, 0)})
	before := readChain(t, database)
	keepChainRow(t, database, true)
	_, err := reg.Apply(t.Context(), Plan{Changes: []Change{{ID: "ca"}}})
	if !errors.Is(err, errNoCopy) || !strings.Contains(err.Error(), "record the copy") {
		t.Fatalf("apply: %v, want errNoCopy", err)
	}
	if got := version(t, database, "ca"); got != 1 {
		t.Fatalf("ca migrated to %d without a recorded copy", got)
	}
	if got := readChain(t, database); !reflect.DeepEqual(got, before) {
		t.Fatalf("row %+v, want %+v", got, before)
	}
}

// A plan that erases takes its own copy even while an update of the addons
// is unfinished: the data it erases may have been written since the first
// copy. The first copy stays the one a failing migration names.
func TestCVM9EraseTakesItsOwnCopy(t *testing.T) {
	database := testDB(t)
	backups := filepath.Join(t.TempDir(), "backups")
	markAdded(t, database, "up", "xx")
	bootOnce(t, database, backups,
		&fake{id: "up", migrations: upTo("up", 1, 0)}, &fake{id: "xx", migrations: upTo("xx", 1, 0)})
	removeAddons(t, database, "up")
	list := []addon.Addon{&fake{id: "up", migrations: upTo("up", 3, 3)}, &fake{id: "xx", migrations: upTo("xx", 1, 0)}}
	reg := applyRegistry(t, database, backups, time.Second, list...)
	first := mustApply(t, reg, Change{ID: "up"}).Backup
	out := mustApply(t, reg, Change{ID: "up"}, Change{ID: "xx", Remove: true, Erase: true})
	if out.Backup == first || out.Backup == "" {
		t.Fatalf("the plan that erases reused the first copy: %s (first %s)", out.Backup, first)
	}
	namesCopy(t, database, "up", first, "retry with an erase")
	var n int
	c := openCopy(t, out.Backup)
	if err := c.QueryRowContext(t.Context(), `SELECT count(*) FROM sqlite_master WHERE name = 'a_xx_items'`).Scan(&n); err != nil || n != 1 {
		t.Fatalf("the plan's own copy does not hold the data it erases: %d %v", n, err)
	}
}
