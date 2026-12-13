package storagemove

import (
	"bytes"
	"context"
	"log/slog"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/quelquun667/orrby/internal/storage"
)

// tLog writes the engine's journal to the test's.
type tLog struct{ t *testing.T }

func (w tLog) Write(p []byte) (int, error) { w.t.Log(string(bytes.TrimSpace(p))); return len(p), nil }

func testLogger(t *testing.T) *slog.Logger {
	return slog.New(slog.NewTextHandler(tLog{t}, &slog.HandlerOptions{Level: slog.LevelDebug}))
}

// upload is one upload's finish as internal/api does it (upload.go,
// beginStoring then transferFile then the node's transaction): the key
// announced in upload_intents, then the object written through the gate
// (it waits during a freeze), then the node named and the intent removed in
// one transaction.
type upload struct {
	key, sum string
	err      error
}

func finishUpload(v *env, data []byte) upload {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	u := upload{key: uuid.NewString(), sum: sum(data)}
	if _, u.err = v.h.db.ExecContext(ctx, `INSERT INTO upload_intents (object_key, upload_id, since) VALUES (?, 'u', 0)`, u.key); u.err != nil {
		return u
	}
	if _, u.err = v.h.holder.Put(ctx, u.key, bytes.NewReader(data)); u.err != nil {
		return u
	}
	tx, err := v.h.db.BeginTx(ctx, nil)
	if u.err = err; err != nil {
		return u
	}
	defer func() { _ = tx.Rollback() }()
	if _, u.err = tx.ExecContext(ctx, `DELETE FROM upload_intents WHERE object_key = ?`, u.key); u.err != nil {
		return u
	}
	if _, u.err = tx.ExecContext(ctx, `INSERT INTO nodes (id, space_id, name, is_dir, size, object_key, sha256) VALUES (?, 1, ?, 0, ?, ?, ?)`,
		uuid.NewString(), uuid.NewString(), len(data), u.key, u.sum); u.err != nil {
		return u
	}
	u.err = tx.Commit()
	return u
}

// TestMoveUploadsUnderTheFreeze: uploads come every 500 ms during the
// catch-up, the freeze and the switch (as in the 1.10.0 trial, C2b), and 20
// more begin while the gate is closed, after the last pass read the
// announced keys. The switch happens, and every upload reads back whole
// from the new storage.
func TestMoveUploadsUnderTheFreeze(t *testing.T) {
	v := newEnv(t, nil, storage.Status{})
	v.h.logger = testLogger(t)
	v.e.t.fenceGap = defaultTuning().fenceGap // the real gap: the gate stays closed over a second
	guardSwitchTx(v)                          // and no call to a storage in the switch's transaction
	for range 20 {
		v.node(randBytes(4<<10), true)
	}
	var (
		mu      sync.Mutex
		ups     []upload
		wg      sync.WaitGroup
		burst   sync.Once
		freezes atomic.Int64
	)
	send := func() {
		wg.Go(func() {
			u := finishUpload(v, randBytes(256<<10))
			mu.Lock()
			ups = append(ups, u)
			mu.Unlock()
		})
	}
	v.e.hooks.beforeFreeze = func() { freezes.Add(1) }
	v.e.hooks.lastPassQuery = func(list string) error {
		if list == "queued" {
			burst.Do(func() {
				for range 20 {
					send()
				}
			})
		}
		return nil
	}
	stop := make(chan struct{})
	ticks := make(chan struct{})
	go func() {
		defer close(ticks)
		tk := time.NewTicker(500 * time.Millisecond)
		defer tk.Stop()
		for {
			send()
			select {
			case <-stop:
				return
			case <-tk.C:
			}
		}
	}()
	v.start()
	m := v.run(in(Switched, Paused, Failed))
	time.Sleep(time.Second) // a few more uploads after the switch
	close(stop)
	<-ticks
	wg.Wait()
	if m.State != string(Switched) {
		t.Fatalf("state %q, reason %q after %d freezes, %d given up: want switched", m.State, m.Reason, freezes.Load(), m.FreezeTries)
	}
	t.Logf("%d freezes, %d given up, %d uploads", freezes.Load(), m.FreezeTries, len(ups))
	target := v.target()
	for _, u := range ups {
		if u.err != nil {
			t.Errorf("an upload failed: %v", u.err)
			continue
		}
		if got := v.read(target, u.key); got == nil || sum(got) != u.sum {
			t.Errorf("an upload does not read back whole from the new storage (%d bytes)", len(got))
		}
	}
	if len(ups) < 21 {
		t.Fatalf("%d uploads, want the 20 under the freeze and more", len(ups))
	}
}

// TestMoveAnnouncedPresentUnderTheFreeze: a key announced under the freeze
// whose object is on the source (an object about to be deleted, queued
// after the last pass read the announced keys) is not passed over: the
// check of the switch finds it, one more pass copies it, the next freeze
// switches.
func TestMoveAnnouncedPresentUnderTheFreeze(t *testing.T) {
	v := newEnv(t, nil, storage.Status{})
	v.node(randBytes(10), true)
	key := uuid.NewString()
	data := randBytes(100)
	v.put(v.src, key, data) // named by no row yet: no pass copies it
	var once sync.Once
	v.e.hooks.lastPassQuery = func(list string) error {
		if list == "queued" {
			once.Do(func() { v.exec(`INSERT INTO pending_blob_deletes (object_key, since) VALUES (?, 0)`, key) })
		}
		return nil
	}
	v.start()
	if m := v.run(in(Switched, Paused, Failed)); m.State != string(Switched) || m.FreezeTries != 0 {
		t.Fatalf("state %q, reason %q, %d freezes given up: want switched", m.State, m.Reason, m.FreezeTries)
	}
	if n := v.e.freezes.Load(); n != 2 {
		t.Fatalf("%d freezes, want 2: the first finds the key announced with its object", n)
	}
	if got := v.read(v.target(), key); sum(got) != sum(data) {
		t.Fatal("the announced key with its object is not on the new storage")
	}
}
