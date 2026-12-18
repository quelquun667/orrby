package filecryptmove

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/quelquun667/orrby/internal/db/store"
	"github.com/quelquun667/orrby/internal/filecrypt"
)

// refusePause is the database, but the write of a pause always fails; it
// counts the tries.
type refusePause struct {
	store.DBTX
	tries atomic.Int64
}

func (r *refusePause) ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error) {
	if strings.Contains(query, "-- name: PauseFilesCrypt ") {
		r.tries.Add(1)
		return nil, errors.New("fake: the database refuses the pause")
	}
	return r.DBTX.ExecContext(ctx, query, args...)
}

// An auto-pause whose write fails is tried again at the next turn of the
// loop, after the loop's idle wait, not at once (S1): over 1 s with a
// 100 ms wait, about 10 tries, never hundreds.
func TestFailedAutoPauseWaitsBetweenTries(t *testing.T) {
	v := newEnv(t)
	v.file("k-1", 10)
	v.start(filecrypt.StateEncrypting)
	db := &refusePause{DBTX: v.h.sqlDB}
	v.h.q = store.New(db)
	v.h.crypt.SetRing(nil) // the key is gone: each turn wants key_locked
	v.e.t.LoopIdle = 100 * time.Millisecond

	ctx, cancel := context.WithCancel(v.ctx)
	finished := make(chan struct{})
	go func() {
		defer close(finished)
		v.e.Run(ctx)
	}()
	time.Sleep(time.Second)
	cancel()
	<-finished

	tries := db.tries.Load()
	if tries > 15 {
		t.Fatalf("the failed auto-pause was tried %d times in 1 s, want at most 15 (one per 100 ms)", tries)
	}
	// Under the race detector the loop may turn less often; it still
	// turns more than once in 1 s.
	if tries < 2 {
		t.Fatalf("the failed auto-pause was tried %d times in 1 s, want at least 2 (the loop goes on)", tries)
	}
	if r := v.row(); r.Paused != 0 || r.State != "encrypting" {
		t.Fatalf("row %s paused %d, want encrypting, not paused", r.State, r.Paused)
	}
}
