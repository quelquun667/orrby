package db

import (
	"context"
	"database/sql"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"testing"
	"testing/fstest"
	"time"
)

// Tests of 00013_autoincrement_ids.sql: users and spaces rebuilt with
// AUTOINCREMENT (issue #75).

const idRebuild = "00013_autoincrement_ids.sql"

// embeddedUpTo returns the embedded migrations up to version n; edit, when
// not nil, rewrites the source of each.
func embeddedUpTo(t *testing.T, n int, edit func(name, src string) string) fs.FS {
	t.Helper()
	out := fstest.MapFS{}
	entries, err := fs.ReadDir(embedded(), ".")
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		v, err := strconv.Atoi(strings.SplitN(e.Name(), "_", 2)[0])
		if err != nil || v > n {
			continue
		}
		src, err := fs.ReadFile(embedded(), e.Name())
		if err != nil {
			t.Fatal(err)
		}
		if edit != nil {
			src = []byte(edit(e.Name(), string(src)))
		}
		out[e.Name()] = &fstest.MapFile{Data: src}
	}
	return out
}

// editRebuildUp inserts before (where "" is the start) the first match of at in
// the Up section of 00013.
func editRebuildUp(at, insert string) func(name, src string) string {
	return func(name, src string) string {
		if name != idRebuild {
			return src
		}
		if !strings.Contains(src, at) {
			panic("no " + at + " in " + name)
		}
		return strings.Replace(src, at, insert+at, 1)
	}
}

type rebuildEnv struct {
	path, backups string
	db            *sql.DB
}

// newRebuildEnv returns a database at schema 12, the one before the rebuild.
func newRebuildEnv(t *testing.T) *rebuildEnv {
	t.Helper()
	dir := t.TempDir()
	e := &rebuildEnv{path: filepath.Join(dir, "orrby.db"), backups: filepath.Join(dir, "backups")}
	e.open(t)
	if v, err := e.migrateTo(t, 12, nil); err != nil || v != 12 {
		t.Fatalf("migrate to 12 = %d, %v", v, err)
	}
	return e
}

func (e *rebuildEnv) open(t *testing.T) {
	t.Helper()
	db, err := Open(e.path)
	if err != nil {
		t.Fatal(err)
	}
	e.db = db
	t.Cleanup(func() { _ = db.Close() })
}

func (e *rebuildEnv) migrateTo(t *testing.T, n int, edit func(name, src string) string) (int64, error) {
	t.Helper()
	return migrate(context.Background(), e.db, embeddedUpTo(t, n, edit), e.backups, time.Now, nil)
}

func (e *rebuildEnv) mustRebuild(t *testing.T) {
	t.Helper()
	if v, err := e.migrateTo(t, 13, nil); err != nil || v != 13 {
		t.Fatalf("migrate to 13 = %d, %v", v, err)
	}
}

