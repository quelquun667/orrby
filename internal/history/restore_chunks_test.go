package history

import (
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/quelquun667/orrby/internal/addon"
	"github.com/quelquun667/orrby/internal/files"
)

// A restore in chunks: run again, the tree changing under it, two at once.

const wantD = "D/0/,D/G/0/,D/S/0/,D/S/c.txt/1/kc,D/a.txt/10/ka,D/b.txt/5/kb,D/m.txt/1/km/T,D/new.txt/2/kn/T"

func reachableAll(t *testing.T, f *fixture) {
	t.Helper()
	got := int64(len(strings.Split(tree(f), ",")))
	if all := f.count(`SELECT count(*) FROM nodes WHERE space_id = 5`); got != all {
		t.Errorf("%d nodes of space 5, %d reachable from the root (a cycle): %s", all, got, tree(f))
	}
}

// A folder moved by someone else between two chunks under the folder the
// restore then puts it in: the restore must not make a cycle.
func TestRestoreChunkMakesNoCycle(t *testing.T) {
	f := newFixture(t)
	writable(f)
	chunked(f, 1)
	f.gesture(1100, revNode(zD, "", "G", true, "", 0, 1100), revNode(zS, zD, "F", true, "", 0, 1100))
	f.gesture(1200, upd(zS, `parent_id = NULL`))
	f.gesture(1300, revNode(zN, "", "new.txt", false, "kn", 2, 1300))
	restoreChunkDone = func(n int) {
		if n == 1 { // G into F: valid now, F is not under G
			f.exec(upd(zD, `parent_id = '`+zS+`'`))
		}
	}
	t.Cleanup(func() { restoreChunkDone = nil })
	_, res, err := restoreAt(t, f, samID, addon.RestoreRequest{SpaceID: 5, At: at(1150)})
	t.Logf("err %v done %d remaining %d tree %s", err, res.Done, res.Remaining, tree(f))
	reachableAll(t, f)
}

// The old content of a.txt forgotten by the purge between two chunks: the
// content is not put back, so it must count in Remaining.
func TestRestorePurgedContentIsRemaining(t *testing.T) {
	f := newFixture(t)
	writable(f)
	chunked(f, 1)
	f.gesture(1100, revNode(zD, "", "D", true, "", 0, 1100), revNode(zA, zD, "a.txt", false, "ka", 10, 1100))
	f.gesture(1200, upd(zA, `object_key = 'ka2', size = 20, updated_at = 1200`))
	f.gesture(1300, revNode(zN, zD, "new.txt", false, "kn", 2, 1300))
	restoreChunkDone = func(n int) {
		if n == 1 {
			f.exec(`DELETE FROM history_blobs WHERE object_key = 'ka'`)
		}
	}
	t.Cleanup(func() { restoreChunkDone = nil })
	plan, res, err := restoreAt(t, f, samID, addon.RestoreRequest{NodeID: zD, At: at(1150)})
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("plan %s done %d remaining %d tree %s", counts(plan), res.Done, res.Remaining, tree(f))
	if !strings.Contains(tree(f), "D/a.txt/20/ka2") {
		t.Errorf("a.txt given a forgotten content: %s", tree(f))
	}
	if res.Done+res.Remaining != 2 {
		t.Errorf("done %d + remaining %d, the plan had 2 changes; a.txt still ka2: %s", res.Done, res.Remaining, tree(f))
	}
}

