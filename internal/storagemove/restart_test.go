package storagemove

import (
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/quelquun667/orrby/internal/db/store"
	"github.com/quelquun667/orrby/internal/storage"
)

// restartedEnv is a local move switched with the sweep token "tok-switch",
// the old storage marked with marker before the move (as
// markStorageAtStart marks the storage in use), then the database's token
// renewed, as every start of Orrby renews it on the current storage only.
func restartedEnv(t *testing.T, marker string) (*env, store.StorageMove) {
	t.Helper()
	v := newEnv(t, nil, storage.Status{})
	for range 10 {
		v.node(randBytes(20), true)
	}
	v.setting("sweep.token", "tok-switch")
	v.put(v.src, MarkerKey, []byte(marker))
	touch(t, v, MarkerKey, time.Now().Add(-time.Hour))
	v.start()
	m := v.run(in(Switched))
	v.e.hooks.old, v.e.hooks.oldRoot = v.src, filepath.Join(v.dir, "src")
	if b, err := v.src.ReadFence(v.ctx, m.FenceName); err != nil || string(b) != "tok-switch" {
		t.Fatalf("the fence holds %q, %v; want the token of the switch", b, err)
	}
	v.setting("sweep.token", "tok-restart")
	return v, m
}

// TestMoveEraseOldAfterRestart: a restart between the switch and the erase
// changes nothing (C1 of the second real test, 2026-12-13): the marker of
// the old storage holds the token of the switch, which the fence names, and
// the erase goes to the end, marker and fence gone. A marker holding any
// other token stays, with the fence and every key (old_in_use).
func TestMoveEraseOldAfterRestart(t *testing.T) {
	t.Run("the token of the switch", func(t *testing.T) {
		v, m := restartedEnv(t, "tok-switch")
		if m = eraseNow(v, m); m.State != string(OldDeleted) || m.OldErasedKeys != 10 {
			t.Fatalf("state %q, reason %q, %d erased; want old_deleted, 10", m.State, m.Reason, m.OldErasedKeys)
		}
		if v.read(v.src, MarkerKey) != nil {
			t.Fatal("the marker of the switch stayed")
		}
		if _, err := v.src.StatFence(v.ctx, m.FenceName); !errors.Is(err, storage.ErrNotFound) {
			t.Fatalf("the fence: %v, want it gone", err)
		}
		if got := v.listKeys(v.src); len(got) != 0 {
			t.Fatalf("the old storage holds %v", got)
		}
	})
	t.Run("the current token", func(t *testing.T) {
		v, m := restartedEnv(t, "tok-restart")
		if m = eraseNow(v, m); m.State != string(OldDeleted) {
			t.Fatalf("state %q, reason %q; want old_deleted", m.State, m.Reason)
		}
	})
	t.Run("another database's token", func(t *testing.T) {
		v, m := restartedEnv(t, "tok-another")
		if m = eraseNow(v, m); m.State != string(Switched) || m.Reason != "old_in_use" || m.OldErasedKeys != 0 {
			t.Fatalf("state %q, reason %q, %d erased; want switched, old_in_use, 0", m.State, m.Reason, m.OldErasedKeys)
		}
		if string(v.read(v.src, MarkerKey)) != "tok-another" {
			t.Fatal("another's marker went")
		}
		if _, err := v.src.StatFence(v.ctx, m.FenceName); err != nil {
			t.Fatalf("the fence went: %v", err)
		}
		if got := v.listKeys(v.src); len(got) != 11 {
			t.Fatalf("the old storage holds %d objects, want 11", len(got))
		}
	})
	// Another's written while the keys are deleted: the read again at the
	// end refuses, after a restart too.
	t.Run("another's during the erase", func(t *testing.T) {
		v, m := restartedEnv(t, "tok-switch")
		v.e.hooks.afterOldKeys = func() { v.put(v.src, MarkerKey, []byte("tok-another")) }
		if m = eraseNow(v, m); m.State != string(Switched) || m.Reason != "old_in_use" {
			t.Fatalf("state %q, reason %q; want switched, old_in_use", m.State, m.Reason)
		}
		if string(v.read(v.src, MarkerKey)) != "tok-another" {
			t.Fatal("another's marker went")
		}
		if _, err := v.src.StatFence(v.ctx, m.FenceName); err != nil {
			t.Fatalf("the fence went: %v", err)
		}
	})
	// An empty fence (a switch without a token) names no token: an empty
	// marker is not taken for it once the database has a token.
	t.Run("an empty fence", func(t *testing.T) {
		v, m := restartedEnv(t, "")
		if err := v.src.PutFence(v.ctx, m.FenceName, nil); err != nil {
			t.Fatal(err)
		}
		if m = eraseNow(v, m); m.State != string(Switched) || m.Reason != "old_in_use" {
			t.Fatalf("state %q, reason %q; want switched, old_in_use", m.State, m.Reason)
		}
	})
}

