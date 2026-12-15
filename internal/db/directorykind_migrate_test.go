package db

import (
	"path/filepath"
	"strings"
	"testing"
)

// Migration 43 (1.11.0): the kind of directory of a synced account or
// group. It only adds: a database of 42 keeps every row, each reads 'ldap'
// (and a "To link" row is no guest, without origin). Its triggers keep
// 'entra' on directory rows only and never turn a directory row of one
// kind into the other. Down removes all it added.
func TestDirectoryKindMigration(t *testing.T) {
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
	if _, err := p.UpTo(ctx, 42); err != nil {
		t.Fatal(err)
	}
	// 1. Accounts, groups and "To link" rows of 1.10.0.
	mustExec(t, db,
		`INSERT INTO users (id, username, password_hash, is_admin, source) VALUES (1, 'admin', 'x', 1, 'local')`,
		`INSERT INTO users (id, username, source, external_id, directory_sid, disabled, disabled_by)
			VALUES (2, 'lou', 'ldap', '6f1c0b2e-0000-4000-8000-000000000002', 'S-1-5-21-1-2-3-1102', 1, 'directory')`,
		`INSERT INTO users (id, username, source, external_id) VALUES (3, 'sam', 'oidc', 'abc123')`,
		`INSERT INTO users (id, username, source, external_id) VALUES (4, 'kim', 'ldap', 'g-4')`,
		`INSERT INTO groups (id, name, source) VALUES (1, 'Sales', 'local')`,
		`INSERT INTO groups (id, name, source, external_id) VALUES (2, 'IT', 'ldap', 'gg-2')`,
		`INSERT INTO group_members (group_id, user_id) VALUES (2, 2), (2, 4)`,
		`INSERT INTO directory_conflicts (kind, source, external_id, wanted_name, local_id, found_at)
			VALUES ('user', 'ldap', 'g-9', 'admin', 1, 5), ('user', 'oidc', 'h-9', 'sam', 3, 6)`,
	)
	before, cols := tableDump(t, db, nil)

	// 2, 3. Up: every row as it was, plus the defaults.
	if _, err := p.UpTo(ctx, 43); err != nil {
		t.Fatal(err)
	}
	after, _ := tableDump(t, db, cols)
	for table, rows := range before {
		if after[table] != rows {
			t.Errorf("table %s changed through the migration:\n%s\nwant\n%s", table, after[table], rows)
		}
	}
	for _, q := range []string{
		`SELECT count(*) FROM users WHERE directory_kind <> 'ldap'`,
		`SELECT count(*) FROM groups WHERE directory_kind <> 'ldap'`,
		`SELECT count(*) FROM directory_conflicts WHERE directory_kind <> 'ldap' OR guest <> 0 OR origin <> ''`,
	} {
		if n := count(t, db, q); n != 0 {
			t.Errorf("%s: %d", q, n)
		}
	}

	// 4. The CHECKs and the triggers, with their messages.
	refused := func(stmt, want string) {
		t.Helper()
		_, err := db.ExecContext(ctx, stmt)
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v, want an error with %q", stmt, err, want)
		}
	}
	mustExec(t, db,
		`INSERT INTO users (id, username, source, external_id, directory_kind) VALUES (10, 'ent', 'ldap', 'e-10', 'entra')`,
		`INSERT INTO groups (id, name, source, external_id, directory_kind) VALUES (10, 'EntraGroup', 'ldap', 'ge-10', 'entra')`)
	const account, group = "an Entra ID account is a directory account", "an Entra ID group is a directory group"
	refused(`INSERT INTO users (username, password_hash, source, directory_kind) VALUES ('loc', 'x', 'local', 'entra')`, account)
	refused(`INSERT INTO users (username, source, external_id, directory_kind) VALUES ('oi', 'oidc', 'h-1', 'entra')`, account)
	refused(`UPDATE users SET source = 'oidc' WHERE id = 10`, account)
	refused(`INSERT INTO users (username, source, external_id, directory_kind) VALUES ('sa', 'ldap', 'x-1', 'saml')`, "CHECK")
	refused(`UPDATE users SET directory_kind = 'entra' WHERE id = 2`, "a directory account keeps its kind of directory")
	refused(`UPDATE users SET directory_kind = 'ldap' WHERE id = 10`, "a directory account keeps its kind of directory")
	refused(`UPDATE users SET directory_kind = 'entra' WHERE id = 1`, account)
	// The source and the kind changed in one statement: an Entra ID account
	// never becomes a local one of kind ldap, then an LDAP one.
	refused(`UPDATE users SET source = 'local', directory_kind = 'ldap', password_hash = 'x', external_id = NULL WHERE id = 10`,
		"a directory account keeps its kind of directory")
	refused(`INSERT INTO groups (name, source, directory_kind) VALUES ('Loc', 'local', 'entra')`, group)
	refused(`UPDATE groups SET source = 'local', external_id = NULL WHERE id = 10`, group)
	refused(`INSERT INTO groups (name, source, external_id, directory_kind) VALUES ('Sa', 'ldap', 'x-2', 'saml')`, "CHECK")
	refused(`UPDATE groups SET directory_kind = 'entra' WHERE id = 2`, "a directory group keeps its kind of directory")
	refused(`UPDATE groups SET directory_kind = 'ldap' WHERE id = 10`, "a directory group keeps its kind of directory")
	refused(`UPDATE groups SET directory_kind = 'entra' WHERE id = 1`, group)
	refused(`UPDATE groups SET source = 'local', directory_kind = 'ldap', external_id = NULL WHERE id = 10`,
		"a directory group keeps its kind of directory")
	refused(`INSERT INTO directory_conflicts (kind, source, external_id, wanted_name, found_at, guest) VALUES ('user', 'ldap', 'e-2', 'x', 1, 2)`, "CHECK")
	refused(`INSERT INTO directory_conflicts (kind, source, external_id, wanted_name, found_at, directory_kind) VALUES ('user', 'ldap', 'e-3', 'x', 1, 'saml')`, "CHECK")
	refused(`INSERT INTO directory_conflicts (kind, source, external_id, wanted_name, found_at, origin) VALUES ('user', 'ldap', 'e-4', 'x', 1, '`+strings.Repeat("a", 321)+`')`, "CHECK")

	// 5. "Link" of a local account to an Entra ID row, in one statement.
	mustExec(t, db, `INSERT INTO users (id, username, password_hash, source) VALUES (11, 'loc', 'x', 'local')`,
		`UPDATE users SET source = 'ldap', directory_kind = 'entra', external_id = 'e-11', password_hash = NULL WHERE id = 11`,
		`INSERT INTO groups (id, name, source) VALUES (11, 'LocGroup', 'local')`,
		`UPDATE groups SET source = 'ldap', directory_kind = 'entra', external_id = 'ge-11' WHERE id = 11`)
	if n := count(t, db, `SELECT count(*) FROM users WHERE id = 11 AND source = 'ldap' AND directory_kind = 'entra'`); n != 1 {
		t.Errorf("linked account: %d", n)
	}
	mustExec(t, db, `DELETE FROM users WHERE id IN (10, 11)`, `DELETE FROM groups WHERE id IN (10, 11)`)

	// 6. Down to 42, then Up: the rows of step 1 are intact.
	if _, err := p.DownTo(ctx, 42); err != nil {
		t.Fatal(err)
	}
	down, _ := tableDump(t, db, cols)
	for table, rows := range before {
		if down[table] != rows {
			t.Errorf("table %s changed through Down:\n%s\nwant\n%s", table, down[table], rows)
		}
	}
	if n := count(t, db, `SELECT count(*) FROM pragma_table_info('users') WHERE name = 'directory_kind'`); n != 0 {
		t.Error("Down kept users.directory_kind")
	}
	if n := count(t, db, `SELECT count(*) FROM sqlite_master WHERE type = 'trigger' AND name LIKE '%entra%' OR name LIKE '%directory_kind%'`); n != 0 {
		t.Errorf("Down kept %d triggers", n)
	}
	if _, err := p.UpTo(ctx, 43); err != nil {
		t.Fatal(err)
	}
	again, _ := tableDump(t, db, cols)
	for table, rows := range before {
		if again[table] != rows {
			t.Errorf("table %s changed through Down then Up", table)
		}
	}
}
