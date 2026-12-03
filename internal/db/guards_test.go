package db

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// withSettings gives the test database the settings table the boot counter
// lives in (the fake migrations have none).
func withSettings(t *testing.T, e *migrateEnv) {
	t.Helper()
	mustExec(t, e.db, `CREATE TABLE settings (key TEXT PRIMARY KEY, value TEXT NOT NULL) WITHOUT ROWID`)
}

// plainDatabase creates a SQLite file without Open (no WAL), as another
// program would, and runs stmts on it.
func plainDatabase(t *testing.T, path string, stmts ...string) {
	t.Helper()
	conn, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatal(err)
	}
	mustExec(t, conn, stmts...)
	if err := conn.Close(); err != nil {
		t.Fatal(err)
	}
}

func readFile(t *testing.T, path string) []byte {
	t.Helper()
	b, err := os.ReadFile(path) //nolint:gosec // G304: a test file
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func wantMode(t *testing.T, path string, want fs.FileMode) {
	t.Helper()
	info, err := os.Lstat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != want {
		t.Errorf("%s: mode %v, want %v", path, info.Mode().Perm(), want)
	}
}

func TestMigrateTakesANewCopyOnceTheServerStarted(t *testing.T) {
	e := newMigrateEnv(t)
	e.mustMigrate(t, 1)
	withSettings(t, e)
	// Migration 2 fails: the schema stays at 1, the copy is 1-to-3.
	if _, err := e.run(brokenMigrations(3, 2), nil); err == nil {
		t.Fatal("broken migration passed")
	}
	if _, err := e.run(brokenMigrations(3, 2), nil); err == nil {
		t.Fatal("broken migration passed")
	}
	first := "orrby-1-to-3-20261115T090200Z.db"
	wantBackups(t, e.backups, first) // a restart loop reuses the copy

	// The older Orrby runs again for a while and writes data.
	if n, err := RecordBoot(context.Background(), e.db); err != nil || n != 1 {
		t.Fatalf("RecordBoot = %d, %v; want 1, nil", n, err)
	}
	mustExec(t, e.db, `INSERT INTO t1 (id) VALUES (42)`)

	if _, err := e.run(brokenMigrations(3, 2), nil); err == nil {
		t.Fatal("broken migration passed")
	}
	second := "orrby-1-to-3-20261115T090400Z.db"
	wantBackups(t, e.backups, first, second)
	conn, err := openReadOnly(filepath.Join(e.backups, second))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close() }()
	if n := count(t, conn, `SELECT count(*) FROM t1 WHERE id = 42`); n != 1 {
		t.Error("the new copy misses the row written after the first copy")
	}
}

func TestMigrateNeverReusesACopyWithoutABootCounter(t *testing.T) {
	e := newMigrateEnv(t)
	e.mustMigrate(t, 1)
	withSettings(t, e)
	// Both sort after the copies the runs take: the latest copy each time.
	garbage := "orrby-1-to-3-20261115T095800Z.db"
	writeFile(t, filepath.Join(e.backups, garbage), "not a database")
	if _, err := e.run(brokenMigrations(3, 2), nil); err == nil {
		t.Fatal("broken migration passed")
	}
	noSettings := "orrby-1-to-3-20261115T095900Z.db"
	plainDatabase(t, filepath.Join(e.backups, noSettings), `CREATE TABLE t1 (id INTEGER)`)
	// Neither unusable file is reused: the valid copy taken by the first
	// run, sorted before them, is (every copy of the step is checked).
	var logs bytes.Buffer
	if _, err := e.run(brokenMigrations(3, 2), slog.New(slog.NewTextHandler(&logs, nil))); err == nil {
		t.Fatal("broken migration passed")
	}
	valid := "orrby-1-to-3-20261115T090200Z.db"
	wantBackups(t, e.backups, valid, garbage, noSettings)
	if !strings.Contains(logs.String(), "reusing the copy") || !strings.Contains(logs.String(), valid) {
		t.Errorf("the valid copy was not the one reused:\n%s", logs.String())
	}
	for _, unusable := range []string{garbage, noSettings} {
		if !strings.Contains(logs.String(), `msg="not reusing an earlier copy" backup=`+filepath.Join(e.backups, unusable)+" reason=") {
			t.Errorf("no log about not reusing %s:\n%s", unusable, logs.String())
		}
	}
}

