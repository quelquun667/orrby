package db

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/pressly/goose/v3"
)

// Tests of the parts of 00013_autoincrement_ids.sql that the mutation run
// of the final check found untested: the guards of the Down section, and a
// foreign key problem that was already there before the migration.

// replaceInRebuildDown replaces the first match of old in the Down section
// of 00013 (the part of the file after "-- +goose Down").
func replaceInRebuildDown(old, repl string) func(name, src string) string {
	return func(name, src string) string {
		if name != idRebuild {
			return src
		}
		up, down, ok := strings.Cut(src, "-- +goose Down")
		if !ok || !strings.Contains(down, old) {
			panic("no " + old + " in the Down section of " + name)
		}
		return up + "-- +goose Down" + strings.Replace(down, old, repl, 1)
	}
}

// downTo12 runs the Down of 00013 (to schema 12) from the edited migrations.
func (e *rebuildEnv) downTo12(t *testing.T, edit func(name, src string) string) error {
	t.Helper()
	p, err := goose.NewProvider(goose.DialectSQLite3, e.db, embeddedUpTo(t, 13, edit))
	if err != nil {
		t.Fatal(err)
	}
	_, err = p.DownTo(context.Background(), 12)
	return err
}

// A Down that loses an account a session refers to adds a foreign key
// problem: the guard stops it, schema 13 stays, no row is lost.
func TestIDRebuildDownForeignKeyGuard(t *testing.T) {
	e := newRebuildEnv(t)
	populate(t, e.db)
	e.mustRebuild(t)
	rows := snapshot(t, e.db)

	err := e.downTo12(t, replaceInRebuildDown("FROM users ORDER BY id;",
		"FROM users WHERE id <> (SELECT min(user_id) FROM sessions) ORDER BY id;"))
	if err == nil || !strings.Contains(err.Error(), "foreign_key_check_adds_nothing") {
		t.Fatalf("down = %v, want the foreign key guard to stop it", err)
	}
	dropIdleConnections(e.db) // what migrate does after a failed Up: Orrby never runs a Down itself
	if v := gooseVersion(t, e.db); v != 13 {
		t.Errorf("version after the refused Down = %d, want 13", v)
	}
	diffMaps(t, "table", rows, snapshot(t, e.db))
	assertForeignKeysOn(t, e.db)
}

// A Down that leaves a defect in users or spaces is stopped by the
// integrity guard: schema 13 stays.
func TestIDRebuildDownIntegrityGuard(t *testing.T) {
	for table, bad := range map[string]string{
		"users":  "UPDATE users_old SET is_admin = 7 WHERE id = (SELECT min(id) FROM users_old);",
		"spaces": "UPDATE spaces_old SET read_only = 7 WHERE id = (SELECT min(id) FROM spaces_old);",
	} {
		t.Run(table, func(t *testing.T) {
			e := newRebuildEnv(t)
			populate(t, e.db)
			e.mustRebuild(t)
			rows := snapshot(t, e.db)

			err := e.downTo12(t, replaceInRebuildDown("DROP TABLE "+table+";",
				"PRAGMA ignore_check_constraints = ON;\n"+bad+"\nPRAGMA ignore_check_constraints = OFF;\nDROP TABLE "+table+";"))
			if err == nil || !strings.Contains(err.Error(), "integrity_check_is_ok") {
				t.Fatalf("down = %v, want the integrity guard to stop it", err)
			}
			dropIdleConnections(e.db)
			if v := gooseVersion(t, e.db); v != 13 {
				t.Errorf("version after the refused Down = %d, want 13", v)
			}
			diffMaps(t, "table", rows, snapshot(t, e.db))
		})
	}
}

// plantOrphans adds a session of an account that does not exist and a
// space owned by one: two foreign key problems, as a database edited by
// hand or restored half way can hold. Foreign keys are off on the
// connection that inserts them.
func plantOrphans(t *testing.T, e *rebuildEnv) {
	t.Helper()
	ctx := context.Background()
	c, err := e.db.Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = c.Close() }()
	for _, q := range []string{
		`PRAGMA foreign_keys = OFF`,
		`INSERT INTO sessions (id, user_id, token_hash, expires_at, created_at, user_agent, ip, device_key)
			VALUES (90, 99, X'0506', 1800000002, 1700000012, '', '', '')`,
		`INSERT INTO spaces (id, name, type, owner_id, created_at) VALUES (90, 'Ghost', 'managed', 99, 1700000034)`,
		`PRAGMA foreign_keys = ON`,
	} {
		if _, err := c.ExecContext(ctx, q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
}

const violationsQuery = `SELECT "table" || '/' || rowid || '/' || parent || '/' || fkid
	FROM pragma_foreign_key_check ORDER BY 1`

// A foreign key problem that was there before the migration is not the
// migration's to fix: it does not block it, and it is left as it was, going
// up and going down.
func TestIDRebuildKeepsForeignKeyProblemsAlreadyThere(t *testing.T) {
	e := newRebuildEnv(t)
	populate(t, e.db)
	plantOrphans(t, e)
	before := queryStrings(t, e.db, violationsQuery)
	if len(before) != 2 {
		t.Fatalf("violations planted = %q, want 2", before)
	}

	e.mustRebuild(t)
	if got := queryStrings(t, e.db, violationsQuery); !slices.Equal(got, before) {
		t.Errorf("violations after Up = %q, want %q", got, before)
	}
	if got := queryStrings(t, e.db, `SELECT id FROM sessions WHERE id = 90 UNION ALL SELECT id FROM spaces WHERE id = 90`); len(got) != 2 {
		t.Errorf("the rows of the problems after Up = %q, want both kept", got)
	}

	p, err := newProvider(e.db)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := p.DownTo(context.Background(), 12); err != nil {
		t.Fatalf("down: %v", err)
	}
	if got := queryStrings(t, e.db, violationsQuery); !slices.Equal(got, before) {
		t.Errorf("violations after Down = %q, want %q", got, before)
	}
}
