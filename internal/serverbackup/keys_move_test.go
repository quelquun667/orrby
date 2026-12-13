package serverbackup

import (
	"context"
	"database/sql"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/quelquun667/orrby/internal/db"
	"github.com/quelquun667/orrby/internal/db/store"
	"github.com/quelquun667/orrby/internal/storage"
)

// The guard of the storage move's inventory: every table of KeyColumns (the
// objects a backup holds) is read by one of the move's StorageMoveMissing*
// queries (the objects it copies), by StorageMoveTotals (what it shows) and
// by StorageMoveUnnamedKeys (what it may leave behind). A key column added
// later, backed up but not copied, would lose its objects at the switch,
// then when the old storage is erased (1.10.0 review, CROIS M-2).
func TestKeyColumnsCoverTheMove(t *testing.T) {
	b, err := os.ReadFile(filepath.Join("..", "db", "queries", "storage_move.sql"))
	if err != nil {
		t.Fatal(err)
	}
	queries := map[string]string{}
	for _, part := range strings.Split(string(b), "-- name: ")[1:] {
		name, body, _ := strings.Cut(part, " ")
		queries[name] = body
	}
	reads := func(body, table string) bool {
		return regexp.MustCompile(`(?i)\bFROM\s+` + regexp.QuoteMeta(table) + `\b`).MatchString(body)
	}
	missing := 0
	for _, c := range KeyColumns {
		copied := false
		for name, body := range queries {
			if strings.HasPrefix(name, "StorageMoveMissing") && reads(body, c.Table) {
				missing++
				copied = true
				break
			}
		}
		if !copied {
			t.Errorf("%s.%s is backed up but no StorageMoveMissing* query reads it: the move would not copy its objects", c.Table, c.Column)
		}
		for _, q := range []string{"StorageMoveTotals", "StorageMoveUnnamedKeys"} {
			if body, ok := queries[q]; !ok {
				t.Fatalf("no query %s in storage_move.sql", q)
			} else if !reads(body, c.Table) {
				t.Errorf("%s.%s is backed up but %s does not read it", c.Table, c.Column, q)
			}
		}
	}
	if missing == 0 {
		t.Fatal("no StorageMoveMissing* query found")
	}
}

// TestStorageMoveTotalsCountEachKeyOnce fixes StorageMoveTotals by its
// effect, table by table of KeyColumns: a row with a new key adds one
// object and its size (a thumbnail has none: its bytes are counted at
// copy); a key in every table counts once, its size once, as the copy
// counts it (C7 of the 1.10.0 trial: 478 objects shown for 249 copied).
func TestStorageMoveTotalsCountEachKeyOnce(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()
	// Foreign keys off: the rows need no space nor account.
	dsn := "file:" + filepath.Join(dir, "orrby.db") + "?_txlock=immediate&_pragma=busy_timeout(5000)&_pragma=foreign_keys(0)"
	mig, err := sql.Open("sqlite", dsn)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Migrate(ctx, mig, filepath.Join(dir, "backups"), slog.New(slog.DiscardHandler)); err != nil {
		t.Fatal(err)
	}
	_ = mig.Close()
	sqlDB, err := sql.Open("sqlite", dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = sqlDB.Close() })
	q := store.New(sqlDB)
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := sqlDB.ExecContext(ctx, query, args...); err != nil {
			t.Fatalf("%s: %v", query, err)
		}
	}
	// One row naming key, of size bytes, for each table of objects.
	add := map[string]func(key string, size int64){
		"nodes": func(key string, size int64) {
			exec(`INSERT INTO nodes (id, space_id, name, is_dir, size, object_key) VALUES (?, 1, ?, 0, ?, ?)`,
				uuid.NewString(), uuid.NewString(), size, key)
		},
		"history_blobs": func(key string, size int64) {
			exec(`INSERT INTO history_blobs (object_key, node_id, space_id, size, released_at) VALUES (?, 'n', 1, ?, 0)`, key, size)
		},
		"addon_blobs": func(key string, size int64) {
			exec(`INSERT INTO addon_blobs (addon_id, key, owner_id, object_key, size, sha256, created_at) VALUES ('notes', ?, 1, ?, ?, ?, 0)`,
				uuid.NewString(), key, size, strings.Repeat("0", 64))
		},
		"node_events": func(key string, size int64) {
			exec(`INSERT INTO node_events (node_id, space_id, type, object_key, size) VALUES ('n', 1, 'update', ?, ?)`, key, size)
		},
		"thumbnails": func(key string, _ int64) {
			exec(`INSERT INTO thumbnails (node_id, size, object_key) VALUES (?, 256, ?)`, uuid.NewString(), key)
		},
	}
	totals := func() store.StorageMoveTotalsRow {
		t.Helper()
		tot, err := q.StorageMoveTotals(context.WithoutCancel(ctx))
		if err != nil {
			t.Fatal(err)
		}
		return tot
	}
	for _, c := range KeyColumns {
		ins, ok := add[c.Table]
		if !ok {
			t.Errorf("%s holds objects (KeyColumns), and this test cannot write a row of it: add it", c.Table)
			continue
		}
		before := totals()
		ins(storage.ThumbPrefix+uuid.NewString(), 7)
		bytes := int64(7)
		if c.Table == "thumbnails" {
			bytes = 0
		}
		if got := totals(); got.Objects != before.Objects+1 || got.Bytes != before.Bytes+bytes {
			t.Errorf("a new key in %s: totals %+v then %+v, want one object and %d bytes more", c.Table, before, got, bytes)
		}
	}
	before := totals()
	shared := storage.ThumbPrefix + uuid.NewString()
	for _, c := range KeyColumns {
		if ins, ok := add[c.Table]; ok {
			ins(shared, 9)
		}
	}
	if got := totals(); got.Objects != before.Objects+1 || got.Bytes != before.Bytes+9 {
		t.Errorf("a key in every table: totals %+v then %+v, want one object and 9 bytes more", before, got)
	}
}
