package api

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"
	"time"

	"github.com/quelquun667/orrby/internal/db/store"
)

// One user asking every ?recent= in turn on a database that hangs, leaving
// each request at once, runs at most homeUserRunningMax computations, not
// one per limit; another user still gets their own.
func TestHomeComputationsBoundedPerUser(t *testing.T) {
	f := newFilesTest(t)
	db := &gateDB{DBTX: f.db, name: "ListSpaces", gate: make(chan struct{})}
	t.Cleanup(func() {
		close(db.gate)
		waitFor(t, "every computation done", func() bool {
			f.srv.homeMemo.mu.Lock()
			defer f.srv.homeMemo.mu.Unlock()
			return len(f.srv.homeMemo.running) == 0
		})
	})
	f.srv.q = store.New(db)
	now := time.Now()
	f.srv.now = func() time.Time { return now }

	// A caller that leaves before the server has started its computation
	// starts none (right: nobody is waiting), however slow the machine. So
	// the callers that must start one leave once it has started; the others,
	// over the bound, only have to leave at once.
	for n := 0; n <= homeRecentMax; n++ {
		target := "/api/v1/home?recent=" + strconv.Itoa(n)
		within(t, 5*time.Second, "a caller that leaves", func() {
			if n < homeUserRunningMax {
				homeLeavingOnceCalls(f, f.alexC, target, db, n+1)
				return
			}
			homeLeaving(f, f.alexC, target, 5*time.Millisecond)
		})
	}
	waitFor(t, "the computations started", func() bool { return db.calls.Load() >= homeUserRunningMax })
	time.Sleep(20 * time.Millisecond) // a computation past the bound would show by now
	if n := db.calls.Load(); n != homeUserRunningMax {
		t.Errorf("%d computations under way for one user, want %d", n, homeUserRunningMax)
	}
	within(t, 5*time.Second, "another user", func() {
		homeLeavingOnceCalls(f, f.adminC, "/api/v1/home", db, homeUserRunningMax+1)
	})
	waitFor(t, "another user's computation", func() bool { return db.calls.Load() == homeUserRunningMax+1 })
}

// homeLeavingOnceCalls asks for the home page and leaves once db has seen
// calls queries (or after 5 seconds, which fails the test's checks).
func homeLeavingOnceCalls(f *filesTest, c *http.Cookie, target string, db *gateDB, calls int) {
	ctx, cancel := context.WithCancel(f.t.Context())
	defer cancel()
	go func() {
		defer cancel()
		for deadline := time.Now().Add(5 * time.Second); int(db.calls.Load()) < calls && time.Now().Before(deadline); {
			time.Sleep(time.Millisecond)
		}
	}()
	r := httptest.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	r.AddCookie(c)
	f.h.ServeHTTP(httptest.NewRecorder(), r)
}
