package db

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// The upgrade from schema 34 to 35 (v0.7): migration 00035 only adds the
// nullable name column to user_identities. Every row reads the same, an
// identity linked before has no name, and a name is 1 to 128 characters.
func TestIdentityNameUpgradeFrom34(t *testing.T) {
	ctx := context.Background()
	d, err := Open(filepath.Join(t.TempDir(), "orrby.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = d.Close() }()
	upTo34 := migrationsWhere(func(n string) bool { return n < "00035" }, nil)
	if v, err := migrate(ctx, d, upTo34, t.TempDir(), time.Now, nil); err != nil || v != 34 {
		t.Fatalf("schema %d, %v; want 34", v, err)
	}
	mustExec(t, d,
		`INSERT INTO users (id, username, password_hash, is_admin) VALUES (1, 'alex', 'h1', 1)`,
		`INSERT INTO user_identities (user_id, issuer, subject, created_at) VALUES (1, 'https://idp.example', 'sub-1', 1)`,
	)
	before, cols := tableDump(t, d, nil)
	objects := schemaObjects(t, d)

	if v, err := migrate(ctx, d, embedded(), t.TempDir(), time.Now, nil); err != nil || v != 44 {
		t.Fatalf("migration from 34: schema %d, %v", v, err)
	}
	after, _ := tableDump(t, d, cols)
	for table, rows := range before {
		if after[table] != rows {
			t.Errorf("table %s changed through the upgrade:\nbefore\n%s\nafter\n%s", table, rows, after[table])
		}
	}
	for name, sqlText := range schemaObjects(t, d) {
		if name != "table user_identities" && name != "table mounts" && name != "table sessions" && name != "table tasks" &&
			name != "trigger nodes_preview_insert_3d" && name != "trigger nodes_preview_change_3d" &&
			!strings.Contains(name, "addon_access") && !strings.Contains(name, "addon_shares") && !strings.Contains(name, "storage_move") &&
			name != "table users" && name != "table groups" && name != "table directory_conflicts" &&
			!strings.Contains(name, "directory_kind_fixed") && !strings.Contains(name, "entra_is_directory") && !strings.Contains(name, "files_crypt") &&
			objects[name] != sqlText { // mounts: 00036 adds trash_mark; sessions: 00037 confirmed_at; tasks: 00038 adds result; 00039 adds the 3D triggers; 00040 adds the addon_access tables, index and triggers; 00041 the addon_shares table, indexes and triggers; 00042 the storage_move tables and triggers; 00043 the directory_kind columns and their triggers; 00044 the files_crypt tables and triggers
			t.Errorf("%s changed through the upgrade:\nbefore %s\nafter  %s", name, objects[name], sqlText)
		}
	}
	if n := count(t, d, `SELECT count(*) FROM user_identities WHERE name IS NULL`); n != 1 {
		t.Errorf("identities linked before, without a name: %d of 1", n)
	}
	mustExec(t, d, `UPDATE user_identities SET name = 'alex'`)
	if _, err := d.ExecContext(ctx, `UPDATE user_identities SET name = ''`); err == nil {
		t.Error("an empty name was taken")
	}
	long := make([]byte, 129)
	for i := range long {
		long[i] = 'a'
	}
	if _, err := d.ExecContext(ctx, `UPDATE user_identities SET name = ?`, string(long)); err == nil {
		t.Error("a name of 129 characters was taken")
	}
}
