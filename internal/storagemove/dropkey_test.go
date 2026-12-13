package storagemove

import (
	"context"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/quelquun667/orrby/internal/storage"
)

// TestMoveCancelAfterDropKeyLeavesTargetEmpty: the check by listing finds a
// copy cut short on the target and drops its key; the move is cancelled
// just after, before the copy again. The target is empty (listed in full),
// and the source lost nothing.
func TestMoveCancelAfterDropKeyLeavesTargetEmpty(t *testing.T) {
	v := newEnv(t, nil, storage.Status{})
	v.e.t.lotObjects = 4
	src := map[string][]byte{}
	for range 8 {
		d := randBytes(100)
		src[v.node(d, true)] = d
	}
	tgt := v.target()
	var short sync.Once
	v.e.hooks.betweenLots = func() {
		short.Do(func() {
			var k string
			if err := v.h.db.QueryRowContext(v.ctx, `SELECT object_key FROM storage_move_keys ORDER BY object_key LIMIT 1`).Scan(&k); err != nil {
				t.Error(err)
				return
			}
			if _, err := tgt.Put(v.ctx, k, strings.NewReader("short")); err != nil {
				t.Error(err)
			}
		})
	}
	var dropped atomic.Int64
	v.e.hooks.afterDropKey = func(string) {
		if dropped.Add(1) == 1 {
			if _, err := v.e.Cancel(v.ctx, 1, "admin"); err != nil {
				t.Error(err)
			}
		}
	}
	v.start()
	if m := v.run(in(Cancelled)); m.State != string(Cancelled) {
		t.Fatalf("state %q", m.State)
	}
	if dropped.Load() == 0 {
		t.Fatal("the check by listing dropped no key")
	}
	if left := v.listKeys(tgt); len(left) != 0 {
		t.Fatalf("the target keeps %d objects after the cancel: %v", len(left), left)
	}
	for k, d := range src {
		if got := v.read(v.src, k); sum(got) != sum(d) {
			t.Fatalf("the source lost an object (%d bytes left)", len(got))
		}
	}
}

// failDelete is a Local whose Delete of one key (set after the start, by
// the test) answers an error.
type failDelete struct {
	*storage.Local
	key atomic.Value // string
}

func (f *failDelete) Delete(ctx context.Context, key string) error {
	if k, _ := f.key.Load().(string); k != "" && k == key {
		return errors.New("target refuses the removal")
	}
	return f.Local.Delete(ctx, key)
}

// TestMoveDropKeyRemovalFailsKeepsTheRow: the check by listing finds a copy
// cut short on the target, but the target refuses to remove it (an error
// other than ErrNotFound). dropKey hands the error back, the row of
// storage_move_keys stays, and the move pauses (state copying, reason
// "outage"). The source lost nothing.
func TestMoveDropKeyRemovalFailsKeepsTheRow(t *testing.T) {
	v := newEnv(t, nil, storage.Status{})
	v.e.t.lotObjects = 4
	src := map[string][]byte{}
	for range 8 {
		d := randBytes(100)
		src[v.node(d, true)] = d
	}
	tgt := v.target()
	fd := &failDelete{Local: tgt}
	v.e.hooks.target = fd
	var short sync.Once
	v.e.hooks.betweenLots = func() {
		short.Do(func() {
			var k string
			if err := v.h.db.QueryRowContext(v.ctx, `SELECT object_key FROM storage_move_keys ORDER BY object_key LIMIT 1`).Scan(&k); err != nil {
				t.Error(err)
				return
			}
			if _, err := tgt.Put(v.ctx, k, strings.NewReader("short")); err != nil {
				t.Error(err)
			}
			fd.key.Store(k)
		})
	}
	var dropped atomic.Int64
	v.e.hooks.afterDropKey = func(string) { dropped.Add(1) }
	v.start()
	m := v.run(in(Paused, Failed, Cancelled))
	if m.State != string(Paused) || m.Reason != "outage" {
		t.Fatalf("state %q, reason %q: want paused, outage", m.State, m.Reason)
	}
	if dropped.Load() != 0 {
		t.Fatal("dropKey went on after the failed removal")
	}
	key, _ := fd.key.Load().(string)
	if key == "" {
		t.Fatal("no short copy was planted")
	}
	var n int
	if err := v.h.db.QueryRowContext(v.ctx, `SELECT count(*) FROM storage_move_keys WHERE object_key = ?`, key).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 1 {
		t.Fatalf("%d rows of storage_move_keys for the key, want 1: the row stays", n)
	}
	for k, d := range src {
		if got := v.read(v.src, k); sum(got) != sum(d) {
			t.Fatalf("the source lost an object (%d bytes left)", len(got))
		}
	}
}
