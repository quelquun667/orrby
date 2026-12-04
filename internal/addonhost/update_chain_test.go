package addonhost

import (
	"database/sql"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/quelquun667/orrby/internal/addon"
	"github.com/quelquun667/orrby/internal/api"
)

// The decision alone: which copy to reuse while an update has not finished.
func TestPlanCopy(t *testing.T) {
	chain := &updateChain{Copy: "c.db", From: map[string]int64{"a": 1, "b": 2, "c": 0}}
	stale := &updateChain{Copy: "c.db", From: map[string]int64{"a": 1}, To: map[string]int64{"a": 3}}
	for _, c := range []struct {
		name  string
		in    []schemaVersion
		chain *updateChain
		want  string
	}{
		{"nothing pending", []schemaVersion{{"a", 3, 3}}, chain, ""},
		{"no update left", []schemaVersion{{"a", 2, 3}}, nil, ""},
		{"retry at an intermediate version", []schemaVersion{{"a", 2, 3}, {"b", 2, 3}}, chain, "c.db"},
		{"retry before any migration", []schemaVersion{{"a", 1, 3}}, chain, "c.db"},
		{"a later update before the first finished", []schemaVersion{{"a", 2, 4}}, chain, "c.db"},
		{"an addon that joins the unfinished update", []schemaVersion{{"a", 2, 3}, {"d", 1, 2}}, chain, "c.db"},
		{"an addon not installed in the copy", []schemaVersion{{"c", 1, 2}}, chain, "c.db"},
		{"an addon of the update not read", []schemaVersion{{"d", 1, 2}, {"a", unreadVersion, 0}}, chain, "c.db"},
		{"the update finished (a stale row)", []schemaVersion{{"a", 3, 4}}, stale, ""},
		{"the update finished, another addon awaits", []schemaVersion{{"a", 3, 3}, {"d", 1, 2}}, stale, ""},
		{"the update not finished, a later build", []schemaVersion{{"a", 2, 4}}, stale, "c.db"},
		{"a schema older than the copy's (put back since)", []schemaVersion{{"b", 1, 3}}, chain, ""},
		{"no copy named", []schemaVersion{{"a", 2, 3}}, &updateChain{From: map[string]int64{"a": 1}}, ""},
	} {
		if got := planCopy(c.in, c.chain); got != c.want {
			t.Errorf("%s: got %q, want %q", c.name, got, c.want)
		}
	}
}

// The decision alone: when the update a copy was taken for has finished.
func TestChainDone(t *testing.T) {
	chain := updateChain{Copy: "c.db", From: map[string]int64{"a": 1, "b": 1}}
	for _, c := range []struct {
		name string
		in   []schemaVersion
		want bool
	}{
		{"all migrated", []schemaVersion{{"a", 3, 3}, {"b", 2, 2}}, true},
		{"one failed on the way", []schemaVersion{{"a", 2, 3}, {"b", 2, 2}}, false},
		{"one not migrated at all", []schemaVersion{{"a", 3, 3}, {"b", 1, 2}}, false},
		{"erased since", []schemaVersion{{"a", 0, 3}, {"b", 2, 2}}, true},
		{"an addon outside the update still pending", []schemaVersion{{"a", 3, 3}, {"z", 1, 2}}, true},
		{"the build no longer has them", nil, true},
		{"one not read", []schemaVersion{{"a", 3, 3}, {"b", unreadVersion, 0}}, false},
	} {
		if got := chainDone(chain, c.in); got != c.want {
			t.Errorf("%s: got %v, want %v", c.name, got, c.want)
		}
	}
	// With the versions the update brings each addon to.
	to := updateChain{Copy: "c.db", From: map[string]int64{"a": 1, "b": 0}, To: map[string]int64{"a": 3, "b": 2}}
	for _, c := range []struct {
		name string
		in   []schemaVersion
		want bool
	}{
		{"reached, a later build has more", []schemaVersion{{"a", 3, 4}, {"b", 2, 3}}, true},
		{"not reached", []schemaVersion{{"a", 2, 4}, {"b", 2, 3}}, false},
		{"first installed during the update, not reached", []schemaVersion{{"a", 3, 3}, {"b", 1, 2}}, false},
	} {
		if got := chainDone(to, c.in); got != c.want {
			t.Errorf("%s: got %v, want %v", c.name, got, c.want)
		}
	}
}

