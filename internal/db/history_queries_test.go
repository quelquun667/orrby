package db

import (
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/quelquun667/orrby/internal/db/store"
)

// historyStep runs the statements of one gesture, then dates the lines and
// old versions it wrote at `at` (the triggers date by unixepoch()).
func historyStep(t *testing.T, db *sql.DB, at int64, stmts ...string) {
	t.Helper()
	start := lastLineID(t, db)
	mustExec(t, db, stmts...)
	mustExec(t, db,
		fmt.Sprintf(`UPDATE node_history SET at = %d WHERE id > %d`, at, start),
		fmt.Sprintf(`UPDATE history_blobs SET released_at = %d WHERE released_at > 1000000000`, at))
}

// historyStory plays a week in space 1, folder D, one gesture per date:
//
//	100 D, a.txt (k1), b.txt (kb1) created   500 a2.txt moved to the root
//	200 a.txt renamed a2.txt                 600 b.txt to the trash
//	300 b.txt gets a new content (kb2)       700 c.txt deleted for good
//	400 c.txt created                        800 b.txt restored
//	900 a2.txt moved back into D             950 b.txt gets kb3
func historyStory(t *testing.T) (*sql.DB, *store.Queries) {
	t.Helper()
	db := historyBase(t)
	historyStep(t, db, 100,
		`INSERT INTO nodes (id, space_id, name, is_dir) VALUES ('D', 1, 'D', 1)`,
		`INSERT INTO nodes (id, space_id, parent_id, name, is_dir, size, object_key) VALUES
		    ('a', 1, 'D', 'a.txt', 0, 1, 'k1'), ('b', 1, 'D', 'b.txt', 0, 2, 'kb1')`)
	historyStep(t, db, 200, `UPDATE nodes SET name = 'a2.txt' WHERE id = 'a'`)
	historyStep(t, db, 300, `UPDATE nodes SET object_key = 'kb2', size = 3 WHERE id = 'b'`)
	historyStep(t, db, 400, `INSERT INTO nodes (id, space_id, parent_id, name, is_dir, size, object_key) VALUES ('c', 1, 'D', 'c.txt', 0, 4, 'kc')`)
	historyStep(t, db, 500, `UPDATE nodes SET parent_id = NULL WHERE id = 'a'`)
	historyStep(t, db, 600, `UPDATE nodes SET deleted_at = 600 WHERE id = 'b'`)
	historyStep(t, db, 700, `DELETE FROM nodes WHERE id = 'c'`)
	historyStep(t, db, 800, `UPDATE nodes SET deleted_at = NULL WHERE id = 'b'`)
	historyStep(t, db, 900, `UPDATE nodes SET parent_id = 'D' WHERE id = 'a'`)
	historyStep(t, db, 950, `UPDATE nodes SET object_key = 'kb3', size = 5 WHERE id = 'b'`)
	return db, store.New(db)
}

func describe(lines []store.NodeHistory) string {
	var out []string
	for _, l := range lines {
		out = append(out, l.Name+":"+l.ObjectKey.String)
	}
	return strings.Join(out, " ")
}