// populate fills every table of schema 12: accounts (local, directory),
// sessions, a group, personal, shared and mounted spaces, nodes (a folder,
// files, a trashed file, a file of the mounted space), access entries,
// events, a thumbnail, finished and pending uploads, settings, secrets.
func populate(t *testing.T, db *sql.DB) {
	t.Helper()
	mustExec(t, db,
		`INSERT INTO users (id, username, password_hash, is_admin, disabled, source, external_id, quota_bytes, created_at, last_login_at) VALUES
			(1, 'alex', '$argon2id$a', 1, 0, 'local', NULL, NULL, 1700000001, 1700000101),
			(2, 'sam', '$argon2id$b', 0, 1, 'local', NULL, 1073741824, 1700000002, NULL),
			(3, 'kim', NULL, 0, 0, 'oidc', 'sub-3', 0, 1700000003, 1700000103),
			(4, 'lee', '$argon2id$d', 0, 0, 'local', NULL, NULL, 1700000004, NULL)`,
		`INSERT INTO sessions (id, user_id, token_hash, expires_at, created_at, user_agent, ip, device_key) VALUES
			(1, 1, X'0102', 1800000000, 1700000010, 'Firefox', '192.0.2.1', 'dev:aa'),
			(2, 3, X'0304', 1800000001, 1700000011, '', '', '')`,
		`INSERT INTO groups (id, name, source, external_id, created_at) VALUES (1, 'Family', 'local', NULL, 1700000020)`,
		`INSERT INTO group_members (group_id, user_id) VALUES (1, 1), (1, 2)`,
		`INSERT INTO spaces (id, name, type, owner_id, root_path, read_only, created_at) VALUES
			(1, 'Alex', 'managed', 1, NULL, 0, 1700000030),
			(2, 'Sam', 'managed', 2, NULL, 0, 1700000031),
			(3, 'Team', 'managed', NULL, NULL, 0, 1700000032),
			(4, 'Photos', 'mounted', NULL, '/srv/photos', 1, 1700000033)`,
		`INSERT INTO mounts (space_id, state, root_dev, root_ino, files, dirs, bytes, skipped, root_mtime_ns)
			VALUES (4, 'ready', 2049, 12, 1, 0, 5, '{"special":1}', 1700000040000000000)`,
		`INSERT INTO nodes (id, space_id, parent_id, name, is_dir, size, mime, object_key, created_at, updated_at) VALUES
			('n1', 1, NULL, 'Docs', 1, 0, '', NULL, 1700000050, 1700000050),
			('n2', 1, 'n1', 'a.png', 0, 10, 'image/png', 'obj-a', 1700000051, 1700000051),
			('n3', 3, NULL, 'plan.pdf', 0, 7, 'application/pdf', 'obj-b', 1700000052, 1700000052)`,
		`INSERT INTO nodes (id, space_id, name, is_dir, size, mime, object_key, deleted_at, trash_batch) VALUES
			('n4', 3, 'old.txt', 0, 3, 'text/plain', 'obj-c', 1700000060, 'batch-1')`,
		`INSERT INTO nodes (id, space_id, name, is_dir, size, mime, rel_path, mtime, fs_dev, fs_ino, fs_mtime_ns, fs_ctime_ns, fs_btime_ns)
			VALUES ('n5', 4, 'b.txt', 0, 5, 'text/plain', 'b.txt', 1700000070, 2049, 13, -1, 1700000070000000001, NULL)`,
		`UPDATE nodes SET thumb_state = 'ready' WHERE id = 'n2'`,
		`INSERT INTO acl_entries (id, space_id, node_id, principal_type, principal_id, level) VALUES
			(1, 3, NULL, 'user', 2, 'write'), (2, 1, 'n1', 'group', 1, 'read'), (3, 3, 'n3', 'user', 4, 'full')`,
		`INSERT INTO node_events (id, node_id, space_id, type, old_parent_id, old_name, object_key, size, at, user_id) VALUES
			(1, 'n2', 1, 'create', NULL, NULL, 'obj-a', 10, 1700000080, 1),
			(2, 'n4', 3, 'delete', NULL, 'old.txt', 'obj-c', 3, 1700000081, 4),
			(3, 'n3', 3, 'rename', 'n9', 'draft.pdf', NULL, NULL, 1700000082, NULL)`,
		`INSERT INTO thumbnails (node_id, size, object_key, content_type) VALUES ('n2', 256, 'thumb-a', 'image/png')`,
		`INSERT INTO settings (key, value) VALUES ('setup_done', '1'), ('audience', 'team')`,
		`INSERT INTO secrets (name, value, updated_at) VALUES ('s3_secret', X'00FF10', 1700000090)`,
		`INSERT INTO known_logins (user_id, login_key, last_login_at) VALUES (1, 'net:abcd', 1700000100), (3, 'dev:ef', 1700000101)`,
		`INSERT INTO finished_uploads (upload_id, user_id, node_id, size, finished_at) VALUES ('up1', 1, 'n2', 10, 1700000110)`,
		`INSERT INTO upload_intents (object_key, upload_id, since) VALUES ('obj-x', 'up2', 1700000120)`,
		`INSERT INTO pending_blob_deletes (object_key, since) VALUES ('obj-y', 1700000130)`,
	)
}