// Cut after each chunk, then run again: the tree of a restore in one go,
// one or two trash batches, ka2 an old version of a.txt; then Undo of the
// first run gives the tree before.
func TestRestoreCutAtEachBoundary(t *testing.T) {
	for k := 1; k <= 6; k++ {
		t.Run(fmt.Sprint(k), func(t *testing.T) {
			f := newFixture(t)
			chunked(f, 1)
			folderGestures(f)
			before := tree(f)
			restoreChunkDone = func(n int) {
				if n == k {
					f.exec(`CREATE TRIGGER cut1 BEFORE UPDATE ON nodes BEGIN SELECT RAISE(ABORT, 'cut'); END`,
						`CREATE TRIGGER cut2 BEFORE INSERT ON nodes BEGIN SELECT RAISE(ABORT, 'cut'); END`)
				}
			}
			t.Cleanup(func() { restoreChunkDone = nil })
			_, first, err := restoreAt(t, f, samID, addon.RestoreRequest{NodeID: zD, At: at(1150)})
			restoreChunkDone = nil
			f.exec(`DROP TRIGGER cut1`, `DROP TRIGGER cut2`)
			if err != nil || first.Remaining == 0 || first.Done != k {
				t.Fatalf("cut: %v done %d remaining %d", err, first.Done, first.Remaining)
			}
			_, again, err := restoreAt(t, f, samID, addon.RestoreRequest{NodeID: zD, At: at(1150)})
			if err != nil || again.Remaining != 0 || first.Done+again.Done != 7 {
				t.Errorf("again: %v done %d+%d remaining %d", err, first.Done, again.Done, again.Remaining)
			}
			if got := tree(f); got != wantD {
				t.Errorf("tree:\n%s\nwant\n%s", got, wantD)
			}
			if n := f.count(`SELECT count(*) FROM history_blobs WHERE object_key = 'ka2' AND node_id = '` + zA + `'`); n != 1 {
				t.Error("ka2 is not an old version of a.txt")
			}
			if n := f.count(`SELECT count(*) FROM nodes WHERE name LIKE '.orrby-restore-%'`); n != 0 {
				t.Errorf("%d temporary names left", n)
			}
			_, _, err = restoreAt(t, f, samID, addon.RestoreRequest{SpaceID: first.UndoSpaceID, NodeID: first.UndoNodeID, At: first.At.Add(-time.Second)})
			if err != nil {
				t.Fatal(err)
			}
			if got := strings.ReplaceAll(tree(f), "D/G/0//T,", ""); got != before {
				t.Errorf("undo:\n%s\nbefore\n%s", got, before)
			}
		})
	}
}

// Two restores of D started together (same plan, same Expect), their
// chunks interleaved: the tree of one restore.
func TestRestoreTwoAtOnceSameDate(t *testing.T) {
	for i := range 8 {
		t.Run(fmt.Sprint(i), func(t *testing.T) {
			f := newFixture(t)
			chunked(f, 1)
			f.r.pause = time.Duration(i%4) * 3 * time.Millisecond
			folderGestures(f)
			req := addon.RestoreRequest{NodeID: zD, At: at(1150), DryRun: true}
			dry, err := f.r.Restore(t.Context(), samID, req)
			if err != nil {
				t.Fatal(err)
			}
			req.DryRun, req.Expect = false, dry.Plan.Fingerprint
			var wg sync.WaitGroup
			res := make([]addon.RestoreResult, 2)
			errs := make([]error, 2)
			for j := range 2 {
				wg.Go(func() { res[j], errs[j] = f.r.Restore(t.Context(), samID, req) })
			}
			wg.Wait()
			t.Logf("errs %v; done %d/%d remaining %d/%d", errs, res[0].Done, res[1].Done, res[0].Remaining, res[1].Remaining)
			if got := tree(f); got != wantD {
				t.Errorf("tree:\n%s\nwant\n%s", got, wantD)
			}
			if n := f.count(`SELECT count(*) FROM nodes WHERE name LIKE '.orrby-restore-%'`); n != 0 {
				t.Errorf("%d temporary names left", n)
			}
		})
	}
}

