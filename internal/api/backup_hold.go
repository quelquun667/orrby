package api

// While a backup of the server is written (issue #23), no object of the
// storage is deleted for good: the backup's copy of the database names
// objects that a delete made after the copy would take away. Every path
// that deletes an object goes through deleteHold.begin:
//   - deleteQueuedBlob (blobs.go), the only one that empties
//     pending_blob_deletes: the deletes of nodes (trash emptied, deleted for
//     good, the trash purge, a space or an account deleted), the abandoned
//     uploads (sweepIntents), the history's pruning (history.Keeper and
//     history.Reader call deleteQueuedBlobs), the addons' objects
//     (AddonBlobDelete, DeleteQueuedObjects on an erase);
//   - deleteOrphan (orphans.go), the sweep of objects nothing names.
// Held, deleteQueuedBlob leaves the row in the queue and deleteOrphan stops
// its tour: nothing is lost, the next run (the backup's end, the hourly
// cleanup, the next sweep) takes them.

import (
	"context"
	"errors"
	"sync"
)

// errDeletesHeld: a backup holds the deletes; the object stays (in its
// queue, or for the next sweep).
var errDeletesHeld = errors.New("api: deletes are held while a backup of the server is written")

// deleteHold holds the deletes of the storage's objects. The zero value
// holds nothing.
type deleteHold struct {
	mu sync.Mutex
	// held counts the holds taken (one backup at a time, but the count
	// keeps it right whatever calls hold).
	held int
	// active counts the deletes running; idle is closed when it falls to
	// 0 while a hold waits.
	active int
	idle   chan struct{}
}

// begin is called before a delete of an object: false while a hold is
// taken (the delete must not happen); otherwise end must be called once
// the delete is over.
func (h *deleteHold) begin() (end func(), ok bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.held > 0 {
		return nil, false
	}
	h.active++
	var once sync.Once
	return func() {
		once.Do(func() {
			h.mu.Lock()
			defer h.mu.Unlock()
			h.active--
			if h.active == 0 && h.idle != nil {
				close(h.idle)
				h.idle = nil
			}
		})
	}, true
}

// hold stops new deletes, then waits for the running ones to end, so that
// none removes an object once it returns. release ends the hold, once,
// whatever calls it how often; on an error (ctx ended while waiting) the
// hold is already released.
func (h *deleteHold) hold(ctx context.Context) (release func(), err error) {
	h.mu.Lock()
	h.held++
	var once sync.Once
	release = func() {
		once.Do(func() {
			h.mu.Lock()
			h.held--
			h.mu.Unlock()
		})
	}
	for h.active > 0 {
		if h.idle == nil {
			h.idle = make(chan struct{})
		}
		idle := h.idle
		h.mu.Unlock()
		select {
		case <-idle:
		case <-ctx.Done():
			release()
			return nil, ctx.Err()
		}
		h.mu.Lock()
	}
	h.mu.Unlock()
	return release, nil
}

// holding reports whether a hold is taken.
func (h *deleteHold) holding() bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.held > 0
}
