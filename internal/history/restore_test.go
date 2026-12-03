package history

// The restore (B3). Gestures go through the real triggers on space 5
// (followed, floor 1000), dated by hand after each one (stamp); the reader's
// clock is 5000, so a restore is dated 5000.

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/quelquun667/orrby/internal/addon"
	"github.com/quelquun667/orrby/internal/db/store"
	"github.com/quelquun667/orrby/internal/storage"
)

func (s shortKeys) Stat(ctx context.Context, key string) (storage.Info, error) {
	return s.Storage.Stat(ctx, storeKey(key))
}

const (
	zD  = "00000000-0000-4000-8000-000000000301"
	zA  = "00000000-0000-4000-8000-000000000302"
	zB  = "00000000-0000-4000-8000-000000000303"
	zS  = "00000000-0000-4000-8000-000000000304"
	zC  = "00000000-0000-4000-8000-000000000305"
	zM  = "00000000-0000-4000-8000-000000000306"
	zN  = "00000000-0000-4000-8000-000000000307"
	zG  = "00000000-0000-4000-8000-000000000308"
	zE  = "00000000-0000-4000-8000-000000000309"
	zH  = "00000000-0000-4000-8000-000000000310"
	zH1 = "00000000-0000-4000-8000-000000000311"
	zH2 = "00000000-0000-4000-8000-000000000312"
	zR  = "00000000-0000-4000-8000-000000000313"
	zR1 = "00000000-0000-4000-8000-000000000314"
	zR2 = "00000000-0000-4000-8000-000000000315"
	zZ  = "00000000-0000-4000-8000-000000000316"
	zQ  = "00000000-0000-4000-8000-000000000317"
	zW  = "00000000-0000-4000-8000-000000000318"
	zX  = "00000000-0000-4000-8000-000000000319"
	zY  = "00000000-0000-4000-8000-000000000320"
)

// writable gives sam "write" at the root of space 5.
func writable(f *fixture) {
	f.exec(`UPDATE acl_entries SET level = 'write' WHERE space_id = 5 AND node_id IS NULL`)
}

func acl(id, level string) string {
	return `INSERT INTO acl_entries (space_id, node_id, principal_type, principal_id, level) VALUES (5, '` + id + `', 'user', 2, '` + level + `')`
}

// restoreAt runs the dry run, then the restore with its fingerprint.
func restoreAt(t *testing.T, f *fixture, viewer addon.UserID, req addon.RestoreRequest) (addon.RestorePlan, addon.RestoreResult, error) {
	t.Helper()
	req.DryRun = true
	dry, err := f.r.Restore(t.Context(), viewer, req)
	if err != nil {
		return addon.RestorePlan{}, addon.RestoreResult{}, err
	}
	req.DryRun, req.Expect = false, dry.Plan.Fingerprint
	res, err := f.r.Restore(t.Context(), viewer, req)
	return dry.Plan, res, err
}

func counts(p addon.RestorePlan) string {
	var sk []string
	for _, s := range p.Skipped {
		sk = append(sk, s.Name+":"+string(s.Reason))
	}
	return fmt.Sprintf("r%d c%d m%d t%d b%d [%s]", p.Restored, p.Changed, p.Moved, p.Trashed, p.BroughtBack, strings.Join(sk, ","))
}

// tree lists the nodes of space 5 today: path, size, key, trashed.
func tree(f *fixture) string {
	rows, err := f.db.QueryContext(f.t.Context(), `WITH RECURSIVE p(id, path) AS (
		SELECT id, name FROM nodes WHERE space_id = 5 AND parent_id IS NULL
		UNION ALL SELECT n.id, p.path || '/' || n.name FROM nodes n JOIN p ON n.parent_id = p.id)
		SELECT p.path, n.size, coalesce(n.object_key, ''), n.deleted_at IS NOT NULL FROM p JOIN nodes n ON n.id = p.id ORDER BY p.path`)
	if err != nil {
		f.t.Fatal(err)
	}
	defer func() { _ = rows.Close() }()
	var out []string
	for rows.Next() {
		var path, key string
		var size int64
		var trashed bool
		if err := rows.Scan(&path, &size, &key, &trashed); err != nil {
			f.t.Fatal(err)
		}
		s := fmt.Sprintf("%s/%d/%s", path, size, key)
		if trashed {
			s += "/T"
		}
		out = append(out, s)
	}
	return strings.Join(out, ",")
}

func (f *fixture) count(query string) int64 {
	f.t.Helper()
	var n int64
	if err := f.db.QueryRowContext(f.t.Context(), query).Scan(&n); err != nil {
		f.t.Fatalf("%s: %v", query, err)
	}
	return n
}

