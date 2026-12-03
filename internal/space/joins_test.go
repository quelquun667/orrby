package space

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
)

// The scan records the root's dates in its mounts row (the API no longer
// does after a listing): a full scan and a scan of the root folder.
func TestScanRecordsRootTimes(t *testing.T) {
	f := newMountFixture(t)
	f.write("a.txt", "a")
	rootTimes := func() (int64, int64) {
		row, err := f.q.GetMount(f.ctx, f.spaceID)
		must(t, err)
		return row.RootMtimeNs.Int64, row.RootCtimeNs.Int64
	}
	disk := func() (int64, int64) {
		e, err := f.sp.Stat(f.ctx, Ref{Dir: true})
		must(t, err)
		return e.ModTime.UnixNano(), e.ChangeTime.UnixNano()
	}
	f.full()
	if gm, gc := rootTimes(); gm == 0 {
		t.Fatal("a full scan recorded no root dates")
	} else if dm, dc := disk(); gm != dm || gc != dc {
		t.Errorf("root dates %d %d, disk %d %d", gm, gc, dm, dc)
	}
	f.later(time.Second)
	f.write("b.txt", "b")
	must(t, f.sc.ScanDir(f.ctx, ""))
	if gm, gc := rootTimes(); true {
		if dm, dc := disk(); gm != dm || gc != dc {
			t.Errorf("after a scan of the root: dates %d %d, disk %d %d", gm, gc, dm, dc)
		}
	}
}

// While a full scan runs, RescanDir says it did not scan (ErrScanBusy).
func TestRescanDirBusyDuringFullScan(t *testing.T) {
	f := newMountFixture(t)
	f.write("a/x", "x")
	f.full()
	m := startReady(t, f)
	waitFor(t, 5*time.Second, "open", func() bool { _, err := m.Space(f.spaceID); return err == nil })
	run, err := m.get(f.spaceID)
	must(t, err)
	run.mu.Lock()
	run.fullRun = true
	run.mu.Unlock()
	if err := m.RescanDir(f.ctx, f.spaceID, "a"); !errors.Is(err, ErrScanBusy) {
		t.Errorf("RescanDir during a full scan = %v, want ErrScanBusy", err)
	}
	run.mu.Lock()
	run.fullRun = false
	run.mu.Unlock()
	must(t, m.RescanDir(f.ctx, f.spaceID, "a"))
}

// readDir reads a folder in batches and keeps every name of every batch.
func TestReadDirInBatches(t *testing.T) {
	f := newMountFixture(t)
	for _, n := range []string{"a", "b", "c", "d", "e"} {
		f.write("dir/"+n, n)
	}
	was := readDirBatch
	readDirBatch = 2
	defer func() { readDirBatch = was }()
	list, err := f.sp.List(f.ctx, Ref{Path: "dir"})
	if err != nil || len(list) != 5 {
		t.Fatalf("List = %d entries, %v; want 5", len(list), err)
	}
	f.full()
	if f.count() != 6 {
		t.Errorf("indexed %d items, want 6", f.count())
	}
}

// A full scan starts with Maintain: what a crash left in .trash/.purge-*
// goes, the rest of the trash stays.
func TestFullScanCleansPurges(t *testing.T) {
	f := newMountFixture(t)
	left := ".purge-" + uuid.NewString()
	f.write(".trash/"+left+"/deep/file", "crash")
	f.write(".trash/b1/old.txt", "o")
	f.write("keep.txt", "k")
	f.full()
	if exists(t, f.abs(".trash/"+left)) {
		t.Error("a full scan kept a purge a crash left aside")
	}
	if !exists(t, f.abs(".trash/b1/old.txt")) || !exists(t, f.abs("keep.txt")) {
		t.Error("the full scan removed something else")
	}
}

// startReady starts a manager on a space whose last scan finished, so no
// full scan runs at start.
func startReady(t *testing.T, f *mfix) *Manager {
	t.Helper()
	if _, err := f.db.ExecContext(f.ctx, `UPDATE mounts SET state = 'ready', scan_started_at = 100, scan_finished_at = 200 WHERE space_id = ?`, f.spaceID); err != nil {
		t.Fatal(err)
	}
	m := NewManager(ManagerConfig{DB: f.db, MountsDir: f.mounts, DataDir: f.data, CheckEvery: time.Hour})
	ctx, cancel := context.WithCancel(f.ctx)
	done := make(chan error, 1)
	go func() { done <- m.Start(ctx) }()
	t.Cleanup(func() {
		cancel()
		if err := <-done; err != nil {
			t.Error(err)
		}
	})
	return m
}

// Without a full scan at start, the manager still runs Maintain once.
func TestManagerStartCleansPurgesWithoutFullScan(t *testing.T) {
	f := newMountFixture(t)
	f.write("keep.txt", "k")
	left := ".purge-" + uuid.NewString()
	f.full()
	f.write(".trash/"+left+"/file", "crash") // after the last scan, as a crash would
	startReady(t, f)
	waitFor(t, 5*time.Second, "leftover purge removed at start", func() bool {
		return !exists(t, f.abs(".trash/"+left))
	})
	if !exists(t, f.abs("keep.txt")) {
		t.Error("maintenance removed a live file")
	}
}

// The manager gives its watcher the space's index, so Moved finds the
// folders of an outside rename that watched no longer holds.
func TestManagerWatcherHasIndex(t *testing.T) {
	f := newMountFixture(t)
	f.write("a/b/c.txt", "c")
	f.full()
	m := startReady(t, f)
	waitFor(t, 5*time.Second, "watcher with an index", func() bool {
		run, err := m.get(f.spaceID)
		if err != nil {
			return false
		}
		run.mu.Lock()
		w := run.watcher
		run.mu.Unlock()
		if w == nil {
			return false
		}
		w.mu.Lock()
		defer w.mu.Unlock()
		return w.index != nil
	})
}
