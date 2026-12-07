package db

import (
	"path/filepath"
	"slices"
	"testing"
)

// Migration 40 (#78): who may use each component. It only adds: a database
// of 39 keeps every row, and has no rule afterwards (everyone). Its three
// triggers drop the entries of a deleted account or group, and of a group
// id taken again; deleting a rule takes its entries along. Down removes
// all it added.
func TestAddonAccessMigration(t *testing.T) {
	ctx := t.Context()
	db, err := Open(filepath.Join(t.TempDir(), "orrby.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	p, err := newProvider(db)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := p.UpTo(ctx, 39); err != nil {
		t.Fatal(err)
	}
	mustExec(t, db,
		`INSERT INTO users (id, username, password_hash, is_admin) VALUES (1, 'admin', 'x', 1), (2, 'alex', 'x', 0), (3, 'sam', 'x', 0)`,
		`INSERT INTO groups (id, name) VALUES (10, 'Compta'), (11, 'Ventes')`,
		`INSERT INTO group_members (group_id, user_id) VALUES (10, 2), (11, 3)`,
		`INSERT INTO addons (id) VALUES ('notes')`,
	)
	before, cols := tableDump(t, db, nil)
	if _, err := p.UpTo(ctx, 40); err != nil {
		t.Fatal(err)
	}
	after, _ := tableDump(t, db, cols)
	for table, rows := range before {
		if after[table] != rows {
			t.Errorf("table %s changed through the migration:\nbefore\n%s\nafter\n%s", table, rows, after[table])
		}
	}
	if n := count(t, db, `SELECT count(*) FROM addon_access`) + count(t, db, `SELECT count(*) FROM addon_access_entries`); n != 0 {
		t.Errorf("rules after the migration: %d, want none (everyone)", n)
	}

	entries := func() []string {
		t.Helper()
		return queryStrings(t, db, `SELECT addon_id || ' ' || principal_type || ' ' || principal_id FROM addon_access_entries
			ORDER BY addon_id, principal_type, principal_id`)
	}
	mustExec(t, db,
		`INSERT INTO addon_access (addon_id, updated_at) VALUES ('notes', 1), ('calendar', 1), ('reminders', 1)`,
		`INSERT INTO addon_access_entries (addon_id, principal_type, principal_id) VALUES
			('notes', 'user', 2), ('notes', 'user', 3), ('notes', 'group', 10), ('notes', 'group', 11),
			('calendar', 'user', 3), ('calendar', 'group', 11), ('reminders', 'group', 10)`,
	)

	// A deleted account takes its entries, not those of a group of the
	// same id, nor the rule: a rule left empty lets nobody in.
	mustExec(t, db, `DELETE FROM users WHERE id = 3`)
	want := []string{"calendar group 11", "notes group 10", "notes group 11", "notes user 2", "reminders group 10"}
	if got := entries(); !slices.Equal(got, want) {
		t.Errorf("after the account is deleted: %v, want %v", got, want)
	}
	// A deleted group takes its entries; the rule of calendar stays, empty.
	mustExec(t, db, `DELETE FROM groups WHERE id = 11`)
	want = []string{"notes group 10", "notes user 2", "reminders group 10"}
	if got := entries(); !slices.Equal(got, want) {
		t.Errorf("after the group is deleted: %v, want %v", got, want)
	}
	if got := queryStrings(t, db, `SELECT addon_id FROM addon_access ORDER BY addon_id`); !slices.Equal(got, []string{"calendar", "notes", "reminders"}) {
		t.Errorf("rules after the deletes: %v, want all three (an emptied rule is nobody, never everyone)", got)
	}
	// An entry left for a group id that is taken again (written before the
	// trigger, or by hand) is forgotten when a new group gets that id.
	mustExec(t, db,
		`INSERT INTO addon_access_entries (addon_id, principal_type, principal_id) VALUES ('notes', 'group', 12), ('notes', 'user', 12)`,
		`INSERT INTO groups (id, name) VALUES (12, 'Nouveau')`,
	)
	want = []string{"notes group 10", "notes user 2", "notes user 12", "reminders group 10"}
	if got := entries(); !slices.Equal(got, want) {
		t.Errorf("after a new group took id 12: %v, want %v", got, want)
	}
	// Deleting a rule takes its entries along (ON DELETE CASCADE).
	mustExec(t, db, `DELETE FROM addon_access WHERE addon_id = 'notes'`)
	if got := entries(); !slices.Equal(got, []string{"reminders group 10"}) {
		t.Errorf("after the rule of notes is deleted: %v", got)
	}

	// The checks.
	for _, q := range []string{
		`INSERT INTO addon_access (addon_id, updated_at) VALUES ('n', 1)`,
		`INSERT INTO addon_access (addon_id, updated_at) VALUES ('Notes', 1)`,
		`INSERT INTO addon_access (addon_id, updated_at) VALUES ('1notes', 1)`,
		`INSERT INTO addon_access (addon_id, updated_at) VALUES ('no_tes', 1)`,
		`INSERT INTO addon_access (addon_id, updated_at) VALUES ('abcdefghijklmnopqrstuvwxy', 1)`,
		`INSERT INTO addon_access (addon_id, updated_at) VALUES ('notes', NULL)`,
		`INSERT INTO addon_access_entries (addon_id, principal_type, principal_id) VALUES ('nowhere', 'user', 2)`,
		`INSERT INTO addon_access_entries (addon_id, principal_type, principal_id) VALUES ('reminders', 'role', 2)`,
		`INSERT INTO addon_access_entries (addon_id, principal_type, principal_id) VALUES ('reminders', 'user', 0)`,
		`INSERT INTO addon_access_entries (addon_id, principal_type, principal_id) VALUES ('reminders', 'group', 10)`,
	} {
		if _, err := db.ExecContext(ctx, q); err == nil {
			t.Errorf("accepted: %s", q)
		}
	}
	mustExec(t, db, `INSERT INTO addon_access (addon_id, updated_at) VALUES ('videopreviews', 1), ('a1', 1)`)

	if _, err := p.DownTo(ctx, 39); err != nil {
		t.Fatalf("down to 39: %v", err)
	}
	if n := count(t, db, `SELECT count(*) FROM sqlite_master WHERE name LIKE '%addon_access%'`); n != 0 {
		t.Errorf("after down: %d objects of migration 40 left", n)
	}
	mustExec(t, db, `DELETE FROM users WHERE id = 2`, `DELETE FROM groups WHERE id = 10`)
	if _, err := p.Up(ctx); err != nil {
		t.Fatalf("up again: %v", err)
	}
	if n := count(t, db, `SELECT count(*) FROM addon_access`); n != 0 {
		t.Errorf("rules after down and up: %d", n)
	}
}