// folderGestures plays every kind of gesture on D after 1150.
func folderGestures(f *fixture) {
	writable(f)
	f.gesture(1100,
		revNode(zD, "", "D", true, "", 0, 1100),
		revNode(zA, zD, "a.txt", false, "ka", 10, 1100),
		revNode(zB, zD, "b.txt", false, "kb", 5, 1100),
		revNode(zS, zD, "S", true, "", 0, 1100),
		revNode(zC, zS, "c.txt", false, "kc", 1, 1100),
		revNode(zG, zD, "G", true, "", 0, 1100),
		revNode(zE, zD, "e.txt", false, "ke", 4, 1100),
		revNode(zM, "", "m.txt", false, "km", 1, 1100))
	f.gesture(1200, upd(zA, `object_key = 'ka2', size = 20, updated_at = 1200`))
	f.gesture(1300, upd(zB, `name = 'b2.txt'`))
	f.gesture(1400, upd(zC, `parent_id = NULL`))
	f.gesture(1500, upd(zM, `parent_id = '`+zD+`'`))
	f.gesture(1600, revNode(zN, zD, "new.txt", false, "kn", 2, 1600))
	f.gesture(1620, upd(zN, `deleted_at = 1620, trash_batch = 'b7'`))
	f.gesture(1640, upd(zN, `deleted_at = NULL, trash_batch = NULL`))
	f.gesture(1700, upd(zS, `deleted_at = 1700, trash_batch = 'b8'`))
	f.gesture(1800, `DELETE FROM nodes WHERE id = '`+zG+`'`)
	f.gesture(1850, `DELETE FROM nodes WHERE id = '`+zE+`'`)
}

// chunked makes f's restores apply n changes per write transaction, with no
// pause between two.
func chunked(f *fixture, n int) {
	f.r.chunk, f.r.pause = n, 0
}

func TestRestoreFolderAfterGestures(t *testing.T) {
	// In one chunk, and one change per chunk: the same result.
	for _, size := range []int{restoreChunk, 1} {
		t.Run(fmt.Sprint(size), func(t *testing.T) { restoreFolderAfterGestures(t, size) })
	}
}

func restoreFolderAfterGestures(t *testing.T, size int) {
	f := newFixture(t)
	chunked(f, size)
	folderGestures(f)
	before := tree(f)
	lastID := f.count(`SELECT max(id) FROM node_history`)
	plan, res, err := restoreAt(t, f, samID, addon.RestoreRequest{NodeID: zD, At: at(1150)})
	if err != nil {
		t.Fatal(err)
	}
	// S out of the trash and G created again; a.txt's content; b2.txt
	// renamed; c.txt brought back from the root; m.txt and new.txt to the
	// trash; e.txt's content went with it.
	if got, want := counts(plan), "r2 c1 m1 t2 b1 [e.txt:content_gone]"; got != want {
		t.Errorf("plan %s, want %s", got, want)
	}
	if res.At.Unix() != 5000 || res.Node == nil || res.Node.ID != zD || res.Node.ChildCount != 4 {
		t.Errorf("result: at %v node %+v", res.At, res.Node)
	}
	// c.txt came from the root: Undo restores the space root.
	if res.Done != 7 || res.Remaining != 0 || res.UndoNodeID != "" || res.UndoSpaceID != 5 {
		t.Errorf("done %d remaining %d undo %q %d", res.Done, res.Remaining, res.UndoNodeID, res.UndoSpaceID)
	}
	want := "D/0/,D/G/0/,D/S/0/,D/S/c.txt/1/kc,D/a.txt/10/ka,D/b.txt/5/kb,D/m.txt/1/km/T,D/new.txt/2/kn/T"
	if got := tree(f); got != want {
		t.Errorf("tree after:\n%s\nwant\n%s", got, want)
	}
	// The listing at the restore's date is the listing of then.
	thenL, _ := f.r.Children(t.Context(), samID, 5, zD, at(1150))
	nowL, _ := f.r.Children(t.Context(), samID, 5, zD, res.At)
	only := func(items []addon.HistoryItem) (out []string) {
		for _, it := range items {
			out = append(out, it.Name)
		}
		return out
	}
	// The listing at the restore's date is the listing of then, but e.txt.
	if got := strings.Join(only(nowL.Items), ","); got != "G,S,a.txt,b.txt" || len(thenL.Items) != 5 {
		t.Errorf("then %s, after %s", names(thenL.Items), got)
	}
	// One instant for every line of the restore; ka2 kept as an old version
	// of a.txt, ka no longer one; one trash batch.
	if n := f.count(fmt.Sprintf(`SELECT count(DISTINCT at) FROM node_history WHERE id > %d AND at = 5000`, lastID)); n != 1 {
		t.Errorf("instants: %d", n)
	}
	if n := f.count(fmt.Sprintf(`SELECT count(*) FROM node_history WHERE id > %d AND at <> 5000`, lastID)); n != 0 {
		t.Errorf("%d lines not at the restore's date", n)
	}
	if n := f.count(`SELECT count(*) FROM history_blobs WHERE object_key = 'ka2' AND node_id = '` + zA + `' AND released_at = 5000`); n != 1 {
		t.Error("ka2 is not an old version of a.txt")
	}
	if n := f.count(`SELECT count(*) FROM history_blobs WHERE object_key = 'ka'`); n != 0 {
		t.Error("ka is still an old version")
	}
	if n := f.count(`SELECT count(DISTINCT trash_batch || '/' || deleted_at) FROM nodes WHERE id IN ('` + zM + `', '` + zN + `')`); n != 1 {
		t.Errorf("trash batches: %d", n)
	}
	if n := f.count(`SELECT count(*) FROM node_events WHERE at = 5000 AND user_id = 2`); n < 7 {
		t.Errorf("events: %d", n)
	}
	// Restoring the space to the instant before undoes it (G, created by
	// the restore, goes to the trash). Restoring D alone would not take
	// c.txt back to the root: it is not under D then.
	if _, _, err := restoreAt(t, f, samID, addon.RestoreRequest{SpaceID: res.UndoSpaceID, At: at(4999)}); err != nil {
		t.Fatal(err)
	}
	if got := strings.ReplaceAll(tree(f), "D/G/0//T,", ""); got != before {
		t.Errorf("undo:\n%s\nbefore\n%s", got, before)
	}
}

