package space

import (
	"database/sql"
	"fmt"
	"math"
	"strings"
	"testing"
	"time"

	"github.com/quelquun667/orrby/internal/db/store"
)

// TestPutManyWritesWhatPutWrites: the items a scan adds in one statement
// (putMany) get the rows, the name index entries, the change feed rows (in
// the same order) and the preview jobs that put gives them one by one,
// including over a node already at the same path (the upsert) and with
// the extreme identities and dates.
func TestPutManyWritesWhatPutWrites(t *testing.T) {
	f := newMountFixture(t)
	other, err := f.q.CreateSpace(f.ctx, store.CreateSpaceParams{
		Name: "Other", Type: "mounted", RootPath: sql.NullString{String: f.root + "2", Valid: true},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := f.q.CreateMount(f.ctx, store.CreateMountParams{SpaceID: other.ID}); err != nil {
		t.Fatal(err)
	}
	at := time.Unix(1_700_000_000, 123_456_789)
	found := []Found{
		{Entry{Name: "Été 'quote\" \\ ✓.JPG", Size: 42, ModTime: at, ChangeTime: at.Add(time.Second),
			ID: FileID{Dev: 66306, Ino: 12}, BirthNS: at.Add(-time.Hour).UnixNano()}},
		{Entry{Name: "no birth.txt", Size: 0, ModTime: time.Unix(0, 0), ChangeTime: time.Unix(-1, 0),
			ID: FileID{Dev: math.MaxUint64, Ino: math.MaxUint64}}},
		{Entry{Name: "dir", Dir: true, Size: 4096, ModTime: at, ChangeTime: at,
			ID: FileID{Dev: 1 << 63, Ino: 1}, BirthNS: math.MaxInt64}},
		{Entry{Name: "kept birth.pdf", Size: math.MaxInt64, ModTime: at, ChangeTime: at, ID: FileID{Dev: 7, Ino: 8}}},
	}
	// An item already indexed at a path of the batch, with the same inode
	// (its birth time is kept) or another one.
	pre := []Found{
		{Entry{Name: "kept birth.pdf", Size: 1, ModTime: at, ChangeTime: at, ID: FileID{Dev: 7, Ino: 8}, BirthNS: 99}},
		{Entry{Name: "no birth.txt", Size: 1, ModTime: at, ChangeTime: at, ID: FileID{Dev: 7, Ino: 9}, BirthNS: 98}},
	}
	const now = 1_800_000_000
	for _, e := range pre {
		for _, sp := range []int64{f.spaceID, other.ID} {
			if _, err := put(f.ctx, f.q, sp, sql.NullString{}, e.Name, e, now-10); err != nil {
				t.Fatal(err)
			}
		}
	}
	for _, e := range found {
		if _, err := put(f.ctx, f.q, f.spaceID, sql.NullString{}, e.Name, e, now); err != nil {
			t.Fatal(err)
		}
	}
	if err := putMany(f.ctx, f.q, other.ID, sql.NullString{}, "", found, now); err != nil {
		t.Fatal(err)
	}

	dump := func(sp int64, query string) string {
		t.Helper()
		rows, err := f.db.QueryContext(f.ctx, query, sp)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = rows.Close() }()
		cols, err := rows.Columns()
		if err != nil {
			t.Fatal(err)
		}
		var b strings.Builder
		for rows.Next() {
			vals := make([]any, len(cols))
			ptrs := make([]any, len(cols))
			for i := range vals {
				ptrs[i] = &vals[i]
			}
			if err := rows.Scan(ptrs...); err != nil {
				t.Fatal(err)
			}
			for i, v := range vals {
				fmt.Fprintf(&b, "%s=%T:%v ", cols[i], v, v)
			}
			b.WriteString("\n")
		}
		if err := rows.Err(); err != nil {
			t.Fatal(err)
		}
		return b.String()
	}
	for _, query := range []string{
		`SELECT name, parent_id, is_dir, size, mime, rel_path, mtime, fs_dev, fs_ino, fs_mtime_ns, fs_ctime_ns,
		        fs_btime_ns, created_at, updated_at, deleted_at, thumb_state, sha256, object_key,
		        typeof(fs_dev), typeof(mtime), typeof(is_dir), typeof(mime), typeof(fs_btime_ns)
		 FROM nodes WHERE space_id = ? ORDER BY name`,
		`SELECT n.name, c.kind FROM node_changes c JOIN nodes n ON n.id = c.node_id WHERE c.space_id = ? ORDER BY c.seq`,
		`SELECT n.name, x.name FROM nodes n JOIN nodes_name_fts_rows r ON r.node_id = n.id
		 JOIN nodes_name_fts x ON x.rowid = r.fts_rowid WHERE n.space_id = ? ORDER BY n.name`,
		`SELECT n.name FROM preview_jobs j JOIN nodes n ON n.id = j.node_id WHERE n.space_id = ? ORDER BY n.name`,
	} {
		got, want := dump(other.ID, query), dump(f.spaceID, query)
		if got != want {
			t.Errorf("%s\nputMany wrote:\n%s\nput wrote:\n%s", query, got, want)
		}
		if want == "" {
			t.Errorf("%s: nothing written", query)
		}
	}
}