// Restore A (D to 1150) and restore B (D to 1650) at the same time: B,
// asked between two chunks of A, is refused (restore_busy) rather than
// leave a tree of neither date; A ends whole.
func TestRestoreSecondOfSameSpaceIsBusy(t *testing.T) {
	f := newFixture(t)
	chunked(f, 1)
	folderGestures(f)
	var bDone int
	restoreChunkDone = func(n int) {
		if n == 1 {
			restoreChunkDone = nil
			_, b, err := restoreAt(t, f, samID, addon.RestoreRequest{NodeID: zD, At: at(1650)})
			if !errors.Is(err, addon.ErrRestoreBusy) {
				t.Errorf("B during A: %v, want ErrRestoreBusy", err)
			}
			bDone = b.Done
			t.Logf("tree after B: %s", tree(f))
		}
	}
	t.Cleanup(func() { restoreChunkDone = nil })
	_, a, err := restoreAt(t, f, samID, addon.RestoreRequest{NodeID: zD, At: at(1150)})
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("A done %d remaining %d, B done %d", a.Done, a.Remaining, bDone)
	if got := tree(f); a.Remaining != 0 || got != wantD {
		t.Errorf("A remaining %d, tree:\n%s\nwant\n%s", a.Remaining, got, wantD)
	}
	// Once A is over, the space is free again; a dry run never waits.
	if _, _, err := restoreAt(t, f, samID, addon.RestoreRequest{NodeID: zD, At: at(1650)}); err != nil {
		t.Errorf("B after A: %v", err)
	}
}

// The lock is given back between two chunks, never after the last: the
// pause is the documented one (about 100 ms, enough for SQLite's busy
// handler to let a waiting writer in).
func TestRestorePausesBetweenChunksOnly(t *testing.T) {
	f := newFixture(t)
	f.r.chunk = 1
	folderGestures(f)
	var seq []string
	f.r.sleep = func(d time.Duration) {
		if d < 100*time.Millisecond {
			t.Errorf("pause of %v", d)
		}
		seq = append(seq, "pause")
	}
	restoreChunkDone = func(n int) { seq = append(seq, fmt.Sprint(n)) }
	t.Cleanup(func() { restoreChunkDone = nil })
	_, res, err := restoreAt(t, f, samID, addon.RestoreRequest{NodeID: zD, At: at(1150)})
	if err != nil || res.Done != 7 {
		t.Fatalf("%v, done %d", err, res.Done)
	}
	want := "1,pause,2,pause,3,pause,4,pause,5,pause,6,pause,7"
	if got := strings.Join(seq, ","); got != want {
		t.Errorf("chunks and pauses %s, want %s", got, want)
	}
}

// Between two chunks, someone puts G at the bottom of 63 folders: F, which
// the restore then puts back in G, would go past the explorer's 64 levels.
// It stays where it is and counts in Remaining.
func TestRestoreChunkKeepsTheDepthLimit(t *testing.T) {
	f := newFixture(t)
	writable(f)
	chunked(f, 1)
	f.gesture(1100, revNode(zD, "", "G", true, "", 0, 1100), revNode(zS, zD, "F", true, "", 0, 1100))
	f.gesture(1200, upd(zS, `parent_id = NULL`))
	f.gesture(1300, revNode(zN, "", "new.txt", false, "kn", 2, 1300))
	restoreChunkDone = func(n int) {
		if n != 1 {
			return
		}
		parent := ""
		for i := range files.MaxFolderDepth - 1 {
			id := fmt.Sprintf("00000000-0000-4000-8000-%012d", 900+i)
			f.exec(revNode(id, parent, fmt.Sprint("C", i), true, "", 0, 1900))
			parent = id
		}
		f.exec(upd(zD, `parent_id = '`+parent+`'`))
	}
	t.Cleanup(func() { restoreChunkDone = nil })
	_, res, err := restoreAt(t, f, samID, addon.RestoreRequest{SpaceID: 5, At: at(1150)})
	if err != nil {
		t.Fatal(err)
	}
	if n := f.count(`SELECT count(*) FROM nodes WHERE id = '` + zS + `' AND parent_id IS NULL`); n != 1 || res.Remaining != 1 {
		t.Errorf("F put 65 levels deep (remaining %d)", res.Remaining)
	}
}