func TestRestoreNameConflicts(t *testing.T) {
	// The swap goes through a temporary name across two chunks too.
	for _, size := range []int{restoreChunk, 1} {
		t.Run(fmt.Sprint(size), func(t *testing.T) { restoreNameConflicts(t, size) })
	}
}

func restoreNameConflicts(t *testing.T, size int) {
	f := newFixture(t)
	chunked(f, size)
	writable(f)
	f.gesture(1100,
		revNode(zD, "", "D", true, "", 0, 1100),
		revNode(zA, zD, "a.txt", false, "ka", 1, 1100),
		revNode(zB, zD, "b.txt", false, "kb", 1, 1100),
		revNode(zX, zD, "x.txt", false, "kx", 1, 1100))
	// a and b swap names; x is renamed and a hidden x.txt takes its name;
	// D is renamed and a hidden D takes its name at the root.
	f.gesture(1200, upd(zA, `name = 'tmp'`), upd(zB, `name = 'a.txt'`), upd(zA, `name = 'b.txt'`),
		upd(zX, `name = 'y.txt'`), upd(zD, `name = 'D-old'`))
	f.gesture(1300, revNode(zH, zD, "x.txt", false, "kh", 1, 1300), revNode(zW, "", "D", true, "", 0, 1300),
		upd(zH, `inherit_acl = 0, hidden_without_access = 1`), upd(zW, `inherit_acl = 0, hidden_without_access = 1`))
	plan, res, err := restoreAt(t, f, samID, addon.RestoreRequest{NodeID: zD, At: at(1150)})
	if err != nil {
		t.Fatal(err)
	}
	if got := counts(plan); got != "r0 c0 m4 t0 b0 []" {
		t.Errorf("plan %s", got)
	}
	want := "D/0/,D (2)/0/,D (2)/a.txt/1/ka,D (2)/b.txt/1/kb,D (2)/x (2).txt/1/kx,D (2)/x.txt/1/kh"
	if got := tree(f); got != want {
		t.Errorf("tree:\n%s\nwant\n%s", got, want)
	}
	if res.Node == nil || res.Node.Name != "D (2)" {
		t.Errorf("node %+v", res.Node)
	}
}

func TestRestoreParentGone(t *testing.T) {
	f := newFixture(t)
	writable(f)
	f.gesture(1100, revNode(zD, "", "D", true, "", 0, 1100), revNode(zA, zD, "a.txt", false, "ka", 1, 1100),
		revNode(zS, "", "S", true, "", 0, 1100), revNode(zB, zS, "b.txt", false, "kb", 1, 1100))
	// a.txt goes to the root, then D is deleted for good; S goes to the
	// trash with b.txt in it.
	f.gesture(1200, upd(zA, `parent_id = NULL, name = 'a2.txt'`))
	f.gesture(1300, `DELETE FROM nodes WHERE id = '`+zD+`'`, upd(zS, `deleted_at = 1300, trash_batch = 'b1'`),
		upd(zB, `deleted_at = 1300, trash_batch = 'b1'`))
	plan, _, err := restoreAt(t, f, samID, addon.RestoreRequest{NodeID: zA, At: at(1150)})
	if err != nil || counts(plan) != "r0 c0 m1 t0 b0 []" {
		t.Fatalf("a.txt: %v %s", err, counts(plan))
	}
	plan, res, err := restoreAt(t, f, samID, addon.RestoreRequest{NodeID: zB, At: at(1150)})
	if err != nil || counts(plan) != "r1 c0 m0 t0 b0 []" || res.Node.ParentID != "" {
		t.Fatalf("b.txt: %v %s %+v", err, counts(plan), res.Node)
	}
	if got := tree(f); got != "S/0//T,a.txt/1/ka,b.txt/1/kb" {
		t.Errorf("tree %s", got)
	}
}

