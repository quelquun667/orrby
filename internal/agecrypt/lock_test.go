package agecrypt

import (
	"bytes"
	"context"
	"errors"
	"io"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// Keys are derived one at a time in the whole process, by Encrypt and
// Decrypt alike: never two scrypt at once.
func TestOneKeyAtATime(t *testing.T) {
	sealed := encrypt(t, []byte("hello"), pass)
	var active, most, calls atomic.Int32
	testHookDerive = func(start bool) {
		if !start {
			active.Add(-1)
			return
		}
		calls.Add(1)
		n := active.Add(1)
		for m := most.Load(); n > m && !most.CompareAndSwap(m, n); m = most.Load() {
		}
		time.Sleep(5 * time.Millisecond) // a derivation that takes a while
	}
	defer func() { testHookDerive = nil }()
	var wg sync.WaitGroup
	errs := make(chan error, 16)
	for i := range 16 {
		wg.Go(func() {
			if i%2 == 0 {
				w, err := Encrypt(io.Discard, pass)
				if err == nil {
					err = w.Close()
				}
				errs <- err
				return
			}
			r, err := DecryptContext(t.Context(), bytes.NewReader(sealed), pass)
			if err == nil {
				_, err = io.ReadAll(r)
			}
			errs <- err
		})
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Error(err)
		}
	}
	if calls.Load() != 16 || most.Load() != 1 {
		t.Errorf("derivations = %d, at most %d at once; want 16, one at a time", calls.Load(), most.Load())
	}
}

// While a key is derived, TryEncrypt answers ErrBusy at once and writes
// nothing; DecryptContext waits until its context is done; once the lock
// is free, both work.
func TestTryEncryptBusy(t *testing.T) {
	sealed := encrypt(t, []byte("hello"), pass)
	keyLock <- struct{}{} // another derivation
	var out bytes.Buffer
	if w, err := TryEncrypt(&out, pass); !errors.Is(err, ErrBusy) || w != nil || out.Len() != 0 {
		t.Errorf("TryEncrypt = %v, %v, wrote %d bytes; want ErrBusy and nothing", w, err, out.Len())
	}
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Millisecond)
	defer cancel()
	if _, err := DecryptContext(ctx, bytes.NewReader(sealed), pass); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("DecryptContext = %v, want the context's error", err)
	}
	unlockKey()
	w, err := TryEncrypt(&out, pass)
	if err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	if r, err := DecryptContext(t.Context(), bytes.NewReader(out.Bytes()), pass); err != nil {
		t.Error(err)
	} else if got, err := io.ReadAll(r); err != nil || len(got) != 0 {
		t.Errorf("read %q, %v", got, err)
	}
	if len(keyLock) != 0 {
		t.Error("the lock is still held")
	}
}
