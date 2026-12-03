package history

import (
	"context"
	"database/sql"
	"errors"
	"testing"

	"github.com/quelquun667/orrby/internal/addon"
	"github.com/quelquun667/orrby/internal/inflight"
)

// endSam ends every session of sam, as a sign-out everywhere or a disable
// does, through the Gate the request entered.
func endSam(t *testing.T, f *fixture, g *inflight.Gate) {
	t.Helper()
	if err := g.RunTx(context.Background(), f.db, func(tx *sql.Tx) error {
		return g.EndSessions(context.Background(), tx, inflight.Scope{UserID: int64(samID)})
	}); err != nil {
		t.Fatal(err)
	}
}

// #352: a restore goes on when its caller leaves, but not once the session
// that asked for it ended (writeTx asks inflight.Cause under the write
// lock).
func TestRestoreStopsOnceItsSessionEnded(t *testing.T) {
	t.Run("before it starts", func(t *testing.T) {
		f := newFixture(t)
		folderGestures(f)
		before := tree(f)
		dry, err := f.r.Restore(t.Context(), samID, addon.RestoreRequest{NodeID: zD, At: at(1150), DryRun: true})
		if err != nil {
			t.Fatal(err)
		}
		g := inflight.New()
		ctx, leave := g.Enter(t.Context(), g.Ticket(), int64(samID), []byte("a session"))
		defer leave()
		endSam(t, f, g)
		// The request still attached is cancelled outright.
		if _, err = f.r.Restore(ctx, samID, addon.RestoreRequest{NodeID: zD, At: at(1150), Expect: dry.Plan.Fingerprint}); err == nil {
			t.Error("Restore after the session ended: no error")
		}
		// Handed on without its cancellation (context.WithoutCancel), as
		// the route does: writeTx still asks why the request ended.
		_, err = f.r.Restore(context.WithoutCancel(ctx), samID, addon.RestoreRequest{NodeID: zD, At: at(1150), Expect: dry.Plan.Fingerprint})
		if !errors.Is(err, inflight.ErrEnded) {
			t.Errorf("detached Restore after the session ended: err = %v, want ErrEnded", err)
		}
		if tree(f) != before {
			t.Error("a restore of an ended session changed the tree")
		}
	})
	t.Run("between two chunks", func(t *testing.T) {
		f := newFixture(t)
		chunked(f, 1)
		folderGestures(f)
		before := tree(f)
		dry, err := f.r.Restore(t.Context(), samID, addon.RestoreRequest{NodeID: zD, At: at(1150), DryRun: true})
		if err != nil {
			t.Fatal(err)
		}
		g := inflight.New()
		ctx, leave := g.Enter(t.Context(), g.Ticket(), int64(samID), []byte("a session"))
		defer leave()
		chunks := 0
		restoreChunkDone = func(n int) {
			chunks = n
			if n == 1 {
				endSam(t, f, g)
			}
		}
		t.Cleanup(func() { restoreChunkDone = nil })
		res, err := f.r.Restore(ctx, samID, addon.RestoreRequest{NodeID: zD, At: at(1150), Expect: dry.Plan.Fingerprint})
		if err != nil {
			t.Fatalf("Restore: %v, want what was done and what is left", err)
		}
		if chunks != 1 {
			t.Errorf("%d chunks committed, want 1: the restore went on after its session ended", chunks)
		}
		if res.Done != 1 || res.Remaining == 0 {
			t.Errorf("done %d, remaining %d: want 1 done and the rest left", res.Done, res.Remaining)
		}
		if tree(f) == before {
			t.Error("the chunk committed before the session ended was lost")
		}
	})
}
