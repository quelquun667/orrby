package db

import (
	"context"
	"io/fs"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"
)

// Tests of the two guards at the end of 00013_autoincrement_ids.sql: the
// rebuild adds no foreign key problem and leaves users and spaces sound,
// whatever was already wrong elsewhere.

// A defect already in a table the rebuild does not touch is not the
// rebuild's to fix: it must not block it (it would block every start).
func TestIDRebuildIgnoresADefectElsewhere(t *testing.T) {
	e := newRebuildEnv(t)
	populate(t, e.db)
	ctx := context.Background()
	c, err := e.db.Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		`PRAGMA ignore_check_constraints = ON`,
		`INSERT INTO nodes (id, space_id, name, is_dir, size) SELECT 'bad-node', min(id), 'bad', 7, 0 FROM spaces`,
		`PRAGMA ignore_check_constraints = OFF`,
	} {
		if _, err := c.ExecContext(ctx, q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	var report string
	if err := c.QueryRowContext(ctx,
		`SELECT group_concat(integrity_check, '; ') FROM pragma_integrity_check`).Scan(&report); err != nil {
		t.Fatal(err)
	}
	if report == "ok" {
		t.Fatal("the defect in nodes is not seen by integrity_check: the test proves nothing")
	}
	_ = c.Close()

	e.mustRebuild(t)
	if n := queryStrings(t, e.db, `SELECT is_dir FROM nodes WHERE id = 'bad-node'`); len(n) != 1 || n[0] != "7" {
		t.Errorf("the defect in nodes = %q, want it left as it was", n)
	}
}

// replaceInRebuildUp replaces the first match of old in the Up section of
// 00013 (the Up section comes first in the file).
func replaceInRebuildUp(old, repl string) func(name, src string) string {
	return func(name, src string) string {
		if name != idRebuild {
			return src
		}
		if !strings.Contains(src, old) {
			panic("no " + old + " in " + name)
		}
		return strings.Replace(src, old, repl, 1)
	}
}

// A rebuild that loses an account a session refers to adds a foreign key
// problem: the guard stops it and the old schema stays.
func TestIDRebuildForeignKeyGuard(t *testing.T) {
	e := newRebuildEnv(t)
	populate(t, e.db)
	rows, schema := snapshot(t, e.db), schemaOf(t, e.db, false)

	_, err := e.migrateTo(t, 13, replaceInRebuildUp("FROM users ORDER BY id;",
		"FROM users WHERE id <> (SELECT min(user_id) FROM sessions) ORDER BY id;"))
	if err == nil || !strings.Contains(err.Error(), "foreign_key_check_adds_nothing") {
		t.Fatalf("migrate = %v, want the foreign key guard to stop it", err)
	}
	assertOldSchema(t, e.db, schema, rows)
}

// A rebuild that leaves a defect in users or spaces (a row breaking its
// CHECK) is stopped by the integrity guard and the old schema stays.
func TestIDRebuildIntegrityGuard(t *testing.T) {
	for table, bad := range map[string]string{
		"users":  "UPDATE users_new SET is_admin = 7 WHERE id = (SELECT min(id) FROM users_new);",
		"spaces": "UPDATE spaces_new SET read_only = 7 WHERE id = (SELECT min(id) FROM spaces_new);",
	} {
		t.Run(table, func(t *testing.T) {
			e := newRebuildEnv(t)
			populate(t, e.db)
			rows, schema := snapshot(t, e.db), schemaOf(t, e.db, false)

			_, err := e.migrateTo(t, 13, editRebuildUp("DROP TABLE "+table+";",
				"PRAGMA ignore_check_constraints = ON;\n"+bad+"\nPRAGMA ignore_check_constraints = OFF;\n"))
			if err == nil || !strings.Contains(err.Error(), "integrity_check_is_ok") {
				t.Fatalf("migrate = %v, want the integrity guard to stop it", err)
			}
			assertOldSchema(t, e.db, schema, rows)
		})
	}
}

// The exception covers the file as it was agreed, not whatever it holds
// later: a 00013 that also drops another table, or empties one, is caught.
func TestDestructiveExceptionPinsTheFile(t *testing.T) {
	src, err := fs.ReadFile(embedded(), idRebuild)
	if err != nil {
		t.Fatal(err)
	}
	for _, extra := range []string{"DROP TABLE nodes;", "DELETE FROM settings;", "-- a comment only\n"} {
		edited := strings.Replace(string(src), "\nCOMMIT;\n", "\n"+extra+"\nCOMMIT;\n", 1)
		bad, err := onlyAddViolations(fstest.MapFS{idRebuild: {Data: []byte(edited)}})
		if err != nil {
			t.Fatal(err)
		}
		if len(bad) != 1 || !strings.HasPrefix(bad[0], idRebuild+":") {
			t.Errorf("violations with %q added = %q, want one for %s", extra, bad, idRebuild)
		}
	}
	if bad, err := onlyAddViolations(fstest.MapFS{idRebuild: {Data: src}}); err != nil || len(bad) != 0 {
		t.Errorf("violations of the agreed file = %q, %v; want none", bad, err)
	}
}

// An update that runs several migrations and fails on the rebuild keeps
// the ones before it, and the copy is named after the whole update, as
// docs/upgrade.md says ("Schema 13").
func TestIDRebuildFailureKeepsTheMigrationsBefore(t *testing.T) {
	dir := t.TempDir()
	e := &rebuildEnv{path: filepath.Join(dir, "orrby.db"), backups: filepath.Join(dir, "backups")}
	e.open(t)
	if v, err := e.migrateTo(t, 11, nil); err != nil || v != 11 {
		t.Fatalf("migrate to 11 = %d, %v", v, err)
	}
	if _, err := e.db.ExecContext(t.Context(), `INSERT INTO users (username, password_hash, is_admin) VALUES ('alex', 'x', 1)`); err != nil {
		t.Fatal(err)
	}
	_, err := e.migrateTo(t, 14, editRebuildUp("\nCOMMIT;\n", "\nSELECT * FROM no_such_table;"))
	if err == nil || !strings.Contains(err.Error(), idRebuild) {
		t.Fatalf("migrate = %v, want the failure of %s", err, idRebuild)
	}
	if v := gooseVersion(t, e.db); v != 12 {
		t.Errorf("schema version = %d, want 12: the migrations before the rebuild stay", v)
	}
	copies, err := filepath.Glob(filepath.Join(e.backups, "orrby-11-to-14-*.db"))
	if err != nil || len(copies) != 1 {
		t.Errorf("copies = %q, %v; want one orrby-11-to-14-<date>.db", copies, err)
	}
}
