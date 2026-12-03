package history

// A restore's rights: nobody brings back what they could not reach today
// by browsing, nor changes what they could not change, in the plan and in
// each chunk.

import (
	"errors"
	"strings"
	"testing"

	"github.com/quelquun667/orrby/internal/addon"
)

// A narrowed folder (inherit_acl = 0, no entry for sam) deleted for good
// comes back, by the administrator's restore, as narrowed as it was: sam,
// who never could see it, must not see it now.
func TestRestoreNarrowedFolderComesBackNarrowed(t *testing.T) {
	f := newFixture(t)
	writable(f)
	f.gesture(1100, revNode(zD, "", "D", true, "", 0, 1100),
		revNode(zY, zD, "Secret", true, "", 0, 1100), upd(zY, `inherit_acl = 0`))
	f.gesture(1300, `DELETE FROM nodes WHERE id = '`+zY+`'`)
	_, res, err := restoreAt(t, f, admID, addon.RestoreRequest{NodeID: zD, At: at(1150)})
	if err != nil {
		t.Fatal(err)
	}
	if n := f.count(`SELECT count(*) FROM nodes WHERE id = '` + zY + `' AND inherit_acl = 1 AND hidden_without_access = 0`); n != 0 {
		t.Error("the narrowed folder came back open (inherit_acl = 1)")
	}
	if n := f.count(`SELECT count(*) FROM nodes WHERE id = '` + zY + `' AND inherit_acl = 0 AND hidden_without_access = 1`); n != 1 {
		t.Errorf("the administrator does not get the narrowed folder back, closed: %s", tree(f))
	}
	l, err := f.r.Children(t.Context(), samID, 5, zD, res.At)
	if err != nil {
		t.Fatal(err)
	}
	for _, it := range l.Items {
		if it.Name == "Secret" {
			t.Error("sam now sees the narrowed folder he never could see")
		}
	}
}

// sam may write D but never reached Secret (narrowed, deleted for good):
// he may not bring it back, even closed; it is listed rights_gone.
func TestRestoreNarrowedFolderNotBroughtBackOutOfReach(t *testing.T) {
	f := newFixture(t)
	writable(f)
	f.gesture(1100, revNode(zD, "", "D", true, "", 0, 1100),
		revNode(zY, zD, "Secret", true, "", 0, 1100), upd(zY, `inherit_acl = 0`))
	f.gesture(1300, `DELETE FROM nodes WHERE id = '`+zY+`'`)
	f.exec(`UPDATE acl_entries SET level = 'full' WHERE space_id = 5 AND node_id IS NULL`)
	plan, _, err := restoreAt(t, f, samID, addon.RestoreRequest{NodeID: zD, At: at(1150)})
	if err != nil {
		t.Fatal(err)
	}
	if n := f.count(`SELECT count(*) FROM nodes WHERE id = '` + zY + `'`); n != 0 {
		t.Errorf("sam brought back a narrowed folder he cannot reach: %s", tree(f))
	}
	if len(plan.Skipped) != 1 || plan.Skipped[0].Reason != addon.SkipRightsGone {
		t.Errorf("skipped %+v, want Secret as rights_gone", plan.Skipped)
	}
}

// Between two chunks, someone moves b2.txt into a folder sam may not see:
// the next chunk must not pull it out of there (docs/addons.md: "moved out
// of the folder meanwhile is not changed and counts in remaining").
func TestRestoreChunkLeavesItemMovedIntoHiddenFolder(t *testing.T) {
	f := newFixture(t)
	chunked(f, 1)
	folderGestures(f)
	restoreChunkDone = func(n int) {
		if n == 1 {
			f.exec(revNode(zH, "", "H", true, "", 0, 1900), upd(zH, `inherit_acl = 0, hidden_without_access = 1`),
				upd(zB, `parent_id = '`+zH+`'`))
		}
	}
	t.Cleanup(func() { restoreChunkDone = nil })
	_, res, err := restoreAt(t, f, samID, addon.RestoreRequest{NodeID: zD, At: at(1150)})
	if err != nil {
		t.Fatal(err)
	}
	if n := f.count(`SELECT count(*) FROM nodes WHERE id = '` + zB + `' AND parent_id = '` + zH + `'`); n != 1 {
		t.Errorf("b2.txt pulled out of a folder sam may not see (remaining %d): %s", res.Remaining, tree(f))
	}
}

// Between two chunks, sam loses every right on a.txt: the next chunk must
// not change its content.
func TestRestoreChunkHonoursRightsLost(t *testing.T) {
	f := newFixture(t)
	chunked(f, 1)
	folderGestures(f)
	restoreChunkDone = func(n int) {
		if n == 1 {
			f.exec(upd(zA, `inherit_acl = 0`))
		}
	}
	t.Cleanup(func() { restoreChunkDone = nil })
	if _, _, err := restoreAt(t, f, samID, addon.RestoreRequest{NodeID: zD, At: at(1150)}); err != nil {
		t.Fatal(err)
	}
	if n := f.count(`SELECT count(*) FROM nodes WHERE id = '` + zA + `' AND object_key = 'ka2'`); n != 1 {
		t.Errorf("a.txt changed after sam lost access to it: %s", tree(f))
	}
}

