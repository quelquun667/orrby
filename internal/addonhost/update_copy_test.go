package addonhost

import (
	"context"
	"database/sql"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/quelquun667/orrby/internal/addon"
	"github.com/quelquun667/orrby/internal/api"
	"github.com/quelquun667/orrby/internal/db"
	"github.com/quelquun667/orrby/internal/scheduler"
)

// The decision alone: a copy only when an addon already installed has a
// migration pending.
func TestAwaitingCopy(t *testing.T) {
	for _, c := range []struct {
		name string
		in   []schemaVersion
		want []string
	}{
		{"nothing added", nil, nil},
		{"nothing pending", []schemaVersion{{"a", 2, 2}, {"b", 0, 0}}, nil},
		{"first install only", []schemaVersion{{"a", 0, 3}}, nil},
		{"newer schema", []schemaVersion{{"a", 4, 3}}, nil},
		{"one pending", []schemaVersion{{"a", 2, 2}, {"b", 1, 2}, {"c", 0, 2}}, []string{"b"}},
		{"two pending", []schemaVersion{{"a", 1, 3}, {"b", 2, 2}, {"c", 2, 3}}, []string{"a", "c"}},
	} {
		if got := awaitingCopy(c.in); !slices.Equal(got, c.want) {
			t.Errorf("%s: got %v, want %v", c.name, got, c.want)
		}
	}
}

// steps is an addon's migrations up to version n: 00001 creates its table,
// 00002 adds a column (bad, when the second migration must fail).
func steps(id string, n int, bad bool) fs.FS {
	fsys := fstest.MapFS{"00001_items.sql": {Data: []byte(
		"-- +goose Up\nCREATE TABLE a_" + id + "_items (id INTEGER PRIMARY KEY);\n" +
			"-- +goose Down\nDROP TABLE a_" + id + "_items;\n")}}
	if n >= 2 {
		up := "ALTER TABLE a_" + id + "_items ADD COLUMN note TEXT;\n"
		if bad {
			up = "INSERT INTO a_" + id + "_items (nope) VALUES (1);\n"
		}
		fsys["00002_note.sql"] = &fstest.MapFile{Data: []byte("-- +goose Up\n" + up + "-- +goose Down\nSELECT 1;\n")}
	}
	return fsys
}

// bootOnce starts a registry over database with its copies in backups, then
// stops it, as a start and a stop of Orrby.
func bootOnce(t *testing.T, database *sql.DB, backups string, addons ...addon.Addon) map[string]api.AddonState {
	t.Helper()
	sched := scheduler.New(scheduler.Options{MinBackoff: time.Millisecond, MaxBackoff: time.Millisecond})
	reg := New(Options{DB: database, Addons: addons, Scheduler: sched, StartTimeout: 2 * time.Second, BackupDir: backups})
	if err := reg.Boot(t.Context(), fakeCore{}); err != nil {
		t.Fatal(err)
	}
	states := map[string]api.AddonState{}
	for _, a := range addons {
		_, states[a.Manifest().ID] = reg.Route(a.Manifest().ID)
	}
	reg.Stop()
	_ = sched.Stop(context.Background())
	return states
}

// updateCopies lists the copies taken before the addons migrated.
func updateCopies(t *testing.T, backups string) []string {
	t.Helper()
	m, err := filepath.Glob(filepath.Join(backups, "orrby-before-"+updateCopyWhat+"-*.db"))
	if err != nil {
		t.Fatal(err)
	}
	return m
}

// version reads an addon's schema version in database.
func version(t *testing.T, database *sql.DB, id string) int64 {
	t.Helper()
	var v int64
	if err := database.QueryRowContext(t.Context(),
		`SELECT coalesce(max(version_id), 0) FROM `+addon.VersionTable(id)+` WHERE is_applied = 1`).Scan(&v); err != nil {
		t.Fatal(err)
	}
	return v
}

func openCopy(t *testing.T, path string) *sql.DB {
	t.Helper()
	c, err := db.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.Close() })
	return c
}

