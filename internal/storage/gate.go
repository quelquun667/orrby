package storage

import (
	"context"
	"errors"
	"sync"
	"time"
)

// The write gate of the Holder (1.10.0): the move of the storage freezes
// the writes for its last pass and its switch, while the reads go on.
//
// A sync.Mutex, a count of the writes running and two channels made again
// at each change, as deleteHold in internal/api: not a sync.RWMutex, as a
// reader waiting for a writer there would hold the new readers back, and
// Freeze must be able to give up.

// ErrFreezeTimeout: Freeze waited wait and writes were still running; the
// gate is open again.
var ErrFreezeTimeout = errors.New("storage: writes still running after the freeze wait")

// ErrFrozen: Freeze was called while a freeze holds the gate.
var ErrFrozen = errors.New("storage: the gate is already frozen")

// FreezeWait is the longest a freeze waits for the running writes.
const FreezeWait = 60 * time.Second

// gate is the Holder's write gate; its zero value is open.
type gate struct {
	mu      sync.Mutex
	writing int  // writes between BeginWrite and release
	frozen  bool // a freeze holds the gate
	// thawed is closed when the gate opens again (nil while it is open);
	// idle is closed when writing drops to 0 during a freeze (nil when
	// nobody waits for it).
	thawed chan struct{}
	idle   chan struct{}
}

// BeginWrite lets one write of the storage begin: it waits while a freeze
// holds the gate (or until ctx ends: ctx's error), then returns the storage
// to write to (the current one at that moment, never the Holder) and
// release, to call once the write is over (idempotent). Between BeginWrite
// and release, the caller writes only to the returned Storage: a call to
// the Holder there would wait for itself during a freeze.
func (h *Holder) BeginWrite(ctx context.Context) (Storage, func(), error) {
	for {
		h.gate.mu.Lock()
		if !h.gate.frozen {
			h.gate.writing++
			h.gate.mu.Unlock()
			break
		}
		thawed := h.gate.thawed
		h.gate.mu.Unlock()
		select {
		case <-thawed:
		case <-ctx.Done():
			return nil, func() {}, ctx.Err()
		}
	}
	var once sync.Once
	release := func() {
		once.Do(func() {
			h.gate.mu.Lock()
			defer h.gate.mu.Unlock()
			h.gate.writing--
			if h.gate.writing == 0 && h.gate.idle != nil {
				close(h.gate.idle)
				h.gate.idle = nil
			}
		})
	}
	// Read after the wait: a write held by a freeze goes to the storage
	// the switch has Set.
	return h.get(), release, nil
}

// Freeze closes the gate: new writes wait in BeginWrite; Freeze waits for
// the running ones to release, at most wait. When they did, it returns thaw
// (idempotent), which opens the gate; the caller may Set first. When they
// did not, it opens the gate again and returns ErrFreezeTimeout. ctx ending
// opens the gate and returns ctx's error.
func (h *Holder) Freeze(ctx context.Context, wait time.Duration) (thaw func(), err error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	h.gate.mu.Lock()
	if h.gate.frozen {
		h.gate.mu.Unlock()
		return nil, ErrFrozen
	}
	h.gate.frozen = true
	thawed := make(chan struct{})
	h.gate.thawed = thawed
	var idle chan struct{}
	if h.gate.writing > 0 {
		idle = make(chan struct{})
		h.gate.idle = idle
	}
	h.gate.mu.Unlock()

	var once sync.Once
	thaw = func() {
		once.Do(func() {
			h.gate.mu.Lock()
			defer h.gate.mu.Unlock()
			// Only this freeze's gate: a thaw kept from an earlier freeze
			// never opens a later one.
			if h.gate.thawed == thawed {
				h.gate.frozen, h.gate.thawed, h.gate.idle = false, nil, nil
				close(thawed)
			}
		})
	}
	if idle != nil {
		timer := time.NewTimer(wait)
		defer timer.Stop()
		select {
		case <-idle:
		case <-timer.C:
			thaw()
			return nil, ErrFreezeTimeout
		case <-ctx.Done():
			thaw()
			return nil, ctx.Err()
		}
	}
	return thaw, nil
}

// Writing is how many writes are between BeginWrite and release (for the
// engine's report and the tests).
func (h *Holder) Writing() int {
	h.gate.mu.Lock()
	defer h.gate.mu.Unlock()
	return h.gate.writing
}
