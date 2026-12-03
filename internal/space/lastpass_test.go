package space

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/google/uuid"
)

// asidePurges lists what .trash holds under the purge prefix.
func asidePurges(t *testing.T, f *mfix) []string {
	t.Helper()
	m, err := filepath.Glob(f.abs(".trash/" + purgePrefix + "*"))
	must(t, err)
	return m
}

// A crash between PurgeLater and the commit: the database never forgot the
// item, so the next start puts it back where it was; once the database has
// forgotten it (the commit went through), the next maintenance removes it.
func TestCrashedPurgeIsPutBackOrRemoved(t *testing.T) {
	f := newMountFixture(t)
	f.write("d/a.txt", "a")
	f.write("d/b.txt", "b")
	f.full()
	a := f.mustNode("d/a.txt")

	// PurgeLater, then the process dies: no commit, no FinishPurge.
	tok, err := f.sp.PurgeLater(f.ctx, "d/a.txt")
	if err != nil || tok == "" {
		t.Fatalf("PurgeLater = %q, %v", tok, err)
	}
	if exists(t, f.abs("d/a.txt")) || !exists(t, f.abs(".trash/.purge-"+tok+fromSuffix)) {
		t.Fatal("not put aside with its .from")
	}

	// A new start on the same folder and the same database.
	m := NewManager(ManagerConfig{DB: f.db, MountsDir: f.mounts, DataDir: f.data, CheckEvery: time.Hour})
	ctx, cancel := context.WithCancel(f.ctx)
	done := make(chan error, 1)
	go func() { done <- m.Start(ctx) }()
	waitFor(t, 5*time.Second, "ready", func() bool {
		st, err := m.Status(f.spaceID)
		return err == nil && st.Progress.State == StateReady
	})
	cancel()
	must(t, <-done)
	if b, err := os.ReadFile(f.abs("d/a.txt")); err != nil || string(b) != "a" {
		t.Fatalf("d/a.txt not put back: %q, %v", b, err)
	}
	if left := asidePurges(t, f); len(left) != 0 {
		t.Errorf("left aside: %v", left)
	}
	if n := f.node("d/a.txt"); n.ID != a.ID {
		t.Errorf("node of d/a.txt = %q, was %q", n.ID, a.ID)
	}

	// The commit went through this time (the node is gone), then the crash.
	tok, err = f.sp.PurgeLater(f.ctx, "d/a.txt")
	if err != nil || tok == "" {
		t.Fatalf("PurgeLater = %q, %v", tok, err)
	}
	if _, err := f.db.ExecContext(f.ctx, `DELETE FROM nodes WHERE id = ?`, a.ID); err != nil {
		t.Fatal(err)
	}
	sp := restarted(t, f)
	must(t, sp.Maintain(f.ctx))
	if exists(t, f.abs("d/a.txt")) {
		t.Error("an item the database forgot was put back")
	}
	if left := asidePurges(t, f); len(left) != 0 {
		t.Errorf("left aside: %v", left)
	}
}

// restarted opens the space as the manager does after a restart.
func restarted(t *testing.T, f *mfix) *MountedSpace {
	t.Helper()
	sp, err := OpenMounted(f.cfg())
	must(t, err)
	sp.keeps = NewStoreIndex(f.db, f.spaceID).Holds
	return sp
}

// An item of the trash put aside, then a crash: the database still has it
// in the trash at that place, so it goes back there (its batch made again).
// A purge put aside before .from files, and a .from alone, are removed.
func TestCrashedPurgeOfTrashAndOldFormat(t *testing.T) {
	f := newMountFixture(t)
	f.write("t.txt", "t")
	f.full()
	n := f.mustNode("t.txt")
	if _, err := f.sp.Trash(f.ctx, Ref{Path: "t.txt"}, "b1"); err != nil {
		t.Fatal(err)
	}
	if _, err := f.db.ExecContext(f.ctx,
		`UPDATE nodes SET deleted_at = 1, trash_batch = 'b1', trash_rel_path = '.trash/b1/t.txt' WHERE id = ?`, n.ID); err != nil {
		t.Fatal(err)
	}
	tok, err := f.sp.PurgeLater(f.ctx, ".trash/b1/t.txt")
	if err != nil || tok == "" {
		t.Fatalf("PurgeLater = %q, %v", tok, err)
	}
	old := purgePrefix + uuid.NewString()
	must(t, os.MkdirAll(f.abs(".trash/"+old+"/x"), 0o700))
	alone := f.abs(".trash/" + purgePrefix + uuid.NewString() + fromSuffix)
	must(t, os.WriteFile(alone, []byte("t.txt"), 0o600))

	sp := restarted(t, f)
	must(t, sp.Maintain(f.ctx))
	if !exists(t, f.abs(".trash/b1/t.txt")) {
		t.Error("the trash item was not put back")
	}
	if left := asidePurges(t, f); len(left) != 0 {
		t.Errorf("left aside: %v", left)
	}
}

// The totals shown come from the index: scans of one folder do not add up
// (241, 264, 272... for 243 indexed), and an offline space keeps them.
func TestScanTotalsFromTheIndex(t *testing.T) {
	f := newMountFixture(t)
	f.write("a/one.txt", "1")
	f.write("a/two.txt", "22")
	f.write("b/three.txt", "333")
	f.full()
	want := func(when string, files, dirs, bytes int64) {
		t.Helper()
		p := f.sc.Progress()
		if p.Files != files || p.Dirs != dirs || p.Bytes != bytes {
			t.Errorf("%s: %d files, %d dirs, %d bytes; want %d, %d, %d", when, p.Files, p.Dirs, p.Bytes, files, dirs, bytes)
		}
	}
	want("after the full scan", 3, 2, 6)
	for range 3 {
		must(t, f.sc.ScanDirListed(f.ctx, "a"))
		must(t, f.sc.ScanDir(f.ctx, ""))
	}
	want("after folder scans", 3, 2, 6)
	f.write("a/four.txt", "4444")
	must(t, f.sc.ScanDir(f.ctx, "a"))
	want("after a new file", 4, 2, 10)

	// The folder goes away: offline, the index's totals stay.
	must(t, os.Rename(f.root, f.root+".away"))
	if err := f.sc.RunFull(f.ctx, false); !errors.Is(err, ErrOffline) {
		t.Fatalf("RunFull = %v, want offline", err)
	}
	if st := f.sc.Progress().State; st != StateOffline {
		t.Fatalf("state = %s", st)
	}
	want("offline", 4, 2, 10)

	// A restart while offline: a new scanner has counted nothing yet.
	f.sc = NewScanner(f.sp, f.idx)
	if err := f.sc.RunFull(f.ctx, false); !errors.Is(err, ErrOffline) {
		t.Fatalf("RunFull after a restart = %v, want offline", err)
	}
	want("offline after a restart", 4, 2, 10)
}

// FinishPurge and CancelPurge leave no .from behind.
func TestPurgeLeavesNoFrom(t *testing.T) {
	f := newMountFixture(t)
	f.write("a.txt", "a")
	f.write("b.txt", "b")
	tok, err := f.sp.PurgeLater(f.ctx, "a.txt")
	must(t, err)
	must(t, f.sp.FinishPurge(f.ctx, tok))
	tok, err = f.sp.PurgeLater(f.ctx, "b.txt")
	must(t, err)
	must(t, f.sp.CancelPurge(f.ctx, tok))
	if left := asidePurges(t, f); len(left) != 0 || !exists(t, f.abs("b.txt")) {
		t.Errorf("left aside: %v", left)
	}
}
