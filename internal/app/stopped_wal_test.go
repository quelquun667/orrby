package app

import (
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"testing"

	_ "modernc.org/sqlite" // the "sqlite" driver
)

// A database whose last changes are still in its -wal, with no -shm (a
// copy of orrby.db and orrby.db-wal only, or a -shm removed by hand): the
// stopped list reads those changes, not the older main file alone (opened
// immutable, it would show every component as never added).
func TestStoppedListReadsAWALWithoutSHM(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root is refused this read (it would create a -shm owned by root)")
	}
	ctx := context.Background()
	src := filepath.Join(t.TempDir(), "orrby.db")
	db, err := sql.Open("sqlite", "file:"+src)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	db.SetMaxOpenConns(1)
	for _, q := range []string{
		`PRAGMA journal_mode=WAL`,
		`PRAGMA wal_autocheckpoint=0`,
		`CREATE TABLE addons (id TEXT PRIMARY KEY, state TEXT NOT NULL, added_at INTEGER NOT NULL DEFAULT 0)`,
		`INSERT INTO addons (id, state) VALUES ('sample', 'added')`,
	} {
		if _, err := db.ExecContext(ctx, q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	dst := filepath.Join(t.TempDir(), "orrby.db")
	for _, suffix := range []string{"", "-wal"} {
		b, err := os.ReadFile(src + suffix) //nolint:gosec // the test's own files
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(dst+suffix, b, 0o600); err != nil { //nolint:gosec // the test's own files
			t.Fatal(err)
		}
	}
	states, err := storedStates(ctx, dst)
	if err != nil || states["sample"].State != "added" {
		t.Fatalf("states = %v, %v; want sample added (from the -wal)", states, err)
	}
}
