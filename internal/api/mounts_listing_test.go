package api

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// slowMounts counts the folder scans and holds each until release closes.
type slowMounts struct {
	*fakeMounts
	scans   atomic.Int32
	release chan struct{}
}

func (s *slowMounts) RescanDir(ctx context.Context, id int64, rel string) error {
	s.scans.Add(1)
	if s.release != nil {
		<-s.release
	}
	return s.fakeMounts.RescanDir(ctx, id, rel)
}

func TestMountedListingScansGated(t *testing.T) {
	m := newMountEnv(t)
	id := m.mount("music")
	m.write("music/docs/a.txt", "a")
	docs := m.index(id, "", "docs", true)
	sm := &slowMounts{fakeMounts: m.fm}
	m.srv.mounts = sm
	touch := func(rel string) {
		at := time.Now().Add(time.Duration(sm.scans.Load()+1) * time.Minute)
		if err := os.Chtimes(filepath.Join(m.mounts, rel), at, at); err != nil {
			t.Fatal(err)
		}
	}
	list := func(target string) {
		wantStatus(t, m.do(http.MethodGet, target, nil, withCookie(m.adminC)), http.StatusOK)
	}
	docsPath := "/api/v1/nodes/" + docs + "/children"

	// Changed every time: one scan per rescanGap, not one per listing.
	list(docsPath)
	touch("music/docs")
	list(docsPath)
	if n := sm.scans.Load(); n != 1 {
		t.Fatalf("two listings of a changing folder within %v: %d scans, want 1", rescanGap, n)
	}
	m.clock = m.clock.Add(rescanGap + time.Second)
	list(docsPath)
	if n := sm.scans.Load(); n != 2 {
		t.Fatalf("a listing after %v: %d scans, want 2", rescanGap, n)
	}

	// Unchanged since its scan: the recorded times keep it from scanning,
	// the root included.
	m.clock = m.clock.Add(rescanGap + time.Second)
	list(docsPath)
	list(spacePath(id))
	m.clock = m.clock.Add(rescanGap + time.Second)
	list(spacePath(id))
	if n := sm.scans.Load(); n != 3 {
		t.Errorf("an unchanged folder, then the root twice: %d scans in all, want 3 (the root once)", n)
	}

	// Many listings at once: one scan, the others wait for it.
	m.clock = m.clock.Add(rescanGap + time.Second)
	touch("music/docs")
	sm.release = make(chan struct{})
	before := sm.scans.Load()
	var wg sync.WaitGroup
	var released atomic.Bool
	var early atomic.Int32 // listings answered before the scan ended
	for range 6 {
		wg.Go(func() {
			list(docsPath)
			if !released.Load() {
				early.Add(1)
			}
		})
	}
	for sm.scans.Load() == before {
		time.Sleep(time.Millisecond)
	}
	time.Sleep(50 * time.Millisecond)
	released.Store(true)
	close(sm.release)
	wg.Wait()
	if n := sm.scans.Load() - before; n != 1 {
		t.Errorf("6 listings at once: %d scans, want 1", n)
	}
	if n := early.Load(); n != 0 {
		t.Errorf("%d listings answered from the index before the running scan ended, want them to wait", n)
	}
	if !m.fm.called(fmt.Sprintf("dir:%d:docs", id)) {
		t.Error("the scan did not reach the manager")
	}
}