// upTo is an addon's migrations up to version n: 00001 creates its table,
// each next one adds a column; the one at failAt fails (0: none).
func upTo(id string, n, failAt int) fs.FS {
	fsys := fstest.MapFS{"00001_items.sql": {Data: []byte(
		"-- +goose Up\nCREATE TABLE a_" + id + "_items (id INTEGER PRIMARY KEY);\n" +
			"-- +goose Down\nDROP TABLE a_" + id + "_items;\n")}}
	for v := 2; v <= n; v++ {
		up := fmt.Sprintf("ALTER TABLE a_%s_items ADD COLUMN c%d TEXT;\n", id, v)
		if v == failAt {
			up = "INSERT INTO a_" + id + "_items (nope) VALUES (1);\n"
		}
		fsys[fmt.Sprintf("%05d_c%d.sql", v, v)] = &fstest.MapFile{Data: []byte("-- +goose Up\n" + up + "-- +goose Down\nSELECT 1;\n")}
	}
	return fsys
}

// chainRows counts the rows that name the copy of an unfinished update.
func chainRows(t *testing.T, database *sql.DB) int {
	t.Helper()
	var n int
	if err := database.QueryRowContext(t.Context(), `SELECT count(*) FROM settings WHERE key = ?`, chainKey).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func namesCopy(t *testing.T, database *sql.DB, id, path, when string) {
	t.Helper()
	if got := lastError(t, database, id).String; !strings.HasSuffix(got, "(the copy taken before this update is "+path+")") {
		t.Fatalf("%s: last_error %q, want it to name %s", when, got, path)
	}
}

// Four starts that fail on the way (1 to 3, the 3 failing: the addon stays
// at 2), then one that succeeds: one copy, at version 1, named by every
// failure and kept after the success; the copy holds no row of the update.
func TestBootRetriesReuseTheFirstCopy(t *testing.T) {
	database := testDB(t)
	backups := filepath.Join(t.TempDir(), "backups")
	markAdded(t, database, "up")
	bootOnce(t, database, backups, &fake{id: "up", migrations: upTo("up", 1, 0)})
	var first string
	for i := range 4 {
		s := bootOnce(t, database, backups, &fake{id: "up", migrations: upTo("up", 3, 3)})
		copies := updateCopies(t, backups)
		if s["up"] != api.AddonInError || len(copies) != 1 || version(t, database, "up") != 2 {
			t.Fatalf("start %d: state %v, copies %v, version %d", i+1, s, copies, version(t, database, "up"))
		}
		first = copies[0]
		namesCopy(t, database, "up", first, fmt.Sprintf("start %d", i+1))
	}
	if s := bootOnce(t, database, backups, &fake{id: "up", migrations: upTo("up", 3, 0)}); s["up"] != api.AddonRunning {
		t.Fatalf("state %v, last_error %q", s, lastError(t, database, "up").String)
	}
	if c := updateCopies(t, backups); len(c) != 1 || c[0] != first {
		t.Fatalf("copies after the success: %v, want %s", c, first)
	}
	before := openCopy(t, first)
	if got := version(t, before, "up"); got != 1 {
		t.Fatalf("the copy is at version %d, want 1", got)
	}
	if n := chainRows(t, before); n != 0 {
		t.Fatalf("the copy holds %d rows of the update", n)
	}
	if n := chainRows(t, database); n != 0 {
		t.Fatalf("the update finished, %d rows left", n)
	}
}

// Three addons update at the same start, one fails four times: one copy,
// with all three at version 1, named by every failure, kept at the end.
func TestBootRetriesOfOneAddonOfThreeReuseTheFirstCopy(t *testing.T) {
	database := testDB(t)
	backups := filepath.Join(t.TempDir(), "backups")
	ids := []string{"one", "two", "three"}
	markAdded(t, database, ids...)
	at := func(n, failTwo int) []addon.Addon {
		var out []addon.Addon
		for _, id := range ids {
			fail := 0
			if id == "two" {
				fail = failTwo
			}
			out = append(out, &fake{id: id, migrations: upTo(id, n, fail)})
		}
		return out
	}
	bootOnce(t, database, backups, at(1, 0)...)
	var first string
	for i := range 4 {
		s := bootOnce(t, database, backups, at(2, 2)...)
		copies := updateCopies(t, backups)
		if s["one"] != api.AddonRunning || s["three"] != api.AddonRunning || s["two"] != api.AddonInError || len(copies) != 1 {
			t.Fatalf("start %d: states %v, copies %v", i+1, s, copies)
		}
		first = copies[0]
		namesCopy(t, database, "two", first, fmt.Sprintf("start %d", i+1))
	}
	if s := bootOnce(t, database, backups, at(2, 0)...); s["two"] != api.AddonRunning {
		t.Fatalf("states %v", s)
	}
	if c := updateCopies(t, backups); len(c) != 1 || c[0] != first {
		t.Fatalf("copies after the success: %v, want %s", c, first)
	}
	before := openCopy(t, first)
	for _, id := range ids {
		if got := version(t, before, id); got != 1 {
			t.Fatalf("%s is at version %d in the copy, want 1", id, got)
		}
	}
}

// Once an update finished, the next one takes a new copy, of the database
// as it is then.
func TestBootANewUpdateAfterASuccessTakesANewCopy(t *testing.T) {
	database := testDB(t)
	backups := filepath.Join(t.TempDir(), "backups")
	markAdded(t, database, "up")
	bootOnce(t, database, backups, &fake{id: "up", migrations: upTo("up", 1, 0)})
	bootOnce(t, database, backups, &fake{id: "up", migrations: upTo("up", 2, 2)})
	bootOnce(t, database, backups, &fake{id: "up", migrations: upTo("up", 2, 0)})
	firstCopies := updateCopies(t, backups)
	if s := bootOnce(t, database, backups, &fake{id: "up", migrations: upTo("up", 3, 0)}); s["up"] != api.AddonRunning {
		t.Fatalf("state %v", s)
	}
	copies := updateCopies(t, backups)
	if len(firstCopies) != 1 || len(copies) != 2 || !strings.Contains(strings.Join(copies, " "), firstCopies[0]) {
		t.Fatalf("copies %v, then %v", firstCopies, copies)
	}
	for _, c := range copies {
		if c == firstCopies[0] {
			continue
		}
		if got := version(t, openCopy(t, c), "up"); got != 2 {
			t.Fatalf("the new copy is at version %d, want 2", got)
		}
	}
}

// The copy of the unfinished update removed by hand, or its row unreadable:
// the next start takes a new copy, and does not stop.
func TestBootTakesANewCopyWhenTheFirstIsGone(t *testing.T) {
	for _, c := range []struct {
		name string
		lose func(t *testing.T, database *sql.DB, copyPath string)
	}{
		{"copy removed", func(t *testing.T, _ *sql.DB, copyPath string) {
			if err := os.Remove(copyPath); err != nil {
				t.Fatal(err)
			}
		}},
		{"row unreadable", func(t *testing.T, database *sql.DB, _ string) {
			if _, err := database.ExecContext(t.Context(), `UPDATE settings SET value = '{' WHERE key = ?`, chainKey); err != nil {
				t.Fatal(err)
			}
		}},
		{"row naming another file", func(t *testing.T, database *sql.DB, _ string) {
			if _, err := database.ExecContext(t.Context(),
				`UPDATE settings SET value = '{"copy":"../orrby.db","from":{"up":1}}' WHERE key = ?`, chainKey); err != nil {
				t.Fatal(err)
			}
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			database := testDB(t)
			backups := filepath.Join(t.TempDir(), "backups")
			markAdded(t, database, "up")
			bootOnce(t, database, backups, &fake{id: "up", migrations: upTo("up", 1, 0)})
			bootOnce(t, database, backups, &fake{id: "up", migrations: upTo("up", 3, 3)})
			taken := updateCopies(t, backups)
			if len(taken) != 1 || chainRows(t, database) != 1 {
				t.Fatalf("copies %v", taken)
			}
			c.lose(t, database, taken[0])
			s := bootOnce(t, database, backups, &fake{id: "up", migrations: upTo("up", 3, 3)})
			// The new copy holds the addon as the failed start left it.
			var fresh string
			for _, p := range updateCopies(t, backups) {
				if version(t, openCopy(t, p), "up") == 2 {
					fresh = p
				}
			}
			if s["up"] != api.AddonInError || fresh == "" {
				t.Fatalf("state %v, copies %v", s, updateCopies(t, backups))
			}
			namesCopy(t, database, "up", fresh, "after the loss")
			if n := chainRows(t, openCopy(t, fresh)); n != 0 {
				t.Fatalf("the new copy holds %d rows of the update left before", n)
			}
		})
	}
}

// readVersion reads, it does not create the version table of an addon never
// installed: the copy stays the database as it was.
func TestReadVersionCreatesNoVersionTable(t *testing.T) {
	database := testDB(t)
	reg := New(Options{DB: database, Addons: []addon.Addon{&fake{id: "fresh", migrations: upTo("fresh", 2, 0)}}})
	v, err := reg.readVersion(t.Context(), reg.byID["fresh"])
	if err != nil || v != (schemaVersion{ID: "fresh", Current: 0, Known: 2}) {
		t.Fatalf("got %+v, %v", v, err)
	}
	var n int
	if err := database.QueryRowContext(t.Context(), `SELECT count(*) FROM sqlite_master WHERE name = ?`,
		addon.VersionTable("fresh")).Scan(&n); err != nil || n != 0 {
		t.Fatalf("version table created: %d %v", n, err)
	}
}

// Six adds that fail on the way (1 to 3, the 3 failing): Apply keeps one
// copy, at version 1, named by every failure, and prunes nothing while the
// add fails. Removed then (its data kept), the addon no longer holds that
// update open: the next start closes it, and the add that succeeds takes a
// copy of the database as it is then; the first copy stays.
func TestApplyRetriesReuseTheFirstCopy(t *testing.T) {
	database := testDB(t)
	backups := filepath.Join(t.TempDir(), "backups")
	markAdded(t, database, "up")
	bootOnce(t, database, backups, &fake{id: "up", migrations: upTo("up", 1, 0)})
	removed := func() {
		if _, err := database.ExecContext(t.Context(), `UPDATE addons SET state = 'removed' WHERE id = 'up'`); err != nil {
			t.Fatal(err)
		}
	}
	removed()
	// Older copies of Apply, enough that a pruning would remove one.
	if err := os.MkdirAll(backups, 0o700); err != nil {
		t.Fatal(err)
	}
	var old []string
	for i := range keepBackups {
		p := filepath.Join(backups, fmt.Sprintf("orrby-before-%s-2020010%dT000000Z.db", backupWhat, i+1))
		if err := os.WriteFile(p, nil, 0o600); err != nil {
			t.Fatal(err)
		}
		old = append(old, p)
	}
	reg := applyRegistry(t, database, backups, time.Second, &fake{id: "up", migrations: upTo("up", 3, 3)})
	var first string
	for i := range 6 {
		out := mustApply(t, reg, Change{ID: "up"})
		if i == 0 {
			first = out.Backup
		}
		if first == "" || out.Backup != first || stateOf(reg.byID["up"]) != api.AddonInError || version(t, database, "up") != 2 {
			t.Fatalf("add %d: outcome %+v, first %s, version %d", i+1, out, first, version(t, database, "up"))
		}
		namesCopy(t, database, "up", first, fmt.Sprintf("add %d", i+1))
		for _, p := range append(old, first) {
			if _, err := os.Stat(p); err != nil {
				t.Fatalf("add %d: a copy was pruned: %v", i+1, err)
			}
		}
	}
	reg.Stop()
	removed()
	reg = applyRegistry(t, database, backups, time.Second, &fake{id: "up", migrations: upTo("up", 3, 0)})
	if n := chainRows(t, database); n != 0 {
		t.Fatalf("the update stayed open with up removed: %d rows", n)
	}
	out := mustApply(t, reg, Change{ID: "up"})
	if out.Backup == "" || out.Backup == first || stateOf(reg.byID["up"]) != api.AddonRunning || version(t, database, "up") != 3 {
		t.Fatalf("outcome %+v, first %s, version %d", out, first, version(t, database, "up"))
	}
	if got := version(t, openCopy(t, out.Backup), "up"); got != 2 {
		t.Fatalf("the copy of the add is at version %d, want 2", got)
	}
	if got := version(t, openCopy(t, first), "up"); got != 1 {
		t.Fatalf("the copy is at version %d, want 1", got)
	}
	if n := chainRows(t, database); n != 0 {
		t.Fatalf("the update finished, %d rows left", n)
	}
}

// The copy cannot be recorded: it is removed, and the addon that waits for
// it is not migrated and is in error with the reason.
func TestBootWithoutRecordingTheCopyMigratesNothing(t *testing.T) {
	database := testDB(t)
	backups := filepath.Join(t.TempDir(), "backups")
	markAdded(t, database, "up")
	bootOnce(t, database, backups, &fake{id: "up", migrations: upTo("up", 1, 0)})
	if _, err := database.ExecContext(t.Context(), `CREATE TRIGGER no_chain BEFORE INSERT ON settings
		WHEN NEW.key = '`+chainKey+`' BEGIN SELECT RAISE(ABORT, 'settings are read-only'); END`); err != nil {
		t.Fatal(err)
	}
	s := bootOnce(t, database, backups, &fake{id: "up", migrations: upTo("up", 2, 0)})
	if s["up"] != api.AddonInError || version(t, database, "up") != 1 {
		t.Fatalf("state %v, version %d", s, version(t, database, "up"))
	}
	if c := updateCopies(t, backups); len(c) != 0 {
		t.Fatalf("a copy no retry would find again was left: %v", c)
	}
	if got := lastError(t, database, "up").String; !strings.Contains(got, "record the copy taken before this update") ||
		!strings.HasSuffix(got, "; nothing was migrated") {
		t.Fatalf("last_error %q", got)
	}
}

// While an add of an addon at an older schema has not finished, adds of
// other addons take their own copies and prune the older ones, never the
// first copy of that update.
func TestApplyKeepsTheFirstCopyWhileOtherAddonsAreAdded(t *testing.T) {
	database := testDB(t)
	backups := filepath.Join(t.TempDir(), "backups")
	markAdded(t, database, "up")
	bootOnce(t, database, backups, &fake{id: "up", migrations: upTo("up", 1, 0)})
	if _, err := database.ExecContext(t.Context(), `UPDATE addons SET state = 'removed' WHERE id = 'up'`); err != nil {
		t.Fatal(err)
	}
	addons := []addon.Addon{&fake{id: "up", migrations: upTo("up", 3, 3)}}
	for i := range keepBackups + 1 {
		id := fmt.Sprintf("f%d", i+1)
		addons = append(addons, &fake{id: id, migrations: upTo(id, 1, 0)})
	}
	reg := applyRegistry(t, database, backups, time.Second, addons...)
	first := mustApply(t, reg, Change{ID: "up"}).Backup
	for _, a := range addons[1:] {
		id := a.Manifest().ID
		if out := mustApply(t, reg, Change{ID: id}); out.Backup == first || stateOf(reg.byID[id]) != api.AddonRunning {
			t.Fatalf("add %s: %+v", id, out)
		}
	}
	if _, err := os.Stat(first); err != nil {
		t.Fatalf("the first copy of the unfinished update was pruned: %v", err)
	}
}
