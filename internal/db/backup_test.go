package db

import (
	"bytes"
	"context"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"
	"time"
)

// brokenMigrations is fakeMigrations(last) where migration broken fails:
// it creates its table, then writes to a table that does not exist.
func brokenMigrations(last, broken int) fs.FS {
	fsys := fakeMigrations(last).(fstest.MapFS)
	fsys[fmt.Sprintf("%05d_t%d.sql", broken, broken)] = &fstest.MapFile{Data: fmt.Appendf(nil,
		"-- +goose Up\nCREATE TABLE t%d (id INTEGER PRIMARY KEY);\nINSERT INTO missing VALUES (1);\n", broken)}
	return fsys
}

// run migrates with fsys, one minute after the previous run.
func (e *migrateEnv) run(fsys fs.FS, logger *slog.Logger) (int64, error) {
	e.clock = e.clock.Add(time.Minute)
	at := e.clock
	return migrate(context.Background(), e.db, fsys, e.backups, func() time.Time { return at }, logger)
}

func schemaVersion(t *testing.T, e *migrateEnv) int {
	t.Helper()
	return count(t, e.db, `SELECT max(version_id) FROM goose_db_version`)
}

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

func wantBackups(t *testing.T, dir string, want ...string) {
	t.Helper()
	if got := backupFiles(t, dir); strings.Join(got, ",") != strings.Join(want, ",") {
		t.Errorf("backups = %v\nwant %v", got, want)
	}
}

func TestMigrateRestartLoopKeepsTheCopyFromBeforeTheUpdate(t *testing.T) {
	e := newMigrateEnv(t)
	e.mustMigrate(t, 1)
	withSettings(t, e) // a copy is reused only when its boot counter is readable
	var logs bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&logs, nil))

	// Migration 2 passes, 3 fails: Docker restarts Orrby again and again.
	const before = "orrby-1-to-3-20261115T090200Z.db"
	for i := range 5 {
		_, err := e.run(brokenMigrations(3, 3), logger)
		if err == nil || !strings.Contains(err.Error(), "00003_t3.sql") ||
			!strings.Contains(err.Error(), filepath.Join(e.backups, before)) {
			t.Fatalf("run %d: error = %v, want one naming 00003_t3.sql and %s", i, err, before)
		}
	}
	if v := schemaVersion(t, e); v != 2 {
		t.Fatalf("schema version = %d, want 2", v)
	}
	wantBackups(t, e.backups, before, "orrby-2-to-3-20261115T090300Z.db")
	if !strings.Contains(logs.String(), "reusing the copy taken before an earlier attempt") {
		t.Errorf("no log about reusing the copy:\n%s", logs.String())
	}

	// Fixed: the update goes through and both copies stay.
	if v, err := e.run(fakeMigrations(3), logger); err != nil || v != 3 {
		t.Fatalf("fixed run = %d, %v; want 3, nil", v, err)
	}
	wantBackups(t, e.backups, before, "orrby-2-to-3-20261115T090300Z.db")
}

func TestMigrateFailureKeepsAndNamesTheCopy(t *testing.T) {
	e := newMigrateEnv(t)
	for n := 1; n <= 4; n++ {
		e.mustMigrate(t, n)
	}
	_, err := e.run(brokenMigrations(5, 5), nil)
	copyPath := filepath.Join(e.backups, "orrby-4-to-5-20261115T090500Z.db")
	if err == nil || !strings.Contains(err.Error(), copyPath) {
		t.Fatalf("error = %v, want one naming %s", err, copyPath)
	}
	// Nothing is pruned after a failure: the older copies all stay.
	wantBackups(t, e.backups,
		"orrby-1-to-2-20261115T090200Z.db",
		"orrby-2-to-3-20261115T090300Z.db",
		"orrby-3-to-4-20261115T090400Z.db",
		filepath.Base(copyPath))
}

func TestMigrateCopiesTablesAtVersionZero(t *testing.T) {
	e := newMigrateEnv(t)
	mustExec(t, e.db,
		`CREATE TABLE goose_db_version (id INTEGER PRIMARY KEY AUTOINCREMENT, version_id INTEGER NOT NULL, `+
			`is_applied INTEGER NOT NULL, tstamp TIMESTAMP DEFAULT (datetime('now')))`,
		`INSERT INTO goose_db_version (version_id, is_applied) VALUES (0, 1)`,
		`CREATE TABLE notes (id INTEGER PRIMARY KEY)`)
	e.mustMigrate(t, 1)
	wantBackups(t, e.backups, "orrby-0-to-1-20261115T090100Z.db")
}

func TestMigrateClockInThePastKeepsTheNewCopy(t *testing.T) {
	e := newMigrateEnv(t)
	for n := 1; n <= 4; n++ {
		e.mustMigrate(t, n)
	}
	// A Raspberry Pi without a clock battery starts in 1970.
	e.clock = time.Unix(-60, 0)
	if v, err := e.run(fakeMigrations(5), nil); err != nil || v != 5 {
		t.Fatalf("run = %d, %v; want 5, nil", v, err)
	}
	wantBackups(t, e.backups,
		"orrby-2-to-3-20261115T090300Z.db",
		"orrby-3-to-4-20261115T090400Z.db",
		"orrby-4-to-5-19700101T000000Z.db")
}