// Between two chunks, someone moves b2.txt into V, a folder sam sees and
// may change: it was moved since the plan, so it stays in V and counts in
// Remaining (docs/addons.md).
func TestRestoreChunkLeavesItemMovedSincePlan(t *testing.T) {
	f := newFixture(t)
	chunked(f, 1)
	folderGestures(f)
	afterChunk(t, 1, func() { f.exec(revNode(zW, "", "V", true, "", 0, 1900), upd(zB, `parent_id = '`+zW+`'`)) })
	_, res, err := restoreAt(t, f, samID, addon.RestoreRequest{NodeID: zD, At: at(1150)})
	if err != nil {
		t.Fatal(err)
	}
	if got := tree(f); !strings.Contains(got, "V/b2.txt/") || res.Remaining != 1 {
		t.Errorf("b2.txt, moved into V since the plan, taken back (remaining %d): %s", res.Remaining, got)
	}
}

// Between two chunks, someone moves new.txt into V, a folder sam sees and
// may change: it is no longer under D, so it is not put in the trash.
func TestRestoreChunkTrashesOnlyWhatIsStillThere(t *testing.T) {
	f := newFixture(t)
	chunked(f, 1)
	folderGestures(f)
	afterChunk(t, 1, func() { f.exec(revNode(zW, "", "V", true, "", 0, 1900), upd(zN, `parent_id = '`+zW+`'`)) })
	_, res, err := restoreAt(t, f, samID, addon.RestoreRequest{NodeID: zD, At: at(1150)})
	if err != nil {
		t.Fatal(err)
	}
	if n := f.count(`SELECT count(*) FROM nodes WHERE id = '` + zN + `' AND deleted_at IS NULL`); n != 1 || res.Remaining != 1 {
		t.Errorf("new.txt, moved into V since the plan, put in the trash (remaining %d): %s", res.Remaining, tree(f))
	}
}

// e.txt, deleted for good, comes back with its kept content; between two
// chunks the purge forgets that content: e.txt is not created again, and
// counts in Remaining.
func TestRestorePurgedContentNotCreatedAgain(t *testing.T) {
	f := newFixture(t)
	chunked(f, 1)
	writable(f)
	f.gesture(1100, revNode(zD, "", "D", true, "", 0, 1100), revNode(zE, zD, "e.txt", false, "ke", 4, 1100))
	f.gesture(1200, revNode(zN, zD, "new.txt", false, "kn", 2, 1200))
	f.gesture(1300, `DELETE FROM nodes WHERE id = '`+zE+`'`)
	f.exec(`INSERT OR IGNORE INTO history_blobs (object_key, node_id, space_id, size, released_at) VALUES ('ke', '` + zE + `', 5, 4, 1300)`)
	afterChunk(t, 1, func() { f.exec(`DELETE FROM history_blobs WHERE object_key = 'ke'`) })
	plan, res, err := restoreAt(t, f, samID, addon.RestoreRequest{NodeID: zD, At: at(1150)})
	if err != nil {
		t.Fatal(err)
	}
	if plan.Restored != 1 || plan.Trashed != 1 {
		t.Fatalf("plan %s, want e.txt restored and new.txt trashed", counts(plan))
	}
	if n := f.count(`SELECT count(*) FROM nodes WHERE id = '` + zE + `'`); n != 0 || res.Done != 1 || res.Remaining != 1 {
		t.Errorf("done %d remaining %d (want 1 and 1), e.txt created with a forgotten content: %s", res.Done, res.Remaining, tree(f))
	}
}

