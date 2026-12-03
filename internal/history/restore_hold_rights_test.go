package history

import (
	"errors"
	"sync"
	"testing"

	"github.com/quelquun667/orrby/internal/addon"
)

// A caller who may not reach a space cannot make the restores of its owner
// answer restore_busy: the space is held only once the plan, and so the
// rights, are checked.
func TestReviewOutsiderHoldsAnotherSpace(t *testing.T) {
	for _, tc := range []struct {
		name string
		req  addon.RestoreRequest
	}{
		{"by space id", addon.RestoreRequest{SpaceID: 1, At: at(1500), Expect: "x"}},
		{"by node id", addon.RestoreRequest{NodeID: idP, At: at(1500), Expect: "x"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t)
			ctx := t.Context()
			stop := make(chan struct{})
			var wg sync.WaitGroup
			for range 4 {
				wg.Add(1)
				go func() {
					defer wg.Done()
					for {
						select {
						case <-stop:
							return
						default:
						}
						// The administrator never reaches alex's personal space.
						if _, err := f.r.Restore(ctx, admID, tc.req); !errors.Is(err, addon.ErrNotFound) {
							t.Errorf("outsider: %v, want ErrNotFound", err)
							return
						}
					}
				}()
			}
			busy := 0
			for range 300 {
				_, err := f.r.Restore(ctx, alex, addon.RestoreRequest{SpaceID: 1, At: at(1500), Expect: "x"})
				if errors.Is(err, addon.ErrRestoreBusy) {
					busy++
				}
			}
			close(stop)
			wg.Wait()
			if busy > 0 {
				t.Errorf("an administrator who may not reach space 1 made %d of alex's 300 restores answer restore_busy", busy)
			}
		})
	}
}

// A restore of the same space that runs and ends between the read of a plan
// and the hold makes the plan stale: it is read again under the hold, and
// the expected fingerprint no longer matches.
func TestRestoreReadsThePlanAgainUnderTheHold(t *testing.T) {
	f := newFixture(t)
	folderGestures(f)
	req := addon.RestoreRequest{NodeID: zD, At: at(1150), DryRun: true}
	dry, err := f.r.Restore(t.Context(), samID, req)
	if err != nil || dry.Plan.Fingerprint == "" {
		t.Fatalf("dry run: %v", err)
	}
	restoreBeforeHold = func() {
		restoreBeforeHold = nil
		other := req
		other.DryRun, other.Expect = false, dry.Plan.Fingerprint
		if _, err := f.r.Restore(t.Context(), samID, other); err != nil {
			t.Errorf("the restore in between: %v", err)
		}
	}
	t.Cleanup(func() { restoreBeforeHold = nil })
	req.DryRun, req.Expect = false, dry.Plan.Fingerprint
	if _, err := f.r.Restore(t.Context(), samID, req); !errors.Is(err, addon.ErrPlanChanged) {
		t.Errorf("a plan read before another restore of the space ended: %v, want ErrPlanChanged", err)
	}
}