func TestHistoryChildrenAtRebuildsTheFolder(t *testing.T) {
	_, q := historyStory(t)
	D := sql.NullString{String: "D", Valid: true}
	for at, want := range map[int64]string{
		99:   "",
		100:  "a.txt:k1 b.txt:kb1",
		199:  "a.txt:k1 b.txt:kb1",
		250:  "a2.txt:k1 b.txt:kb1",
		300:  "a2.txt:k1 b.txt:kb2",
		450:  "a2.txt:k1 b.txt:kb2 c.txt:kc",
		550:  "b.txt:kb2 c.txt:kc",
		650:  "c.txt:kc",
		750:  "",
		800:  "b.txt:kb2",
		900:  "a2.txt:k1 b.txt:kb2",
		2000: "a2.txt:k1 b.txt:kb3",
	} {
		got, err := q.HistoryChildrenAt(t.Context(), store.HistoryChildrenAtParams{SpaceID: 1, ParentID: D, At: at})
		if err != nil {
			t.Fatal(err)
		}
		if describe(got) != want {
			t.Errorf("D at %d = %q, want %q", at, describe(got), want)
		}
	}
	for at, want := range map[int64]string{99: "", 100: "D:", 550: "D: a2.txt:k1", 900: "D:"} {
		got, err := q.HistoryRootAt(t.Context(), store.HistoryRootAtParams{SpaceID: 1, At: at})
		if err != nil {
			t.Fatal(err)
		}
		if describe(got) != want {
			t.Errorf("root at %d = %q, want %q", at, describe(got), want)
		}
	}
	// The other space has nothing.
	if got, _ := q.HistoryRootAt(t.Context(), store.HistoryRootAtParams{SpaceID: 2, At: 2000}); len(got) != 0 {
		t.Errorf("space 2 = %q, want nothing", describe(got))
	}

	c, err := q.HistoryNodeAt(t.Context(), store.HistoryNodeAtParams{NodeID: "c", At: 750})
	if err != nil || c.Kind != "gone" || c.Name != "c.txt" {
		t.Errorf("c at 750 = %+v, %v; want gone", c, err)
	}
	if _, err := q.HistoryNodeAt(t.Context(), store.HistoryNodeAtParams{NodeID: "c", At: 399}); !errors.Is(err, sql.ErrNoRows) {
		t.Errorf("c at 399: %v, want no rows", err)
	}
	all, err := q.HistorySpaceAt(t.Context(), store.HistorySpaceAtParams{SpaceID: 1, At: 650})
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, l := range all {
		names = append(names, fmt.Sprintf("%s:%s:%v", l.Name, l.ParentID.String, l.Trashed))
	}
	slices.Sort(names)
	if got := strings.Join(names, " "); got != "D::false a2.txt::false b.txt:D:true c.txt:D:false" {
		t.Errorf("space at 650 = %q", got)
	}
}

// Versions: the lines of a file, each saying whether its object is still
// kept; an object purged from history_blobs is not.
func TestHistoryNodeLinesAndVersions(t *testing.T) {
	db, q := historyStory(t)
	lines, err := q.HistoryNodeLines(t.Context(), "b")
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, l := range lines {
		got = append(got, fmt.Sprintf("%d:%s:%s:%d", l.At, l.Kind, l.ObjectKey.String, l.Kept))
	}
	if want := "100:create:kb1:1 300:content:kb2:1 600:trash:kb2:1 800:restore:kb2:1 950:content:kb3:1"; strings.Join(got, " ") != want {
		t.Errorf("lines of b = %q, want %q", strings.Join(got, " "), want)
	}
	if n, err := q.HistoryDeleteBlob(t.Context(), "kb1"); err != nil || n != 1 {
		t.Fatalf("HistoryDeleteBlob = %d, %v", n, err)
	}
	line, err := q.HistoryLine(t.Context(), store.HistoryLineParams{ID: lines[0].ID, NodeID: "b"})
	if err != nil || line.Kept != 0 || line.ObjectKey.String != "kb1" {
		t.Errorf("first line after its purge = %+v, %v; want kb1 not kept", line, err)
	}
	if _, err := q.HistoryLine(t.Context(), store.HistoryLineParams{ID: lines[0].ID, NodeID: "a"}); !errors.Is(err, sql.ErrNoRows) {
		t.Errorf("a line asked under another node: %v, want no rows", err)
	}
	_ = db
}

