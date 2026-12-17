// Package filecryptmove is the pass that encrypts, or decrypts, in place
// the objects already in the managed S3 bucket (1.12.0): one object at a
// time per worker, each rewritten under a temporary name, read back,
// checked against its SHA-256, then promoted onto its key. A cut at any
// step leaves either the original or its checked new form, never less.
package filecryptmove

import (
	"time"

	"github.com/quelquun667/orrby/internal/storage"
)

// Tuning holds the engine's settings. DefaultTuning gives the values the
// server runs with; the tests shorten the waits.
type Tuning struct {
	// PassWorkers: objects handled at a time (4 shared cores; the network
	// is the brake).
	PassWorkers int
	// PassLot: keys per page of the inventory, as the 1.10.0 storage move.
	PassLot int64
	// PassMaxBytesPerSecond: the bytes the pass reads, at most (a token
	// bucket over its reads), so that the machine and the link still answer.
	PassMaxBytesPerSecond int64
	// Backoff: the waits after a service error; then a probe of the bucket
	// decides between read_failed (it answers) and a pause service_down.
	Backoff []time.Duration
	// BackupPoll: how often BackupRunning is read again while the pass
	// yields to a server backup.
	BackupPoll time.Duration
	// ProgressEvery: how often the progress is written.
	ProgressEvery time.Duration
	// FreezeWait: the freeze at the end of a pass and at boot.
	FreezeWait time.Duration
	// StartFreezeWait: the freeze inside the request that starts a pass
	// (under the server's 60 s WriteTimeout).
	StartFreezeWait time.Duration
	// FinishFreezeRetry: a freeze that failed at the end of a pass or at
	// boot is tried again after this, with no count and no pause.
	FinishFreezeRetry time.Duration
	// LoopIdle: the loop's wait when nothing wakes it.
	LoopIdle time.Duration
}

// DefaultTuning is the server's tuning.
func DefaultTuning() Tuning {
	return Tuning{
		PassWorkers:           2,
		PassLot:               64,
		PassMaxBytesPerSecond: 50 << 20,
		Backoff:               []time.Duration{time.Second, 5 * time.Second, 30 * time.Second},
		BackupPoll:            5 * time.Second,
		ProgressEvery:         2 * time.Second,
		FreezeWait:            storage.FreezeWait,
		StartFreezeWait:       20 * time.Second,
		FinishFreezeRetry:     30 * time.Second,
		LoopIdle:              time.Minute,
	}
}
