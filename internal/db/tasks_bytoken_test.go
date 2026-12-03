package db

import (
	"context"
	"path/filepath"
	"slices"
	"testing"
	"time"
)

// The upgrade from schema 32 to 33 (#276): migration 00033 only adds the
// column tasks.by_token. Every row of every table reads the same after it,
// every index and trigger is the same, the tasks queued, running or
// finished before it read 0 (asked with a session), and the column takes
// nothing but 0 and 1.
func TestTasksByTokenUpgradeFrom32(t *testing.T) {
	ctx := context.Background()
	d, err := Open(filepath.Join(t.TempDir(), "orrby.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = d.Close() }()
	upTo32 := migrationsWhere(func(n string) bool { return n < "00033" }, nil)
	if v, err := migrate(ctx, d, upTo32, t.TempDir(), time.Now, nil); err != nil || v != 32 {
		t.Fatalf("schema %d, %v; want 32", v, err)
	}
	mustExec(t, d,
		`INSERT INTO users (id, username, password_hash, is_admin) VALUES (1, 'alex', 'h1', 1), (2, 'sami', 'h2', 0)`,
		`INSERT INTO tasks (owner_id, kind, state, input_node_id, params, attempts, created_at, updated_at)
			VALUES (1, 'convert.image', 'queued', 'n1', '{}', 0, 10, 10),
			       (1, 'convert.image', 'running', 'n2', '{"w":1}', 1, 11, 12),
			       (2, 'convert.video', 'failed', NULL, '{}', 2, 13, 14)`,
	)
	before, cols := tableDump(t, d, nil)
	objects := schemaObjects(t, d)
	columns := func() []string {
		return lines(t, d, `SELECT name || ' ' || type || ' ' || "notnull" || ' ' || ifnull(dflt_value, 'NULL')
			FROM pragma_table_info('tasks') ORDER BY cid`)
	}
	was := columns()

	// Up to 00033 only: a later migration may add columns to other tables
	// (00034 adds three to groups and seven to users), which is not what
	// this test guards; each migration's upgrade has its own test.
	upTo33 := migrationsWhere(func(n string) bool { return n < "00034" }, nil)
	if v, err := migrate(ctx, d, upTo33, t.TempDir(), time.Now, nil); err != nil || v != 33 {
		t.Fatalf("migration from 32: schema %d, %v", v, err)
	}
	after, _ := tableDump(t, d, cols)
	for table, rows := range before {
		if after[table] != rows {
			t.Errorf("table %s changed through the upgrade:\nbefore\n%s\nafter\n%s", table, rows, after[table])
		}
	}
	objectsAfter := schemaObjects(t, d)
	for name, sqlText := range objects {
		if name == "table tasks" {
			continue
		}
		if objectsAfter[name] != sqlText {
			t.Errorf("%s changed through the upgrade:\nbefore %s\nafter  %s", name, sqlText, objectsAfter[name])
		}
	}
	now := columns()
	if len(now) != len(was)+1 || !slices.Equal(now[:len(was)], was) || now[len(was)] != "by_token INTEGER 1 0" {
		t.Errorf("tasks columns\n%v\nwere\n%v", now, was)
	}
	if n := count(t, d, `SELECT count(*) FROM tasks WHERE by_token = 0`); n != 3 {
		t.Errorf("old tasks with by_token 0: %d of 3", n)
	}
	if _, err := d.ExecContext(ctx, `UPDATE tasks SET by_token = 2`); err == nil {
		t.Error("by_token took 2")
	}
	if _, err := d.ExecContext(ctx, `UPDATE tasks SET by_token = 1 WHERE state = 'queued'`); err != nil {
		t.Errorf("by_token 1: %v", err)
	}
}