// The plan checks the net bytes (+90 - 100 = -10, within the quota), but a
// chunk that adds before the one that frees is refused: the restore fails
// although its result fits.
func TestRestoreQuotaJudgesTheWholePlan(t *testing.T) {
	for _, size := range []int{restoreChunk, 1} {
		t.Run(strings.Repeat("c", size%7), func(t *testing.T) { quotaChunkOrder(t, size) })
	}
}

func quotaChunkOrder(t *testing.T, size int) {
	f := newFixture(t)
	chunked(f, size)
	writable(f)
	f.exec(`UPDATE spaces SET owner_id = 2 WHERE id = 5`)
	f.gesture(1100, revNode(zD, "", "D", true, "", 0, 1100),
		revNode(zA, zD, "x.txt", false, "kx1", 100, 1100), revNode(zB, zD, "y.txt", false, "ky1", 100, 1100))
	f.gesture(1200, upd(zA, `object_key = 'kx2', size = 10`), upd(zB, `object_key = 'ky2', size = 200`))
	f.exec(`UPDATE users SET quota_bytes = 250 WHERE id = 2`)
	_, res, err := restoreAt(t, f, samID, addon.RestoreRequest{NodeID: zD, At: at(1150)})
	if err != nil || res.Remaining != 0 {
		t.Fatalf("a restore whose result fits the quota: %v (remaining %d) %s", err, res.Remaining, tree(f))
	}
	if got := tree(f); !strings.Contains(got, "D/x.txt/100/kx1") || !strings.Contains(got, "D/y.txt/100/ky1") {
		t.Errorf("tree %s", got)
	}
}

// sam may write P (an entry on P) but only read the space root. Restoring
// D brings q.txt back from P/Z: undoing it means restoring P, which needs
// write on the root: no "Undo" is offered rather than one that is refused.
func TestRestoreUndoOnlyWhenAllowed(t *testing.T) {
	f := newFixture(t)
	f.gesture(1100, revNode(zR, "", "P", true, "", 0, 1100), acl(zR, "write"), revNode(zD, zR, "D", true, "", 0, 1100),
		revNode(zZ, zR, "Z", true, "", 0, 1100), revNode(zQ, zD, "q.txt", false, "kq", 1, 1100))
	f.gesture(1200, upd(zQ, `parent_id = '`+zZ+`'`))
	_, res, err := restoreAt(t, f, samID, addon.RestoreRequest{NodeID: zD, At: at(1150)})
	if err != nil {
		t.Fatal(err)
	}
	if res.At.IsZero() {
		t.Fatal("the restore changed nothing")
	}
	if res.UndoSpaceID != 0 || res.UndoNodeID != "" {
		undo := addon.RestoreRequest{NodeID: res.UndoNodeID, At: res.At.Add(-1e9)}
		if res.UndoNodeID == "" {
			undo = addon.RestoreRequest{SpaceID: res.UndoSpaceID, At: res.At.Add(-1e9)}
		}
		_, _, err := restoreAt(t, f, samID, undo)
		t.Errorf("Undo (%q, space %d) offered to sam, who may not restore it: %v", res.UndoNodeID, res.UndoSpaceID, err)
		if !errors.Is(err, addon.ErrForbidden) {
			t.Log("(and not even refused)")
		}
	}
}

// After the last chunk, someone moves D into a folder sam may not see: the
// answer must not describe D (its place is out of his reach).
func TestRestoreResultHidesNodeOutOfReach(t *testing.T) {
	f := newFixture(t)
	chunked(f, 1)
	folderGestures(f)
	restoreChunkDone = func(n int) {
		if n == 7 {
			f.exec(revNode(zH, "", "H", true, "", 0, 1900), upd(zH, `inherit_acl = 0, hidden_without_access = 1`),
				upd(zD, `parent_id = '`+zH+`'`))
		}
	}
	t.Cleanup(func() { restoreChunkDone = nil })
	_, res, err := restoreAt(t, f, samID, addon.RestoreRequest{NodeID: zD, At: at(1150)})
	if err != nil {
		t.Fatal(err)
	}
	if res.Node != nil {
		t.Errorf("the answer describes D, now in a folder sam may not see: %+v", res.Node)
	}
}

// afterChunk runs fn once, after chunk n of the next restore committed.
func afterChunk(t *testing.T, n int, fn func()) {
	t.Helper()
	restoreChunkDone = func(k int) {
		if k == n {
			fn()
		}
	}
	t.Cleanup(func() { restoreChunkDone = nil })
}

// Between two chunks, D becomes read-only to sam: G, deleted for good,
// must not be created again in it.
func TestRestoreChunkNeedsWriteOnTheDestination(t *testing.T) {
	f := newFixture(t)
	chunked(f, 1)
	folderGestures(f)
	afterChunk(t, 1, func() { f.exec(upd(zD, `inherit_acl = 0`), acl(zD, "read")) })
	_, res, err := restoreAt(t, f, samID, addon.RestoreRequest{NodeID: zD, At: at(1150)})
	if err != nil {
		t.Fatal(err)
	}
	if n := f.count(`SELECT count(*) FROM nodes WHERE id = '` + zG + `'`); n != 0 {
		t.Errorf("G created again in D, read-only to sam now (remaining %d): %s", res.Remaining, tree(f))
	}
}