// TestMoveForgetOldClearsReason: « Forget » after a refused erase leaves no
// reason (C5 of the second real test, 2026-12-13); the refusal stays until
// then. A reason_key goes with it.
func TestMoveForgetOldClearsReason(t *testing.T) {
	v, m := restartedEnv(t, "tok-another")
	if m = eraseNow(v, m); m.State != string(Switched) || m.Reason != "old_in_use" {
		t.Fatalf("state %q, reason %q; want switched, old_in_use", m.State, m.Reason)
	}
	v.exec(`UPDATE storage_move SET reason_key = 'k' WHERE id = ?`, m.ID)
	got, err := v.e.ForgetOld(v.ctx, 1)
	if err != nil {
		t.Fatal(err)
	}
	if m = v.move(); m.State != string(OldForgotten) || m.Reason != "" || m.ReasonKey != "" || got.Reason != "" {
		t.Fatalf("state %q, reason %q, key %q (answered %q); want old_forgotten without a reason", m.State, m.Reason, m.ReasonKey, got.Reason)
	}
	if string(v.read(v.src, MarkerKey)) != "tok-another" || len(v.listKeys(v.src)) != 11 {
		t.Fatal("« Forget » touched the old storage")
	}
}

// TestMoveForgetOldJournalReason: the journal line of « Forget » keeps the
// reason of the last refusal, the one the close clears from the move (#125);
// without a refusal it has none.
func TestMoveForgetOldJournalReason(t *testing.T) {
	t.Run("after a refusal", func(t *testing.T) {
		v, m := restartedEnv(t, "tok-another")
		if m = eraseNow(v, m); m.Reason != "old_in_use" {
			t.Fatalf("reason %q; want old_in_use", m.Reason)
		}
		if _, err := v.e.ForgetOld(v.ctx, 1); err != nil {
			t.Fatal(err)
		}
		got := v.h.forgotten()
		if got["reason"] != "old_in_use" || got["kind"] == nil || got["objects"] == nil {
			t.Fatalf("details %v; want kind, objects and reason old_in_use", got)
		}
		if v.move().Reason != "" {
			t.Fatal("the move kept its reason after the forget")
		}
	})
	t.Run("without a refusal", func(t *testing.T) {
		v, _ := restartedEnv(t, "tok-another")
		if _, err := v.e.ForgetOld(v.ctx, 1); err != nil {
			t.Fatal(err)
		}
		if _, has := v.h.forgotten()["reason"]; has {
			t.Fatalf("details %v; want no reason", v.h.forgotten())
		}
	})
}

// TestOurMarker: the token of the switch or the current one, nothing else;
// an empty token of the switch matches nothing.
func TestOurMarker(t *testing.T) {
	for _, c := range []struct {
		body, current, atSwitch string
		want                    bool
	}{
		{"a", "a", "b", true},
		{"b", "a", "b", true},
		{"c", "a", "b", false},
		{"", "a", "", false},
		{"", "", "b", true},
		{"a", "", "", false},
	} {
		if got := ourMarker(c.body, c.current, c.atSwitch); got != c.want {
			t.Errorf("ourMarker(%q, %q, %q) = %v, want %v", c.body, c.current, c.atSwitch, got, c.want)
		}
	}
}
