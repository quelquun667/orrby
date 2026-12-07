package db

import (
	"context"
	"path/filepath"
	"testing"
	"time"
)

// The upgrade from schema 33 to 34 (#303): migration 00034 only adds
// columns to users and groups, two tables, two indexes and a trigger. Every
// row reads the same after it, every object that existed is the same apart
// from the two tables that took columns, an account disabled before reads
// disabled_by NULL (the sync then treats it as disabled by an admin), and
// nobody has to change a password.
func TestDirectoryUpgradeFrom33(t *testing.T) {
	ctx := context.Background()
	d, err := Open(filepath.Join(t.TempDir(), "orrby.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = d.Close() }()
	upTo33 := migrationsWhere(func(n string) bool { return n < "00034" }, nil)
	if v, err := migrate(ctx, d, upTo33, t.TempDir(), time.Now, nil); err != nil || v != 33 {
		t.Fatalf("schema %d, %v; want 33", v, err)
	}
	mustExec(t, d,
		`INSERT INTO users (id, username, password_hash, is_admin, disabled) VALUES (1, 'alex', 'h1', 1, 0), (2, 'sami', 'h2', 0, 1)`,
		`INSERT INTO groups (id, name) VALUES (1, 'Famille')`,
	)
	before, cols := tableDump(t, d, nil)
	objects := schemaObjects(t, d)

	if v, err := migrate(ctx, d, embedded(), t.TempDir(), time.Now, nil); err != nil || v != 40 {
		t.Fatalf("migration from 33: schema %d, %v", v, err)
	}
	after, _ := tableDump(t, d, cols)
	for table, rows := range before {
		if after[table] != rows {
			t.Errorf("table %s changed through the upgrade:\nbefore\n%s\nafter\n%s", table, rows, after[table])
		}
	}
	objectsAfter := schemaObjects(t, d)
	for name, sqlText := range objects {
		if name == "table users" || name == "table groups" || name == "table mounts" || name == "table sessions" || name == "table tasks" { // mounts: 00036 adds trash_mark; sessions: 00037 confirmed_at; tasks: 00038 adds result
			continue
		}
		if objectsAfter[name] != sqlText {
			t.Errorf("%s changed through the upgrade:\nbefore %s\nafter  %s", name, sqlText, objectsAfter[name])
		}
	}
	if n := count(t, d, `SELECT count(*) FROM users WHERE disabled_by IS NULL AND must_change_password = 0
		AND directory_sid IS NULL AND directory_missing_since IS NULL`); n != 2 {
		t.Errorf("old accounts with the new columns empty: %d of 2", n)
	}
	if _, err := d.ExecContext(ctx, `UPDATE users SET disabled_by = 'sync' WHERE id = 2`); err == nil {
		t.Error("disabled_by took 'sync'")
	}
	mustExec(t, d, `UPDATE groups SET directory_sid = 'S-1-5-21-1' WHERE id = 1`)
	if _, err := d.ExecContext(ctx, `INSERT INTO groups (name, directory_sid) VALUES ('Amis', 'S-1-5-21-1')`); err == nil {
		t.Error("two groups took the same SID")
	}
}
