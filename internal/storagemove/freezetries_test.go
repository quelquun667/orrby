package storagemove

import (
	"testing"

	"github.com/quelquun667/orrby/internal/storage"
)

// The freezes given up start again from 0 when the administrator starts the
// move again (C2a of the 1.10.0 trial): without it, a move paused
// freeze_timeout paused again at the first pass of every Resume, even after
// a restart, and only Cancel got out of it.

// pausedAfterTries opens a move of one file and leaves it in state with
// reason, after 10 freezes given up, as the engine leaves it.
func pausedAfterTries(t *testing.T, state State, reason string) (*env, string) {
	t.Helper()
	v := newEnv(t, nil, storage.Status{})
	key := v.node(randBytes(10), true)
	m := v.start()
	v.exec(`UPDATE storage_move SET state = ?, reason = ?, freeze_tries = 10 WHERE id = ?`, string(state), reason, m.ID)
	return v, key
}

// TestMoveResumeClearsFreezeTries: Resume of a move paused freeze_timeout
// after 10 freezes given up writes 0 with the state, and the move switches.
func TestMoveResumeClearsFreezeTries(t *testing.T) {
	v, key := pausedAfterTries(t, Paused, "freeze_timeout")
	if _, err := v.e.Resume(v.ctx, 1); err != nil {
		t.Fatal(err)
	}
	if m := v.move(); m.State != string(Copying) || m.FreezeTries != 0 || m.Reason != "" {
		t.Fatalf("after Resume: state %q, reason %q, %d freezes given up; want copying, none", m.State, m.Reason, m.FreezeTries)
	}
	if m := v.run(in(Switched, Paused, Failed)); m.State != string(Switched) || m.FreezeTries != 0 {
		t.Fatalf("state %q, reason %q, %d freezes given up: want switched", m.State, m.Reason, m.FreezeTries)
	}
	if v.read(v.target(), key) == nil {
		t.Fatal("the file is not on the new storage")
	}
}

// TestMoveRetryClearsFreezeTries: the same for Retry of a failed move.
func TestMoveRetryClearsFreezeTries(t *testing.T) {
	v, key := pausedAfterTries(t, Failed, "target_refused")
	if _, err := v.e.Retry(v.ctx, 1); err != nil {
		t.Fatal(err)
	}
	if m := v.move(); m.State != string(Copying) || m.FreezeTries != 0 || m.Reason != "" {
		t.Fatalf("after Retry: state %q, reason %q, %d freezes given up; want copying, none", m.State, m.Reason, m.FreezeTries)
	}
	if m := v.run(in(Switched, Paused, Failed)); m.State != string(Switched) {
		t.Fatalf("state %q, reason %q, %d freezes given up: want switched", m.State, m.Reason, m.FreezeTries)
	}
	if v.read(v.target(), key) == nil {
		t.Fatal("the file is not on the new storage")
	}
}

// TestMoveResumeThenRestart: a restart just after Resume reads 0 (a new
// engine on the same database), and a progress written late by the stretch
// that paused (its count still 10 in memory) does not bring the count back.
func TestMoveResumeThenRestart(t *testing.T) {
	v, key := pausedAfterTries(t, Paused, "freeze_timeout")
	if _, err := v.e.Resume(v.ctx, 1); err != nil {
		t.Fatal(err)
	}
	late := &run{move: v.move().ID}
	late.freezeTries.Store(10)
	v.e.writeProgress(v.ctx, late, true)
	if m := v.move(); m.FreezeTries != 0 {
		t.Fatalf("a late progress wrote %d freezes given up back, want 0", m.FreezeTries)
	}
	restarted := New(v.h)
	restarted.t = v.e.t
	v.e = restarted
	if m := v.run(in(Switched, Paused, Failed)); m.State != string(Switched) || m.FreezeTries != 0 {
		t.Fatalf("after the restart: state %q, reason %q, %d freezes given up: want switched", m.State, m.Reason, m.FreezeTries)
	}
	if n := v.e.freezes.Load(); n != 1 {
		t.Fatalf("%d freezes after the restart, want the first to switch", n)
	}
	if v.read(v.target(), key) == nil {
		t.Fatal("the file is not on the new storage")
	}
}
