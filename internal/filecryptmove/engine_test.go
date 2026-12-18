package filecryptmove

import (
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/quelquun667/orrby/internal/audit"
	"github.com/quelquun667/orrby/internal/filecrypt"
	"github.com/quelquun667/orrby/internal/storage"
)

// TestStartEmptyGoesOn (A-M3): no key to handle: off -> encrypting -> on in
// one transaction, with both journal lines, and no pass; the way back
// removes the key.
func TestStartEmptyGoesOn(t *testing.T) {
	v := newEnv(t)
	if err := v.e.Start(v.ctx, filecrypt.StateEncrypting, false); err != nil {
		t.Fatal(err)
	}
	r := v.row()
	if r.State != "on" || r.Paused != 0 || r.PassID != 1 {
		t.Fatalf("row %+v, want on, pass 1", r)
	}
	if v.h.crypt.State() != filecrypt.StateOn {
		t.Fatalf("Crypt %v, want on", v.h.crypt.State())
	}
	want := []audit.Action{audit.StorageFilesEncryptionStarted, audit.StorageFilesEncryptionFinished}
	if got := v.h.actions(); !slices.Equal(got, want) {
		t.Fatalf("journal %v, want %v", got, want)
	}
	if v.s3.staleAborts.Load() != 1 {
		t.Fatalf("AbortStale called %d times, want 1", v.s3.staleAborts.Load())
	}
	if v.e.Running() {
		t.Fatal("Running after an empty start")
	}
	if err := v.e.Disable(v.ctx); err != nil {
		t.Fatal(err)
	}
	if r := v.row(); r.State != "off" || r.KeyID != "" {
		t.Fatalf("row %+v, want off without a key", r)
	}
	if _, err := v.h.vault.Get(v.ctx, "files.key."+v.keyID); err == nil {
		t.Fatal("the files key is still in the vault")
	}
}

// TestFreezeBeforeState (V4): the state never changes while a write is
// between BeginWrite and its release; then it does.
func TestFreezeBeforeState(t *testing.T) {
	v := newEnv(t)
	v.file("k-1", 10)
	_, release, err := v.h.holder.BeginWrite(v.ctx)
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- v.e.Start(v.ctx, filecrypt.StateEncrypting, false) }()
	for range 20 {
		time.Sleep(5 * time.Millisecond)
		if s := v.h.crypt.State(); s != filecrypt.StateOff {
			t.Fatalf("Crypt is %v while a write runs", s)
		}
		if r := v.row(); r.State != "off" {
			t.Fatalf("row is %s while a write runs", r.State)
		}
	}
	release()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(limit()):
		t.Fatal("Start did not return")
	}
	if s := v.h.crypt.State(); s != filecrypt.StateEncrypting {
		t.Fatalf("Crypt %v, want encrypting", s)
	}
	if r := v.row(); r.State != "encrypting" || r.ObjectsTotal != 1 {
		t.Fatalf("row %+v", r)
	}
	// A write held past StartFreezeWait: ErrFreezeTimeout, nothing changes.
	w := newEnv(t)
	w.file("k-1", 10)
	w.e.t.StartFreezeWait = 20 * time.Millisecond
	_, release, _ = w.h.holder.BeginWrite(w.ctx)
	defer release()
	if err := w.e.Start(w.ctx, filecrypt.StateEncrypting, false); !errors.Is(err, storage.ErrFreezeTimeout) {
		t.Fatalf("Start = %v, want ErrFreezeTimeout", err)
	}
	if r := w.row(); r.State != "off" || w.h.crypt.State() != filecrypt.StateOff {
		t.Fatalf("row %s, Crypt %v after a timeout", r.State, w.h.crypt.State())
	}
}

// TestActionsRefused: the actions go through filecrypt.Next.
func TestActionsRefused(t *testing.T) {
	v := newEnv(t)
	for name, err := range map[string]error{
		"pause":   v.e.Pause(v.ctx),
		"resume":  v.e.Resume(v.ctx),
		"retry":   v.e.Retry(v.ctx),
		"approve": v.e.Approve(v.ctx, 0),
		"disable": v.e.Disable(v.ctx),
		"to on":   v.e.Start(v.ctx, filecrypt.StateOn, false),
	} {
		var refusal filecrypt.Refusal
		if err == nil || (!errors.As(err, &refusal) && !errors.Is(err, ErrBadDirection)) {
			t.Errorf("%s in state off = %v, want a refusal", name, err)
		}
	}
	// A locked ring: no start.
	v.h.crypt.SetRing(nil)
	v.file("k-1", 10)
	if err := v.e.Start(v.ctx, filecrypt.StateEncrypting, false); !errors.Is(err, filecrypt.ErrKeyLocked) {
		t.Fatalf("Start with a locked ring = %v", err)
	}
}