// After the clock went back, a current copy sorts before a stale one of the
// same step. Checking only the copy sorted last took a whole new copy at
// every restart of a crash loop, until the disk was full.
func TestMigrateReusesACurrentCopySortedBeforeAStaleOne(t *testing.T) {
	e := newMigrateEnv(t)
	e.mustMigrate(t, 1)
	withSettings(t, e)
	if _, err := e.run(brokenMigrations(3, 2), nil); err == nil {
		t.Fatal("broken migration passed")
	}
	// The older Orrby runs again, then the machine restarts in 1970.
	if _, err := RecordBoot(context.Background(), e.db); err != nil {
		t.Fatal(err)
	}
	e.clock = time.Unix(-60, 0)
	for range 5 {
		if _, err := e.run(brokenMigrations(3, 2), nil); err == nil {
			t.Fatal("broken migration passed")
		}
	}
	wantBackups(t, e.backups, "orrby-1-to-3-19700101T000000Z.db", "orrby-1-to-3-20261115T090200Z.db")
}

func TestMigrateReusesOnlyACopyForTheSameTarget(t *testing.T) {
	e := newMigrateEnv(t)
	e.mustMigrate(t, 1)
	withSettings(t, e)
	if _, err := e.run(brokenMigrations(3, 2), nil); err == nil {
		t.Fatal("broken migration passed")
	}
	// A newer build with one more migration: same from, other to.
	if _, err := e.run(brokenMigrations(4, 2), nil); err == nil {
		t.Fatal("broken migration passed")
	}
	wantBackups(t, e.backups, "orrby-1-to-3-20261115T090200Z.db", "orrby-1-to-4-20261115T090300Z.db")
}

func TestMigrateWritesTheCopyUnderATemporaryName(t *testing.T) {
	e := newMigrateEnv(t)
	e.mustMigrate(t, 1)
	called := false
	t.Cleanup(func() { beforeRename = func(string, string) {} })
	beforeRename = func(tmp, path string) {
		called = true
		if _, err := os.Lstat(path); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("%s exists before the copy is complete: %v", path, err)
		}
		if info, err := os.Stat(tmp); err != nil || info.Size() == 0 {
			t.Errorf("%s: %v, want the written copy", tmp, err)
		}
	}
	e.mustMigrate(t, 2)
	if !called {
		t.Fatal("no rename from a temporary file")
	}
	wantBackups(t, e.backups, "orrby-1-to-2-20261115T090200Z.db")
}

func TestMigrateFailureRemovesNoCopy(t *testing.T) {
	e := newMigrateEnv(t)
	e.mustMigrate(t, 1)
	older := []string{
		"orrby-0-to-1-20261101T000000Z.db",
		"orrby-0-to-1-20261102T000000Z.db",
		"orrby-0-to-1-20261103T000000Z.db",
		"orrby-0-to-1-20261104T000000Z.db",
	}
	for _, n := range older {
		writeFile(t, filepath.Join(e.backups, n), "x")
	}
	if _, err := e.run(brokenMigrations(3, 2), nil); err == nil {
		t.Fatal("broken migration passed")
	}
	wantBackups(t, e.backups, append(older, "orrby-1-to-3-20261115T090200Z.db")...)
}

func TestPruneKeepsTheCopyOfThisRun(t *testing.T) {
	dir := t.TempDir()
	names := []string{
		"orrby-0-to-2-20261101T000000Z.db", // the first copy for schema 2
		"orrby-1-to-2-20261102T000000Z.db", // this run's copy
		"orrby-5-to-6-20261103T000000Z.db", // copies of a newer Orrby, rolled back
		"orrby-6-to-7-20261104T000000Z.db",
		"orrby-7-to-8-20261105T000000Z.db",
	}
	for _, n := range names {
		writeFile(t, filepath.Join(dir, n), "x")
	}
	if err := pruneBackups(dir, 3, 2, filepath.Join(dir, names[1])); err != nil {
		t.Fatal(err)
	}
	wantBackups(t, dir, names...)
}

