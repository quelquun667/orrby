package db

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"
	"testing/fstest"
	"time"
)

// fakeMigrations returns n goose migrations, each creating table tN.
func fakeMigrations(n int) fs.FS {
	fsys := fstest.MapFS{}
	for i := 1; i <= n; i++ {
		fsys[fmt.Sprintf("%05d_t%d.sql", i, i)] = &fstest.MapFile{Data: fmt.Appendf(nil,
			"-- +goose Up\nCREATE TABLE t%d (id INTEGER PRIMARY KEY);\n-- +goose Down\nDROP TABLE t%d;\n", i, i)}
	}
	return fsys
}

// migrateEnv is a database in a temporary directory with its backup
// directory and a clock that moves one minute per migration run.
type migrateEnv struct {
	db      *sql.DB
	backups string
	clock   time.Time
}

func newMigrateEnv(t *testing.T) *migrateEnv {
	t.Helper()
	dir := t.TempDir()
	db, err := Open(filepath.Join(dir, "orrby.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return &migrateEnv{
		db:      db,
		backups: filepath.Join(dir, "backups"),
		clock:   time.Date(2026, 11, 15, 10, 0, 0, 0, time.FixedZone("CET", 3600)),
	}
}

func (e *migrateEnv) migrate(n int) (int64, error) {
	e.clock = e.clock.Add(time.Minute)
	at := e.clock
	return migrate(context.Background(), e.db, fakeMigrations(n), e.backups,
		func() time.Time { return at }, nil)
}

func (e *migrateEnv) mustMigrate(t *testing.T, n int) {
	t.Helper()
	if v, err := e.migrate(n); err != nil || v != int64(n) {
		t.Fatalf("migrate(%d) = %d, %v; want %d, nil", n, v, err, n)
	}
}

// backupFiles lists the backup directory, sorted; nil when it is missing.
func backupFiles(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	sort.Strings(names)
	return names
}

func TestMigrateFreshDatabaseTakesNoCopy(t *testing.T) {
	e := newMigrateEnv(t)
	e.mustMigrate(t, 2)
	if got := backupFiles(t, e.backups); len(got) != 0 {
		t.Errorf("backups of a fresh database: %v, want none", got)
	}
}

func TestMigrateUpToDateTakesNoCopy(t *testing.T) {
	e := newMigrateEnv(t)
	e.mustMigrate(t, 2)
	e.mustMigrate(t, 2)
	if got := backupFiles(t, e.backups); len(got) != 0 {
		t.Errorf("backups with nothing to apply: %v, want none", got)
	}
}

func TestMigrateCopiesBeforeApplying(t *testing.T) {
	e := newMigrateEnv(t)
	e.mustMigrate(t, 1)
	mustExec(t, e.db, `INSERT INTO t1 (id) VALUES (42)`)
	e.mustMigrate(t, 2)

	got := backupFiles(t, e.backups)
	// The stamp is UTC: 10:02 CET is 09:02Z.
	if want := []string{"orrby-1-to-2-20261115T090200Z.db"}; strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("backups = %v, want %v", got, want)
	}
	path := filepath.Join(e.backups, got[0])
	for p, want := range map[string]os.FileMode{e.backups: 0o700, path: 0o600} {
		info, err := os.Stat(p)
		if err != nil {
			t.Fatal(err)
		}
		if info.Mode().Perm() != want {
			t.Errorf("%s: mode %v, want %v", p, info.Mode().Perm(), want)
		}
	}

	copyDB, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = copyDB.Close() }()
	if v := count(t, copyDB, `SELECT max(version_id) FROM goose_db_version`); v != 1 {
		t.Errorf("copy schema version = %d, want 1", v)
	}
	if n := count(t, copyDB, `SELECT count(*) FROM t1 WHERE id = 42`); n != 1 {
		t.Error("the copy lost the row written before migrating")
	}
	if n := count(t, copyDB, `SELECT count(*) FROM sqlite_master WHERE name = 't2'`); n != 0 {
		t.Error("the copy has t2: it was taken after migrating")
	}
}

