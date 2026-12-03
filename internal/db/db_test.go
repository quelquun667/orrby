package db

import (
	"context"
	"database/sql"
	"path/filepath"
	"strings"
	"testing"
)

// openTest opens a migrated database in a temporary directory.
func openTest(t *testing.T) *sql.DB {
	t.Helper()
	db, err := Open(filepath.Join(t.TempDir(), "orrby.db"))
	if err != nil {
		t.Fatalf("Open() error = %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if _, err := Migrate(context.Background(), db, t.TempDir(), nil); err != nil {
		t.Fatalf("Migrate() error = %v", err)
	}
	return db
}

// mustExec runs statements that set up a test and fails the test on error.
func mustExec(t *testing.T, db *sql.DB, stmts ...string) {
	t.Helper()
	for _, s := range stmts {
		if _, err := db.ExecContext(context.Background(), s); err != nil {
			t.Fatalf("exec %q: %v", s, err)
		}
	}
}

func count(t *testing.T, db *sql.DB, query string) int {
	t.Helper()
	var n int
	if err := db.QueryRowContext(context.Background(), query).Scan(&n); err != nil {
		t.Fatalf("query %q: %v", query, err)
	}
	return n
}

func TestOpenSetsPragmas(t *testing.T) {
	db := openTest(t)
	ctx := context.Background()

	// Pin one connection so every pragma is read from the same one.
	conn, err := db.Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close() }()

	for _, tc := range []struct{ pragma, want string }{
		{"journal_mode", "wal"},
		{"foreign_keys", "1"},
		{"busy_timeout", "5000"},
		{"synchronous", "1"}, // NORMAL
	} {
		var got string
		if err := conn.QueryRowContext(ctx, "PRAGMA "+tc.pragma).Scan(&got); err != nil {
			t.Fatalf("PRAGMA %s: %v", tc.pragma, err)
		}
		if got != tc.want {
			t.Errorf("PRAGMA %s = %q, want %q", tc.pragma, got, tc.want)
		}
	}
}

func TestOpenRejectsBadPath(t *testing.T) {
	for _, p := range []string{"", "a?mode=ro", filepath.Join(t.TempDir(), "missing", "orrby.db")} {
		if db, err := Open(p); err == nil {
			_ = db.Close()
			t.Errorf("Open(%q): want an error, got nil", p)
		}
	}
}

const userTables = `SELECT count(*) FROM sqlite_master
	WHERE type = 'table' AND name NOT LIKE 'sqlite_%' AND name <> 'goose_db_version'`

