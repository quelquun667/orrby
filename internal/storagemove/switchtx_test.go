package storagemove

import (
	"bytes"
	"context"
	"io"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/google/uuid"

	"github.com/quelquun667/orrby/internal/storage"
)

// spy is a Local whose calls fail the test while the switch's transaction
// is open, and whose Stat can be made to answer an error (statErr).
type spy struct {
	*storage.Local
	t       *testing.T
	name    string
	open    *atomic.Bool
	statErr func(key string) error
}

func (s *spy) during(op, key string) {
	if s.open != nil && s.open.Load() {
		s.t.Errorf("%s: %s %s while the switch's transaction is open", s.name, op, key)
	}
}

func (s *spy) Stat(ctx context.Context, key string) (storage.Info, error) {
	s.during("Stat", key)
	if s.statErr != nil {
		if err := s.statErr(key); err != nil {
			return storage.Info{}, err
		}
	}
	return s.Local.Stat(ctx, key)
}

func (s *spy) Open(ctx context.Context, key string) (storage.Object, error) {
	s.during("Open", key)
	return s.Local.Open(ctx, key)
}

func (s *spy) Put(ctx context.Context, key string, r io.Reader) (int64, error) {
	s.during("Put", key)
	return s.Local.Put(ctx, key, r)
}

func (s *spy) Adopt(ctx context.Context, key, path string) (int64, error) {
	s.during("Adopt", key)
	return s.Local.Adopt(ctx, key, path)
}

func (s *spy) Copy(ctx context.Context, srcKey, dstKey string) (int64, error) {
	s.during("Copy", dstKey)
	return s.Local.Copy(ctx, srcKey, dstKey)
}

func (s *spy) Delete(ctx context.Context, key string) error {
	s.during("Delete", key)
	return s.Local.Delete(ctx, key)
}

func (s *spy) List(ctx context.Context, fn func(storage.Listed) error) error {
	s.during("List", "")
	return s.Local.List(ctx, fn)
}

func (s *spy) PutFence(ctx context.Context, name string, body []byte) error {
	s.during("PutFence", name)
	return s.Local.PutFence(ctx, name, body)
}

func (s *spy) StatFence(ctx context.Context, name string) (storage.Info, error) {
	s.during("StatFence", name)
	return s.Local.StatFence(ctx, name)
}

func (s *spy) DeleteFence(ctx context.Context, name string) error {
	s.during("DeleteFence", name)
	return s.Local.DeleteFence(ctx, name)
}

// guardSwitchTx puts spies on the source (the Holder's) and on the target:
// a call to either while the switch's transaction is open fails the test.
// It returns the source's spy.
func guardSwitchTx(v *env) *spy {
	open := &atomic.Bool{}
	v.e.hooks.switchTx = func(o bool) { open.Store(o) }
	src := &spy{Local: v.src, t: v.t, name: "source", open: open}
	v.h.holder = storage.NewHolder(src, storage.Status{Kind: storage.KindLocal, State: storage.StateReady})
	v.e.hooks.target = &spy{Local: v.target(), t: v.t, name: "target", open: open}
	return src
}

// TestMoveSwitchTxTouchesNoStorage: no call to the source nor to the target
// while the switch's transaction holds SQLite's write lock (a slow S3 would
// make every other write of the database wait, then fail). "announced
// before BEGIN": a key announced between the read of the announced keys and
// BEGIN is passed over without asking the source; the switch happens at the
// same freeze, and the upload's write, which waited for the gate, lands on
// the new storage. TestMoveUploadsUnderTheFreeze runs under the same guard.
func TestMoveSwitchTxTouchesNoStorage(t *testing.T) {
	t.Run("no upload", func(t *testing.T) {
		v := newEnv(t, nil, storage.Status{})
		want := map[string][]byte{}
		for range 10 {
			d := randBytes(300)
			want[v.node(d, true)] = d
		}
		guardSwitchTx(v)
		v.start()
		if m := v.run(in(Switched, Paused, Failed)); m.State != string(Switched) || m.FreezeTries != 0 {
			t.Fatalf("state %q, reason %q, %d freezes given up: want switched", m.State, m.Reason, m.FreezeTries)
		}
		for k, d := range want {
			if got := v.read(v.target(), k); sum(got) != sum(d) {
				t.Fatal("an object does not read back whole from the new storage")
			}
		}
	})
	t.Run("announced before BEGIN", func(t *testing.T) {
		v := newEnv(t, nil, storage.Status{})
		for range 5 {
			v.node(randBytes(300), true)
		}
		guardSwitchTx(v)
		key, data := uuid.NewString(), randBytes(500)
		var once sync.Once
		v.e.hooks.beforeBegin = func() {
			once.Do(func() { v.exec(`INSERT INTO upload_intents (object_key, upload_id, since) VALUES (?, 'u', 0)`, key) })
		}
		v.start()
		if m := v.run(in(Switched, Paused, Failed)); m.State != string(Switched) || m.FreezeTries != 0 {
			t.Fatalf("state %q, reason %q, %d freezes given up: want switched", m.State, m.Reason, m.FreezeTries)
		}
		if n := v.e.freezes.Load(); n != 1 {
			t.Fatalf("%d freezes, want 1: the key announced before BEGIN is passed over", n)
		}
		if _, err := v.h.holder.Put(v.ctx, key, bytes.NewReader(data)); err != nil {
			t.Fatal(err)
		}
		if got := v.read(v.target(), key); sum(got) != sum(data) {
			t.Fatal("the upload announced before BEGIN is not on the new storage")
		}
	})
	// A key both queued for deletion and named by a table, not copied yet,
	// appears under the freeze: the queue's pass-over must not hide it from
	// the table's own list (the key is never put in r.absent). The check
	// answers switchMissing, one more pass copies the object, the next
	// freeze switches.
	t.Run("queued and named under the freeze", func(t *testing.T) {
		v := newEnv(t, nil, storage.Status{})
		for range 5 {
			v.node(randBytes(300), true)
		}
		guardSwitchTx(v)
		key, data := uuid.NewString(), randBytes(500)
		v.put(v.src, key, data)
		var once sync.Once
		v.e.hooks.beforeBegin = func() {
			once.Do(func() {
				v.exec(`INSERT INTO pending_blob_deletes (object_key, since) VALUES (?, 0)`, key)
				v.exec(`INSERT INTO nodes (id, space_id, name, is_dir, size, object_key, sha256) VALUES (?, 1, 'late', 0, ?, ?, ?)`,
					uuid.NewString(), len(data), key, sum(data))
			})
		}
		v.start()
		if m := v.run(in(Switched, Paused, Failed)); m.State != string(Switched) || m.FreezeTries != 0 {
			t.Fatalf("state %q, reason %q, %d freezes given up: want switched", m.State, m.Reason, m.FreezeTries)
		}
		if n := v.e.freezes.Load(); n != 2 {
			t.Fatalf("%d freezes, want 2: the first finds the key named and not copied", n)
		}
		if got := v.read(v.target(), key); sum(got) != sum(data) {
			t.Fatal("the object does not read back whole from the new storage")
		}
	})
}
