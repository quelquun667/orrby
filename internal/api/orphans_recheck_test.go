package api

import (
	"context"
	"testing"
	"time"
)

// TestSweepObjectRewrittenAfterTheListing: an object listed old, then
// written again under the same key before its delete (an S3 object
// replaced, a key put back by hand), is young again: the date read right
// before the delete keeps it.
func TestSweepObjectRewrittenAfterTheListing(t *testing.T) {
	t.Parallel()
	e := newSweepEnv(t)
	k := orphanKey(1)
	e.put(k, 48*time.Hour)
	e.st.after = func(_ context.Context, key string) error {
		if key == k {
			e.put(k, time.Minute)
		}
		return nil
	}
	st := e.srv.sweepOrphans(t.Context())
	if st.Held != "" || st.Deleted != 0 || st.Recent != 1 {
		t.Fatalf("sweep = %+v, want the rewritten object kept as recent", st)
	}
	e.wantKept(k)
}
