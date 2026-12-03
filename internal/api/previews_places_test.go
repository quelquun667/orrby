package api

import (
	"reflect"
	"runtime"
	"testing"
	"unsafe"

	"golang.org/x/sync/semaphore"
)

// The decoders of the budget: one per worker, and previewSpareDecoders (2)
// for those given up on that still run. Counted by taking them all.
func TestPreviewBudgetDecoderPlaces(t *testing.T) {
	p := newPreviewState("", 0)
	f := reflect.ValueOf(p.budget).Elem().FieldByName("decoders")
	sem := reflect.NewAt(f.Type(), unsafe.Pointer(f.UnsafeAddr())).Elem().Interface().(*semaphore.Weighted) //nolint:gosec // test: reads a private field
	n := 0
	for sem.TryAcquire(1) {
		n++
	}
	if want := previewWorkers(runtime.NumCPU()) + 2; n != want {
		t.Fatalf("%d decoder places, want workers + 2 = %d", n, want)
	}
}