func TestListCopiesOrdersByTargetThenSourceThenTime(t *testing.T) {
	dir := t.TempDir()
	// Oldest first; neither the names nor the dates give this order.
	want := []string{
		"orrby-8-to-9-20300101T000000Z.db",
		"orrby-9-to-10-20250101T000000Z.db",
		"orrby-9-to-11-20190101T000000Z.db",
		"orrby-9-to-11-20210101T000000Z.db",
		"orrby-10-to-11-20200101T000000Z.db",
		"orrby-3-to-12-20200101T000000Z.db",
	}
	for _, n := range want {
		writeFile(t, filepath.Join(dir, n), "x")
	}
	copies, err := listCopies(dir)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, c := range copies {
		got = append(got, c.name)
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("order:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

func TestMigrateOnlyWarnsWhenTheBackupDirectoryKeepsItsMode(t *testing.T) {
	e := newMigrateEnv(t)
	e.mustMigrate(t, 1)
	if err := os.Mkdir(e.backups, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(e.backups, 0o755); err != nil { //nolint:gosec // G302: the mode under test
		t.Fatal(err)
	}
	t.Cleanup(func() { chmod = os.Chmod })
	chmod = func(string, fs.FileMode) error { return errors.New("operation not permitted") }
	var logs bytes.Buffer
	if v, err := e.run(fakeMigrations(2), slog.New(slog.NewTextHandler(&logs, nil))); err != nil || v != 2 {
		t.Fatalf("run = %d, %v; want 2, nil", v, err)
	}
	if !strings.Contains(logs.String(), "level=WARN") ||
		!strings.Contains(logs.String(), "could not restrict the backup directory") {
		t.Errorf("no warning about the backup directory:\n%s", logs.String())
	}
}

func TestOpenNeverChmodsThroughALink(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "elsewhere.db")
	writeFile(t, target, "")
	if err := os.Chmod(target, 0o644); err != nil { //nolint:gosec // G302: the mode under test
		t.Fatal(err)
	}
	link := filepath.Join(dir, "orrby.db")
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
	db, err := Open(link)
	if err != nil {
		t.Fatal(err)
	}
	_ = db.Close()
	wantMode(t, target, 0o644)
}

func TestOpenRestrictsTheWalAndShmFiles(t *testing.T) {
	path := filepath.Join(t.TempDir(), "orrby.db")
	// A first connection keeps the -wal and -shm files, as a crash leaves
	// them: SQLite opens them as they are instead of creating them.
	first, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = first.Close() }()
	mustExec(t, first, `CREATE TABLE x (id INTEGER)`)
	for _, p := range []string{path + "-wal", path + "-shm"} {
		if err := os.Chmod(p, 0o644); err != nil { //nolint:gosec // G302: the mode under test
			t.Fatal(err)
		}
	}
	db, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	mustExec(t, db, `INSERT INTO x VALUES (1)`)
	wantMode(t, path+"-wal", 0o600)
	wantMode(t, path+"-shm", 0o600)
}

func TestOpenCreatesTheDatabaseOwnerOnly(t *testing.T) {
	path := filepath.Join(t.TempDir(), "orrby.db")
	var logs bytes.Buffer
	db, err := Open(path, WithLogger(slog.New(slog.NewTextHandler(&logs, nil))))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	mustExec(t, db, `CREATE TABLE x (id INTEGER)`)
	if strings.Contains(logs.String(), "restricted") {
		t.Errorf("a new database had to be restricted after its creation:\n%s", logs.String())
	}
	for _, p := range []string{path, path + "-wal", path + "-shm"} {
		wantMode(t, p, 0o600)
	}
}

// checkLeavesUntouched runs checkBeforeOpen on path and wants errWant, with
// the file byte for byte as it was and no file created next to it.
func checkLeavesUntouched(t *testing.T, path, errWant string) {
	t.Helper()
	before := readFile(t, path)
	entries, err := os.ReadDir(filepath.Dir(path))
	if err != nil {
		t.Fatal(err)
	}
	err = checkBeforeOpen(context.Background(), path, "/data/backups", 3)
	if err == nil || !strings.Contains(err.Error(), errWant) {
		t.Fatalf("checkBeforeOpen = %v, want an error with %q", err, errWant)
	}
	if !bytes.Equal(readFile(t, path), before) {
		t.Error("the refused database was modified")
	}
	after, err := os.ReadDir(filepath.Dir(path))
	if err != nil {
		t.Fatal(err)
	}
	if len(after) != len(entries) {
		t.Errorf("files next to the refused database: %d before, %d after", len(entries), len(after))
	}
}

func TestCheckBeforeOpenRefusesAForeignDatabaseWithoutWriting(t *testing.T) {
	path := filepath.Join(t.TempDir(), "orrby.db")
	plainDatabase(t, path, `CREATE TABLE notes (id INTEGER PRIMARY KEY, body TEXT)`,
		`INSERT INTO notes (body) VALUES ('mine')`)
	checkLeavesUntouched(t, path, "no goose_db_version table")

	// In WAL mode, closed cleanly: no -wal file, and none may appear.
	wal := filepath.Join(t.TempDir(), "orrby.db")
	plainDatabase(t, wal, `PRAGMA journal_mode = WAL`, `CREATE TABLE notes (id INTEGER PRIMARY KEY)`)
	checkLeavesUntouched(t, wal, "no goose_db_version table")
}

func TestCheckBeforeOpenRefusesANewerSchemaWithoutWriting(t *testing.T) {
	path := filepath.Join(t.TempDir(), "orrby.db")
	plainDatabase(t, path,
		`CREATE TABLE goose_db_version (id INTEGER PRIMARY KEY AUTOINCREMENT, version_id INTEGER NOT NULL, `+
			`is_applied INTEGER NOT NULL, tstamp TIMESTAMP DEFAULT (datetime('now')))`,
		`INSERT INTO goose_db_version (version_id, is_applied) VALUES (0, 1), (4, 1)`,
		`CREATE TABLE t4 (id INTEGER)`)
	checkLeavesUntouched(t, path, "database schema 4 comes from a newer version of Orrby")
}

func TestCheckBeforeOpenAcceptsOrrbyDatabases(t *testing.T) {
	dir := t.TempDir()
	ctx := context.Background()
	missing := filepath.Join(dir, "missing.db")
	if err := CheckBeforeOpen(ctx, missing, dir); err != nil {
		t.Errorf("missing database: %v", err)
	}
	if _, err := os.Lstat(missing); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("the check created %s: %v", missing, err)
	}
	empty := filepath.Join(dir, "empty.db")
	writeFile(t, empty, "")
	if err := CheckBeforeOpen(ctx, empty, dir); err != nil {
		t.Errorf("empty database: %v", err)
	}

	path := filepath.Join(dir, "orrby.db")
	db, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Migrate(ctx, db, filepath.Join(dir, "backups"), nil); err != nil {
		t.Fatal(err)
	}
	// Open, with a -wal file next to it: read without immutable.
	if err := CheckBeforeOpen(ctx, path, dir); err != nil {
		t.Errorf("open Orrby database: %v", err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	if err := CheckBeforeOpen(ctx, path, dir); err != nil {
		t.Errorf("closed Orrby database: %v", err)
	}
}

func TestRecordBootCounts(t *testing.T) {
	db := openTest(t)
	if _, err := Migrate(context.Background(), db, t.TempDir(), nil); err != nil {
		t.Fatal(err)
	}
	for want := int64(1); want <= 3; want++ {
		if n, err := RecordBoot(context.Background(), db); err != nil || n != want {
			t.Fatalf("RecordBoot = %d, %v; want %d, nil", n, err, want)
		}
	}
	if n, err := bootCount(context.Background(), db); err != nil || n != 3 {
		t.Errorf("bootCount = %d, %v; want 3, nil", n, err)
	}
}

// UPDATE and upserts (INSERT ... ON CONFLICT DO UPDATE) stay allowed: a
// migration that fills a new column needs them, and flagging them would
// mostly raise false alarms.
func TestDestructiveStatementDetectionOfViewsTriggersAndSchema(t *testing.T) {
	for _, tc := range []struct {
		up   string
		want bool
	}{
		{"DROP VIEW v;", true},
		{"drop view if exists v;", true},
		{"DROP TRIGGER t;", true},
		{"DROP TRIGGER IF EXISTS main.t;", true},
		{"PRAGMA writable_schema = ON;", true},
		{"pragma main.writable_schema=1;", true},
		{"CREATE VIEW v AS SELECT 1;", false},
		{"CREATE TRIGGER t AFTER INSERT ON x BEGIN SELECT 1; END;", false},
		{"INSERT INTO s (k, v) VALUES ('a', 'b') ON CONFLICT (k) DO UPDATE SET v = excluded.v;", false},
		{"UPDATE nodes SET name = lower(name);", false},
		{"INSERT INTO notes (body) VALUES ('DROP VIEW v');", false},
	} {
		src := "-- +goose Up\n" + tc.up + "\n-- +goose Down\nDROP VIEW v;\nDROP TRIGGER t;\n"
		if got := destructiveStatement(src) != ""; got != tc.want {
			t.Errorf("destructiveStatement(%q) = %v, want %v", tc.up, got, tc.want)
		}
	}
}
