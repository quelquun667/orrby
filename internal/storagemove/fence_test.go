package storagemove

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/quelquun667/orrby/internal/db/store"
	"github.com/quelquun667/orrby/internal/storage"
)

// skewed is the old storage seen through a service whose clock is off by d:
// every ModTime it gives, the fence's included, is shifted.
type skewed struct {
	*storage.Local
	d time.Duration
}

func (s skewed) Stat(ctx context.Context, key string) (storage.Info, error) {
	info, err := s.Local.Stat(ctx, key)
	info.ModTime = info.ModTime.Add(s.d)
	return info, err
}

func (s skewed) StatFence(ctx context.Context, name string) (storage.Info, error) {
	info, err := s.Local.StatFence(ctx, name)
	info.ModTime = info.ModTime.Add(s.d)
	return info, err
}

func (s skewed) List(ctx context.Context, fn func(storage.Listed) error) error {
	return s.Local.List(ctx, func(o storage.Listed) error {
		o.Info.ModTime = o.Info.ModTime.Add(s.d)
		return fn(o)
	})
}

// noFence is a source that refuses the fence.
type noFence struct{ *storage.Local }

func (noFence) PutFence(context.Context, string, []byte) error {
	return errors.New("the service refuses the fence")
}

// touch sets the ModTime of key on the local old storage of v.
func touch(t *testing.T, v *env, key string, at time.Time) {
	t.Helper()
	p := filepath.Join(v.dir, "src", "objects", key[:2], key)
	if err := os.Chtimes(p, at, at); err != nil {
		t.Fatal(err)
	}
}

func fenceInfo(t *testing.T, v *env, m store.StorageMove) storage.Info {
	t.Helper()
	info, err := v.src.StatFence(v.ctx, m.FenceName)
	if err != nil {
		t.Fatalf("the fence %q on the old storage: %v", m.FenceName, err)
	}
	return info
}

// TestMoveFenceWritten: the switch writes the fence on the source, with the
// token, under a name no List sees; the row keeps the name; the erase
// deletes it last.
func TestMoveFenceWritten(t *testing.T) {
	v := newEnv(t, nil, storage.Status{})
	v.setting("sweep.token", "tok-f")
	for range 4 {
		v.node(randBytes(10), true)
	}
	v.start()
	m := v.run(in(Switched))
	if m.FenceName != fenceName(m.ID) || storage.ValidKey(m.FenceName) {
		t.Fatalf("fence name %q", m.FenceName)
	}
	b, err := os.ReadFile(filepath.Join(v.dir, "src", m.FenceName))
	if err != nil || string(b) != "tok-f" {
		t.Fatalf("fence %q, %v", b, err)
	}
	if got := v.listKeys(v.src); len(got) != 4 {
		t.Fatalf("the old storage lists %v", got)
	}
	v.e.hooks.old, v.e.hooks.oldRoot = v.src, filepath.Join(v.dir, "src")
	if m = eraseNow(v, m); m.State != string(OldDeleted) {
		t.Fatalf("state %q, reason %q", m.State, m.Reason)
	}
	if _, err := v.src.StatFence(v.ctx, m.FenceName); !errors.Is(err, storage.ErrNotFound) {
		t.Fatalf("the fence stayed: %v", err)
	}
}

// TestMoveEraseOldSameSecondAsFence: an object written on the old storage
// in the same second as the switch, by another installation: old_in_use,
// nothing erased (D-1). Its ModTime is the fence's exactly.
func TestMoveEraseOldSameSecondAsFence(t *testing.T) {
	v, m, _ := switchedEnv(t, 10)
	foreign := uuid.NewString()
	v.put(v.src, foreign, []byte("another installation"))
	touch(t, v, foreign, fenceInfo(t, v, m).ModTime)
	m = eraseNow(v, m)
	if m.State != string(Switched) || m.Reason != "old_in_use" {
		t.Fatalf("state %q, reason %q", m.State, m.Reason)
	}
	if got := v.listKeys(v.src); len(got) != 11 {
		t.Fatalf("the old storage holds %d objects, want 11", len(got))
	}
}