// Activity: the lines that change the listing of a folder or of the root,
// moves out included, the baseline left out.
func TestHistoryFolderAndRootChanges(t *testing.T) {
	db, q := historyStory(t)
	mustExec(t, db, `INSERT INTO node_history (node_id, space_id, at, kind, parent_id, name, is_dir, size, mime, created_at, modified_at, trashed, narrowed)
		VALUES ('z', 1, 50, 'baseline', 'D', 'z', 0, 0, '', 0, 0, 0, 0)`)
	D := sql.NullString{String: "D", Valid: true}
	folder, err := q.HistoryFolderChanges(t.Context(), store.HistoryFolderChangesParams{SpaceID: 1, FolderID: D, FromAt: 0, ToAt: 10000, MaxLines: 100})
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, l := range folder {
		got = append(got, fmt.Sprintf("%d:%s:%s", l.At, l.NodeID, l.Kind))
	}
	if want := "100:a:create 100:b:create 200:a:move 300:b:content 400:c:create 500:a:move 600:b:trash 700:c:gone 800:b:restore 900:a:move 950:b:content"; strings.Join(got, " ") != want {
		t.Errorf("changes of D = %q, want %q", strings.Join(got, " "), want)
	}
	folder, _ = q.HistoryFolderChanges(t.Context(), store.HistoryFolderChangesParams{SpaceID: 1, FolderID: D, FromAt: 300, ToAt: 600, MaxLines: 2})
	if len(folder) != 2 || folder[0].At != 300 || folder[1].At != 400 {
		t.Errorf("changes of D 300..600, 2 lines = %+v", folder)
	}
	root, err := q.HistoryRootChanges(t.Context(), store.HistoryRootChangesParams{SpaceID: 1, FromAt: 0, ToAt: 10000, MaxLines: 100})
	if err != nil {
		t.Fatal(err)
	}
	got = nil
	for _, l := range root {
		got = append(got, fmt.Sprintf("%d:%s:%s", l.At, l.NodeID, l.Kind))
	}
	if want := "100:D:create 500:a:move 900:a:move"; strings.Join(got, " ") != want {
		t.Errorf("changes of the root = %q, want %q", strings.Join(got, " "), want)
	}
}

// The purge moves the floor forward and compacts: every rebuild at the
// floor or after is the same as before, nothing before the floor is kept
// but the state at the floor, and a node gone at the floor leaves nothing.
func TestHistoryCompactLeavesNoHole(t *testing.T) {
	db, q := historyStory(t)
	snapshot := func(from int64) map[int64]string {
		out := map[int64]string{}
		for at := from; at <= 1000; at += 25 {
			all, err := q.HistorySpaceAt(t.Context(), store.HistorySpaceAtParams{SpaceID: 1, At: at})
			if err != nil {
				t.Fatal(err)
			}
			var s []string
			for _, l := range all {
				s = append(s, fmt.Sprintf("%s|%s|%s|%s|%d|%v", l.NodeID, l.Name, l.ParentID.String, l.ObjectKey.String, l.Size, l.Trashed))
			}
			slices.Sort(s)
			out[at] = strings.Join(s, ";")
		}
		return out
	}
	const floor = 725
	before := snapshot(floor)
	linesBefore := count(t, db, `SELECT count(*) FROM node_history`)

	if err := q.HistoryAdvanceFloor(t.Context(), store.HistoryAdvanceFloorParams{SpaceID: 1, FloorAt: floor}); err != nil {
		t.Fatal(err)
	}
	if err := q.HistoryAdvanceFloor(t.Context(), store.HistoryAdvanceFloorParams{SpaceID: 1, FloorAt: 10}); err != nil {
		t.Fatal(err)
	}
	if s, _ := q.HistorySpace(t.Context(), 1); s.FloorAt != floor {
		t.Errorf("floor = %d, want %d (never back)", s.FloorAt, floor)
	}
	// The purge forgets the old contents released before the floor first
	// (purgeAge); the one released at 950 is kept, and the first line that
	// names it (b at 300) stays with it.
	mustExec(t, db, fmt.Sprintf(`DELETE FROM history_blobs WHERE released_at < %d`, floor))
	var removed int64
	for {
		n, err := q.HistoryCompact(t.Context(), store.HistoryCompactParams{SpaceID: 1, FloorAt: floor, MaxRows: 2})
		if err != nil {
			t.Fatal(err)
		}
		if n == 0 {
			break
		}
		removed += n
	}
	after := snapshot(floor)
	for at, want := range before {
		if after[at] != want {
			t.Errorf("space at %d after the purge =\n%s\nwant\n%s", at, after[at], want)
		}
	}
	// Kept before the floor: one line each for D (100), a (500), b (600),
	// and b at 300, which names a version still kept; c, gone at 700,
	// leaves nothing. After: a 900, b 800 and 950.
	if got := queryStrings(t, db, `SELECT node_id || ':' || at FROM node_history WHERE space_id = 1 ORDER BY id`); strings.Join(got, " ") != "D:100 b:300 a:500 b:600 b:800 a:900 b:950" {
		t.Errorf("lines kept = %v", got)
	}
	if int64(linesBefore)-removed != int64(count(t, db, `SELECT count(*) FROM node_history`)) {
		t.Errorf("HistoryCompact counted %d removed lines, the table says %d", removed, linesBefore-count(t, db, `SELECT count(*) FROM node_history`))
	}
}

