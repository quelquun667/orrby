package space

import (
	"context"
	"errors"
	"fmt"
	"os"
	"sync"
	"testing"
	"time"
)

func waitFor(t *testing.T, d time.Duration, what string, ok func() bool) time.Duration {
	t.Helper()
	start := time.Now()
	for time.Since(start) < d {
		if ok() {
			return time.Since(start)
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("not within %s: %s", d, what)
	return 0
}

// The manager resumes a scan cut by a restart, watches the folders with
// fsnotify, sees changes made by other programs within seconds, and puts a
// folder that went away offline without touching its index.
func TestManagerScansWatchesAndGoesOffline(t *testing.T) {
	f := newMountFixture(t)
	f.write("a/one.txt", "1")
	f.write("a/two.txt", "2")
	f.write("b/three.txt", "3")
	// The last scan was cut short by a restart.
	if _, err := f.db.ExecContext(f.ctx, `UPDATE mounts SET state = 'scanning', scan_started_at = 100 WHERE space_id = ?`, f.spaceID); err != nil {
		t.Fatal(err)
	}
	m := NewManager(ManagerConfig{DB: f.db, MountsDir: f.mounts, DataDir: f.data, CheckEvery: 200 * time.Millisecond})
	ctx, cancel := context.WithCancel(f.ctx)
	done := make(chan error, 1)
	go func() { done <- m.Start(ctx) }()
	defer func() {
		cancel()
		if err := <-done; err != nil {
			t.Error(err)
		}
	}()
	id := f.spaceID
	waitFor(t, 5*time.Second, "ready and watched", func() bool {
		st, err := m.Status(id)
		return err == nil && st.Progress.State == StateReady && st.Watch == WatchOn && st.Watches == 3
	})
	row, err := f.q.GetMount(f.ctx, id)
	if err != nil || row.State != "ready" || row.Files != 3 || row.Dirs != 2 || !row.ScanFinishedAt.Valid || !row.RootIno.Valid {
		t.Fatalf("mounts row = %+v, %v", row, err)
	}
	one, two := f.mustNode("a/one.txt"), f.mustNode("a/two.txt")

	// Another shell: echo >>, mv, rm, a new file.
	fh, err := os.OpenFile(f.abs("a/one.txt"), os.O_APPEND|os.O_WRONLY, 0)
	must(t, err)
	_, _ = fh.WriteString("\n")
	_ = fh.Close()
	must(t, os.Rename(f.abs("a/two.txt"), f.abs("b/two.txt")))
	must(t, os.Remove(f.abs("b/three.txt")))
	f.write("a/four.txt", "4")
	took := waitFor(t, 15*time.Second, "changes indexed", func() bool {
		n1, n2 := f.node("a/one.txt"), f.node("b/two.txt")
		return n1.Size == 2 && n1.ID == one.ID && n2.ID == two.ID &&
			f.node("b/three.txt").ID == "" && f.node("a/four.txt").ID != ""
	})
	t.Logf("changes seen in %s", took)

	// Flags.
	sp, err := m.Space(id)
	if err != nil {
		t.Fatal(err)
	}
	must(t, m.Update(id, true, false))
	if !sp.ReadOnly() {
		t.Error("Update did not apply read-only")
	}
	must(t, m.RescanDir(f.ctx, id, "a"))
	if _, err := m.Space(99); !errors.Is(err, ErrNoSuchMount) {
		t.Errorf("Space(99) = %v", err)
	}

	// The folder goes away: offline, index kept; it comes back by itself.
	n := f.count()
	must(t, os.Rename(f.root, f.root+".away"))
	waitFor(t, 5*time.Second, "offline", func() bool {
		st, _ := m.Status(id)
		_, err := m.Space(id)
		return st.Progress.State == StateOffline && errors.Is(err, ErrOffline)
	})
	if f.count() != n {
		t.Errorf("offline space lost items: %d, was %d", f.count(), n)
	}
	must(t, os.Rename(f.root+".away", f.root))
	waitFor(t, 5*time.Second, "back", func() bool {
		st, _ := m.Status(id)
		return st.Progress.State == StateReady
	})
	if f.count() != n || f.mustNode("b/two.txt").ID != two.ID {
		t.Error("index changed after the folder came back")
	}
	must(t, m.Remove(id))
	if _, err := m.Status(id); !errors.Is(err, ErrNoSuchMount) {
		t.Errorf("Status after Remove = %v", err)
	}
}

// Past the inotify limit the watch says partial.
func TestWatcherPartial(t *testing.T) {
	f := newMountFixture(t)
	for _, d := range []string{"a", "b", "c"} {
		f.write(d+"/x", "x")
	}
	w := NewWatcher(f.sp, nil, nil)
	w.limit = 2
	ctx, cancel := context.WithCancel(f.ctx)
	defer cancel()
	go func() { _ = w.Run(ctx) }()
	for _, d := range []string{"a", "b", "c"} {
		must(t, w.Add(d))
	}
	waitFor(t, 2*time.Second, "partial", func() bool {
		st, n := w.State()
		return st == WatchPartial && n == 2
	})
}

// A space reported ready has no full scan running: RescanDir right after the
// ready state is published scans the folder instead of answering
// ErrScanBusy. The hook holds the manager between publishing the state and
// what follows, so the check does not depend on timing.
func TestManagerReadyMeansFullScanOver(t *testing.T) {
	f := newMountFixture(t)
	f.write("a/one.txt", "1")
	reached, release := make(chan State, 1), make(chan struct{})
	var once sync.Once
	afterFullScan = func(id int64, st State) {
		if id != f.spaceID {
			return
		}
		once.Do(func() {
			reached <- st
			<-release
		})
	}
	t.Cleanup(func() { afterFullScan = nil })

	m := NewManager(ManagerConfig{DB: f.db, MountsDir: f.mounts, DataDir: f.data, CheckEvery: time.Hour})
	ctx, cancel := context.WithCancel(f.ctx)
	done := make(chan error, 1)
	go func() { done <- m.Start(ctx) }()
	defer func() {
		cancel()
		if err := <-done; err != nil {
			t.Error(err)
		}
	}()
	defer close(release)

	var st State
	select {
	case st = <-reached:
	case <-time.After(20 * time.Second):
		t.Fatal("the first full scan did not end")
	}
	if st != StateReady {
		t.Fatalf("first full scan ended %s, want ready", st)
	}
	if s, err := m.Status(f.spaceID); err != nil || s.Progress.State != StateReady {
		t.Fatalf("status = %+v, %v; want ready", s, err)
	}
	if err := m.RescanDir(f.ctx, f.spaceID, "a"); err != nil {
		t.Fatalf("RescanDir on a ready space = %v, want nil", err)
	}
}

// RescanDir reads the full-scan flag under the run's lock. Called in a loop
// while a full scan starts and ends, an unlocked read of it is a data race
// (the test runs under -race in CI): the loop goes on until the scan is over
// and RescanDir scans the folder itself.
func TestRescanDirReadsFullScanFlagUnderLock(t *testing.T) {
	f := newMountFixture(t)
	for i := range 200 {
		f.write(fmt.Sprintf("a/f%03d.txt", i), "x")
	}
	m := NewManager(ManagerConfig{DB: f.db, MountsDir: f.mounts, DataDir: f.data, CheckEvery: time.Hour})
	ctx, cancel := context.WithCancel(f.ctx)
	done := make(chan error, 1)
	go func() { done <- m.Start(ctx) }()
	defer func() {
		cancel()
		if err := <-done; err != nil {
			t.Error(err)
		}
	}()

	busy := 0
	deadline := time.Now().Add(20 * time.Second)
	for time.Now().Before(deadline) {
		err := m.RescanDir(f.ctx, f.spaceID, "a")
		if err == nil {
			if busy == 0 {
				t.Log("the full scan ended before the first call: the loop saw no busy answer")
			}
			return
		}
		if errors.Is(err, ErrScanBusy) {
			busy++
		}
	}
	t.Fatal("RescanDir never scanned the folder: the full scan did not end")
}