func TestRestorePlanChanged(t *testing.T) {
	f := newFixture(t)
	folderGestures(f)
	dry, err := f.r.Restore(t.Context(), samID, addon.RestoreRequest{NodeID: zD, At: at(1150), DryRun: true})
	if err != nil {
		t.Fatal(err)
	}
	again, _ := f.r.Restore(t.Context(), samID, addon.RestoreRequest{NodeID: zD, At: at(1150), DryRun: true})
	if again.Plan.Fingerprint != dry.Plan.Fingerprint || dry.Plan.Fingerprint == "" {
		t.Fatal("the fingerprint is not stable")
	}
	f.gesture(2000, upd(zB, `name = 'b3.txt'`))
	before := tree(f)
	_, err = f.r.Restore(t.Context(), samID, addon.RestoreRequest{NodeID: zD, At: at(1150), Expect: dry.Plan.Fingerprint})
	if !errors.Is(err, addon.ErrPlanChanged) {
		t.Fatalf("err %v", err)
	}
	if _, err := f.r.Restore(t.Context(), samID, addon.RestoreRequest{NodeID: zD, At: at(1150), Expect: "x"}); !errors.Is(err, addon.ErrPlanChanged) {
		t.Fatalf("made-up expect: %v", err)
	}
	if tree(f) != before {
		t.Error("a refused restore changed the tree")
	}
	if _, err := f.r.Restore(t.Context(), samID, addon.RestoreRequest{NodeID: zD, At: at(1150)}); !errors.Is(err, addon.ErrInvalidRequest) {
		t.Errorf("no expect: %v", err)
	}
}

// TestRestoreCutThenRunAgain cuts a restore half way (a trigger refuses one
// rename, one change per chunk): what was done stays, the rest is told as
// remaining, and running the same restore again gives the tree a restore
// in one go gives.
func TestRestoreCutThenRunAgain(t *testing.T) {
	whole := newFixture(t)
	folderGestures(whole)
	if _, _, err := restoreAt(t, whole, samID, addon.RestoreRequest{NodeID: zD, At: at(1150)}); err != nil {
		t.Fatal(err)
	}
	f := newFixture(t)
	chunked(f, 1)
	folderGestures(f)
	before := tree(f)
	f.exec(`CREATE TRIGGER boom BEFORE UPDATE OF name ON nodes WHEN NEW.name = 'b.txt' BEGIN SELECT RAISE(ABORT, 'boom'); END`)
	plan, res, err := restoreAt(t, f, samID, addon.RestoreRequest{NodeID: zD, At: at(1150)})
	if err != nil {
		t.Fatal(err)
	}
	cut := tree(f)
	total := plan.Restored + plan.Changed + plan.Moved + plan.Trashed + plan.BroughtBack
	if res.Done == 0 || res.Remaining == 0 || res.Done+res.Remaining != total || cut == before || cut == tree(whole) {
		t.Fatalf("cut: done %d remaining %d of %d\n%s", res.Done, res.Remaining, total, cut)
	}
	f.exec(`DROP TRIGGER boom`)
	again, res, err := restoreAt(t, f, samID, addon.RestoreRequest{NodeID: zD, At: at(1150)})
	if err != nil || res.Remaining != 0 || res.Done != res.Remaining+again.Restored+again.Changed+again.Moved+again.Trashed+again.BroughtBack {
		t.Fatalf("again: %v %+v", err, res)
	}
	if got, want := tree(f), tree(whole); got != want {
		t.Errorf("cut then run again:\n%s\nin one go\n%s", got, want)
	}
	// Once more: nothing left to do.
	plan, res, err = restoreAt(t, f, samID, addon.RestoreRequest{NodeID: zD, At: at(1150)})
	if err != nil || res.Done != 0 || counts(plan) != "r0 c0 m0 t0 b0 [e.txt:content_gone]" {
		t.Errorf("third: %v %s %+v", err, counts(plan), res)
	}
}

// TestRestoreChunkReadsItsItemsAgain changes the tree between two chunks:
// each chunk applies its items as they are now. a.txt deleted for good is
// remaining; b.txt renamed again still gets its name of then.
func TestRestoreChunkReadsItsItemsAgain(t *testing.T) {
	f := newFixture(t)
	chunked(f, 1)
	folderGestures(f)
	restoreChunkDone = func(n int) {
		if n == 1 {
			f.exec(`DELETE FROM nodes WHERE id = '`+zA+`'`, upd(zB, `name = 'b9.txt'`))
		}
	}
	t.Cleanup(func() { restoreChunkDone = nil })
	_, res, err := restoreAt(t, f, samID, addon.RestoreRequest{NodeID: zD, At: at(1150)})
	if err != nil {
		t.Fatal(err)
	}
	if res.Done != 6 || res.Remaining != 1 {
		t.Errorf("done %d remaining %d", res.Done, res.Remaining)
	}
	want := "D/0/,D/G/0/,D/S/0/,D/S/c.txt/1/kc,D/b.txt/5/kb,D/m.txt/1/km/T,D/new.txt/2/kn/T"
	if got := tree(f); got != want {
		t.Errorf("tree:\n%s\nwant\n%s", got, want)
	}
}

