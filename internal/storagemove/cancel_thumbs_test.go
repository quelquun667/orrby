package storagemove

import (
	"context"
	"errors"
	"io"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/google/uuid"

	"github.com/quelquun667/orrby/internal/storage"
)

// TestMoveCancelAfterStopLeavesTargetEmpty: thumbnails are made during the
// copy (between its lots, as the previews do); the server stops just as a
// thumbnail lands on the target, before the copy noted it; it starts again,
// and the move is cancelled. The target is empty (listed in full) and the
// source lost nothing (the thumbnail left on the target after a cancel in
// the 1.10.0 trial). "cut": the stop cuts the Put, which fails after the
// object landed (an S3 PUT whose answer is lost).
func TestMoveCancelAfterStopLeavesTargetEmpty(t *testing.T) {
	for _, mode := range []string{"noted", "cut"} {
		t.Run(mode, func(t *testing.T) {
			v := newEnv(t, nil, storage.Status{})
			tgt := v.target()
			cancelAfterStop(t, v, mode, tgt, func() { v.start() }, func() []string { return v.listKeys(tgt) })
		})
	}
}

// cancelAfterStop runs the stop and the cancel of the tests above against
// tgt, started by start; left lists the target in full.
func cancelAfterStop(t *testing.T, v *env, mode string, tgt storage.Storage, start func(), left func() []string) {
	t.Helper()
	v.e.t.lotObjects = 4
	src := map[string][]byte{}
	for range 8 {
		d := randBytes(100)
		src[v.node(d, true)] = d
	}
	var mu sync.Mutex
	var made atomic.Int64
	v.e.hooks.betweenLots = func() {
		if made.Add(1) > 3 {
			return
		}
		k, d := storage.ThumbPrefix+uuid.NewString(), randBytes(2201)
		v.put(v.h.holder, k, d)
		v.exec(`INSERT INTO thumbnails (node_id, size, object_key) VALUES (?, 256, ?)`, uuid.NewString(), k)
		mu.Lock()
		src[k] = d
		mu.Unlock()
	}
	ctx, stop := context.WithCancel(v.ctx)
	var stopped atomic.Bool
	var landed atomic.Value
	v.e.hooks.target = wrapped{Storage: tgt, put: func(pctx context.Context, key string, r io.Reader) (int64, error) {
		n, err := tgt.Put(pctx, key, r)
		if err == nil && strings.HasPrefix(key, storage.ThumbPrefix) && stopped.CompareAndSwap(false, true) {
			landed.Store(key)
			stop() // the server stops: the object is on the target
			if mode == "cut" {
				return 0, errors.New("connection reset by peer")
			}
		}
		return n, err
	}}
	start()
	v.e.Run(ctx) // returns once the stop is seen
	if !stopped.Load() {
		t.Fatal("no thumbnail was copied before the stop")
	}
	if mode == "noted" {
		// The Put ended well: the copy is noted, not lost to the stop.
		var n int
		if err := v.h.db.QueryRowContext(v.ctx, `SELECT count(*) FROM storage_move_keys WHERE object_key = ?`, landed.Load()).Scan(&n); err != nil || n != 1 {
			t.Fatalf("the thumbnail copied just before the stop is not noted (%d rows, %v)", n, err)
		}
	}
	restarted := New(v.h)
	restarted.t, restarted.hooks.target = v.e.t, tgt
	v.e = restarted
	if _, err := v.e.Cancel(v.ctx, 1, "admin"); err != nil {
		t.Fatal(err)
	}
	if m := v.run(in(Cancelled)); m.State != string(Cancelled) {
		t.Fatalf("state %q", m.State)
	}
	if keys := left(); len(keys) != 0 {
		t.Fatalf("the target keeps %d objects after the cancel: %v", len(keys), keys)
	}
	for k, d := range src {
		if got := v.read(v.src, k); sum(got) != sum(d) {
			t.Fatalf("the source lost an object (%d bytes left)", len(got))
		}
	}
}