// A first install takes no copy; the update of an installed addon takes
// one, before it migrates, which holds the database as it was; a start with
// nothing pending takes none.
func TestBootCopiesBeforeAnAddonUpdates(t *testing.T) {
	database := testDB(t)
	backups := filepath.Join(t.TempDir(), "backups")
	markAdded(t, database, "up")
	if s := bootOnce(t, database, backups, &fake{id: "up", migrations: steps("up", 1, false)}); s["up"] != api.AddonRunning {
		t.Fatalf("first start: %v", s)
	}
	if c := updateCopies(t, backups); len(c) != 0 {
		t.Fatalf("a first install took a copy: %v", c)
	}
	if _, err := database.ExecContext(t.Context(), `INSERT INTO a_up_items (id) VALUES (7)`); err != nil {
		t.Fatal(err)
	}

	if s := bootOnce(t, database, backups, &fake{id: "up", migrations: steps("up", 2, false)}); s["up"] != api.AddonRunning {
		t.Fatalf("update: %v, last_error %q", s, lastError(t, database, "up").String)
	}
	copies := updateCopies(t, backups)
	if len(copies) != 1 {
		t.Fatalf("copies after the update: %v", copies)
	}
	if got := version(t, database, "up"); got != 2 {
		t.Fatalf("database at version %d, want 2", got)
	}
	before := openCopy(t, copies[0])
	if got := version(t, before, "up"); got != 1 {
		t.Fatalf("the copy is at version %d, want 1", got)
	}
	var n int
	if err := before.QueryRowContext(t.Context(), `SELECT count(*) FROM a_up_items WHERE id = 7`).Scan(&n); err != nil || n != 1 {
		t.Fatalf("the copy misses the row written before: %d %v", n, err)
	}
	if info, err := os.Stat(copies[0]); err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("copy mode: %v %v", info, err)
	}

	bootOnce(t, database, backups, &fake{id: "up", migrations: steps("up", 2, false)})
	if c := updateCopies(t, backups); len(c) != 1 {
		t.Fatalf("a start with nothing pending took a copy: %v", c)
	}
}

// Two addons to update: one copy for both.
func TestBootTakesOneCopyForAllTheUpdates(t *testing.T) {
	database := testDB(t)
	backups := filepath.Join(t.TempDir(), "backups")
	markAdded(t, database, "one", "two")
	bootOnce(t, database, backups, &fake{id: "one", migrations: steps("one", 1, false)},
		&fake{id: "two", migrations: steps("two", 1, false)})
	s := bootOnce(t, database, backups, &fake{id: "one", migrations: steps("one", 2, false)},
		&fake{id: "two", migrations: steps("two", 2, false)})
	if s["one"] != api.AddonRunning || s["two"] != api.AddonRunning {
		t.Fatalf("states %v", s)
	}
	if c := updateCopies(t, backups); len(c) != 1 {
		t.Fatalf("copies: %v", c)
	}
	if version(t, database, "one") != 2 || version(t, database, "two") != 2 {
		t.Fatal("not migrated")
	}
}

