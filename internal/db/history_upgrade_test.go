package db

import (
	"context"
	"io/fs"
	"path/filepath"
	"testing"
	"testing/fstest"
	"time"

	"github.com/quelquun667/orrby/internal/addon"
	"github.com/quelquun667/orrby/internal/history"
)

// migrationsWhere copies the embedded migrations that keep keeps, plus
// extra files.
func migrationsWhere(keep func(name string) bool, extra map[string]string) fs.FS {
	out := fstest.MapFS{}
	src := embedded()
	ents, _ := fs.ReadDir(src, ".")
	for _, e := range ents {
		if keep(e.Name()) {
			b, _ := fs.ReadFile(src, e.Name())
			out[e.Name()] = &fstest.MapFile{Data: b}
		}
	}
	for k, v := range extra {
		out[k] = &fstest.MapFile{Data: []byte(v)}
	}
	return out
}

// The upgrade from 0.2.0 (schema 25) records nothing until the component
// is added; the add writes one baseline line per node (docs/upgrade.md,
// "Schema 27", measures the time it takes); and a schema 26 that arrives
// after 27 is refused (on a database that skipped it: 00026 now ships with
// 00027, so the one above went through it).
func TestHistoryUpgradeFrom020(t *testing.T) {
	if testing.Short() {
		t.Skip("writes 100,000 nodes")
	}
	ctx := context.Background()
	d, err := Open(filepath.Join(t.TempDir(), "orrby.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = d.Close() }()
	upTo25 := migrationsWhere(func(n string) bool { return n < "00026" }, nil)
	if v, err := migrate(ctx, d, upTo25, t.TempDir(), time.Now, nil); err != nil || v != 25 {
		t.Fatalf("0.2.0: schema %d, %v", v, err)
	}
	if _, err := d.ExecContext(ctx, `INSERT INTO spaces (id, name, type) VALUES (300, 'Team', 'managed')`); err != nil {
		t.Fatal(err)
	}
	const nodes = 100000
	if _, err := d.ExecContext(ctx, `WITH RECURSIVE c(i) AS (SELECT 1 UNION ALL SELECT i+1 FROM c WHERE i < 100000)
		INSERT INTO nodes (id, space_id, parent_id, name, is_dir, size, object_key)
		SELECT printf('%08x-0000-4000-8000-%012x', i, i), 300, NULL, 'f' || i, 0, 4, printf('k%d', i) FROM c`); err != nil {
		t.Fatal(err)
	}
	t0 := time.Now()
	// Up to the history's own migrations (26 and 27): the later ones are not
	// what this test times, and pinning the latest schema broke it at 28.
	upTo27 := migrationsWhere(func(n string) bool { return n < "00028" }, nil)
	if v, err := migrate(ctx, d, upTo27, t.TempDir(), time.Now, nil); err != nil || v != 27 {
		t.Fatalf("migration from 25: schema %d, %v; want 27, nil", v, err)
	}
	t.Logf("migration from 25: %v", time.Since(t0))
	// A change before the add: nothing is recorded.
	if _, err := d.ExecContext(ctx, `UPDATE nodes SET object_key = 'z1' WHERE name = 'f1'`); err != nil {
		t.Fatal(err)
	}
	var lines, blobs int
	if err := d.QueryRowContext(ctx, `SELECT (SELECT count(*) FROM node_history), (SELECT count(*) FROM history_blobs)`).Scan(&lines, &blobs); err != nil {
		t.Fatal(err)
	}
	if lines != 0 || blobs != 0 {
		t.Errorf("before the add: %d lines, %d old contents, want none", lines, blobs)
	}
	k := history.NewKeeper(history.Options{DB: d})
	t1 := time.Now()
	if err := k.Enable(ctx, addon.HistorySettings{Retention: 30 * 24 * time.Hour}); err != nil {
		t.Fatal(err)
	}
	t.Logf("the add (Enable, one transaction) for %d nodes: %v", nodes, time.Since(t1))
	var base int
	if err := d.QueryRowContext(ctx, `SELECT count(*) FROM node_history WHERE kind = 'baseline'`).Scan(&base); err != nil {
		t.Fatal(err)
	}
	if base != nodes {
		t.Errorf("%d baseline lines, want one per node (%d)", base, nodes)
	}

	// A 00026 that arrives after 00027 is refused: a database that went to
	// 27 without it, then the full set.
	late, err := Open(filepath.Join(t.TempDir(), "late.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = late.Close() }()
	no26 := migrationsWhere(func(n string) bool { return n[:5] != "00026" && n < "00028" }, nil)
	if v, err := migrate(ctx, late, no26, t.TempDir(), time.Now, nil); err != nil || v != 27 {
		t.Fatalf("without 26: schema %d, %v; want 27, nil", v, err)
	}
	if _, err := migrate(ctx, late, embedded(), t.TempDir(), time.Now, nil); err == nil {
		t.Error("a schema 26 that arrived after 27 was applied")
	} else {
		t.Logf("26 after 27: %v", err)
	}
}