func TestPruneOrdersByVersionsNotNamesOrDates(t *testing.T) {
	dir := t.TempDir()
	names := []string{
		"orrby-2-to-9-20271231T000000Z.db",
		"orrby-9-to-10-20261115T000000Z.db",
		"orrby-10-to-11-20200101T000000Z.db",
		"orrby-11-to-12-19700101T000000Z.db",
		"orrby-12-to-13-19700101T000000Z.db",
	}
	for _, n := range names {
		writeFile(t, filepath.Join(dir, n), "x")
	}
	if err := pruneBackups(dir, 3, 13, filepath.Join(dir, names[4])); err != nil {
		t.Fatal(err)
	}
	wantBackups(t, dir, names[2], names[3], names[4])
}

func TestPruneKeepsTheCopyFromBeforeTheUpdate(t *testing.T) {
	dir := t.TempDir()
	names := []string{
		"orrby-0-to-1-20261101T000000Z.db",
		"orrby-1-to-5-20261102T000000Z.db", // the database before the update
		"orrby-2-to-5-20261103T000000Z.db",
		"orrby-3-to-5-20261104T000000Z.db",
		"orrby-4-to-5-20261105T000000Z.db",
	}
	for _, n := range names {
		writeFile(t, filepath.Join(dir, n), "x")
	}
	if err := pruneBackups(dir, 3, 5, filepath.Join(dir, names[4])); err != nil {
		t.Fatal(err)
	}
	wantBackups(t, dir, names[1:]...)
}

func TestPruneNeverTouchesLinksOrDirectories(t *testing.T) {
	dir := t.TempDir()
	outside := filepath.Join(t.TempDir(), "precious.db")
	writeFile(t, outside, "precious")
	link := "orrby-0-to-1-20000101T000000Z.db"
	if err := os.Symlink(outside, filepath.Join(dir, link)); err != nil {
		t.Fatal(err)
	}
	sub := "orrby-0-to-2-20000101T000000Z.db"
	if err := os.Mkdir(filepath.Join(dir, sub), 0o700); err != nil {
		t.Fatal(err)
	}
	copies := []string{
		"orrby-1-to-2-20261101T000000Z.db",
		"orrby-2-to-3-20261102T000000Z.db",
		"orrby-3-to-4-20261103T000000Z.db",
		"orrby-4-to-5-20261104T000000Z.db",
	}
	for _, n := range copies {
		writeFile(t, filepath.Join(dir, n), "x")
	}
	if err := pruneBackups(dir, 3, 5, filepath.Join(dir, copies[3])); err != nil {
		t.Fatal(err)
	}
	wantBackups(t, dir, link, sub, copies[1], copies[2], copies[3])
	if b, err := os.ReadFile(outside); err != nil || string(b) != "precious" { //nolint:gosec // G304: a test file
		t.Errorf("link target = %q, %v; want it untouched", b, err)
	}
}

func TestMigrateNeverOverwritesAFileNamedAsTheCopy(t *testing.T) {
	e := newMigrateEnv(t)
	e.mustMigrate(t, 1)
	existing := filepath.Join(e.backups, "orrby-1-to-2-20261115T090200Z.db")
	writeFile(t, existing, "mine")
	// A copy from a newer Orrby, rolled back since: the latest copy is not
	// for this step, so it is not reused and a new copy is due.
	writeFile(t, filepath.Join(e.backups, "orrby-5-to-6-20261201T000000Z.db"), "newer")
	_, err := e.migrate(2)
	if err == nil || !strings.Contains(err.Error(), "nothing was migrated") {
		t.Fatalf("error = %v, want nothing migrated", err)
	}
	if b, err := os.ReadFile(existing); err != nil || string(b) != "mine" { //nolint:gosec // G304: a test file
		t.Errorf("existing file = %q, %v; want it intact", b, err)
	}
	if v := schemaVersion(t, e); v != 1 {
		t.Errorf("schema version = %d, want 1", v)
	}
}