// Without a copy, the addon that waits for it is not migrated and is in
// error with the reason; a first install and an addon with nothing pending
// start.
func TestBootWithoutACopyMigratesNoInstalledAddon(t *testing.T) {
	database := testDB(t)
	dir := t.TempDir()
	backups := filepath.Join(dir, "backups")
	markAdded(t, database, "up", "same")
	bootOnce(t, database, backups, &fake{id: "up", migrations: steps("up", 1, false)},
		&fake{id: "same", migrations: steps("same", 1, false)})
	markAdded(t, database, "fresh")
	// The backup directory cannot be created: a file holds its name.
	blocked := filepath.Join(dir, "blocked")
	if err := os.WriteFile(blocked, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	up := &fake{id: "up", migrations: steps("up", 2, false)}
	s := bootOnce(t, database, blocked, up, &fake{id: "same", migrations: steps("same", 1, false)},
		&fake{id: "fresh", migrations: steps("fresh", 2, false)})
	if s["up"] != api.AddonInError || up.started.Load() != 0 {
		t.Fatalf("up: %v, started %d", s["up"], up.started.Load())
	}
	if got := lastError(t, database, "up").String; !strings.HasPrefix(got,
		"migrations: copy the database before migrating from version 1 to 2: ") || !strings.HasSuffix(got, "; nothing was migrated") {
		t.Fatalf("last_error %q", got)
	}
	if got := version(t, database, "up"); got != 1 {
		t.Fatalf("migrated without a copy: version %d", got)
	}
	if s["same"] != api.AddonRunning || s["fresh"] != api.AddonRunning || version(t, database, "fresh") != 2 {
		t.Fatalf("the others: %v", s)
	}
}

// Without a backup directory at all, the same.
func TestBootWithoutABackupDirectoryMigratesNoInstalledAddon(t *testing.T) {
	database := testDB(t)
	markAdded(t, database, "up")
	bootOnce(t, database, filepath.Join(t.TempDir(), "backups"), &fake{id: "up", migrations: steps("up", 1, false)})
	s := bootOnce(t, database, "", &fake{id: "up", migrations: steps("up", 2, false)})
	if s["up"] != api.AddonInError || version(t, database, "up") != 1 {
		t.Fatalf("state %v, version %d", s, version(t, database, "up"))
	}
	if got := lastError(t, database, "up").String; !strings.Contains(got, "no backup directory") {
		t.Fatalf("last_error %q", got)
	}
}

// A migration that fails names the copy taken before, and keeps the older
// copies; one that succeeds keeps the newest three.
func TestBootNamesTheCopyAndPrunesAfterSuccess(t *testing.T) {
	database := testDB(t)
	backups := filepath.Join(t.TempDir(), "backups")
	markAdded(t, database, "up")
	bootOnce(t, database, backups, &fake{id: "up", migrations: steps("up", 1, false)})
	old := []string{"20200101T000000Z", "20200102T000000Z", "20200103T000000Z", "20200104T000000Z"}
	if err := os.MkdirAll(backups, 0o700); err != nil {
		t.Fatal(err)
	}
	for _, stamp := range old {
		if err := os.WriteFile(filepath.Join(backups, "orrby-before-"+updateCopyWhat+"-"+stamp+".db"), nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}

	s := bootOnce(t, database, backups, &fake{id: "up", migrations: steps("up", 2, true)})
	copies := updateCopies(t, backups)
	if s["up"] != api.AddonInError || len(copies) != len(old)+1 {
		t.Fatalf("state %v, copies %v", s, copies)
	}
	taken := copies[len(copies)-1]
	if got := lastError(t, database, "up").String; !strings.HasSuffix(got, "(the copy taken before this update is "+taken+")") {
		t.Fatalf("last_error %q, want it to name %s", got, taken)
	}

	if s := bootOnce(t, database, backups, &fake{id: "up", migrations: steps("up", 2, false)}); s["up"] != api.AddonRunning {
		t.Fatalf("state %v", s)
	}
	copies = updateCopies(t, backups)
	// The success reuses the copy taken before the failure, then keeps the
	// newest three by their name: two of 2020 and that copy.
	if len(copies) != keepUpdateCopies || !strings.HasSuffix(copies[0], old[len(old)-2]+".db") || !slices.Contains(copies, taken) {
		t.Fatalf("copies after success: %v", copies)
	}
}

// An add from Administration (or orrby install) of an addon removed at an
// older schema migrates it after Apply's own copy, which holds the older
// schema; Boot's copy is not taken then.
func TestApplyAddOfAnOlderAddonUsesItsCopy(t *testing.T) {
	database := testDB(t)
	backups := filepath.Join(t.TempDir(), "backups")
	markAdded(t, database, "up")
	bootOnce(t, database, backups, &fake{id: "up", migrations: steps("up", 1, false)})
	if _, err := database.ExecContext(t.Context(), `UPDATE addons SET state = 'removed' WHERE id = 'up'`); err != nil {
		t.Fatal(err)
	}
	reg := applyRegistry(t, database, backups, time.Second, &fake{id: "up", migrations: steps("up", 2, false)})
	out := mustApply(t, reg, Change{ID: "up"})
	if out.Backup == "" || stateOf(reg.byID["up"]) != api.AddonRunning || version(t, database, "up") != 2 {
		t.Fatalf("outcome %+v, version %d", out, version(t, database, "up"))
	}
	if got := version(t, openCopy(t, out.Backup), "up"); got != 1 {
		t.Fatalf("Apply's copy is at version %d, want 1", got)
	}
	if c := updateCopies(t, backups); len(c) != 0 {
		t.Fatalf("Boot took a copy for a removed addon: %v", c)
	}
}

// Apply's copy is named when the migration it allowed fails.
func TestApplyNamesItsCopyWhenAMigrationFails(t *testing.T) {
	database := testDB(t)
	backups := filepath.Join(t.TempDir(), "backups")
	markAdded(t, database, "up")
	bootOnce(t, database, backups, &fake{id: "up", migrations: steps("up", 1, false)})
	if _, err := database.ExecContext(t.Context(), `UPDATE addons SET state = 'removed' WHERE id = 'up'`); err != nil {
		t.Fatal(err)
	}
	reg := applyRegistry(t, database, backups, time.Second, &fake{id: "up", migrations: steps("up", 2, true)})
	out := mustApply(t, reg, Change{ID: "up"})
	if got := lastError(t, database, "up").String; out.Backup == "" ||
		!strings.HasSuffix(got, "(the copy taken before this update is "+out.Backup+")") {
		t.Fatalf("last_error %q, copy %q", got, out.Backup)
	}
}