// Enable: a space starts once, gets its baseline; started again only after
// Disable, with the new floor. Settings are kept for the core.
func TestHistoryStartBaselineStop(t *testing.T) {
	db := openTest(t)
	q := store.New(db)
	mustExec(t, db,
		`INSERT INTO spaces (id, name, type) VALUES (1, 'Shared', 'managed')`,
		`INSERT INTO spaces (id, name, type, root_path) VALUES (3, 'Disk', 'mounted', '/mnt/disk')`,
		`INSERT INTO nodes (id, space_id, name, is_dir) VALUES ('d', 1, 'D', 1)`,
		`INSERT INTO nodes (id, space_id, parent_id, name, is_dir, size, object_key, deleted_at, inherit_acl) VALUES ('f', 1, 'd', 'f', 0, 2, 'k', 9, 0)`)
	ids, err := q.HistoryManagedSpaceIDs(t.Context())
	if err != nil || len(ids) != 1 || ids[0] != 1 {
		t.Fatalf("managed spaces = %v, %v; want [1]", ids, err)
	}
	if n, err := q.HistoryStartSpace(t.Context(), store.HistoryStartSpaceParams{SpaceID: 1, FloorAt: 1000}); err != nil || n != 1 {
		t.Fatalf("start = %d, %v; want 1", n, err)
	}
	if n, err := q.HistoryBaseline(t.Context(), store.HistoryBaselineParams{SpaceID: 1, At: 1000}); err != nil || n != 2 {
		t.Fatalf("baseline = %d, %v; want 2", n, err)
	}
	wantLines(t, "baseline", historyLines(t, db, 0), "d|baseline|-|-|D|-|0|0|0", "f|baseline|d|-|f|k|2|1|1")
	if n, _ := q.HistoryStartSpace(t.Context(), store.HistoryStartSpaceParams{SpaceID: 1, FloorAt: 2000}); n != 0 {
		t.Errorf("start while recording = %d, want 0", n)
	}
	if err := q.HistoryStopRecording(t.Context()); err != nil {
		t.Fatal(err)
	}
	if s, _ := q.HistorySpace(t.Context(), 1); s.Recording || s.FloorAt != 1000 {
		t.Errorf("stopped = %+v", s)
	}
	if n, _ := q.HistoryStartSpace(t.Context(), store.HistoryStartSpaceParams{SpaceID: 1, FloorAt: 3000}); n != 1 {
		t.Errorf("start after stop = %d, want 1", n)
	}
	if s, _ := q.HistorySpace(t.Context(), 1); !s.Recording || s.FloorAt != 3000 {
		t.Errorf("started again = %+v, want recording from 3000", s)
	}

	if _, err := q.HistorySettings(t.Context()); !errors.Is(err, sql.ErrNoRows) {
		t.Errorf("settings before Enable: %v, want no rows", err)
	}
	for _, s := range []store.HistorySetSettingsParams{{RetentionSeconds: 30 * 86400}, {RetentionSeconds: 7 * 86400, UnquotedMaxBytes: 5 << 30}} {
		if err := q.HistorySetSettings(t.Context(), s); err != nil {
			t.Fatal(err)
		}
	}
	if s, err := q.HistorySettings(t.Context()); err != nil || s.RetentionSeconds != 7*86400 || s.UnquotedMaxBytes != 5<<30 {
		t.Errorf("settings = %+v, %v", s, err)
	}
	if err := q.HistorySetSettings(t.Context(), store.HistorySetSettingsParams{RetentionSeconds: 3600}); err == nil {
		t.Error("a retention of one hour was accepted")
	}
}

