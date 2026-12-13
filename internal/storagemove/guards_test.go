package storagemove

import (
	"context"
	"errors"
	"io"
	"sync"
	"testing"

	"github.com/quelquun667/orrby/internal/storage"
)

// The guards against a loss that no test saw (D-3 of the data review:
// mutations M5, M7, M8, M9).

// TestMoveCancelBeforeSwitchCommit (M9): a cancel that lands after the
// fence, before the switch's transaction: the row is no longer freezing,
// so the switch does not commit. The source stays in use, the settings do
// not move, and the cancel erases only the target's copies.
func TestMoveCancelBeforeSwitchCommit(t *testing.T) {
	v := newEnv(t, nil, storage.Status{})
	v.setting(storage.SettingKind, storage.KindLocal)
	var keys []string
	for range 5 {
		keys = append(keys, v.node(randBytes(10), true))
	}
	var once sync.Once
	v.e.hooks.beforeSwitch = func() {
		once.Do(func() {
			if _, err := v.e.Cancel(context.Background(), 1, "command"); err != nil {
				t.Error(err)
			}
		})
	}
	v.start()
	m := v.run(in(Cancelled))
	if m.SwitchedAt.Valid {
		t.Fatal("the switch committed after the cancel")
	}
	if cur, _ := v.h.holder.Current(); cur != storage.Storage(v.src) {
		t.Fatal("the source is no longer in use")
	}
	if _, ok := v.get(storage.SettingOldKind); ok {
		t.Fatal("storage.old.kind written by a switch the cancel won")
	}
	for _, k := range keys {
		if v.read(v.src, k) == nil {
			t.Fatalf("%s gone from the source", k)
		}
	}
	if _, err := v.src.StatFence(v.ctx, fenceName(m.ID)); !errors.Is(err, storage.ErrNotFound) {
		t.Fatalf("the fence stayed on the source: %v", err)
	}
}

// TestMoveEraseOldCurrentShort (M5): an object of the current storage
// shorter than the size recorded: current_incomplete on it, nothing erased.
func TestMoveEraseOldCurrentShort(t *testing.T) {
	v, m, keys := switchedEnv(t, 10)
	v.put(v.target(), keys[4], []byte("short"))
	m = eraseNow(v, m)
	if m.State != string(Switched) || m.Reason != "current_incomplete" || m.ReasonKey != keys[4] {
		t.Fatalf("state %q, reason %q on %q", m.State, m.Reason, m.ReasonKey)
	}
	if got := v.listKeys(v.src); len(got) != 10 {
		t.Fatalf("the old storage holds %d objects, want 10", len(got))
	}
}

// TestMoveFrozenCopyLostByTarget (M8): a key copied under the freeze that
// the target then does not hold is copied again before the switch.
func TestMoveFrozenCopyLostByTarget(t *testing.T) {
	v := newEnv(t, nil, storage.Status{})
	for range 3 {
		v.node(randBytes(10), true)
	}
	var mu sync.Mutex
	late, dropped := "", false
	var once sync.Once
	v.e.hooks.beforeFreeze = func() {
		once.Do(func() {
			k := v.node(randBytes(30), true)
			mu.Lock()
			late = k
			mu.Unlock()
		})
	}
	dst := v.target()
	v.e.hooks.target = wrapped{Storage: dst, put: func(ctx context.Context, key string, r io.Reader) (int64, error) {
		mu.Lock()
		drop := key == late && !dropped
		dropped = dropped || drop
		mu.Unlock()
		if drop {
			return io.Copy(io.Discard, r) // said written, never kept
		}
		return dst.Put(ctx, key, r)
	}}
	v.start()
	v.run(in(Switched))
	mu.Lock()
	defer mu.Unlock()
	if !dropped {
		t.Fatal("the late key was not copied under the freeze")
	}
	if v.read(dst, late) == nil {
		t.Fatal("switched with a key the target lost")
	}
}

// TestMoveCancelKeepsAnotherMarker (M7): the cancel erases the target's
// marker only when it holds our token: another installation's stays.
func TestMoveCancelKeepsAnotherMarker(t *testing.T) {
	v := newEnv(t, nil, storage.Status{})
	v.setting("sweep.token", "tok-ours")
	for range 5 {
		v.node(randBytes(10), true)
	}
	var once sync.Once
	v.e.hooks.lastPassQuery = func(string) error {
		once.Do(func() {
			v.put(v.target(), MarkerKey, []byte("tok-another"))
			if _, err := v.e.Cancel(context.Background(), 1, "command"); err != nil {
				t.Error(err)
			}
		})
		return nil
	}
	v.start()
	v.run(in(Cancelled))
	if got := v.read(v.target(), MarkerKey); string(got) != "tok-another" {
		t.Fatalf("the target's marker is %q after the cancel, want another's", got)
	}
}
