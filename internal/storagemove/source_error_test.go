package storagemove

import (
	"errors"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/google/uuid"

	"github.com/quelquun667/orrby/internal/storage"
)

// TestMoveSourceErrorOnAnnouncedKey: the source answers an error (not "not
// found") to the Stat of a key announced under the freeze whose object is
// there (a finish tried again on a key already written). That freeze gives
// up, counted; the next pass copies the key, and the next freeze switches.
// Nothing is lost: the new storage and the old one read everything back
// whole.
func TestMoveSourceErrorOnAnnouncedKey(t *testing.T) {
	v := newEnv(t, nil, storage.Status{})
	want := map[string][]byte{}
	for range 5 {
		d := randBytes(300)
		want[v.node(d, true)] = d
	}
	key, data := uuid.NewString(), randBytes(700)
	v.put(v.src, key, data) // named by no row: no pass copies it before it is announced
	want[key] = data
	src := guardSwitchTx(v)
	var asked atomic.Int64
	src.statErr = func(k string) error {
		if k == key && asked.Add(1) == 1 {
			return errors.New("503 Slow Down")
		}
		return nil
	}
	var once sync.Once
	v.e.hooks.lastPassQuery = func(list string) error {
		if list == "queued" {
			once.Do(func() { v.exec(`INSERT INTO upload_intents (object_key, upload_id, since) VALUES (?, 'u', 0)`, key) })
		}
		return nil
	}
	v.start()
	m := v.run(in(Switched, Paused, Failed))
	if m.State != string(Switched) || m.FreezeTries != 1 {
		t.Fatalf("state %q, reason %q, %d freezes given up: want switched after one given up", m.State, m.Reason, m.FreezeTries)
	}
	if n := v.e.freezes.Load(); n != 2 {
		t.Fatalf("%d freezes, want 2: the first gives up on the source's error", n)
	}
	if n := asked.Load(); n < 1 {
		t.Fatal("the source was never asked for the announced key")
	}
	for k, d := range want {
		if got := v.read(v.target(), k); sum(got) != sum(d) {
			t.Fatalf("%s does not read back whole from the new storage (%d bytes)", k, len(got))
		}
		if got := v.read(v.src, k); sum(got) != sum(d) {
			t.Fatalf("%s does not read back whole from the old storage (%d bytes)", k, len(got))
		}
	}
}