func TestMigrateKeepsTheLastThreeCopies(t *testing.T) {
	e := newMigrateEnv(t)
	e.mustMigrate(t, 1)
	if err := os.MkdirAll(e.backups, 0o700); err != nil {
		t.Fatal(err)
	}
	// Files that only look like copies are not Orrby's to remove.
	foreign := []string{"notes.txt", "orrby-1-to-2-manual.db", "orrby-0-to-1-20200101T000000Z.db.bak"}
	for _, name := range foreign {
		if err := os.WriteFile(filepath.Join(e.backups, name), []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for n := 2; n <= 5; n++ {
		e.mustMigrate(t, n)
	}

	want := append([]string{
		"orrby-2-to-3-20261115T090300Z.db",
		"orrby-3-to-4-20261115T090400Z.db",
		"orrby-4-to-5-20261115T090500Z.db",
	}, foreign...)
	sort.Strings(want)
	if got := backupFiles(t, e.backups); strings.Join(got, ",") != strings.Join(want, ",") {
		t.Errorf("backups = %v\nwant %v", got, want)
	}
}

func TestMigrateDoesNothingWithoutACopy(t *testing.T) {
	e := newMigrateEnv(t)
	e.mustMigrate(t, 1)
	// A regular file where the backup directory should go: it cannot be created.
	blocker := filepath.Join(filepath.Dir(e.backups), "blocker")
	if err := os.WriteFile(blocker, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	e.backups = filepath.Join(blocker, "backups")

	_, err := e.migrate(2)
	if err == nil || !strings.Contains(err.Error(), e.backups) || !strings.Contains(err.Error(), "nothing was migrated") {
		t.Fatalf("migrate(2) error = %v, want one naming %s and saying nothing was migrated", err, e.backups)
	}
	if v := count(t, e.db, `SELECT max(version_id) FROM goose_db_version`); v != 1 {
		t.Errorf("schema version after a failed copy = %d, want 1", v)
	}
}

func TestBackupFailureLeavesNoPartialFile(t *testing.T) {
	e := newMigrateEnv(t)
	e.mustMigrate(t, 1)
	ctx, cancel := context.WithCancel(context.Background())
	cancel() // VACUUM INTO fails after the empty file is created
	if _, err := backupBeforeMigrating(ctx, e.db, e.backups, 1, 2, e.clock); err == nil {
		t.Fatal("backupBeforeMigrating with a cancelled context: want an error")
	}
	if got := backupFiles(t, e.backups); len(got) != 0 {
		t.Errorf("backups after a failed copy: %v, want none", got)
	}
}

func TestMigrateRefusesANewerSchema(t *testing.T) {
	e := newMigrateEnv(t)
	e.mustMigrate(t, 3)
	_, err := e.migrate(2)
	want := "database schema 3 comes from a newer version of Orrby (this one knows up to 2): " +
		"run that newer version, or restore a copy from " + e.backups +
		`: see "Upgrade and roll back" in the README`
	if err == nil || err.Error() != want {
		t.Fatalf("migrate(2) on schema 3: error = %v\nwant %s", err, want)
	}
	if got := backupFiles(t, e.backups); len(got) != 0 {
		t.Errorf("backups after refusing: %v, want none", got)
	}
	if n := count(t, e.db, `SELECT count(*) FROM sqlite_master WHERE name = 't3'`); n != 1 {
		t.Error("refusing a newer schema must leave it as it is")
	}
}

func TestMigrateEmbeddedWritesTheCopyInBackupDir(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	db, err := Open(filepath.Join(dir, "orrby.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	p, err := newProvider(db)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := p.UpTo(ctx, 1); err != nil {
		t.Fatal(err)
	}
	backups := filepath.Join(dir, "backups")
	if _, err := Migrate(ctx, db, backups, nil); err != nil {
		t.Fatal(err)
	}
	got := backupFiles(t, backups)
	if len(got) != 1 || !regexp.MustCompile(`^orrby-1-to-\d+-\d{8}T\d{6}Z\.db$`).MatchString(got[0]) {
		t.Errorf("backups = %v, want one orrby-1-to-<last>-<stamp>.db", got)
	}
}

// Migrations only add (docs/compatibility.md): a table, a column, an index, a trigger,
// rows. They never drop, rename or overwrite a table, a column, an index or
// rows, so an older Orrby still runs on the database a newer one migrated
// (its queries find what they expect), and a bad migration cannot lose data
// by itself.
//
// Only the Up section counts: Down undoes what Up added.
//
// To ask for an exception, add the migration's file name to
// destructiveAllowed with the reason, the issue where it was agreed and the
// SHA-256 of the file, in the same pull request as the migration. The
// exception covers that content only: any later change to the file, even a
// comment, needs the digest updated, knowingly.
var destructiveAllowed = map[string]destructiveException{
	// Rebuilds users and spaces with AUTOINCREMENT, so an account or space
	// id is never given out twice (issue #75). Agreed by the project owner
	// on 16/11/2026, once and before v0.1.0, while no installation holds
	// data yet; the copy taken before every migration covers it.
	"00013_autoincrement_ids.sql": {
		reason: "issue #75: ids never given out twice (decision of 16/11/2026)",
		sha256: "f89d87134165b90cd7e4ac263efe607540523871fe6ef8ab0e83cd8289df90b6",
	},
}

// destructiveException is an agreed exception: why, and the digest of the
// file as it was agreed.
type destructiveException struct {
	reason, sha256 string
}

// destructive matches statements that remove, rename or overwrite data.
// SQLite accepts ALTER TABLE t DROP c without COLUMN, so DROP after the table
// name counts; INSERT OR REPLACE and UPDATE OR REPLACE delete the rows they
// clash with.
var destructive = []*regexp.Regexp{
	regexp.MustCompile(`\bDROP\s+TABLE\b`),
	regexp.MustCompile(`\bDROP\s+COLUMN\b`),
	regexp.MustCompile(`\bDROP\s+INDEX\b`),
	regexp.MustCompile(`\bDROP\s+VIEW\b`),
	regexp.MustCompile(`\bDROP\s+TRIGGER\b`),
	// It lets a statement rewrite sqlite_master, so any schema object.
	regexp.MustCompile(`\bWRITABLE_SCHEMA\b`),
	regexp.MustCompile(`\bDELETE\s+FROM\b`),
	regexp.MustCompile(`\bREPLACE\s+INTO\b`),
	regexp.MustCompile(`\bOR\s+REPLACE\b`),
	regexp.MustCompile(`\bALTER\s+TABLE\s+(?:"[^"]*"|` + "`[^`]*`" + `|\[[^\]]*\]|\S+)\s+(?:RENAME|DROP)\b`),
}

// triggerBody matches the body of a CREATE TRIGGER: adding a trigger is
// allowed, and what its body does to rows happens later, row by row, not
// during the migration. It stops at the first END, so a CASE ... END in the
// body leaves the rest to be checked (a false alarm, never a miss).
var triggerBody = regexp.MustCompile(`(?s)\bCREATE\s+(?:TEMP\s+|TEMPORARY\s+)?TRIGGER\b.*?\bBEGIN\b.*?\bEND\b`)

// gooseAnnotation returns the annotation of a goose annotation line, in
// lower case ("up", "down", "statementbegin"...), or "" for another line. It
// reads them as goose does: a line starting with "--" that holds "+goose",
// whatever the case and the spaces.
func gooseAnnotation(line string) string {
	t := strings.TrimSpace(line)
	if !strings.HasPrefix(t, "--") || !strings.Contains(t, "+goose") {
		return ""
	}
	t = strings.Replace(strings.ReplaceAll(t, "--", ""), "+goose", "", 1)
	return strings.ToLower(strings.TrimSpace(t))
}

// sqlCode returns src without its comments and with the text of its string
// literals removed, so that neither can hide a statement ('--' in a string)
// or fake one ('DROP TABLE' in a string). Quoted identifiers are kept as
// they are, and a "--" inside one starts no comment.
func sqlCode(src string) string {
	closing := map[byte]string{'\'': "'", '"': `"`, '`': "`", '[': "]"}
	var b strings.Builder
	for i := 0; i < len(src); {
		rest := src[i:]
		// after returns the index just past end, searched from rest[from:],
		// or the end of src.
		after := func(end string, from int) int {
			if j := strings.Index(rest[from:], end); j >= 0 {
				return i + from + j + len(end)
			}
			return len(src)
		}
		switch {
		case strings.HasPrefix(rest, "--"):
			i = after("\n", 2)
			b.WriteString(" \n")
		case strings.HasPrefix(rest, "/*"):
			i = after("*/", 2)
			b.WriteByte(' ')
		case rest[0] == '\'':
			// 'it''s' reads as two literals: both are emptied all the same.
			i = after("'", 1)
			b.WriteString("''")
		case closing[rest[0]] != "":
			j := after(closing[rest[0]], 1)
			b.WriteString(src[i:j])
			i = j
		default:
			b.WriteByte(rest[0])
			i++
		}
	}
	return b.String()
}

// upSection returns the code of the Up part of a goose migration, without
// comments or string contents, in upper case; ok is false when the file has
// no Up annotation goose would read.
func upSection(src string) (up string, ok bool) {
	var lines []string
	in := false
	for _, line := range strings.Split(src, "\n") {
		switch gooseAnnotation(line) {
		case "up":
			in, ok = true, true
			continue
		case "down":
			in = false
			continue
		}
		if in {
			lines = append(lines, line)
		}
	}
	code := strings.ToUpper(sqlCode(strings.Join(lines, "\n")))
	return triggerBody.ReplaceAllString(code, "CREATE TRIGGER"), ok
}

// destructiveStatement returns the first statement of the Up section that
// removes, renames or overwrites data, a reason when there is no Up section
// to read, or "".
func destructiveStatement(src string) string {
	up, ok := upSection(src)
	if !ok {
		return "no -- +goose Up annotation"
	}
	for _, re := range destructive {
		if m := re.FindString(up); m != "" {
			return m
		}
	}
	return ""
}

func TestMigrationsOnlyAdd(t *testing.T) {
	bad, err := onlyAddViolations(embedded())
	if err != nil {
		t.Fatal(err)
	}
	for _, msg := range bad {
		t.Error(msg)
	}
}

// onlyAddViolations returns, for each migration of fsys outside
// destructiveAllowed (matched by its exact file name), the statement of its
// Up section that does more than add.
func onlyAddViolations(fsys fs.FS) ([]string, error) {
	var bad []string
	err := fs.WalkDir(fsys, ".", func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(path, ".sql") {
			return err
		}
		src, err := fs.ReadFile(fsys, path)
		if err != nil {
			return err
		}
		if ex, ok := destructiveAllowed[path]; ok {
			if sum := sha256.Sum256(src); hex.EncodeToString(sum[:]) == ex.sha256 {
				return nil
			}
			bad = append(bad, fmt.Sprintf("%s: the file changed since its exception was agreed (%s): "+
				"check every statement of its Up section, then update the sha256 in destructiveAllowed", path, ex.reason))
			return nil
		}
		if m := destructiveStatement(string(src)); m != "" {
			bad = append(bad, fmt.Sprintf("%s: %q in the Up section: migrations only add, see docs/compatibility.md "+
				"(destructiveAllowed says how an exception was agreed before 1.0)", path, m))
		}
		return nil
	})
	return bad, err
}

func TestDestructiveStatementDetection(t *testing.T) {
	const down = "\n-- +goose Down\nDROP TABLE x;\nALTER TABLE x DROP COLUMN y;\n"
	for _, tc := range []struct {
		up   string
		want bool
	}{
		{"CREATE TABLE x (id INTEGER);", false},
		{"ALTER TABLE users ADD COLUMN last_login_at INTEGER;", false},
		{"-- we never DROP TABLE here\nCREATE INDEX i ON x (y);", false},
		{"/* DROP TABLE users */ CREATE TABLE y (id INTEGER);", false},
		{"DROP INDEX i;", true},
		{"drop table users;", true},
		{"DROP TABLE IF EXISTS users;", true},
		{"ALTER TABLE users DROP COLUMN email;", true},
		{"ALTER TABLE users DROP email;", true},
		{"alter table users rename to people;", true},
		{"ALTER TABLE users RENAME COLUMN email TO mail;", true},
		{`ALTER TABLE "my users" RENAME TO people;`, true},
		{"ALTER TABLE\n  users\n  RENAME TO people;", true},
		{"DROP INDEX IF EXISTS i;", true},
		{"DELETE FROM sessions;", true},
		{"delete  from sessions WHERE 1;", true},
		{"REPLACE INTO settings (k, v) VALUES ('a', 'b');", true},
		{"INSERT OR REPLACE INTO settings (k, v) VALUES ('a', 'b');", true},
		{"UPDATE OR REPLACE users SET id = 1;", true},
		{"INSERT INTO notes (body) VALUES ('--'); DROP TABLE users;", true},
		{"INSERT INTO notes (body) VALUES ('/*'); DROP TABLE users; -- */", true},
		{"INSERT INTO notes (body) VALUES ('it''s -- fine'); DROP TABLE users;", true},
		{"-- don't worry\nDROP TABLE users;", true},
		{`CREATE TABLE "a--b" (id INTEGER); DROP TABLE users;`, true},
		{"CREATE TABLE [a--b] (id INTEGER); DROP TABLE users;", true},
		{"INSERT INTO notes (body) VALUES ('DROP TABLE users');", false},
		{"UPDATE nodes SET trash_batch = 'legacy-' || deleted_at;", false},
		{"CREATE TABLE x (id INTEGER REFERENCES users (id) ON DELETE CASCADE);", false},
		{"CREATE TRIGGER t AFTER DELETE ON users\nBEGIN\n    DELETE FROM acl WHERE id = OLD.id;\nEND;", false},
		{"CREATE TRIGGER t AFTER DELETE ON users BEGIN SELECT 1; END; DELETE FROM acl;", true},
		{"CREATE TRIGGER t AFTER INSERT ON x BEGIN SELECT CASE WHEN 1 THEN 1 END; DELETE FROM acl; END;", true},
	} {
		src := "-- +goose Up\n" + tc.up + down
		if got := destructiveStatement(src) != ""; got != tc.want {
			t.Errorf("destructiveStatement(%q) = %v, want %v", tc.up, got, tc.want)
		}
	}
}

func TestDestructiveStatementReadsHeadersAsGooseDoes(t *testing.T) {
	for _, tc := range []struct {
		src  string
		want bool
	}{
		{"-- +goose up\nDROP TABLE users;\n", true},
		{"-- +goose UP\nDROP TABLE users;\n", true},
		{"--+goose Up\nDROP TABLE users;\n", true},
		{"--   +goose    Up  \nDROP TABLE users;\n", true},
		{"-- +goose Up\nCREATE TABLE x (id INTEGER);\n-- +goose down\nDROP TABLE x;\n", false},
		{"-- +goose Up\n-- +goose StatementBegin\nCREATE TABLE x (id INTEGER);\n-- +goose StatementEnd\n", false},
		// No Up section to read: the check fails rather than see nothing.
		{"DROP TABLE users;\n", true},
		{"-- goose Up\nCREATE TABLE x (id INTEGER);\n", true},
	} {
		if got := destructiveStatement(tc.src); (got != "") != tc.want {
			t.Errorf("destructiveStatement(%q) = %q, want destructive %v", tc.src, got, tc.want)
		}
	}
}