func TestMigrateRestrictsAnOpenBackupDirectory(t *testing.T) {
	e := newMigrateEnv(t)
	e.mustMigrate(t, 1)
	if err := os.Mkdir(e.backups, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(e.backups, 0o755); err != nil { //nolint:gosec // G302: the mode under test
		t.Fatal(err)
	}
	e.mustMigrate(t, 2)
	info, err := os.Stat(e.backups)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o700 {
		t.Errorf("backup directory mode = %v, want 0700", info.Mode().Perm())
	}
}

func TestMigrateNeverChmodsThroughALink(t *testing.T) {
	e := newMigrateEnv(t)
	e.mustMigrate(t, 1)
	target := t.TempDir()
	if err := os.Chmod(target, 0o755); err != nil { //nolint:gosec // G302: the mode under test
		t.Fatal(err)
	}
	if err := os.Symlink(target, e.backups); err != nil {
		t.Fatal(err)
	}
	var logs bytes.Buffer
	if v, err := e.run(fakeMigrations(2), slog.New(slog.NewTextHandler(&logs, nil))); err != nil || v != 2 {
		t.Fatalf("run = %d, %v; want 2, nil", v, err)
	}
	info, err := os.Stat(target)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o755 {
		t.Errorf("link target mode = %v, want 0755 untouched", info.Mode().Perm())
	}
	wantBackups(t, target, "orrby-1-to-2-20261115T090200Z.db")
	if !strings.Contains(logs.String(), "level=WARN") {
		t.Errorf("no warning about the open link target:\n%s", logs.String())
	}
}

func TestMigrateRemovesUnfinishedCopies(t *testing.T) {
	e := newMigrateEnv(t)
	e.mustMigrate(t, 1)
	left := []string{
		"orrby-1-to-2-20261115T080000Z.db.tmp",
		"orrby-1-to-2-20261115T080000Z.db.tmp-journal",
	}
	for _, n := range left {
		writeFile(t, filepath.Join(e.backups, n), "half")
	}
	foreign := "notes.db.tmp"
	writeFile(t, filepath.Join(e.backups, foreign), "x")
	sub := "orrby-1-to-2-20261115T070000Z.db.tmp"
	if err := os.Mkdir(filepath.Join(e.backups, sub), 0o700); err != nil {
		t.Fatal(err)
	}
	e.mustMigrate(t, 2)
	wantBackups(t, e.backups, foreign, sub, "orrby-1-to-2-20261115T090200Z.db")
}

func TestMigrateRefusesWithoutEnoughSpace(t *testing.T) {
	e := newMigrateEnv(t)
	e.mustMigrate(t, 1)
	size, err := databaseSize(context.Background(), e.db)
	if err != nil {
		t.Fatal(err)
	}
	need := size + size/10
	free := need - 1
	saved := freeSpace
	t.Cleanup(func() { freeSpace = saved })
	freeSpace = func(string) (uint64, error) { return free, nil }

	_, err = e.migrate(2)
	if err == nil || !strings.Contains(err.Error(), "MB free are needed in "+e.backups) ||
		!strings.Contains(err.Error(), "nothing was migrated") {
		t.Fatalf("error = %v, want one saying how much space is needed in %s", err, e.backups)
	}
	if v := schemaVersion(t, e); v != 1 {
		t.Errorf("schema version = %d, want 1", v)
	}
	wantBackups(t, e.backups)

	free = need // exactly enough
	e.mustMigrate(t, 2)
}

func TestMigrateLogsTheSizeBeforeCopying(t *testing.T) {
	e := newMigrateEnv(t)
	e.mustMigrate(t, 1)
	var logs bytes.Buffer
	if _, err := e.run(fakeMigrations(2), slog.New(slog.NewTextHandler(&logs, nil))); err != nil {
		t.Fatal(err)
	}
	s := logs.String()
	before := strings.Index(s, "copying the database before migrating")
	after := strings.Index(s, "database copied before migrating")
	if before < 0 || after < before || !strings.Contains(s[before:after], "size_bytes=") {
		t.Errorf("want a log with size_bytes before the copy, then one after:\n%s", s)
	}
}

func TestMigrateRefusesTablesWithoutGooseTable(t *testing.T) {
	e := newMigrateEnv(t)
	mustExec(t, e.db, `CREATE TABLE notes (id INTEGER PRIMARY KEY)`)
	_, err := e.migrate(2)
	if err == nil || !strings.Contains(err.Error(), "no goose_db_version table") {
		t.Fatalf("error = %v, want a refusal", err)
	}
	if n := count(t, e.db, `SELECT count(*) FROM sqlite_master WHERE name <> 'notes'`); n != 0 {
		t.Errorf("%d objects written into a database Orrby refused", n)
	}
	if _, err := os.Lstat(e.backups); !os.IsNotExist(err) {
		t.Errorf("backup directory created for a refused database: %v", err)
	}
}

func TestOpenRestrictsTheDatabaseFile(t *testing.T) {
	dir := t.TempDir()
	fresh := filepath.Join(dir, "fresh.db")
	db, err := Open(fresh)
	if err != nil {
		t.Fatal(err)
	}
	mustExec(t, db, `CREATE TABLE x (id INTEGER)`)
	_ = db.Close()

	open := filepath.Join(dir, "open.db")
	writeFile(t, open, "")
	if err := os.Chmod(open, 0o644); err != nil { //nolint:gosec // G302: the mode under test
		t.Fatal(err)
	}
	var logs bytes.Buffer
	db, err = Open(open, WithLogger(slog.New(slog.NewTextHandler(&logs, nil))))
	if err != nil {
		t.Fatal(err)
	}
	_ = db.Close()

	for _, p := range []string{fresh, open} {
		info, err := os.Stat(p)
		if err != nil {
			t.Fatal(err)
		}
		if info.Mode().Perm() != 0o600 {
			t.Errorf("%s: mode %v, want 0600", p, info.Mode().Perm())
		}
	}
	if !strings.Contains(logs.String(), "database file restricted to its owner") {
		t.Errorf("no log about restricting the file:\n%s", logs.String())
	}
}