// TestRestoreUndoBringsBack: a restore of D that brought q.txt back from Z
// names their folder P for Undo; restoring P to At - 1 sends q.txt back.
func TestRestoreUndoBringsBack(t *testing.T) {
	f := newFixture(t)
	writable(f)
	f.gesture(1100, revNode(zR, "", "P", true, "", 0, 1100), revNode(zD, zR, "D", true, "", 0, 1100),
		revNode(zZ, zR, "Z", true, "", 0, 1100), revNode(zQ, zD, "q.txt", false, "kq", 1, 1100))
	f.gesture(1200, upd(zQ, `parent_id = '`+zZ+`'`))
	before := tree(f)
	_, res, err := restoreAt(t, f, samID, addon.RestoreRequest{NodeID: zD, At: at(1150)})
	if err != nil || res.UndoNodeID != zR || tree(f) != "P/0/,P/D/0/,P/D/q.txt/1/kq,P/Z/0/" {
		t.Fatalf("%v undo %q tree %s", err, res.UndoNodeID, tree(f))
	}
	if _, _, err := restoreAt(t, f, samID, addon.RestoreRequest{NodeID: res.UndoNodeID, At: res.At.Add(-time.Second)}); err != nil {
		t.Fatal(err)
	}
	if got := tree(f); got != before {
		t.Errorf("undo:\n%s\nbefore\n%s", got, before)
	}
	// Without anything brought back, Undo is the target itself.
	f.gesture(5100, upd(zQ, `name = 'q2.txt'`))
	_, res, err = restoreAt(t, f, samID, addon.RestoreRequest{NodeID: zQ, At: at(5050)})
	if err != nil || res.UndoNodeID != zQ {
		t.Errorf("%v undo %q", err, res.UndoNodeID)
	}
}

// TestRestoreSkipsFolderHoldingTarget: A was in T; T was moved into A. A
// cannot go back under T: it stays, listed holds_target.
func TestRestoreSkipsFolderHoldingTarget(t *testing.T) {
	f := newFixture(t)
	writable(f)
	f.gesture(1100, revNode(zD, "", "T", true, "", 0, 1100), revNode(zS, zD, "A", true, "", 0, 1100))
	f.gesture(1200, upd(zS, `parent_id = NULL`))
	f.gesture(1300, upd(zD, `parent_id = '`+zS+`'`))
	plan, _, err := restoreAt(t, f, samID, addon.RestoreRequest{NodeID: zD, At: at(1150)})
	if err != nil || counts(plan) != "r0 c0 m1 t0 b0 [A:holds_target]" {
		t.Fatalf("%v %s", err, counts(plan))
	}
	if got := tree(f); got != "A/0/,T/0/" {
		t.Errorf("tree %s", got)
	}
}

// TestRestoreTooDeep: a folder brought back that would go past the
// explorer's 64 levels with what it holds today stays, listed too_deep.
func TestRestoreTooDeep(t *testing.T) {
	f := newFixture(t)
	writable(f)
	// D (level 1) holds a chain of 62 folders; X at level 64 in the last.
	f.gesture(1100, revNode(zD, "", "D", true, "", 0, 1100),
		`WITH RECURSIVE s(i) AS (SELECT 1 UNION ALL SELECT i + 1 FROM s WHERE i < 62)
		 INSERT INTO nodes (id, space_id, parent_id, name, is_dir, created_at, updated_at)
		 SELECT printf('60000000-0000-4000-8000-%012d', i), 5,
		        CASE i WHEN 1 THEN '`+zD+`' ELSE printf('60000000-0000-4000-8000-%012d', i - 1) END, 'c', 1, 1100, 1100 FROM s`,
		revNode(zX, "60000000-0000-4000-8000-000000000062", "X", true, "", 0, 1100))
	// X goes to the root and gets a folder Y.
	f.gesture(1200, upd(zX, `parent_id = NULL`), revNode(zY, zX, "Y", true, "", 0, 1200))
	plan, _, err := restoreAt(t, f, samID, addon.RestoreRequest{NodeID: zD, At: at(1150)})
	if err != nil || counts(plan) != "r0 c0 m0 t0 b0 [X:too_deep]" {
		t.Fatalf("%v %s", err, counts(plan))
	}
	// Without Y, it fits: level 64.
	f.exec(`DELETE FROM nodes WHERE id = '` + zY + `'`)
	plan, _, err = restoreAt(t, f, samID, addon.RestoreRequest{NodeID: zD, At: at(1150)})
	if err != nil || counts(plan) != "r0 c0 m0 t0 b1 []" {
		t.Fatalf("%v %s", err, counts(plan))
	}
}

func TestRestoreTooLarge(t *testing.T) {
	f := newFixture(t)
	writable(f)
	f.gesture(1100, revNode(zD, "", "D", true, "", 0, 1100))
	fill := func(from, to int) {
		f.gesture(1200, fmt.Sprintf(`WITH RECURSIVE s(i) AS (SELECT %d UNION ALL SELECT i + 1 FROM s WHERE i < %d)
			INSERT INTO nodes (id, space_id, parent_id, name, is_dir, size, mime, object_key, created_at, updated_at)
			SELECT printf('50000000-0000-4000-8000-%%012d', i), 5, '%s', printf('f%%05d', i), 0, 1, 'text/plain', printf('kf%%d', i), 1200, 1200 FROM s`,
			from, to, zD))
	}
	fill(1, addon.MaxRestoreChanges)
	dry, err := f.r.Restore(t.Context(), samID, addon.RestoreRequest{NodeID: zD, At: at(1150), DryRun: true})
	if err != nil || dry.Plan.Trashed != addon.MaxRestoreChanges {
		t.Fatalf("at the cap: %v %d", err, dry.Plan.Trashed)
	}
	fill(addon.MaxRestoreChanges+1, addon.MaxRestoreChanges+1)
	if _, err := f.r.Restore(t.Context(), samID, addon.RestoreRequest{NodeID: zD, At: at(1150), DryRun: true}); !errors.Is(err, addon.ErrRestoreTooLarge) {
		t.Fatalf("past the cap, dry run: %v", err)
	}
	var fp string
	if err := f.r.readTx(t.Context(), func(q *store.Queries) error {
		p, err := person(t.Context(), q, samID)
		if err != nil {
			return err
		}
		pl, err := planRestore(t.Context(), q, p, zD, 0, 1150)
		fp = pl.plan.Fingerprint
		return err
	}); err != nil {
		t.Fatal(err)
	}
	_, err = f.r.Restore(t.Context(), samID, addon.RestoreRequest{NodeID: zD, At: at(1150), Expect: fp})
	if !errors.Is(err, addon.ErrRestoreTooLarge) || f.count(`SELECT count(*) FROM nodes WHERE deleted_at IS NOT NULL AND space_id = 5`) != 0 {
		t.Fatalf("past the cap: %v", err)
	}
}

