package api

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"
)

// Close ends a pass that outlives its request and waits for it: nothing
// reads the database once the caller closes it. A pass asked for afterwards
// does not start.
func TestCloseStopsTheKeptComputations(t *testing.T) {
	t.Parallel()
	life := newLifetime()
	m := &storageMemo{life: life}
	h := &homeMemo{life: life}
	started := make(chan struct{})
	var ended atomic.Bool
	left, leave := context.WithCancel(t.Context())
	go func() {
		_, _ = m.wait(left, time.Now(), storageKey{user: 1, space: 1}, func(ctx context.Context) (any, error) {
			close(started)
			<-ctx.Done() // a pass that would run long: only the server's end stops it
			time.Sleep(20 * time.Millisecond)
			ended.Store(true)
			return nil, ctx.Err()
		})
	}()
	<-started
	leave() // the request is gone; the pass goes on for the next one

	closed := make(chan struct{})
	go func() {
		life.close()
		close(closed)
	}()
	select {
	case <-closed:
	case <-time.After(10 * time.Second):
		t.Fatal("Close did not end the pass")
	}
	if !ended.Load() {
		t.Error("Close returned before the pass did")
	}

	ran := false
	if _, err := m.wait(t.Context(), time.Now(), storageKey{user: 2, space: 1}, func(context.Context) (any, error) {
		ran = true
		return 1, nil
	}); !errors.Is(err, errServerClosed) || ran {
		t.Errorf("a pass after Close: ran %v, error %v; want errServerClosed", ran, err)
	}
	if _, err := h.get(time.Now(), homeKey{user: 1}, func() (homeResponse, error) {
		ran = true
		return homeResponse{}, nil
	}); !errors.Is(err, errServerClosed) || ran {
		t.Errorf("a home computation after Close: ran %v, error %v; want errServerClosed", ran, err)
	}
	life.close() // twice is fine
}