// Usage, the caps and the counts read history_blobs and the owner's quota.
func TestHistoryUsageAndCounts(t *testing.T) {
	db := historyBase(t)
	q := store.New(db)
	mustExec(t, db, `INSERT INTO spaces (id, name, type) VALUES (5, 'Big', 'managed')`,
		`INSERT INTO history_spaces (space_id, recording, floor_at) VALUES (5, 1, 0)`)
	historyStep(t, db, 100, `INSERT INTO nodes (id, space_id, name, is_dir, size, object_key) VALUES
		('p', 1, 'p', 0, 10, 'p1'), ('s', 2, 's', 0, 20, 's1'), ('b', 5, 'b', 0, 300, 'b1')`)
	historyStep(t, db, 200, `UPDATE nodes SET object_key = 'p2' WHERE id = 'p'`, `UPDATE nodes SET object_key = 's2' WHERE id = 's'`)
	historyStep(t, db, 300, `UPDATE nodes SET object_key = 'b2' WHERE id = 'b'`, `UPDATE nodes SET object_key = 's3' WHERE id = 's'`)

	usage, err := q.HistoryUsage(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, u := range usage {
		got = append(got, fmt.Sprintf("%d:%d:%d:%d", u.SpaceID, u.Versions, u.Bytes, u.QuotaBytes.Int64))
	}
	if want := "1:1:10:1000000 2:2:40:0 3:0:0:0 5:1:300:0"; strings.Join(got, " ") != want {
		t.Errorf("usage = %q, want %q", strings.Join(got, " "), want)
	}
	unq, err := q.HistoryUnquotedSpacesBySize(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	got = nil
	for _, u := range unq {
		got = append(got, fmt.Sprintf("%d:%d:%d", u.SpaceID, u.Versions, u.Bytes))
	}
	if want := "5:1:300 2:2:40"; strings.Join(got, " ") != want {
		t.Errorf("unquoted spaces = %q, want %q (largest first, space 1 has a quota)", strings.Join(got, " "), want)
	}
	old, err := q.HistoryBlobsOldestInSpace(t.Context(), store.HistoryBlobsOldestInSpaceParams{SpaceID: 2, MaxRows: 1})
	if err != nil || len(old) != 1 || old[0].ObjectKey != "s1" || old[0].ReleasedAt != 200 {
		t.Errorf("oldest of space 2 = %+v, %v; want s1 at 200", old, err)
	}
	aged, err := q.HistoryBlobsReleasedBefore(t.Context(), store.HistoryBlobsReleasedBeforeParams{Before: 300, MaxRows: 10})
	if err != nil || len(aged) != 2 || aged[0].ObjectKey != "p1" || aged[1].ObjectKey != "s1" {
		t.Errorf("released before 300 = %+v, %v; want p1, s1", aged, err)
	}
	all, err := q.HistoryCountAll(t.Context())
	if err != nil || all.Versions != 4 || all.Bytes != 350 || all.Lines != 7 {
		t.Errorf("count all = %+v, %v; want 4 versions, 350 bytes, 7 lines", all, err)
	}
	some, err := q.HistoryCountNodes(t.Context(), []string{"s", "unknown"})
	if err != nil || some.Versions != 2 || some.Bytes != 40 || some.Lines != 3 {
		t.Errorf("count s = %+v, %v; want 2 versions, 40 bytes, 3 lines", some, err)
	}
}
