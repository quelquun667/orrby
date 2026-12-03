package tools

import (
	"net/http"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// PlanCached is the whole decision of a call that must not wait for a check
// (#344): the last answer is always given; a stale answer starts a check only
// when none runs; "checking" is true while one runs or starts.
func TestPlanCached(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	cases := []struct {
		name    string
		checked time.Time
		ok      bool
		running bool
		want    CachePlan
	}{
		{"nothing learnt yet", time.Time{}, false, false, CachePlan{Answer: false, Start: true, Checking: true}},
		{"nothing learnt, a check runs", time.Time{}, false, true, CachePlan{Answer: false, Start: false, Checking: true}},
		{"fresh ok", now.Add(-freshOK + time.Second), true, false, CachePlan{Answer: true}},
		{"stale ok", now.Add(-freshOK), true, false, CachePlan{Answer: true, Start: true, Checking: true}},
		{"stale ok, a check runs", now.Add(-freshOK), true, true, CachePlan{Answer: true, Checking: true}},
		{"fresh failure", now.Add(-freshFailed + time.Second), false, false, CachePlan{}},
		{"stale failure", now.Add(-freshFailed), false, false, CachePlan{Start: true, Checking: true}},
		{"an ok stays fresh longer than a failure", now.Add(-freshFailed), true, false, CachePlan{Answer: true}},
	}
	for _, tc := range cases {
		if got := PlanCached(tc.checked, now, tc.ok, tc.running); got != tc.want {
			t.Errorf("%s: PlanCached = %+v, want %+v", tc.name, got, tc.want)
		}
	}
}

// Status answers at once while a check is held, and runs one check however
// often it is asked (#344): ten calls during the check start no other.
func TestStatusRunsOneCheckAtATime(t *testing.T) {
	var jobs atomic.Int32
	started := make(chan struct{}, 16)
	hold := make(chan struct{})
	released := make(chan struct{})
	service := fakeService(t, func(string) {
		jobs.Add(1)
		started <- struct{}{}
	}, func(w http.ResponseWriter) {
		select {
		case <-hold:
		case <-released:
		}
		d := sampleSeconds
		writeJSON(w, http.StatusOK, Probe{Format: "mov", Duration: &d, Streams: []Stream{}})
	})
	t.Cleanup(func() { close(released) })
	clock := time.Unix(1_700_000_000, 0)
	var mu sync.Mutex
	now := func() time.Time { mu.Lock(); defer mu.Unlock(); return clock }
	c, _ := newRemote(t, service.URL, now)

	status := func(want, wantChecking bool, when string) {
		t.Helper()
		type pair struct{ ok, checking bool }
		got := make(chan pair, 1)
		go func() { ok, checking := c.Status(); got <- pair{ok, checking} }()
		select {
		case p := <-got:
			if p.ok != want || p.checking != wantChecking {
				t.Fatalf("%s: Status() = %+v, want available %v checking %v", when, p, want, wantChecking)
			}
		case <-time.After(checkTimeout / 3):
			t.Fatalf("%s: Status() waited for the check", when)
		}
	}
	status(false, true, "nothing learnt yet")
	select {
	case <-started:
	case <-time.After(checkTimeout / 3):
		t.Fatal("no check started")
	}
	for range 10 {
		status(false, true, "during the check")
	}
	select {
	case <-started:
		t.Fatalf("a second check started (%d jobs): one at a time", jobs.Load())
	case <-time.After(300 * time.Millisecond):
	}
	close(hold)
	if !c.Available(t.Context()) {
		t.Fatal("Available() = false once the service answers")
	}
	if n := jobs.Load(); n != 1 {
		t.Fatalf("%d jobs for ten calls and one wait, want 1", n)
	}
	status(true, false, "after the check")

	var nilClient *Client
	if ok, checking := nilClient.Status(); ok || checking {
		t.Error("a nil client is available or checking")
	}
}

// panicTransport stands for a check that panics (a fake check: the real one
// does not, but a panic must not leave "checking" true for good).
type panicTransport struct{}

func (panicTransport) RoundTrip(*http.Request) (*http.Response, error) { panic("the check panicked") }

// A check that panics (recovered here, as net/http recovers a handler) still
// clears "checking" and wakes its waiters, so the next Status starts a new
// check (#344).
func TestStatusStartsANewCheckAfterAPanickingOne(t *testing.T) {
	var jobs atomic.Int32
	service := fakeService(t, func(string) { jobs.Add(1) }, func(w http.ResponseWriter) {
		d := sampleSeconds
		writeJSON(w, http.StatusOK, Probe{Format: "mov", Duration: &d, Streams: []Stream{}})
	})
	c, _ := newRemote(t, service.URL, nil)
	realHTTP, realLong := c.http.Transport, c.long.Transport
	c.http.Transport, c.long.Transport = panicTransport{}, panicTransport{}

	func() {
		defer func() {
			if recover() == nil {
				t.Error("the fake check did not panic")
			}
		}()
		c.Available(t.Context())
	}()
	c.mu.Lock()
	still := c.checking != nil
	c.mu.Unlock()
	if still {
		t.Fatal("c.checking stays set after a panicking check")
	}

	c.http.Transport, c.long.Transport = realHTTP, realLong
	if ok, checking := c.Status(); ok || !checking {
		t.Fatalf("Status() = {%v %v} after the panic, want a new check started", ok, checking)
	}
	if !c.Available(t.Context()) {
		t.Fatal("Available() = false once the service answers")
	}
	if n := jobs.Load(); n != 1 {
		t.Fatalf("%d jobs, want 1 (the new check)", n)
	}
}
