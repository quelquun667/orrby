package scheduler

import (
	"context"
	"sync"
)

// Slots limits the heavy jobs that run at once (previews, content hashes,
// video posters): each takes a slot for its duration. ORRBY_HEAVY_JOBS
// sets their number (default 1).
type Slots struct {
	ch chan struct{}
}

// NewSlots returns n slots (at least 1).
func NewSlots(n int) *Slots {
	return &Slots{ch: make(chan struct{}, max(n, 1))}
}

// Size returns the number of slots.
func (s *Slots) Size() int { return cap(s.ch) }

// Acquire waits for a free slot, or for ctx to end (then ctx.Err()). The
// returned function gives the slot back; calling it more than once does
// nothing more.
func (s *Slots) Acquire(ctx context.Context) (release func(), err error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	select {
	case s.ch <- struct{}{}:
		return sync.OnceFunc(func() { <-s.ch }), nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}