// Between two chunks, new.txt becomes read-only to sam: the next chunk
// must not put it in the trash.
func TestRestoreChunkTrashesOnlyWhatMayChange(t *testing.T) {
	f := newFixture(t)
	chunked(f, 1)
	folderGestures(f)
	afterChunk(t, 1, func() { f.exec(upd(zN, `inherit_acl = 0`), acl(zN, "read")) })
	_, res, err := restoreAt(t, f, samID, addon.RestoreRequest{NodeID: zD, At: at(1150)})
	if err != nil {
		t.Fatal(err)
	}
	if n := f.count(`SELECT count(*) FROM nodes WHERE id = '` + zN + `' AND deleted_at IS NULL`); n != 1 || res.Remaining == 0 {
		t.Errorf("new.txt, read-only to sam now, put in the trash (remaining %d): %s", res.Remaining, tree(f))
	}
}

// Between two chunks, someone puts D in a folder hidden from sam and gives
// him "write" on D itself: he may write there but no longer reaches it by
// browsing, so the next chunks change nothing in D and create nothing in it.
func TestRestoreChunkNeedsTheItemsInReach(t *testing.T) {
	f := newFixture(t)
	chunked(f, 1)
	folderGestures(f)
	afterChunk(t, 1, func() {
		f.exec(revNode(zH, "", "H", true, "", 0, 1900), upd(zH, `inherit_acl = 0, hidden_without_access = 1`),
			upd(zD, `parent_id = '`+zH+`', inherit_acl = 0`), acl(zD, "write"))
	})
	_, res, err := restoreAt(t, f, samID, addon.RestoreRequest{NodeID: zD, At: at(1150)})
	if err != nil {
		t.Fatal(err)
	}
	got := tree(f)
	for _, want := range []string{"H/D/a.txt/20/ka2", "H/D/b2.txt/"} {
		if !strings.Contains(got, want) {
			t.Errorf("%s changed in D, out of sam's reach now: %s", want, got)
		}
	}
	if n := f.count(`SELECT count(*) FROM nodes WHERE id = '` + zG + `'`); n != 0 {
		t.Errorf("G created again in D, out of sam's reach now: %s", got)
	}
	if res.Done != 1 || res.Remaining != 6 {
		t.Errorf("done %d remaining %d, want 1 and 6", res.Done, res.Remaining)
	}
}

// Between two chunks, D becomes read-only to sam and b2.txt writable on its
// own: renaming it changes D, which he may not change; it stays as it is.
func TestRestoreChunkNeedsWriteOnTheItemsFolder(t *testing.T) {
	f := newFixture(t)
	chunked(f, 1)
	folderGestures(f)
	afterChunk(t, 1, func() {
		f.exec(upd(zD, `inherit_acl = 0`), acl(zD, "read"), upd(zB, `inherit_acl = 0`), acl(zB, "write"))
	})
	_, res, err := restoreAt(t, f, samID, addon.RestoreRequest{NodeID: zD, At: at(1150)})
	if err != nil {
		t.Fatal(err)
	}
	if got := tree(f); !strings.Contains(got, "D/b2.txt/") {
		t.Errorf("b2.txt renamed in D, read-only to sam now (remaining %d): %s", res.Remaining, got)
	}
}

// The administrator restores D, where a narrowed folder deleted for good
// comes back closed; between two chunks he stops being an administrator
// (he keeps "write" on the space): the folder would come back closed to
// him, out of his reach, so it is not created.
func TestRestoreChunkNarrowedFolderNeedsReach(t *testing.T) {
	f := newFixture(t)
	chunked(f, 1)
	writable(f)
	f.gesture(1100, revNode(zD, "", "D", true, "", 0, 1100),
		revNode(zY, zD, "Secret", true, "", 0, 1100), upd(zY, `inherit_acl = 0`))
	f.gesture(1200, revNode(zN, zD, "new.txt", false, "kn", 2, 1200))
	f.gesture(1300, `DELETE FROM nodes WHERE id = '`+zY+`'`)
	afterChunk(t, 1, func() {
		f.exec(`UPDATE users SET is_admin = 0 WHERE id = 3`,
			`INSERT INTO acl_entries (space_id, node_id, principal_type, principal_id, level) VALUES (5, NULL, 'user', 3, 'write')`)
	})
	_, res, err := restoreAt(t, f, admID, addon.RestoreRequest{NodeID: zD, At: at(1150)})
	if err != nil {
		t.Fatal(err)
	}
	if n := f.count(`SELECT count(*) FROM nodes WHERE id = '` + zY + `'`); n != 0 || res.Done != 1 || res.Remaining != 1 {
		t.Errorf("Secret created again out of reach (done %d remaining %d): %s", res.Done, res.Remaining, tree(f))
	}
}
