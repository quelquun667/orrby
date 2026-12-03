package addonhost

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/quelquun667/orrby/internal/api"
)

// serveAsync sends one request through h and returns its status code once
// it is answered.
func serveAsync(h http.Handler) <-chan int {
	code := make(chan int, 1)
	go func() {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/x", nil))
		code <- rec.Code
	}()
	return code
}

// waitEntered waits, up to 5 s, for a request to reach a blocking addon.
func waitEntered(t *testing.T, entered <-chan struct{}) {
	t.Helper()
	select {
	case <-entered:
	case <-time.After(5 * time.Second):
		t.Fatal("the request never reached the addon")
	}
}

// blockingWithStop is a blocking addon that records how many requests were
// in flight when its Stop ran (-1: Stop never ran).
func blockingWithStop(id string, requires ...string) (*blocking, *atomic.Int32) {
	b := &blocking{fake: &fake{id: id, requires: requires}, release: make(chan struct{}), entered: make(chan struct{}, 8)}
	var atStop atomic.Int32
	atStop.Store(-1)
	b.onStop = func() { atStop.Store(b.inflight.Load()) }
	return b, &atStop
}

// stopsAfterItsRequests runs stop (which puts the blocking addon b in
// error or removes what it requires) with one request in flight in b, and
// checks that b's gate closes at once (a handler fetched before gets 404
// without reaching b), that b's Stop waits for the request, and that the
// request is answered by b (run with -race).
func stopsAfterItsRequests(t *testing.T, reg *Registry, b *blocking, atStop *atomic.Int32, stop func()) {
	t.Helper()
	h, _ := reg.Route(b.id)
	run := reg.byID[b.id].cur.Load()
	code := serveAsync(h)
	waitEntered(t, b.entered)

	stopped := make(chan struct{})
	go func() {
		defer close(stopped)
		stop()
	}()
	waitGateClosed(t, run)
	checkRefused(t, h)
	select {
	case <-stopped:
		t.Fatal("the stop ended with a request in flight")
	case <-time.After(100 * time.Millisecond):
	}
	if b.stopped.Load() != 0 {
		t.Fatal("Stop ran with a request in flight")
	}
	close(b.release)
	if c := <-code; c != http.StatusTeapot {
		t.Fatalf("the request in flight got %d", c)
	}
	select {
	case <-stopped:
	case <-time.After(5 * time.Second):
		t.Fatal("the stop never ended")
	}
	if atStop.Load() != 0 || b.stopped.Load() != 1 {
		t.Fatalf("Stop ran with %d requests in flight (stopped %d)", atStop.Load(), b.stopped.Load())
	}
	if _, state := reg.Route(b.id); state != api.AddonInError {
		t.Fatalf("%s is %v, want in error", b.id, state)
	}
}

// Removing an addon puts the ones that require it in error the way the
// removed one stops: their requests in flight finish before their Stop, and
// a handler fetched before the removal no longer reaches them.
func TestApplyRemoveDrainsTheDependents(t *testing.T) {
	database := testDB(t)
	base := &fake{id: "base"}
	dep, atStop := blockingWithStop("dep", "base")
	reg := applyRegistry(t, database, t.TempDir(), 10*time.Second, base, dep)
	mustApply(t, reg, Change{ID: "base"}, Change{ID: "dep"})

	stopsAfterItsRequests(t, reg, dep, atStop, func() {
		if _, err := reg.Apply(context.Background(), Plan{Changes: []Change{{ID: "base", Remove: true}}}); err != nil {
			t.Error(err)
		}
	})
	if _, state := reg.Route("base"); state != api.AddonAbsent || base.stopped.Load() != 1 {
		t.Fatalf("base: %v, stopped %d", state, base.stopped.Load())
	}
}

// An addon put in error by TooManyPanics lets its requests in flight finish
// before its Stop too.
func TestTooManyPanicsDrainsTheRequests(t *testing.T) {
	database := testDB(t)
	b, atStop := blockingWithStop("busy")
	reg := applyRegistry(t, database, t.TempDir(), 10*time.Second, b)
	mustApply(t, reg, Change{ID: "busy"})

	stopsAfterItsRequests(t, reg, b, atStop, func() { reg.TooManyPanics(ownerPrefix + "busy") })
}