// TestMoveEraseOldClockSkew: the old storage's clock is behind or ahead of
// Orrby's. Behind: a foreign write after the switch is still seen. Ahead:
// the objects Orrby wrote before the switch do not stop the erase (D-1,
// D-2): every date compared comes from the same service.
func TestMoveEraseOldClockSkew(t *testing.T) {
	t.Run("behind", func(t *testing.T) {
		v, m, keys := switchedEnv(t, 10)
		v.e.hooks.old = skewed{Local: v.src, d: -time.Minute}
		v.put(v.src, keys[1], []byte("rewritten by another installation"))
		touch(t, v, keys[1], fenceInfo(t, v, m).ModTime.Add(30*time.Second))
		m = eraseNow(v, m)
		if m.State != string(Switched) || m.Reason != "old_in_use" {
			t.Fatalf("state %q, reason %q", m.State, m.Reason)
		}
		if got := v.listKeys(v.src); len(got) != 10 {
			t.Fatalf("the old storage holds %d objects, want 10", len(got))
		}
	})
	t.Run("ahead", func(t *testing.T) {
		v, m, _ := switchedEnv(t, 10)
		v.e.hooks.old = skewed{Local: v.src, d: 2 * time.Minute}
		for range 3 {
			if m = eraseNow(v, m); m.State == string(OldDeleted) {
				break
			}
		}
		if m.State != string(OldDeleted) {
			t.Fatalf("state %q, reason %q: a clock ahead keeps the old storage", m.State, m.Reason)
		}
		if got := v.listKeys(v.src); len(got) != 0 {
			t.Fatalf("the old storage holds %v", got)
		}
	})
}

// TestMoveFenceNotWritten: a source that refuses the fence never switches;
// the source stays in use.
func TestMoveFenceNotWritten(t *testing.T) {
	src, err := storage.NewLocal(filepath.Join(t.TempDir(), "src"))
	if err != nil {
		t.Fatal(err)
	}
	v := newEnv(t, noFence{src}, storage.Status{Kind: storage.KindLocal, State: storage.StateReady})
	for range 3 {
		v.node(randBytes(10), true)
	}
	var freezes atomic.Int64
	v.e.hooks.beforeFreeze = func() { freezes.Add(1) }
	v.start()
	m := v.run(func(m store.StorageMove) bool {
		return freezes.Load() >= 3 || m.State == string(Paused) || m.State == string(Switched)
	})
	if m.State == string(Switched) || m.SwitchedAt.Valid {
		t.Fatalf("switched without a fence: state %q", m.State)
	}
	if cur, _ := v.h.holder.Current(); cur != storage.Storage(noFence{src}) {
		t.Fatal("the source is no longer in use")
	}
	if _, ok := v.get(storage.SettingOldKind); ok {
		t.Fatal("storage.old.kind written without a switch")
	}
}

// TestMoveEraseOldMarker: the sweep marker on the old storage. Ours, even
// rolled after the switch, is passed over and erased; another's refuses
// before any Delete and stays (D-7).
func TestMoveEraseOldMarker(t *testing.T) {
	t.Run("ours", func(t *testing.T) {
		v, m, _ := switchedEnv(t, 10)
		v.setting("sweep.token", "tok-ours")
		v.put(v.src, MarkerKey, []byte("tok-ours"))
		touch(t, v, MarkerKey, time.Now().Add(time.Hour))
		if m = eraseNow(v, m); m.State != string(OldDeleted) {
			t.Fatalf("state %q, reason %q", m.State, m.Reason)
		}
		if v.read(v.src, MarkerKey) != nil {
			t.Fatal("our marker stayed")
		}
	})
	t.Run("another's", func(t *testing.T) {
		v, m, _ := switchedEnv(t, 10)
		v.setting("sweep.token", "tok-ours")
		v.put(v.src, MarkerKey, []byte("tok-another"))
		touch(t, v, MarkerKey, time.Now().Add(-time.Hour))
		if m = eraseNow(v, m); m.State != string(Switched) || m.Reason != "old_in_use" {
			t.Fatalf("state %q, reason %q", m.State, m.Reason)
		}
		if got := v.listKeys(v.src); len(got) != 11 || string(v.read(v.src, MarkerKey)) != "tok-another" {
			t.Fatalf("the old storage holds %d objects", len(got))
		}
	}) // Another's written after the first look, while the keys are deleted
	// (an installation that takes the old storage then): the read again at
	// the end refuses, and neither its marker nor the fence goes.
	t.Run("another's during the erase", func(t *testing.T) {
		v, m, _ := switchedEnv(t, 10)
		v.setting("sweep.token", "tok-ours")
		v.put(v.src, MarkerKey, []byte("tok-ours"))
		v.e.hooks.afterOldKeys = func() { v.put(v.src, MarkerKey, []byte("tok-another")) }
		if m = eraseNow(v, m); m.State != string(Switched) || m.Reason != "old_in_use" {
			t.Fatalf("state %q, reason %q, want switched, old_in_use", m.State, m.Reason)
		}
		if string(v.read(v.src, MarkerKey)) != "tok-another" {
			t.Fatal("another's marker went")
		}
		if _, err := v.src.StatFence(v.ctx, m.FenceName); err != nil {
			t.Fatalf("the fence went: %v", err)
		}
	})
}
