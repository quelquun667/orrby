package storagemove

import (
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
