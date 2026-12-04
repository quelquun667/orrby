package db

import (
	"database/sql"
	"errors"
	"io/fs"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/pressly/goose/v3"
)

// migratedFile is a database file migrated to version (the last one when
// 0), with each statement of extra run after.
func migratedFile(t *testing.T, version int64, extra ...string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "orrby.db")
	conn, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close() }()
	conn.SetMaxOpenConns(1)
	if version == 0 {
		if version, err = KnownSchema(); err != nil {
			t.Fatal(err)
		}
	}
	if err := migrateTo(t.Context(), conn, embedded(), "", version); err != nil {
		t.Fatal(err)
	}
	for _, q := range extra {
		if _, err := conn.ExecContext(t.Context(), q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	return path
}

// coreObject is the name of a core object of type typ, other than the
// version and settings tables.
func coreObject(t *testing.T, typ string) string {
	t.Helper()
	ref := migratedFile(t, 0)
	conn, err := sql.Open("sqlite", ref)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close() }()
	var name string
	if err := conn.QueryRowContext(t.Context(), `SELECT name FROM sqlite_master WHERE type = ?
		AND name NOT IN ('goose_db_version', 'settings') AND name NOT LIKE 'sqlite_%' ORDER BY name LIMIT 1`, typ).Scan(&name); err != nil {
		t.Fatalf("no core %s: %v", typ, err)
	}
	return name
}

// A database the migrations made passes, at the last schema and at an older
// one (an archive of an older version).
func TestCheckCopyTakesWhatTheMigrationsMake(t *testing.T) {
	known, err := KnownSchema()
	if err != nil {
		t.Fatal(err)
	}
	names, err := fs.Glob(embedded(), "*.sql")
	if err != nil || len(names) < 2 {
		t.Fatal(names, err)
	}
	slices.Sort(names)
	older, err := goose.NumericComponent(names[len(names)/2])
	if err != nil {
		t.Fatal(err)
	}
	for _, v := range []int64{known, older} {
		got, err := CheckCopy(t.Context(), migratedFile(t, v, `ANALYZE`))
		if err != nil || got != v {
			t.Errorf("schema %d: got %d, %v", v, got, err)
		}
	}
}

// A database that adds a trigger or a view, changes a trigger, lacks a
// table, or only says it is at the last schema is refused.
func TestCheckCopyRefusesATrappedSchema(t *testing.T) {
	known, err := KnownSchema()
	if err != nil {
		t.Fatal(err)
	}
	trigger, table := coreObject(t, "trigger"), coreObject(t, "table")
	cases := map[string]struct {
		path string
		want string
	}{
		"trigger": {migratedFile(t, 0,
			`CREATE TRIGGER wipe AFTER INSERT ON settings BEGIN DELETE FROM users; END`), "unknown trigger wipe"},
		"changed trigger": {migratedFile(t, 0, `DROP TRIGGER `+trigger,
			`CREATE TRIGGER `+trigger+` AFTER INSERT ON settings BEGIN DELETE FROM users; END`), "changed trigger " + trigger},
		"view":           {migratedFile(t, 0, `CREATE VIEW peek AS SELECT * FROM users`), "unknown view peek"},
		"index":          {migratedFile(t, 0, `CREATE INDEX extra ON settings (value)`), "unknown index extra"},
		"missing table":  {migratedFile(t, 0, `PRAGMA foreign_keys = OFF`, `DROP TABLE `+table), "missing table " + table},
		"unknown addon":  {migratedFile(t, 0, `CREATE TABLE a_x_items (id INTEGER PRIMARY KEY)`), "unknown table a_x_items"},
		"two tables only": {func() string {
			path := filepath.Join(t.TempDir(), "orrby.db")
			conn, err := sql.Open("sqlite", path)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = conn.Close() }()
			for _, q := range []string{
				`CREATE TABLE goose_db_version (id INTEGER PRIMARY KEY AUTOINCREMENT, version_id INTEGER NOT NULL, is_applied INTEGER NOT NULL, tstamp TIMESTAMP DEFAULT (datetime('now')))`,
				`INSERT INTO goose_db_version (version_id, is_applied) VALUES (0, 1)`,
				`INSERT INTO goose_db_version (version_id, is_applied) VALUES (` + strconv.FormatInt(known, 10) + `, 1)`,
				`CREATE TABLE settings (key TEXT PRIMARY KEY, value TEXT NOT NULL)`,
			} {
				if _, err := conn.ExecContext(t.Context(), q); err != nil {
					t.Fatal(err)
				}
			}
			return path
		}(), "its schema is not what the migrations make: missing "},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			_, err := CheckCopy(t.Context(), c.path)
			if !errors.Is(err, ErrNotOrrby) || !strings.Contains(err.Error(), c.want) {
				t.Errorf("err = %v, want ErrNotOrrby with %q", err, c.want)
			}
		})
	}
}

// An addon's tables pass only when its migrations are given, up to the
// version its table holds.
func TestCheckCopyComparesTheAddonTables(t *testing.T) {
	set := MigrationSet{Table: "a_x_goose_db_version", FS: fstest.MapFS{
		"1_items.sql": {Data: []byte("-- +goose Up\nCREATE TABLE a_x_items (id INTEGER PRIMARY KEY);\n")},
		"2_tags.sql":  {Data: []byte("-- +goose Up\nCREATE TABLE a_x_tags (id INTEGER PRIMARY KEY);\n")},
	}}
	path := migratedFile(t, 0)
	conn, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	conn.SetMaxOpenConns(1)
	if err := migrateTo(t.Context(), conn, set.FS, set.Table, 1); err != nil {
		t.Fatal(err)
	}
	_ = conn.Close()
	if _, err := CheckCopy(t.Context(), path, set); err != nil {
		t.Errorf("with its migrations: %v", err)
	}
	if _, err := CheckCopy(t.Context(), path); !errors.Is(err, ErrNotOrrby) || !strings.Contains(err.Error(), "unknown table a_x_items") {
		t.Errorf("without them: %v", err)
	}
	// One table of version 2 too many.
	conn, err = sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := conn.ExecContext(t.Context(), `CREATE TABLE a_x_tags (id INTEGER PRIMARY KEY)`); err != nil {
		t.Fatal(err)
	}
	_ = conn.Close()
	if _, err := CheckCopy(t.Context(), path, set); !errors.Is(err, ErrNotOrrby) || !strings.Contains(err.Error(), "unknown table a_x_tags") {
		t.Errorf("a table of a later version: %v", err)
	}
}