func TestRestoreRights(t *testing.T) {
	f := newFixture(t)
	ctx := t.Context()
	// sam reads space 2: no restore there.
	if _, err := f.r.Restore(ctx, samID, addon.RestoreRequest{NodeID: idA, At: at(1500), DryRun: true}); !errors.Is(err, addon.ErrForbidden) {
		t.Errorf("reader: %v", err)
	}
	if _, err := f.r.Restore(ctx, samID, addon.RestoreRequest{SpaceID: 2, At: at(1500), DryRun: true}); !errors.Is(err, addon.ErrForbidden) {
		t.Errorf("reader, root: %v", err)
	}
	// An administrator never acts in another person's personal space.
	if _, err := f.r.Restore(ctx, admID, addon.RestoreRequest{NodeID: idP, At: at(1500), DryRun: true}); !errors.Is(err, addon.ErrNotFound) {
		t.Errorf("admin, personal folder: %v", err)
	}
	if _, err := f.r.Restore(ctx, admID, addon.RestoreRequest{SpaceID: 1, At: at(1500), DryRun: true}); !errors.Is(err, addon.ErrNotFound) {
		t.Errorf("admin, personal root: %v", err)
	}
	// Mounted, before the floor, not then.
	if _, err := f.r.Restore(ctx, admID, addon.RestoreRequest{SpaceID: 3, At: at(1500), DryRun: true}); !errors.Is(err, addon.ErrHistoryUnavailable) {
		t.Errorf("mounted: %v", err)
	}
	if _, err := f.r.Restore(ctx, admID, addon.RestoreRequest{NodeID: idA, At: at(999), DryRun: true}); !errors.Is(err, addon.ErrBeforeFloor) {
		t.Errorf("floor: %v", err)
	}
	if _, err := f.r.Restore(ctx, admID, addon.RestoreRequest{NodeID: idN, At: at(1500), DryRun: true}); !errors.Is(err, addon.ErrNotThen) {
		t.Errorf("not then: %v", err)
	}
}

// TestRestoreBringBackNeedsWrite: an item brought back from a folder the
// viewer only reads refuses the whole restore.
func TestRestoreBringBackNeedsWrite(t *testing.T) {
	f := newFixture(t)
	writable(f)
	f.gesture(1100, revNode(zD, "", "D", true, "", 0, 1100), revNode(zQ, zD, "q.txt", false, "kq", 1, 1100),
		revNode(zZ, "", "Z", true, "", 0, 1100), upd(zZ, `inherit_acl = 0`), acl(zZ, "read"),
		revNode(zN, zD, "n.txt", false, "kn", 1, 1100))
	f.gesture(1200, upd(zQ, `parent_id = '`+zZ+`'`), upd(zN, `name = 'n2.txt'`))
	before := tree(f)
	if _, err := f.r.Restore(t.Context(), samID, addon.RestoreRequest{NodeID: zD, At: at(1150), DryRun: true}); !errors.Is(err, addon.ErrForbidden) {
		t.Fatalf("err %v", err)
	}
	if tree(f) != before {
		t.Error("changed")
	}
	// With "write" on Z, it comes back.
	f.exec(`UPDATE acl_entries SET level = 'write' WHERE node_id = '` + zZ + `'`)
	plan, _, err := restoreAt(t, f, samID, addon.RestoreRequest{NodeID: zD, At: at(1150)})
	if err != nil || counts(plan) != "r0 c0 m1 t0 b1 []" {
		t.Fatalf("%v %s", err, counts(plan))
	}
}