func TestMigrateUpDownUp(t *testing.T) {
	ctx := context.Background()
	db, err := Open(filepath.Join(t.TempDir(), "orrby.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()

	v, err := Migrate(ctx, db, t.TempDir(), nil)
	if err != nil {
		t.Fatalf("Migrate() error = %v", err)
	}
	if v != 37 {
		t.Errorf("schema version = %d, want 37", v)
	}
	if n := count(t, db, userTables); n != 47 {
		t.Errorf("after up: %d tables, want 47", n)
	}

	p, err := newProvider(db)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := p.DownTo(ctx, 0); err != nil {
		t.Fatalf("DownTo(0) error = %v", err)
	}
	if n := count(t, db, userTables); n != 0 {
		t.Errorf("after down: %d tables left, want 0", n)
	}
	if n := count(t, db, "SELECT count(*) FROM sqlite_master WHERE type IN ('index', 'trigger') AND sql IS NOT NULL"); n != 0 {
		t.Errorf("after down: %d indexes or triggers left, want 0", n)
	}

	if v, err := Migrate(ctx, db, t.TempDir(), nil); err != nil || v != 37 {
		t.Fatalf("Migrate() again = %d, %v; want 37, nil", v, err)
	}
	// Running it once more is a no-op.
	if v, err := Migrate(ctx, db, t.TempDir(), nil); err != nil || v != 37 {
		t.Fatalf("Migrate() on an up-to-date database = %d, %v; want 37, nil", v, err)
	}
}

func TestMigrateFailureNamesTheMigration(t *testing.T) {
	db, err := Open(filepath.Join(t.TempDir(), "orrby.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	// goose's version table at version 0 (a database without it is refused
	// before any migration runs), and a table that clashes with 00001.
	mustExec(t, db,
		`CREATE TABLE goose_db_version (id INTEGER PRIMARY KEY AUTOINCREMENT, version_id INTEGER NOT NULL, `+
			`is_applied INTEGER NOT NULL, tstamp TIMESTAMP DEFAULT (datetime('now')))`,
		`INSERT INTO goose_db_version (version_id, is_applied) VALUES (0, 1)`,
		`CREATE TABLE users (id INTEGER PRIMARY KEY)`)

	_, err = Migrate(context.Background(), db, t.TempDir(), nil)
	if err == nil || !strings.Contains(err.Error(), "00001_initial_schema.sql") {
		t.Fatalf("Migrate() error = %v, want one naming 00001_initial_schema.sql", err)
	}
	// The failed migration left nothing half-applied.
	if n := count(t, db, `SELECT count(*) FROM sqlite_master WHERE name = 'sessions'`); n != 0 {
		t.Errorf("sessions table exists after a failed migration")
	}
}

// fixtures: two users, a group, a personal space (1, owned by alice), a
// shared space (2) and a mounted space (3), a folder and a file in space 2.
func fixtures(t *testing.T, db *sql.DB) {
	t.Helper()
	mustExec(t, db,
		`INSERT INTO users (id, username, password_hash) VALUES (1, 'alice', 'h'), (2, 'bob', 'h')`,
		`INSERT INTO groups (id, name) VALUES (1, 'staff')`,
		`INSERT INTO group_members (group_id, user_id) VALUES (1, 1), (1, 2)`,
		`INSERT INTO spaces (id, name, type, owner_id) VALUES (1, 'Alice', 'managed', 1)`,
		`INSERT INTO spaces (id, name, type) VALUES (2, 'Shared', 'managed')`,
		`INSERT INTO spaces (id, name, type, root_path, read_only) VALUES (3, 'Films', 'mounted', '/mnt/films', 1)`,
		`INSERT INTO nodes (id, space_id, parent_id, name, is_dir) VALUES ('d1', 2, NULL, 'Docs', 1)`,
		`INSERT INTO nodes (id, space_id, parent_id, name, is_dir, size, object_key) VALUES ('f1', 2, 'd1', 'a.txt', 0, 3, 'objects/ab/f1')`,
	)
}

func TestConstraintsRejectBadRows(t *testing.T) {
	db := openTest(t)
	fixtures(t, db)

	for _, tc := range []struct{ name, stmt string }{
		{"empty username", `INSERT INTO users (username) VALUES ('')`},
		{"username differing only in case", `INSERT INTO users (username) VALUES ('ALICE')`},
		{"unknown user source", `INSERT INTO users (username, source, external_id) VALUES ('c', 'saml', 'x')`},
		{"local user with external id", `INSERT INTO users (username, external_id) VALUES ('c', 'x')`},
		{"directory user without external id", `INSERT INTO users (username, source) VALUES ('c', 'ldap')`},
		{"directory user with a password", `INSERT INTO users (username, source, external_id, password_hash) VALUES ('c', 'oidc', 'x', 'h')`},
		{"negative quota", `INSERT INTO users (username, quota_bytes) VALUES ('c', -1)`},
		{"is_admin not boolean", `INSERT INTO users (username, is_admin) VALUES ('c', 2)`},
		{"duplicate session token", `INSERT INTO sessions (user_id, token_hash, expires_at) VALUES (1, x'01', 9), (2, x'01', 9)`},
		{"session of unknown user", `INSERT INTO sessions (user_id, token_hash, expires_at) VALUES (99, x'02', 9)`},
		{"unknown space type", `INSERT INTO spaces (name, type) VALUES ('X', 'cloud')`},
		{"managed space with root path", `INSERT INTO spaces (name, type, root_path) VALUES ('X', 'managed', '/mnt/x')`},
		{"read-only managed space", `INSERT INTO spaces (name, type, read_only) VALUES ('X', 'managed', 1)`},
		{"mounted space without root path", `INSERT INTO spaces (name, type) VALUES ('X', 'mounted')`},
		{"mounted space with owner", `INSERT INTO spaces (name, type, root_path, owner_id) VALUES ('X', 'mounted', '/mnt/x', 2)`},
		{"second personal space", `INSERT INTO spaces (name, type, owner_id) VALUES ('X', 'managed', 1)`},
		{"unknown group source", `INSERT INTO groups (name, source, external_id) VALUES ('g', 'oidc', 'x')`},
		{"duplicate group name", `INSERT INTO groups (name) VALUES ('Staff')`},
		{"duplicate group member", `INSERT INTO group_members (group_id, user_id) VALUES (1, 1)`},
		{"unknown acl level", `INSERT INTO acl_entries (space_id, principal_type, principal_id, level) VALUES (2, 'user', 1, 'owner')`},
		{"unknown principal type", `INSERT INTO acl_entries (space_id, principal_type, principal_id, level) VALUES (2, 'role', 1, 'read')`},
		{"duplicate root acl entry", `INSERT INTO acl_entries (space_id, principal_type, principal_id, level) VALUES (2, 'user', 1, 'read'), (2, 'user', 1, 'write')`},
		{"duplicate node acl entry", `INSERT INTO acl_entries (space_id, node_id, principal_type, principal_id, level) VALUES (2, 'd1', 'group', 1, 'read'), (2, 'd1', 'group', 1, 'full')`},
		{"acl entry on a node of another space", `INSERT INTO acl_entries (space_id, node_id, principal_type, principal_id, level) VALUES (3, 'd1', 'user', 1, 'read')`},
		{"empty node name", `INSERT INTO nodes (id, space_id, name, is_dir) VALUES ('n', 2, '', 0)`},
		{"dot-dot node name", `INSERT INTO nodes (id, space_id, name, is_dir) VALUES ('n', 2, '..', 1)`},
		{"slash in node name", `INSERT INTO nodes (id, space_id, name, is_dir) VALUES ('n', 2, 'a/b', 0)`},
		{"folder with a blob", `INSERT INTO nodes (id, space_id, name, is_dir, object_key) VALUES ('n', 2, 'n', 1, 'k')`},
		{"negative size", `INSERT INTO nodes (id, space_id, name, is_dir, size) VALUES ('n', 2, 'n', 0, -1)`},
		{"bad sha256", `INSERT INTO nodes (id, space_id, name, is_dir, sha256) VALUES ('n', 2, 'n', 0, 'abc')`},
		{"parent in another space", `INSERT INTO nodes (id, space_id, parent_id, name, is_dir) VALUES ('n', 3, 'd1', 'n', 0)`},
		{"unknown parent", `INSERT INTO nodes (id, space_id, parent_id, name, is_dir) VALUES ('n', 2, 'nope', 'n', 0)`},
		{"node of unknown space", `INSERT INTO nodes (id, space_id, name, is_dir) VALUES ('n', 99, 'n', 0)`},
		{"unknown event type", `INSERT INTO node_events (node_id, space_id, type) VALUES ('f1', 2, 'copy')`},
		{"zero thumbnail size", `INSERT INTO thumbnails (node_id, size, object_key) VALUES ('f1', 0, 'k')`},
		{"unknown audience", `INSERT INTO settings (key, value) VALUES ('audience', 'everyone')`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := db.ExecContext(context.Background(), tc.stmt)
			if err == nil {
				t.Fatal("want a constraint error, got nil")
			}
			if !strings.Contains(err.Error(), "constraint failed") {
				t.Errorf("want a constraint error, got %v", err)
			}
		})
	}

	// Rows that look close to the rejected ones are accepted.
	mustExec(t, db,
		`INSERT INTO users (username, source, external_id) VALUES ('carol', 'ldap', 'uid=carol')`,
		`INSERT INTO users (username, source, external_id) VALUES ('dave', 'oidc', 'sub-1')`,
		`INSERT INTO groups (name, source, external_id) VALUES ('ldap-staff', 'ldap', 'cn=staff')`,
		`INSERT INTO settings (key, value) VALUES ('audience', 'team')`,
		`INSERT INTO acl_entries (space_id, principal_type, principal_id, level) VALUES (2, 'user', 1, 'read')`,
		`INSERT INTO acl_entries (space_id, node_id, principal_type, principal_id, level) VALUES (2, 'd1', 'user', 1, 'write')`,
	)
}

func TestSiblingNamesUniqueAmongLiveNodes(t *testing.T) {
	ctx := context.Background()
	db := openTest(t)
	fixtures(t, db)

	insert := func(id, parent string) error {
		var p any
		if parent != "" {
			p = parent
		}
		_, err := db.ExecContext(ctx,
			`INSERT INTO nodes (id, space_id, parent_id, name, is_dir) VALUES (?, 2, ?, 'same', 0)`, id, p)
		return err
	}

	for _, parent := range []string{"d1", ""} { // in a folder, then at the space root
		first, second, third := "a"+parent, "b"+parent, "c"+parent
		if err := insert(first, parent); err != nil {
			t.Fatalf("parent %q: first node: %v", parent, err)
		}
		if err := insert(second, parent); err == nil {
			t.Errorf("parent %q: a live sibling with the same name was accepted", parent)
		}
		mustExec(t, db, `UPDATE nodes SET deleted_at = 1 WHERE id = '`+first+`'`)
		if err := insert(second, parent); err != nil {
			t.Errorf("parent %q: a deleted sibling blocked the name: %v", parent, err)
		}
		// Several deleted nodes may share a name.
		mustExec(t, db, `UPDATE nodes SET deleted_at = 2 WHERE id = '`+second+`'`)
		if err := insert(third, parent); err != nil {
			t.Errorf("parent %q: third node: %v", parent, err)
		}
	}

	// The same name in another space is fine.
	mustExec(t, db, `INSERT INTO nodes (id, space_id, name, is_dir) VALUES ('x', 3, 'same', 0)`)
}

func TestForeignKeyActions(t *testing.T) {
	db := openTest(t)
	fixtures(t, db)
	mustExec(t, db,
		`INSERT INTO sessions (user_id, token_hash, expires_at) VALUES (2, x'02', 9)`,
		`INSERT INTO acl_entries (space_id, principal_type, principal_id, level) VALUES (2, 'user', 2, 'read'), (2, 'group', 1, 'write')`,
		`INSERT INTO acl_entries (space_id, node_id, principal_type, principal_id, level) VALUES (2, 'd1', 'user', 2, 'full')`,
		`INSERT INTO node_events (node_id, space_id, type, user_id) VALUES ('f1', 2, 'create', 2)`,
		`INSERT INTO thumbnails (node_id, size, object_key) VALUES ('f1', 256, 'thumbs/f1')`,
	)

	// A user who owns a space cannot be deleted before the space.
	if _, err := db.ExecContext(context.Background(), `DELETE FROM users WHERE id = 1`); err == nil {
		t.Error("deleting the owner of a personal space was accepted")
	}

	// Deleting bob drops his sessions, memberships and access entries, and
	// keeps his events without the author.
	mustExec(t, db, `DELETE FROM users WHERE id = 2`)
	for query, want := range map[string]int{
		`SELECT count(*) FROM sessions WHERE user_id = 2`:                                     0,
		`SELECT count(*) FROM group_members WHERE user_id = 2`:                                0,
		`SELECT count(*) FROM acl_entries WHERE principal_type = 'user' AND principal_id = 2`: 0,
		`SELECT count(*) FROM acl_entries WHERE principal_type = 'group'`:                     1,
		`SELECT count(*) FROM node_events WHERE user_id IS NULL`:                              1,
	} {
		if got := count(t, db, query); got != want {
			t.Errorf("after deleting a user: %s = %d, want %d", query, got, want)
		}
	}

	// Deleting a group drops its memberships and access entries.
	mustExec(t, db, `DELETE FROM groups WHERE id = 1`)
	if got := count(t, db, `SELECT count(*) FROM group_members`); got != 0 {
		t.Errorf("after deleting a group: %d memberships left, want 0", got)
	}
	if got := count(t, db, `SELECT count(*) FROM acl_entries`); got != 0 {
		t.Errorf("after deleting a group: %d access entries left, want 0", got)
	}

	// Purging a folder removes its children with their thumbnails and events.
	mustExec(t, db,
		`INSERT INTO acl_entries (space_id, node_id, principal_type, principal_id, level) VALUES (2, 'f1', 'user', 1, 'read')`,
		`DELETE FROM nodes WHERE id = 'd1'`,
	)
	for _, table := range []string{"nodes", "thumbnails", "node_events", "acl_entries"} {
		if got := count(t, db, `SELECT count(*) FROM `+table); got != 0 {
			t.Errorf("after purging a folder: %d rows left in %s, want 0", got, table)
		}
	}

	// Deleting a space removes its nodes and access entries; then its owner can go.
	mustExec(t, db,
		`INSERT INTO nodes (id, space_id, name, is_dir) VALUES ('p1', 1, 'notes.md', 0)`,
		`INSERT INTO acl_entries (space_id, principal_type, principal_id, level) VALUES (1, 'user', 1, 'full')`,
		`DELETE FROM spaces WHERE id = 1`,
		`DELETE FROM users WHERE id = 1`,
	)
	if got := count(t, db, `SELECT count(*) FROM nodes`) + count(t, db, `SELECT count(*) FROM acl_entries`); got != 0 {
		t.Errorf("after deleting a space: %d nodes and entries left, want 0", got)
	}
}

// Migration 3 gives what was already trashed one batch per second, as
// deleted_at grouped it, and leaves live nodes without one.
func TestMigrateTrashBatch(t *testing.T) {
	ctx := context.Background()
	db, err := Open(filepath.Join(t.TempDir(), "orrby.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	p, err := newProvider(db)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := p.UpTo(ctx, 2); err != nil {
		t.Fatal(err)
	}
	mustExec(t, db,
		`INSERT INTO spaces (id, name, type) VALUES (1, 'S', 'managed')`,
		`INSERT INTO nodes (id, space_id, name, is_dir, deleted_at) VALUES ('a', 1, 'a', 1, 7), ('b', 1, 'b', 1, 7)`,
		`INSERT INTO nodes (id, space_id, name, is_dir, deleted_at) VALUES ('c', 1, 'c', 1, 8), ('live', 1, 'live', 1, NULL)`,
	)
	if _, err := Migrate(ctx, db, t.TempDir(), nil); err != nil {
		t.Fatal(err)
	}
	if n := count(t, db, `SELECT count(DISTINCT trash_batch) FROM nodes WHERE id IN ('a', 'b')`); n != 1 {
		t.Errorf("a and b, trashed in the same second: %d batches, want 1", n)
	}
	if n := count(t, db, `SELECT count(*) FROM nodes WHERE id = 'c' AND trash_batch <> (SELECT trash_batch FROM nodes WHERE id = 'a')`); n != 1 {
		t.Error("c, trashed another second, should have its own batch")
	}
	if n := count(t, db, `SELECT count(*) FROM nodes WHERE id = 'live' AND trash_batch IS NULL`); n != 1 {
		t.Error("a live node should have no batch")
	}
}
