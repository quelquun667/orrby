package app

import (
	"context"
	"log/slog"
	"testing"

	"github.com/quelquun667/orrby/internal/api"
	"github.com/quelquun667/orrby/internal/scheduler"
	"github.com/quelquun667/orrby/internal/scheduler/schedtest"
)

// The API server runs the encryption's loop: Boot, then the engine.
var _ filesCryptServer = (*api.Server)(nil)

type cryptCore struct{ *fakeCore }

func (f cryptCore) FilesCryptLoop(ctx context.Context) { f.record("files crypt", 0); <-ctx.Done() }

// TestBootResumesPass: the loop of the encryption of the files (Boot, which
// resumes an open pass, then the engine) starts once with the core's
// tasks, after the server is open, and never again.
func TestBootResumesPass(t *testing.T) {
	clock := schedtest.NewClock()
	sched := scheduler.New(scheduler.Options{Clock: clock})
	defer stopScheduler(t, sched)
	core := cryptCore{newFakeCore()}
	if err := startCoreTasks(sched.Group(coreOwner), core, slog.New(slog.DiscardHandler)); err != nil {
		t.Fatal(err)
	}
	schedtest.Eventually(t, "the start", func() bool { return core.count("files crypt") == 1 && core.count("mark") == 1 })
	clock.WaitTimers(t, 6)
	clock.Advance(cleanupEvery)
	schedtest.Eventually(t, "an hour later", func() bool { return core.count("sessions") == 2 })
	if n := core.count("files crypt"); n != 1 {
		t.Errorf("the loop started %d times", n)
	}
}
