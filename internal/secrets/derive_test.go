package secrets

import (
	"bytes"
	"context"
	"errors"
	"os"
	"testing"
)

func TestDeriveKey(t *testing.T) {
	e := newEnv(t)
	s := e.open(t)
	a, err := s.DeriveKey("history version ids v1", 32)
	if err != nil || len(a) != 32 {
		t.Fatalf("DeriveKey = %d bytes, %v", len(a), err)
	}
	// Stable across a restart, apart per purpose, never the key itself.
	again, _ := e.open(t).DeriveKey("history version ids v1", 32)
	other, _ := s.DeriveKey("something else", 32)
	raw, _ := os.ReadFile(e.keyPath)
	if !bytes.Equal(a, again) || bytes.Equal(a, other) || bytes.Contains(raw, a) {
		t.Error("derived keys: not stable, not apart, or the key itself")
	}
	for _, n := range []int{0, 15, 65} {
		if _, err := s.DeriveKey("x", n); err == nil {
			t.Errorf("length %d accepted", n)
		}
	}
	if _, err := s.DeriveKey("", 32); err == nil {
		t.Error("empty purpose accepted")
	}
	// After a reset of a store that was not locked, the key stays: so do the
	// derived bytes.
	if err := s.Reset(context.Background()); err != nil {
		t.Fatal(err)
	}
	if after, err := s.DeriveKey("history version ids v1", 32); err != nil || !bytes.Equal(a, after) {
		t.Errorf("after a reset: %v", err)
	}
}

func TestDeriveKeyLocked(t *testing.T) {
	e := newEnv(t)
	s := e.open(t)
	if err := s.Put(context.Background(), "a", NewValue("v")); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(e.keyPath); err != nil {
		t.Fatal(err)
	}
	locked := e.open(t)
	if _, err := locked.DeriveKey("x", 32); !errors.Is(err, ErrKeyUnavailable) {
		t.Errorf("locked: %v", err)
	}
	// A reset of a locked store makes a new key: derived bytes follow it.
	if err := locked.Reset(context.Background()); err != nil {
		t.Fatal(err)
	}
	if k, err := locked.DeriveKey("x", 32); err != nil || len(k) != 32 {
		t.Errorf("after a reset: %v", err)
	}
}