// snapshot returns every row of every table but goose's, each value with its
// Go type, rows sorted.
func snapshot(t *testing.T, db *sql.DB) map[string][]string {
	t.Helper()
	ctx := context.Background()
	names := queryStrings(t, db, `SELECT name FROM sqlite_master WHERE type = 'table'
		AND name NOT LIKE 'sqlite\_%' ESCAPE '\' AND name <> 'goose_db_version'`)
	out := map[string][]string{}
	for _, name := range names {
		rows, err := db.QueryContext(ctx, `SELECT * FROM "`+name+`"`) //nolint:gosec // G202: names come from sqlite_master
		if err != nil {
			t.Fatal(err)
		}
		cols, err := rows.Columns()
		if err != nil {
			t.Fatal(err)
		}
		lines := []string{}
		for rows.Next() {
			vals := make([]any, len(cols))
			ptrs := make([]any, len(cols))
			for i := range vals {
				ptrs[i] = &vals[i]
			}
			if err := rows.Scan(ptrs...); err != nil {
				t.Fatal(err)
			}
			var b strings.Builder
			for i, v := range vals {
				fmt.Fprintf(&b, "%s=%T:%v ", cols[i], v, v)
			}
			lines = append(lines, b.String())
		}
		if err := rows.Close(); err != nil {
			t.Fatal(err)
		}
		sort.Strings(lines)
		out[name] = lines
	}
	return out
}