// TestRestoreLeavesHiddenAndReadOnlyItems: what sam sees and may not change
// is skipped; what he does not see is neither changed, counted nor listed.
func TestRestoreLeavesHiddenAndReadOnlyItems(t *testing.T) {
	f := newFixture(t)
	writable(f)
	f.gesture(1100, revNode(zD, "", "D", true, "", 0, 1100),
		revNode(zH, zD, "H", true, "", 0, 1100), revNode(zH1, zH, "h.txt", false, "kh", 1, 1100),
		upd(zH, `inherit_acl = 0, hidden_without_access = 1`),
		revNode(zR, zD, "R", true, "", 0, 1100), revNode(zR1, zR, "r.txt", false, "kr", 1, 1100),
		upd(zR, `inherit_acl = 0`), acl(zR, "read"),
		revNode(zY, zD, "Y", true, "", 0, 1100), upd(zY, `inherit_acl = 0`),
		revNode(zA, zD, "a.txt", false, "ka", 1, 1100))
	f.gesture(1200, upd(zH1, `name = 'h2.txt'`), upd(zR1, `name = 'r2.txt'`), upd(zA, `name = 'a2.txt'`),
		revNode(zH2, zH, "added.txt", false, "kx", 1, 1200), revNode(zR2, zR, "added.txt", false, "ky", 1, 1200))
	// Y, narrowed, is deleted for good: only who may manage D sees it then.
	f.gesture(1300, `DELETE FROM nodes WHERE id = '`+zY+`'`)
	plan, _, err := restoreAt(t, f, samID, addon.RestoreRequest{NodeID: zD, At: at(1150)})
	if err != nil {
		t.Fatal(err)
	}
	if got := counts(plan); got != "r0 c0 m1 t0 b0 [r.txt:no_access,added.txt:no_access]" {
		t.Errorf("plan %s", got)
	}
	for _, s := range plan.Skipped {
		if s.ID == zH || s.ID == zH1 || s.ID == zH2 || s.ID == zY {
			t.Errorf("hidden item told: %+v", s)
		}
	}
	got := tree(f)
	for _, want := range []string{"D/H/h2.txt", "D/H/added.txt/1/kx,", "D/R/r2.txt", "D/a.txt"} {
		if !strings.Contains(got, want) {
			t.Errorf("tree %s lacks %s", got, want)
		}
	}
	if strings.Contains(got, "D/Y") {
		t.Error("a narrowed folder sam could not see came back")
	}
	// The administrator (full) sees and restores all of it.
	plan, _, err = restoreAt(t, f, admID, addon.RestoreRequest{NodeID: zD, At: at(1150)})
	if err != nil || counts(plan) != "r1 c0 m2 t2 b0 []" {
		t.Errorf("admin: %v %s", err, counts(plan))
	}
}

func TestRestoreQuota(t *testing.T) {
	f := newFixture(t)
	// p.txt had kp at 1000 (an old version kept); make it 2 MB, past alex's
	// quota of 1 MB.
	f.exec(`UPDATE node_history SET size = 2000000 WHERE object_key = 'kp'`)
	before := f.count(`SELECT count(*) FROM node_history`)
	_, err := f.r.Restore(t.Context(), alex, addon.RestoreRequest{NodeID: idP, At: at(1500), DryRun: true})
	if !errors.Is(err, addon.ErrQuotaExceeded) {
		t.Fatalf("folder: %v", err)
	}
	if err := f.r.readTx(t.Context(), func(q *store.Queries) error { return nil }); err != nil {
		t.Fatal(err)
	}
	vl, err := f.r.Versions(t.Context(), alex, idP1)
	if err != nil || len(vl.Versions) != 2 {
		t.Fatalf("versions %v %d", err, len(vl.Versions))
	}
	if _, err := f.st.Put(t.Context(), storeKey("kp"), strings.NewReader("p")); err != nil {
		t.Fatal(err)
	}
	if _, err := f.r.RestoreVersion(t.Context(), alex, idP1, vl.Versions[1].ID); !errors.Is(err, addon.ErrQuotaExceeded) {
		t.Errorf("version: %v", err)
	}
	if f.count(`SELECT count(*) FROM node_history`) != before {
		t.Error("a refused restore wrote lines")
	}
	// Within the quota, it goes through.
	f.exec(`UPDATE node_history SET size = 400 WHERE object_key = 'kp'`)
	if _, _, err := restoreAt(t, f, alex, addon.RestoreRequest{NodeID: idP, At: at(1500)}); err != nil {
		t.Errorf("within the quota: %v", err)
	}
}

