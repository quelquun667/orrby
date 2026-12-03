package videopreviews

import (
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/quelquun667/orrby/internal/addon"
)

// A video that makes ffmpeg run over its limit fails each try with the plain
// error addonhost.toolsError gives a 504 "timeout": the try is counted and
// delayed, so the video is given up after maxAttempts and, meanwhile, the
// next video is not held back (the queue used to take the same job again
// for ever, because a timeout was taken for an unavailable service).
func TestOneSlowVideoDoesNotHoldTheQueue(t *testing.T) {
	e := newEnv(t, true)
	slow, other := e.video("a-slow", 640, 360, 10), e.video("b-other", 640, 360, 10)
	e.tools.probeErr["a-slow"] = fmt.Errorf("tools: probe: %w", errors.New("timeout: the job took longer than its limit (504)"))
	e.change(slow, addon.ChangeCreated)
	e.change(other, addon.ChangeCreated)

	e.tick()
	if got := e.media("b-other").State; got != stateReady {
		t.Fatalf("after the first tick the other video is %q", got)
	}
	if got := e.count(`SELECT attempts FROM a_videopreviews_jobs WHERE node_id = 'a-slow'`); got != 1 {
		t.Fatalf("the slow video's attempts: %d, want 1 (counted)", got)
	}
	for range maxAttempts {
		e.later(time.Hour)
		e.tick()
	}
	if got := e.media("a-slow").State; got != stateFailed {
		t.Fatalf("after %d tries the slow video is %q, want failed", maxAttempts, got)
	}
	if e.tools.probes > 1+maxAttempts+1 {
		t.Fatalf("%d probes: the slow video was tried more than %d times", e.tools.probes, maxAttempts)
	}
}

// A 503 "busy" is the whole service being full, not this video: it is not
// counted against it, the queue waits as a whole (the other videos are not
// tried while it waits, since they would find the same full service), and
// everything goes on, with no try lost, when the service answers again.
func TestRepeatedBusyWaitsGloballyAndCountsNothing(t *testing.T) {
	e := newEnv(t, true)
	a, b := e.video("a", 640, 360, 10), e.video("b", 640, 360, 10)
	e.tools.probeErr["a"] = addon.ErrToolsUnavailable // what a 503 busy becomes
	e.change(a, addon.ChangeCreated)
	e.change(b, addon.ChangeCreated)

	e.tick()
	probes := e.tools.probes
	for range 10 {
		e.later(20 * time.Minute) // longer than the longest wait: a try each time
		e.tick()
	}
	if got := e.count(`SELECT attempts FROM a_videopreviews_jobs WHERE node_id = 'a'`); got != 0 {
		t.Fatalf("busy counted against the video: attempts %d", got)
	}
	if e.tools.probes != probes+10 {
		t.Fatalf("probes: %d, want one per wait (%d): the queue must try the same job once per wait", e.tools.probes, probes+10)
	}
	if got := e.media("b").State; got == stateReady {
		t.Fatal("the second video went through while the first one was still held: the wait is no longer global")
	}
	delete(e.tools.probeErr, "a")
	e.later(20 * time.Minute)
	e.tick()
	if e.media("a").State != stateReady || e.media("b").State != stateReady {
		t.Fatalf("once the service answers: a %+v, b %+v", e.media("a"), e.media("b"))
	}
}