// In sam's own space (quota 250 B, 211 used): restoring D
// gives x.txt back its 100 B (+90) and y.txt its 100 B (-100, and its
// name). Between two chunks y.txt is moved away: what it would have given
// back does not come, and the restore must not leave the quota past its
// limit on the strength of it.
func TestRestoreQuotaNotPassedOnCredit(t *testing.T) {
	f := newFixture(t)
	chunked(f, 1)
	f.exec(`UPDATE spaces SET owner_id = 2 WHERE id = 5`)
	f.gesture(1100, revNode(zD, "", "D", true, "", 0, 1100),
		revNode(zA, zD, "x.txt", false, "kx1", 100, 1100), revNode(zB, zD, "y.txt", false, "ky1", 100, 1100))
	f.gesture(1200, upd(zA, `object_key = 'kx2', size = 10`), upd(zB, `name = 'y2.txt', object_key = 'ky2', size = 200`))
	f.gesture(1300, revNode(zN, zD, "z.txt", false, "kz", 1, 1300))
	f.exec(`UPDATE users SET quota_bytes = 250 WHERE id = 2`)
	afterChunk(t, 1, func() { f.exec(revNode(zW, "", "V", true, "", 0, 1900), upd(zB, `parent_id = '`+zW+`'`)) })
	_, res, err := restoreAt(t, f, samID, addon.RestoreRequest{NodeID: zD, At: at(1150)})
	used := f.count(`SELECT sum(size) FROM nodes WHERE space_id = 5`)
	t.Logf("err %v done %d remaining %d used %d tree %s", err, res.Done, res.Remaining, used, tree(f))
	if used > 250 {
		t.Errorf("%d bytes used after the restore, past the quota of 250", used)
	}
	if err == nil && res.Remaining == 0 {
		t.Error("y.txt was moved away: something is left")
	}
}

// Between the plan and the first chunk, sam loses "write": no chunk
// changes anything, so the restore has no instant and offers no Undo.
func TestRestoreNoUndoWhenNothingChanged(t *testing.T) {
	f := newFixture(t)
	chunked(f, 1)
	folderGestures(f)
	restoreStarting = func() { f.exec(`UPDATE acl_entries SET level = 'read' WHERE space_id = 5 AND node_id IS NULL`) }
	t.Cleanup(func() { restoreStarting = nil })
	_, res, err := restoreAt(t, f, samID, addon.RestoreRequest{NodeID: zD, At: at(1150)})
	if err != nil {
		t.Fatal(err)
	}
	if res.Done != 0 || res.Remaining != 7 {
		t.Errorf("done %d remaining %d, want 0 and 7", res.Done, res.Remaining)
	}
	if !res.At.IsZero() || res.UndoNodeID != "" || res.UndoSpaceID != 0 {
		t.Errorf("nothing changed, yet at %v and Undo (%q, space %d) offered", res.At, res.UndoNodeID, res.UndoSpaceID)
	}
}

// Between the plan and the first chunk, m.txt (the first change: to the
// trash) becomes read-only to sam: the restore's instant is that of its
// first change made, and Undo still takes everything back.
func TestRestoreInstantOfFirstChange(t *testing.T) {
	f := newFixture(t)
	chunked(f, 1)
	folderGestures(f)
	before := tree(f)
	restoreStarting = func() { f.exec(upd(zM, `inherit_acl = 0`), acl(zM, "read")) }
	t.Cleanup(func() { restoreStarting = nil })
	_, res, err := restoreAt(t, f, samID, addon.RestoreRequest{NodeID: zD, At: at(1150)})
	restoreStarting = nil
	if err != nil || res.At.IsZero() || res.Remaining != 1 {
		t.Fatalf("%v at %v remaining %d", err, res.At, res.Remaining)
	}
	f.exec(upd(zM, `inherit_acl = 1`))
	undo := addon.RestoreRequest{NodeID: res.UndoNodeID, SpaceID: res.UndoSpaceID, At: res.At.Add(-time.Second)}
	if undo.NodeID != "" {
		undo.SpaceID = 0
	}
	if _, _, err := restoreAt(t, f, samID, undo); err != nil {
		t.Fatal(err)
	}
	if got := strings.ReplaceAll(tree(f), "D/G/0//T,", ""); got != before {
		t.Errorf("undo:\n%s\nbefore\n%s", got, before)
	}
}
