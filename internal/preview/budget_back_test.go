package preview

import (
	"bytes"
	"testing"

	"golang.org/x/sync/semaphore"
)

// The memory budget is given back before Make returns, not just after: the
// next image, started right away, finds the whole budget free. Repeated,
// since a late release only shows when the scheduler runs the caller first:
// this probe is not certain to catch it (it did not on a quiet 4-core
// machine; TestMakeRefusesBombFromHeader caught it once on CI).
func TestMakeGivesTheBudgetBackBeforeReturning(t *testing.T) {
	src := pngFile(t, 8, 8, 0xff)
	mem := semaphore.NewWeighted(1 << 20)
	for i := range 500 {
		if _, err := Make(t.Context(), bytes.NewReader(src), PNG, DefaultLimits, mem, 1<<20); err != nil {
			t.Fatal(err)
		}
		if !mem.TryAcquire(1 << 20) {
			t.Fatalf("image %d: the budget was still held after Make returned", i)
		}
		mem.Release(1 << 20)
	}
}
