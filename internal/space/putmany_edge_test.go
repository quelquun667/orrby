package space

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/quelquun667/orrby/internal/db/store"
)

// otherMountedSpace adds a second mounted space at root to the fixture's
// database.
func otherMountedSpace(t *testing.T, f *mfix, root string) int64 {
	t.Helper()
	sp, err := f.q.CreateSpace(f.ctx, store.CreateSpaceParams{
		Name: "Other " + filepath.Base(root), Type: "mounted", RootPath: sql.NullString{String: root, Valid: true},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := f.q.CreateMount(f.ctx, store.CreateMountParams{SpaceID: sp.ID}); err != nil {
		t.Fatal(err)
	}
	return sp.ID
}

// dumpSpace prints, byte for byte, what a space's nodes left in nodes, the
// change feed (in its order), the name index and the preview jobs.
func dumpSpace(t *testing.T, f *mfix, sp int64) string {
	t.Helper()
	var b strings.Builder
	for _, query := range []string{
		`SELECT hex(name), hex(rel_path), is_dir, size, mime, mtime, fs_dev, fs_ino, fs_mtime_ns, fs_ctime_ns, fs_btime_ns,
		        typeof(name), typeof(rel_path), typeof(size), typeof(fs_btime_ns)
		 FROM nodes WHERE space_id = ? ORDER BY rel_path`,
		`SELECT hex(n.rel_path), c.kind FROM node_changes c JOIN nodes n ON n.id = c.node_id WHERE c.space_id = ? ORDER BY c.seq`,
		`SELECT hex(n.rel_path), hex(x.name) FROM nodes n JOIN nodes_name_fts_rows r ON r.node_id = n.id
		 JOIN nodes_name_fts x ON x.rowid = r.fts_rowid WHERE n.space_id = ? ORDER BY n.rel_path`,
		`SELECT hex(n.rel_path) FROM preview_jobs j JOIN nodes n ON n.id = j.node_id WHERE n.space_id = ? ORDER BY j.id`,
	} {
		rows, err := f.db.QueryContext(f.ctx, query, sp)
		if err != nil {
			t.Fatal(err)
		}
		cols, err := rows.Columns()
		if err != nil {
			t.Fatal(err)
		}
		for rows.Next() {
			vals := make([]any, len(cols))
			ptrs := make([]any, len(cols))
			for i := range vals {
				ptrs[i] = &vals[i]
			}
			if err := rows.Scan(ptrs...); err != nil {
				t.Fatal(err)
			}
			fmt.Fprintln(&b, vals...)
		}
		if err := rows.Err(); err != nil {
			t.Fatal(err)
		}
		_ = rows.Close()
		b.WriteString("--\n")
	}
	return b.String()
}

// TestPutManyMatchesPutOnHardBatches: putMany writes what put writes, byte
// for byte, for names JSON escapes or could read as something else, names
// that are not UTF-8 (JSON would turn their bytes into U+FFFD: a path that
// is not on the disk), the same path twice in one batch (the second one
// updates the first) and an empty batch.
func TestPutManyMatchesPutOnHardBatches(t *testing.T) {
	at := time.Unix(1_700_000_000, 5)
	item := func(name string, ino uint64) Found {
		return Found{Entry{Name: name, Size: int64(len(name)), ModTime: at, ChangeTime: at, ID: FileID{Dev: 3, Ino: ino}}}
	}
	var odd []Found
	for i, n := range []string{"ctl\x01\x1f\x7f", "nl\nline", "u2028  ", "\ufeffbom", "<>&\"'\\", `A`,
		"\U0010FFFF￿", "é", strings.Repeat("é", 127) + "x", "123", "true", "null", "1e5", "-0", "a b"} {
		odd = append(odd, item(n, uint64(i+1)))
	}
	for name, found := range map[string][]Found{
		"escaped":   odd,
		"not utf-8": {item("ok before", 1), item("bad\xffname", 2), item("sur\xed\xa0\x80rogate", 3), item("ok after", 4)},
		"same path": {item("same", 1), item("other", 2), item("same", 3)},
		"empty":     {},
	} {
		t.Run(name, func(t *testing.T) {
			f := newMountFixture(t)
			other := otherMountedSpace(t, f, f.root+"2")
			for _, e := range found {
				if _, err := put(f.ctx, f.q, f.spaceID, sql.NullString{}, e.Name, e, 100); err != nil {
					t.Fatal(err)
				}
			}
			if err := putMany(f.ctx, f.q, other, sql.NullString{}, "", found, 100); err != nil {
				t.Fatal(err)
			}
			if got, want := dumpSpace(t, f, other), dumpSpace(t, f, f.spaceID); got != want {
				t.Errorf("putMany wrote:\n%s\nput wrote:\n%s", got, want)
			}
		})
	}
}

// TestApplyKeepsNothingOfAFailedFolder: an item the database refuses in the
// middle of a folder's batch fails Apply, which keeps nothing of that
// transaction (neither the items before it nor what it forgot), and the
// next scan works.
func TestApplyKeepsNothingOfAFailedFolder(t *testing.T) {
	f := newMountFixture(t)
	f.write("keep.txt", "k")
	f.write("gone.txt", "g")
	f.full()
	gone := f.node("gone.txt")
	at := time.Unix(1_700_000_000, 5)
	err := f.idx.Apply(f.ctx, "", Diff{
		Gone: []Indexed{{NodeID: gone.ID, RelPath: "gone.txt"}},
		Added: []Found{
			{Entry{Name: "a.txt", ModTime: at, ChangeTime: at, ID: FileID{Dev: 1, Ino: 1}}},
			{Entry{Name: ".", ModTime: at, ChangeTime: at, ID: FileID{Dev: 1, Ino: 2}}}, // CHECK on nodes.name
			{Entry{Name: "b.txt", ModTime: at, ChangeTime: at, ID: FileID{Dev: 1, Ino: 3}}},
		},
	})
	if err == nil {
		t.Fatal("Apply took a name the database refuses")
	}
	if f.node("gone.txt").ID != gone.ID || f.node("a.txt").ID != "" || f.node("b.txt").ID != "" {
		t.Fatal("Apply kept part of a failed transaction")
	}
	f.write("c.txt", "c")
	f.full()
	if f.node("c.txt").ID == "" || f.node("gone.txt").ID != gone.ID {
		t.Fatal("the scan after a failed Apply did not index the folder")
	}
}

// TestTxStmtsClosesItsStatementsWithTheTransaction: the statements txStmts
// prepared are closed when their transaction ends, committed or rolled
// back, after an error too: none is left open over many scans.
func TestTxStmtsClosesItsStatementsWithTheTransaction(t *testing.T) {
	f := newMountFixture(t)
	var kept []*sql.Stmt
	for i := range 200 {
		tx, err := f.db.BeginTx(f.ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		c := newTxStmts(tx)
		q := store.New(c)
		if _, err := q.MountIndexCount(f.ctx, f.spaceID); err != nil {
			t.Fatal(err)
		}
		if err := putMany(f.ctx, q, f.spaceID, sql.NullString{}, "", []Found{{Entry{Name: "."}}}, 1); err == nil {
			t.Fatal("putMany took a name the database refuses")
		}
		for _, s := range c.stmts {
			kept = append(kept, s)
		}
		if i%2 == 0 {
			err = tx.Rollback()
		} else {
			err = tx.Commit() // after a failed statement: SQLite still commits the rest
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	if len(kept) < 400 {
		t.Fatalf("%d statements prepared, want 2 per transaction", len(kept))
	}
	for _, s := range kept {
		if _, err := s.ExecContext(f.ctx); err == nil || !strings.Contains(err.Error(), "statement is closed") {
			t.Fatalf("a statement outlived its transaction: %v", err)
		}
	}
}

// TestScansOfTwoSpacesAtOnce: two spaces scanned at the same time, each in
// its own transactions and statements, index all of their files.
func TestScansOfTwoSpacesAtOnce(t *testing.T) {
	f := newMountFixture(t)
	root2 := filepath.Join(f.mounts, "disk2")
	for i := range 300 {
		f.write(fmt.Sprintf("d%d/f%03d", i%7, i), "x")
		p := filepath.Join(root2, fmt.Sprintf("e%d", i%5), fmt.Sprintf("g%03d", i))
		if err := os.MkdirAll(filepath.Dir(p), 0o750); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("y"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	other := otherMountedSpace(t, f, root2)
	sp2, err := OpenMounted(MountConfig{SpaceID: other, Root: root2, MountsDir: f.mounts, DataDir: f.data})
	if err != nil {
		t.Fatal(err)
	}
	scanners := []*Scanner{f.sc, NewScanner(sp2, NewStoreIndex(f.db, other))}
	for round := range 3 {
		var wg sync.WaitGroup
		errs := make([]error, len(scanners))
		for i, sc := range scanners {
			wg.Go(func() { errs[i] = sc.RunFull(context.Background(), false) })
		}
		wg.Wait()
		for i, err := range errs {
			if err != nil {
				t.Fatalf("round %d, space %d: %v", round, i, err)
			}
		}
	}
	for sp, want := range map[int64]int64{f.spaceID: 300 + 7, other: 300 + 5} {
		if n, err := f.q.MountIndexCount(f.ctx, sp); err != nil || n != want {
			t.Fatalf("space %d: %d nodes (%v), want %d", sp, n, err, want)
		}
	}
}