func queryStrings(t *testing.T, db *sql.DB, q string, args ...any) []string {
	t.Helper()
	rows, err := db.QueryContext(context.Background(), q, args...)
	if err != nil {
		t.Fatalf("%s: %v", q, err)
	}
	defer func() { _ = rows.Close() }()
	var out []string
	for rows.Next() {
		var s sql.NullString
		if err := rows.Scan(&s); err != nil {
			t.Fatal(err)
		}
		out = append(out, s.String)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

var spaces = regexp.MustCompile(`\s+`)

// schemaOf returns every object of sqlite_master: its table and its SQL with
// the spaces collapsed. With rebuilt, the CREATE TABLE of users and spaces
// is read without the two things the rebuild changes on purpose:
// AUTOINCREMENT, and the quotes ALTER TABLE ... RENAME puts around the name.
func schemaOf(t *testing.T, db *sql.DB, rebuilt bool) map[string]string {
	t.Helper()
	rows := queryStrings(t, db, `SELECT type || ' ' || name || ' on ' || tbl_name || ': ' || coalesce(sql, '')
		FROM sqlite_master WHERE name NOT IN ('goose_db_version', 'sqlite_sequence')`)
	out := map[string]string{}
	for _, r := range rows {
		key, sqlText, _ := strings.Cut(r, ": ")
		sqlText = spaces.ReplaceAllString(sqlText, " ")
		if rebuilt {
			for _, tbl := range []string{"users", "spaces"} {
				sqlText = strings.Replace(sqlText, `CREATE TABLE "`+tbl+`" (`, "CREATE TABLE "+tbl+" (", 1)
			}
			if strings.HasPrefix(key, "table users ") || strings.HasPrefix(key, "table spaces ") {
				sqlText = strings.Replace(sqlText, "id INTEGER PRIMARY KEY AUTOINCREMENT,", "id INTEGER PRIMARY KEY,", 1)
			}
		}
		out[key] = sqlText
	}
	return out
}

func diffMaps[V any](t *testing.T, what string, before, after map[string]V) {
	t.Helper()
	keys := map[string]bool{}
	for k := range before {
		keys[k] = true
	}
	for k := range after {
		keys[k] = true
	}
	for k := range keys {
		if b, a := fmt.Sprint(before[k]), fmt.Sprint(after[k]); b != a {
			t.Errorf("%s %s changed:\nbefore %s\nafter  %s", what, k, b, a)
		}
	}
}

func newUser(t *testing.T, db *sql.DB, name string) int64 {
	t.Helper()
	var id int64
	if err := db.QueryRowContext(context.Background(),
		`INSERT INTO users (username, password_hash) VALUES (?, 'h') RETURNING id`, name).Scan(&id); err != nil {
		t.Fatal(err)
	}
	return id
}

func newSpace(t *testing.T, db *sql.DB, name string) int64 {
	t.Helper()
	var id int64
	if err := db.QueryRowContext(context.Background(),
		`INSERT INTO spaces (name, type) VALUES (?, 'managed') RETURNING id`, name).Scan(&id); err != nil {
		t.Fatal(err)
	}
	return id
}

func gooseVersion(t *testing.T, db *sql.DB) int64 {
	t.Helper()
	p, err := newProvider(db)
	if err != nil {
		t.Fatal(err)
	}
	v, err := p.GetDBVersion(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return v
}

// assertOldSchema checks that the database is still the one before the
// rebuild: schema 12, same objects, same rows, foreign keys on.
func assertOldSchema(t *testing.T, db *sql.DB, schema map[string]string, rows map[string][]string) {
	t.Helper()
	if v := gooseVersion(t, db); v != 12 {
		t.Errorf("schema version = %d, want 12", v)
	}
	diffMaps(t, "object", schema, schemaOf(t, db, false))
	diffMaps(t, "table", rows, snapshot(t, db))
	assertForeignKeysOn(t, db)
}

// assertForeignKeysOn checks every connection the pool hands out, and that
// none is left inside a transaction.
func assertForeignKeysOn(t *testing.T, db *sql.DB) {
	t.Helper()
	ctx := context.Background()
	var conns []*sql.Conn
	defer func() {
		for _, c := range conns {
			_ = c.Close()
		}
	}()
	for range 3 {
		c, err := db.Conn(ctx)
		if err != nil {
			t.Fatal(err)
		}
		conns = append(conns, c)
		var on int
		if err := c.QueryRowContext(ctx, "PRAGMA foreign_keys").Scan(&on); err != nil || on != 1 {
			t.Errorf("a connection has foreign_keys = %d, %v; want 1", on, err)
		}
		if _, err := c.ExecContext(ctx, "BEGIN; ROLLBACK;"); err != nil {
			t.Errorf("a connection is left inside a transaction: %v", err)
		}
	}
}

// Every row of every table is the same after the rebuild, field by field
// and type by type; every object but users and spaces keeps its SQL, and
// those two only gain AUTOINCREMENT. The tables that refer to them keep
// their ON DELETE: checked by deleting.
func TestIDRebuildKeepsEveryRowAndConstraint(t *testing.T) {
	e := newRebuildEnv(t)
	populate(t, e.db)
	rows, schema := snapshot(t, e.db), schemaOf(t, e.db, false)
	for name, r := range rows {
		if len(r) == 0 {
			t.Errorf("populate leaves table %s empty: the check would not see it", name)
		}
	}
	xinfo := map[string][]string{}
	for _, tbl := range []string{"users", "spaces"} {
		xinfo[tbl] = queryStrings(t, e.db, `SELECT name || ' ' || type || ' ' || "notnull" || ' ' || coalesce(dflt_value, '-') || ' ' || pk
			FROM pragma_table_xinfo(?)`, tbl)
	}

	e.mustRebuild(t)

	diffMaps(t, "table", rows, snapshot(t, e.db))
	diffMaps(t, "object", schema, schemaOf(t, e.db, true))
	for _, tbl := range []string{"users", "spaces"} {
		if got := queryStrings(t, e.db, `SELECT sql FROM sqlite_master WHERE name = ?`, tbl); len(got) != 1 ||
			!strings.Contains(spaces.ReplaceAllString(got[0], " "), "id INTEGER PRIMARY KEY AUTOINCREMENT,") {
			t.Errorf("%s is %q, want AUTOINCREMENT", tbl, got)
		}
		got := queryStrings(t, e.db, `SELECT name || ' ' || type || ' ' || "notnull" || ' ' || coalesce(dflt_value, '-') || ' ' || pk
			FROM pragma_table_xinfo(?)`, tbl)
		diffMaps(t, "columns of", map[string][]string{tbl: xinfo[tbl]}, map[string][]string{tbl: got})
	}
	if n := count(t, e.db, `SELECT count(*) FROM pragma_foreign_key_check`); n != 0 {
		t.Errorf("foreign_key_check: %d problems", n)
	}
	assertForeignKeysOn(t, e.db)

	// ON DELETE RESTRICT: an owner of a space cannot go.
	if _, err := e.db.ExecContext(t.Context(), `DELETE FROM users WHERE id = 2`); err == nil {
		t.Error("deleted the owner of a space: RESTRICT lost")
	}
	// CASCADE, SET NULL and the trigger on acl_entries.
	mustExec(t, e.db, `DELETE FROM users WHERE id = 4`)
	if n := count(t, e.db, `SELECT count(*) FROM acl_entries WHERE principal_type = 'user' AND principal_id = 4`); n != 0 {
		t.Error("users_delete_acl lost: the access entries of a deleted user stay")
	}
	if n := count(t, e.db, `SELECT count(*) FROM node_events WHERE id = 2 AND user_id IS NULL`); n != 1 {
		t.Error("node_events.user_id ON DELETE SET NULL lost")
	}
	mustExec(t, e.db, `DELETE FROM users WHERE id = 3`)
	for _, q := range []string{
		`SELECT count(*) FROM sessions WHERE user_id = 3`,
		`SELECT count(*) FROM known_logins WHERE user_id = 3`,
	} {
		if n := count(t, e.db, q); n != 0 {
			t.Errorf("%s = %d: ON DELETE CASCADE lost", q, n)
		}
	}
	mustExec(t, e.db, `DELETE FROM nodes WHERE space_id = 1`, `DELETE FROM spaces WHERE id = 1`)
	mustExec(t, e.db, `DELETE FROM users WHERE id = 1`)
	for _, q := range []string{
		`SELECT count(*) FROM group_members WHERE user_id = 1`,
		`SELECT count(*) FROM finished_uploads WHERE user_id = 1`,
		`SELECT count(*) FROM acl_entries WHERE space_id = 1`,
	} {
		if n := count(t, e.db, q); n != 0 {
			t.Errorf("%s = %d: ON DELETE CASCADE lost", q, n)
		}
	}
	mustExec(t, e.db, `DELETE FROM spaces WHERE id = 4`)
	if n := count(t, e.db, `SELECT count(*) FROM mounts`) + count(t, e.db, `SELECT count(*) FROM nodes WHERE space_id = 4`); n != 0 {
		t.Error("mounts or nodes of a deleted space stay: ON DELETE CASCADE lost")
	}
	// The trigger on preview_jobs reads spaces again.
	mustExec(t, e.db, `INSERT INTO nodes (id, space_id, name, is_dir, size, mime) VALUES ('n6', 2, 'c.jpg', 0, 1, 'image/jpeg')`)
	if got := queryStrings(t, e.db, `SELECT owner FROM preview_jobs WHERE node_id = 'n6'`); len(got) != 1 || got[0] != "u2" {
		t.Errorf("owner of a new preview job = %q, want u2", got)
	}
}

// A deleted id below the highest is never given again, before or after the
// rebuild; an id deleted after the rebuild is never given again, even the
// highest.
func TestIDRebuildNeverGivesADeletedIDAgain(t *testing.T) {
	e := newRebuildEnv(t)
	populate(t, e.db)
	mustExec(t, e.db, `DELETE FROM nodes WHERE space_id = 2`, `DELETE FROM acl_entries WHERE space_id = 2`)
	mustExec(t, e.db, `DELETE FROM spaces WHERE id = 2`, `DELETE FROM users WHERE id = 2`) // below the highest
	e.mustRebuild(t)

	if id := newUser(t, e.db, "new1"); id != 5 {
		t.Errorf("first account after the rebuild got id %d, want 5", id)
	}
	if id := newSpace(t, e.db, "new1"); id != 5 {
		t.Errorf("first space after the rebuild got id %d, want 5", id)
	}
	mustExec(t, e.db, `DELETE FROM users WHERE id = 5`, `DELETE FROM spaces WHERE id = 5`)
	if id := newUser(t, e.db, "new2"); id != 6 {
		t.Errorf("account after deleting the highest got id %d, want 6", id)
	}
	if id := newSpace(t, e.db, "new2"); id != 6 {
		t.Errorf("space after deleting the highest got id %d, want 6", id)
	}
}

// Where the order lies (1): before the rebuild SQLite kept no trace of an id
// whose row is gone, so the highest id, deleted before the rebuild, is given
// once more. Documented in the migration; this test pins what it does.
func TestIDRebuildCannotKnowTheHighestIDDeletedBeforeIt(t *testing.T) {
	e := newRebuildEnv(t)
	populate(t, e.db)
	mustExec(t, e.db, `DELETE FROM users WHERE id = 4`, `DELETE FROM mounts`, `DELETE FROM nodes WHERE space_id = 4`,
		`DELETE FROM spaces WHERE id = 4`)
	e.mustRebuild(t)
	if id := newUser(t, e.db, "new"); id != 4 {
		t.Errorf("account got id %d; the known limit gives 4 (the highest id, deleted before the rebuild)", id)
	}
	if id := newSpace(t, e.db, "new"); id != 4 {
		t.Errorf("space got id %d; the known limit gives 4", id)
	}
}

// Where the order lies (2): the file ran and committed, but goose did not
// record it (a crash between the two): it runs again on tables whose counter
// is above their highest id, and keeps the counter.
func TestIDRebuildRunAgainKeepsAHigherCounter(t *testing.T) {
	e := newRebuildEnv(t)
	populate(t, e.db)
	e.mustRebuild(t)
	id := newUser(t, e.db, "gone")
	sid := newSpace(t, e.db, "gone")
	mustExec(t, e.db, `DELETE FROM users WHERE id = `+strconv.FormatInt(id, 10),
		`DELETE FROM spaces WHERE id = `+strconv.FormatInt(sid, 10),
		`DELETE FROM goose_db_version WHERE version_id = 13`)
	e.mustRebuild(t)
	if got := newUser(t, e.db, "new"); got != id+1 {
		t.Errorf("account after a second run got id %d, want %d", got, id+1)
	}
	if got := newSpace(t, e.db, "new"); got != sid+1 {
		t.Errorf("space after a second run got id %d, want %d", got, sid+1)
	}
}

// Where the order lies (3): a counter below the highest id (edited by hand,
// or a row inserted with an id) does not bring the counter down.
func TestIDRebuildTakesTheHighestIDOverALowCounter(t *testing.T) {
	e := newRebuildEnv(t)
	populate(t, e.db)
	e.mustRebuild(t)
	mustExec(t, e.db, `UPDATE sqlite_sequence SET seq = 1 WHERE name IN ('users', 'spaces')`,
		`DELETE FROM goose_db_version WHERE version_id = 13`)
	e.mustRebuild(t)
	for _, tbl := range []string{"users", "spaces"} {
		if got := queryStrings(t, e.db, `SELECT seq FROM sqlite_sequence WHERE name = ?`, tbl); len(got) != 1 || got[0] != "4" {
			t.Errorf("counter of %s = %q, want one row at 4", tbl, got)
		}
	}
}

// A new installation goes through the rebuild on empty tables.
func TestIDRebuildOnANewInstallation(t *testing.T) {
	db := openTest(t)
	if id := newUser(t, db, "alex"); id != 1 {
		t.Errorf("first account got id %d, want 1", id)
	}
	mustExec(t, db, `DELETE FROM users`)
	if id := newUser(t, db, "alex"); id != 2 {
		t.Errorf("account after deleting the first got id %d, want 2", id)
	}
	if id := newSpace(t, db, "Team"); id != 1 {
		t.Errorf("first space got id %d, want 1", id)
	}
	assertForeignKeysOn(t, db)
}

// A rebuild that fails half-way (here a statement that cannot run, just
// before COMMIT) leaves the database as it was, and no connection of the
// pool inside the rebuild's transaction or with foreign keys off.
func TestIDRebuildFailureLeavesTheOldSchema(t *testing.T) {
	e := newRebuildEnv(t)
	populate(t, e.db)
	rows, schema := snapshot(t, e.db), schemaOf(t, e.db, false)

	_, err := e.migrateTo(t, 13, editRebuildUp("\nCOMMIT;\n", "\nSELECT * FROM no_such_table;"))
	if err == nil || !strings.Contains(err.Error(), idRebuild) {
		t.Fatalf("migrate = %v, want the failure of %s", err, idRebuild)
	}
	assertOldSchema(t, e.db, schema, rows)

	// Then the real one runs.
	e.mustRebuild(t)
	diffMaps(t, "table", rows, snapshot(t, e.db))
}

// The disk fills up during the rebuild (SQLite's max_page_count stands for
// it): the database stays as it was, and the rebuild runs once there is room.
func TestIDRebuildWithTheDiskFull(t *testing.T) {
	e := newRebuildEnv(t)
	populate(t, e.db)
	// Enough accounts that the copy of users needs pages the file lacks.
	mustExec(t, e.db, `WITH RECURSIVE n(i) AS (SELECT 100 UNION ALL SELECT i + 1 FROM n WHERE i < 3000)
		INSERT INTO users (id, username, password_hash) SELECT i, 'user' || i, hex(randomblob(64)) FROM n`)
	rows, schema := snapshot(t, e.db), schemaOf(t, e.db, false)

	// One connection, so the limit holds on the one goose runs on.
	e.db.SetMaxOpenConns(1)
	var pages int
	if err := e.db.QueryRowContext(t.Context(), `PRAGMA page_count`).Scan(&pages); err != nil {
		t.Fatal(err)
	}
	mustExec(t, e.db, fmt.Sprintf(`PRAGMA max_page_count = %d`, pages+5))

	_, err := e.migrateTo(t, 13, nil)
	if err == nil || !strings.Contains(err.Error(), idRebuild) || !strings.Contains(err.Error(), "full") {
		t.Fatalf("migrate = %v, want %s to fail on a full database", err, idRebuild)
	}
	e.db.SetMaxOpenConns(0)
	assertOldSchema(t, e.db, schema, rows)

	e.mustRebuild(t) // a new connection: no limit
	diffMaps(t, "table", rows, snapshot(t, e.db))
}

// An older Orrby (schema 12) refuses the rebuilt database instead of running
// on tables it does not know.
func TestIDRebuildRefusedByAnOlderOrrby(t *testing.T) {
	e := newRebuildEnv(t)
	populate(t, e.db)
	e.mustRebuild(t)
	before := snapshot(t, e.db)
	_, err := e.migrateTo(t, 12, nil)
	if err == nil || !strings.Contains(err.Error(), "newer version of Orrby") {
		t.Fatalf("an older Orrby on the rebuilt database: %v, want the newer schema refusal", err)
	}
	if v := gooseVersion(t, e.db); v != 13 {
		t.Errorf("schema version = %d, want 13", v)
	}
	diffMaps(t, "table", before, snapshot(t, e.db))
	if err := CheckBeforeOpen(context.Background(), e.path, e.backups); err != nil {
		t.Fatalf("CheckBeforeOpen with this Orrby: %v", err)
	}
}

// The copy taken before the rebuild is the database of schema 12, row for
// row: restoring it as docs/upgrade.md says gives the old database back.
func TestIDRebuildCopyRestoresTheOldDatabase(t *testing.T) {
	e := newRebuildEnv(t)
	populate(t, e.db)
	rows, schema := snapshot(t, e.db), schemaOf(t, e.db, false)
	e.mustRebuild(t)

	copies, err := filepath.Glob(filepath.Join(e.backups, "*-to-13-*.db"))
	if err != nil || len(copies) != 1 {
		names, _ := os.ReadDir(e.backups)
		t.Fatalf("copies before 13: %v, %v (directory: %v)", copies, err, names)
	}
	restored := filepath.Join(t.TempDir(), "orrby.db")
	data, err := os.ReadFile(copies[0])
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(restored, data, 0o600); err != nil { //nolint:gosec // G703: a file in the test's own temporary folder
		t.Fatal(err)
	}
	db, err := Open(restored)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	assertOldSchema(t, db, schema, rows)
}

// The process is killed in the middle of the rebuild, after pages of it were
// written to the WAL: the database reopens at schema 12, row for row, and the
// rebuild then runs.
func TestIDRebuildKilledMidway(t *testing.T) {
	if testing.Short() {
		t.Skip("starts a process")
	}
	e := newRebuildEnv(t)
	populate(t, e.db)
	rows, schema := snapshot(t, e.db), schemaOf(t, e.db, false)
	if err := e.db.Close(); err != nil {
		t.Fatal(err)
	}

	cmd := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestIDRebuildKillHelper$") //nolint:gosec // G204: this test binary
	// The helper finds the database by its working directory, not by a path
	// in the environment (gosec would follow that path into every os call).
	cmd.Dir = filepath.Dir(e.path)
	cmd.Env = append(os.Environ(), "ORRBY_IDS_KILL_HELPER=1")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	killed := false
	defer func() {
		if !killed {
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
		}
	}()

	// The helper holds the write lock once the rebuild's BEGIN IMMEDIATE ran.
	probe, err := sql.Open("sqlite", "file:"+e.path+"?_pragma=busy_timeout(0)")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = probe.Close() }()
	deadline := time.Now().Add(60 * time.Second)
	for {
		_, err := probe.ExecContext(t.Context(), "BEGIN IMMEDIATE")
		if err != nil && (strings.Contains(err.Error(), "busy") || strings.Contains(err.Error(), "locked")) {
			break
		}
		if err == nil {
			_, _ = probe.ExecContext(t.Context(), "ROLLBACK")
		}
		if time.Now().After(deadline) {
			t.Fatal("the helper never started the rebuild")
		}
		time.Sleep(20 * time.Millisecond)
	}
	time.Sleep(500 * time.Millisecond) // into the slow statement, after the rebuild
	if err := cmd.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	_ = cmd.Wait()
	killed = true
	// Before closing the probe: the last connection to go deletes the WAL.
	if st, err := os.Stat(e.path + "-wal"); err != nil || st.Size() == 0 {
		t.Fatalf("WAL after the kill: %v, %v; want the rebuild's pages in it", st, err)
	}
	if err := probe.Close(); err != nil {
		t.Fatal(err)
	}

	e.open(t)
	assertOldSchema(t, e.db, schema, rows)
	e.mustRebuild(t)
	diffMaps(t, "table", rows, snapshot(t, e.db))
}

// TestIDRebuildKillHelper runs the rebuild for TestIDRebuildKilledMidway, with
// a tiny page cache (pages go to the WAL before COMMIT) and a statement that
// lasts minutes just before COMMIT.
func TestIDRebuildKillHelper(t *testing.T) {
	if os.Getenv("ORRBY_IDS_KILL_HELPER") != "1" {
		t.Skip("run by TestIDRebuildKilledMidway")
	}
	dir, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "orrby.db")
	db, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	slow := "\nCREATE TEMP TABLE slow AS WITH RECURSIVE c(x) AS (SELECT 1 UNION ALL SELECT x + 1 FROM c WHERE x < 5000000000) SELECT count(*) AS n FROM c;"
	edit := func(name, src string) string {
		src = editRebuildUp("\nCOMMIT;\n", slow)(name, src)
		return editRebuildUp("BEGIN IMMEDIATE;", "PRAGMA cache_size = 1;\n")(name, src)
	}
	_, err = migrate(context.Background(), db, embeddedUpTo(t, 13, edit), filepath.Join(dir, "backups"), time.Now, nil)
	t.Fatalf("the rebuild ended (%v): it should have been killed", err)
}

// The exception to "migrations only add" is the rebuild alone, by its exact
// file name: the same statements in any other migration are refused.
func TestOnlyTheIDRebuildMayDestroy(t *testing.T) {
	if len(destructiveAllowed) != 1 {
		t.Errorf("destructiveAllowed = %v: the only exception agreed is %s", destructiveAllowed, idRebuild)
	}
	if _, ok := destructiveAllowed[idRebuild]; !ok {
		t.Fatalf("destructiveAllowed lacks %s", idRebuild)
	}
	src, err := fs.ReadFile(embedded(), idRebuild)
	if err != nil {
		t.Fatal(err)
	}
	if destructiveStatement(string(src)) == "" {
		t.Errorf("%s only adds: the exception is not needed", idRebuild)
	}
	bad, err := onlyAddViolations(fstest.MapFS{
		idRebuild:                         {Data: src},
		"00014_rebuild_again.sql":         {Data: src},
		"sub/00013_autoincrement_ids.sql": {Data: src},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(bad) != 2 || !strings.HasPrefix(bad[0], "00014_rebuild_again.sql:") ||
		!strings.HasPrefix(bad[1], "sub/00013_autoincrement_ids.sql:") {
		t.Errorf("violations = %q, want 00014_rebuild_again.sql and sub/%s", bad, idRebuild)
	}
}

// Down goes back to the tables of schema 12, rows kept, counters gone.
func TestIDRebuildDown(t *testing.T) {
	e := newRebuildEnv(t)
	populate(t, e.db)
	rows, schema := snapshot(t, e.db), schemaOf(t, e.db, false)
	e.mustRebuild(t)
	p, err := newProvider(e.db)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := p.DownTo(context.Background(), 12); err != nil {
		t.Fatal(err)
	}
	diffMaps(t, "table", rows, snapshot(t, e.db))
	got := schemaOf(t, e.db, true) // the quotes of the rename stay
	diffMaps(t, "object", schema, got)
	if n := count(t, e.db, `SELECT count(*) FROM sqlite_sequence WHERE name IN ('users', 'spaces')`); n != 0 {
		t.Errorf("%d counters left for users and spaces", n)
	}
	if strings.Contains(strings.Join(queryStrings(t, e.db, `SELECT sql FROM sqlite_master WHERE name IN ('users', 'spaces')`), " "), "AUTOINCREMENT") {
		t.Error("AUTOINCREMENT left after Down")
	}
	assertForeignKeysOn(t, e.db)
}