func TestRestoreVersion(t *testing.T) {
	f := newFixture(t)
	ctx := t.Context()
	var deleted []string
	f.r.deleteBlobs = func(_ context.Context, keys []string) { deleted = append(deleted, keys...) }
	f.exec(`INSERT INTO thumbnails (node_id, size, object_key) VALUES ('` + idF1 + `', 256, 'thumb1')`)
	vl, err := f.r.Versions(ctx, admID, idF1)
	if err != nil || len(vl.Versions) != 2 || !vl.Versions[0].Current {
		t.Fatalf("versions %v %+v", err, vl)
	}
	cur, old := vl.Versions[0].ID, vl.Versions[1].ID
	// Rights and errors first.
	if _, err := f.r.RestoreVersion(ctx, samID, idF1, old); !errors.Is(err, addon.ErrForbidden) {
		t.Errorf("reader: %v", err)
	}
	if _, err := f.r.RestoreVersion(ctx, admID, idR, old); !errors.Is(err, addon.ErrNotFound) {
		t.Errorf("another node's version: %v", err)
	}
	if _, err := f.r.RestoreVersion(ctx, admID, "x", old); !errors.Is(err, addon.ErrInvalidRequest) {
		t.Errorf("bad id: %v", err)
	}
	res, err := f.r.RestoreVersion(ctx, admID, idF1, cur)
	if err != nil || !res.At.IsZero() || res.Node.ID != idF1 {
		t.Errorf("current: %v %+v", err, res)
	}
	res, err = f.r.RestoreVersion(ctx, admID, idF1, old)
	if err != nil {
		t.Fatal(err)
	}
	if res.At.Unix() != 5000 || res.Node.Size != 3 {
		t.Errorf("result %+v", res)
	}
	var key, sum sql.NullString
	if err := f.db.QueryRowContext(ctx, `SELECT object_key, sha256 FROM nodes WHERE id = ?`, idF1).Scan(&key, &sum); err != nil {
		t.Fatal(err)
	}
	if key.String != "k1" {
		t.Errorf("key %s", key.String)
	}
	if f.count(`SELECT count(*) FROM history_blobs WHERE object_key = 'k2' AND node_id = '`+idF1+`' AND released_at = 5000`) != 1 ||
		f.count(`SELECT count(*) FROM history_blobs WHERE object_key = 'k1'`) != 0 {
		t.Error("the old versions were not swapped")
	}
	if f.count(`SELECT count(*) FROM thumbnails WHERE node_id = '`+idF1+`'`) != 0 || !slices.Contains(deleted, "thumb1") {
		t.Errorf("thumbnails: %v", deleted)
	}
	if f.count(`SELECT count(*) FROM node_events WHERE node_id = '`+idF1+`' AND type = 'update' AND object_key = 'k1' AND user_id = 3 AND at = 5000`) != 1 {
		t.Error("no event")
	}
	// The listing at At - 1 shows k2 again: Undo.
	vl, _ = f.r.Versions(ctx, admID, idF1)
	if len(vl.Versions) != 3 || !vl.Versions[0].Current || vl.Versions[0].At.Unix() != 5000 {
		t.Errorf("versions after %+v", vl.Versions)
	}
	if _, err := f.r.RestoreVersion(ctx, admID, idF1, vl.Versions[1].ID); err != nil {
		t.Errorf("undo: %v", err)
	}
	// In the trash; gone.
	tv, _ := f.r.Versions(ctx, admID, idT)
	if _, err := f.r.RestoreVersion(ctx, admID, idT, tv.Versions[0].ID); !errors.Is(err, addon.ErrInTrash) {
		t.Errorf("trash: %v", err)
	}
	vl, _ = f.r.Versions(ctx, admID, idF1)
	f.exec(`DELETE FROM history_blobs WHERE object_key = 'k1'`)
	if _, err := f.r.RestoreVersion(ctx, admID, idF1, vl.Versions[1].ID); !errors.Is(err, addon.ErrVersionGone) {
		t.Errorf("gone: %v", err)
	}
}

// TestRestoreVersionObjectMissing: a kept version whose object is missing
// from the storage (a restored backup) is gone, and nothing changes.
func TestRestoreVersionObjectMissing(t *testing.T) {
	f := newFixture(t)
	vl, _ := f.r.Versions(t.Context(), admID, idF1)
	if err := f.st.Delete(t.Context(), storeKey("k1")); err != nil {
		t.Fatal(err)
	}
	if _, err := f.r.RestoreVersion(t.Context(), admID, idF1, vl.Versions[1].ID); !errors.Is(err, addon.ErrVersionGone) {
		t.Errorf("err %v", err)
	}
	// sam may not change it: forbidden comes first, whatever the storage says.
	if _, err := f.r.RestoreVersion(t.Context(), samID, idF1, vl.Versions[1].ID); !errors.Is(err, addon.ErrForbidden) {
		t.Errorf("reader: %v", err)
	}
}

// RestoreVersion needs "write" on the file and on its folder: sam gets
// "write" on one of them only, then on both.
func TestRestoreVersionNeedsWriteOnFileAndFolder(t *testing.T) {
	entry := func(node, level string) string {
		return `INSERT INTO acl_entries (space_id, node_id, principal_type, principal_id, level) VALUES (2, '` + node + `', 'user', 2, '` + level + `')`
	}
	for _, c := range []struct {
		name         string
		folder, file string
		want         error
	}{
		{"folder only", "write", "read", addon.ErrForbidden},
		{"file only", "", "write", addon.ErrForbidden},
		{"both", "write", "write", nil},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := newFixture(t)
			f.exec(upd(idF1, `inherit_acl = 0`), entry(idF1, c.file))
			if c.folder != "" {
				f.exec(entry(idA, c.folder))
			}
			vl, err := f.r.Versions(t.Context(), samID, idF1)
			if err != nil || len(vl.Versions) != 2 {
				t.Fatalf("versions %v %+v", err, vl)
			}
			_, err = f.r.RestoreVersion(t.Context(), samID, idF1, vl.Versions[1].ID)
			if !errors.Is(err, c.want) {
				t.Errorf("err %v, want %v", err, c.want)
			}
			if key := f.count(`SELECT count(*) FROM nodes WHERE id = '` + idF1 + `' AND object_key = 'k1'`); (key == 1) != (c.want == nil) {
				t.Errorf("content k1: %d", key)
			}
		})
	}
}
