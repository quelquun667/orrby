package tools

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// AnswerKnown is the whole decision of toolsAnswered (#160): no check ended
// yet (zero), no answer; any check that ended, whatever it found, one.
func TestAnswerKnown(t *testing.T) {
	if AnswerKnown(time.Time{}) {
		t.Error("AnswerKnown(zero) = true, want false: no check ended yet")
	}
	if !AnswerKnown(time.Unix(1_700_000_000, 0)) {
		t.Error("AnswerKnown(a check's time) = false, want true")
	}
}

// Answered is false until the first check ends, then true for good: during
// the next check (the service still absent), Status says a check runs and
// Answered says its "unavailable" is a real answer, not a missing one (#160).
func TestAnsweredBeforeAndAfterTheFirstCheck(t *testing.T) {
	var calls atomic.Int32
	hold := make(chan struct{})
	var release sync.Once
	open := func() { release.Do(func() { close(hold) }) }
	service := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) > 1 {
			select {
			case <-hold:
			case <-r.Context().Done():
			}
		}
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	t.Cleanup(service.Close)
	t.Cleanup(open)
	clock := time.Unix(1_700_000_000, 0)
	var mu sync.Mutex
	now := func() time.Time { mu.Lock(); defer mu.Unlock(); return clock }
	c, _ := newRemote(t, service.URL, now)

	if c.Answered() {
		t.Fatal("Answered() = true before any check")
	}
	if ok, checking := c.Status(); ok || !checking {
		t.Fatalf("first Status() = {%v %v}, want a check started", ok, checking)
	}
	if c.Answered() {
		t.Fatal("Answered() = true while the first check runs")
	}
	if c.Available(t.Context()) {
		t.Fatal("Available() = true, the service answers 503")
	}
	if !c.Answered() {
		t.Fatal("Answered() = false once the first check ended")
	}

	// The failure is stale (11 s, over the 10 s it is trusted): Status starts
	// a second check, held by the service.
	mu.Lock()
	clock = clock.Add(11 * time.Second)
	mu.Unlock()
	if ok, checking := c.Status(); ok || !checking {
		t.Fatalf("Status() with a stale failure = {%v %v}, want a new check", ok, checking)
	}
	if !c.Answered() {
		t.Fatal("Answered() = false while a later check runs: the last answer is known")
	}
	open()
	c.Available(t.Context())
	if !c.Answered() {
		t.Fatal("Answered() = false after the second check")
	}

	var nilClient *Client
	if nilClient.Answered() {
		t.Error("a nil client has an answer")
	}
}

// A check whose caller left (a request abandoned while the first check runs)
// learnt nothing about the service: Answered must stay false, or the page
// would say "unavailable" for a service nobody got an answer from (#160).
func TestACheckCancelledByItsCallerIsNotAnAnswer(t *testing.T) {
	started := make(chan struct{})
	var once sync.Once
	service := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		once.Do(func() { close(started) })
		<-r.Context().Done()
	}))
	t.Cleanup(service.Close)
	c, _ := newRemote(t, service.URL, time.Now)

	ctx, cancel := context.WithCancel(t.Context())
	t.Cleanup(cancel)
	result := make(chan bool, 1)
	go func() { result <- c.Available(ctx) }()
	<-started
	cancel()
	if <-result {
		t.Fatal("Available() = true for a check its caller abandoned")
	}
	if c.Answered() {
		t.Fatal("Answered() = true after a check its caller abandoned: nothing was learnt")
	}
	if ok, _ := c.Status(); ok {
		t.Fatal("Status() says available after an abandoned check")
	}
}
