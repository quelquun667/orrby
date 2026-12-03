package db

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// The upgrade from 0.3 (schema 27) to the task queue (28, #228): a copy of
// the database first, the data kept, and the new table's rules hold.
func TestTasksUpgradeFrom27(t *testing.T) {
	ctx := context.Background()
	d, err := Open(filepath.Join(t.TempDir(), "orrby.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = d.Close() }()
	upTo27 := migrationsWhere(func(n string) bool { return n < "00028" }, nil)
	if v, err := migrate(ctx, d, upTo27, t.TempDir(), time.Now, nil); err != nil || v != 27 {
		t.Fatalf("0.3: schema %d, %v", v, err)
	}
	if _, err := d.ExecContext(ctx, `INSERT INTO users (id, username) VALUES (7, 'alex')`); err != nil {
		t.Fatal(err)
	}
	backups := t.TempDir()
	// Up to 29 only: the later migrations have their own upgrade tests.
	upTo29 := migrationsWhere(func(n string) bool { return n < "00030" }, nil)
	if v, err := migrate(ctx, d, upTo29, backups, time.Now, nil); err != nil || v != 29 {
		t.Fatalf("migration from 27: schema %d, %v; want 29, nil", v, err)
	}
	ents, err := os.ReadDir(backups)
	if err != nil || len(ents) != 1 || !strings.HasPrefix(ents[0].Name(), "orrby-27-to-29-") {
		t.Errorf("copies before the migration: %v, %v", ents, err)
	}
	var users int
	if err := d.QueryRowContext(ctx, `SELECT count(*) FROM users WHERE username = 'alex'`).Scan(&users); err != nil || users != 1 {
		t.Errorf("the account before the migration: %d, %v", users, err)
	}

	insert := func(state, input string) error {
		var in any
		if input != "" {
			in = input
		}
		_, err := d.ExecContext(ctx, `INSERT INTO tasks (owner_id, kind, state, input_node_id, created_at, updated_at)
			VALUES (7, 'test.fake', ?, ?, 1, 1)`, state, in)
		return err
	}
	if err := insert("queued", "n1"); err != nil {
		t.Fatal(err)
	}
	// The same task once while queued or running, even without an input.
	if err := insert("running", "n1"); err == nil {
		t.Error("the same task was queued twice")
	}
	if err := insert("queued", ""); err != nil {
		t.Fatal(err)
	}
	if err := insert("queued", ""); err == nil {
		t.Error("the same task without input was queued twice")
	}
	// Finished ones do not count.
	for range 2 {
		if err := insert("done", "n1"); err != nil {
			t.Errorf("a finished copy: %v", err)
		}
	}
	for _, bad := range []string{
		`INSERT INTO tasks (owner_id, kind, state, created_at, updated_at) VALUES (7, 'k.x', 'paused', 1, 1)`,
		`INSERT INTO tasks (owner_id, kind, progress, created_at, updated_at) VALUES (7, 'k.y', 1.5, 1, 1)`,
		`INSERT INTO tasks (owner_id, kind, created_at, updated_at) VALUES (7, '', 1, 1)`,
	} {
		if _, err := d.ExecContext(ctx, bad); err == nil {
			t.Errorf("accepted: %s", bad)
		}
	}
	// An account deleted takes its tasks.
	if _, err := d.ExecContext(ctx, `DELETE FROM users WHERE id = 7`); err != nil {
		t.Fatal(err)
	}
	var left int
	if err := d.QueryRowContext(ctx, `SELECT count(*) FROM tasks`).Scan(&left); err != nil || left != 0 {
		t.Errorf("%d tasks left after the account went, %v", left, err)
	}
}
