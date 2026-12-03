package api

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// Guard: hashSettle looks at both sides of the read. A mounted file whose
// time is far ahead of the clock (a disk clock set forward) is read at once:
// it is not "recent", and waiting for the clock to reach it would delay its
// hash for as long as the gap. A file whose time is only 2 seconds ahead
// waits like one that changed 2 seconds ago.
func TestHashMountedFutureTimes(t *testing.T) {
	cases := []struct {
		name  string
		ahead time.Duration
		waits bool
	}{
		{"far ahead", 10 * time.Hour, false},
		{"2 s ahead", 2 * time.Second, true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			content := randomBytes(t, 4096)
			m, mgr, sp, ids := hashMount(t, map[string][]byte{"a.bin": content, "b.bin": randomBytes(t, 4096)})
			a := ids["a.bin"]
			at := m.clock.Add(c.ahead)
			if err := os.Chtimes(filepath.Join(m.mounts, "music", "a.bin"), at, at); err != nil {
				t.Fatal(err)
			}
			if err := mgr.RescanDir(t.Context(), sp, ""); err != nil {
				t.Fatal(err)
			}
			m.drainHashes()
			got := m.nodeSum(a)
			if c.waits {
				if got != "" {
					t.Fatalf("a.bin with a time %s ahead was stamped %q, want it to wait", c.ahead, got)
				}
				notBefore, attempts, _, ok := m.hashJobOf(a)
				if !ok || notBefore != m.clock.Add(hashLater).Unix() || attempts != 0 {
					t.Errorf("job = due %d, %d attempts, queued %v; want due %d, 0 attempts", notBefore, attempts, ok, m.clock.Add(hashLater).Unix())
				}
				return
			}
			if got != sumOf(content) {
				t.Errorf("a.bin with a time %s ahead: hash %q, want %q (read at once)", c.ahead, got, sumOf(content))
			}
		})
	}
}

// A file whose stamp keeps losing to a newer index (a new blob at each
// read) is read again at once, but not for ever: each read counts as an
// attempt, so it ends after hashMaxAttempts reads, with no hash, and the
// heavy slot is not held by an endless loop.
func TestHashStaleStampIsBounded(t *testing.T) {
	u := newUploadEnv(t)
	u.putFile(u.alexSpace, "b.bin", []byte("0123456789"))
	a := u.putFile(u.alexSpace, "a.bin", []byte("0123456789"))
	// a.bin is the older job: every claim takes it first while it is due.
	u.exec(`UPDATE hash_jobs SET not_before = 0 WHERE node_id = ?`, a)
	u.exec(`UPDATE hash_jobs SET not_before = ? WHERE node_id <> ?`, u.clock.Add(time.Hour).Unix(), a)
	reads := 0
	u.srv.hashes.afterRead = func(id string) {
		if id != a {
			return
		}
		reads++
		key := keyOf(fmt.Sprintf("stale%d", reads))
		if _, err := u.srv.storage.Put(t.Context(), key, bytes.NewReader([]byte("ABCDEFGHIJ"))); err != nil {
			t.Error(err)
			return
		}
		u.exec(`UPDATE nodes SET object_key = ? WHERE id = ?`, key, a)
	}
	for i := 1; i < hashMaxAttempts; i++ {
		if worked, err := u.srv.runHashJob(t.Context()); !worked || err != nil {
			t.Fatalf("read %d: runHashJob() = %v, %v", i, worked, err)
		}
		notBefore, attempts, running, ok := u.hashJobOf(a)
		if !ok || notBefore > u.clock.Unix() || attempts != int64(i) || running != 0 {
			t.Fatalf("after stale read %d: job = due %d, %d attempts, running %d, queued %v; want due now, %d attempts", i, notBefore, attempts, running, ok, i)
		}
	}
	u.drainHashes()
	if reads != hashMaxAttempts {
		t.Errorf("the file was read %d times, want %d", reads, hashMaxAttempts)
	}
	if _, _, _, ok := u.hashJobOf(a); ok {
		t.Error("the job is still queued after its last attempt")
	}
	if got := u.nodeSum(a); got != "" {
		t.Errorf("hash = %q, want none", got)
	}
}

// Crossing: the database refuses the hand-back, then keeps refusing at the
// hand-back of the held job. The worker claims nothing meanwhile (the held
// job is not forgotten, nor made twice), reports the error at each try, and
// nothing is lost: after a stop (the held map is gone, the job still runs =
// 1 in the database) ResetHashJobs frees it and both files get their hash.
func TestHashHeldJobSurvivesARefusingDatabaseAndAStop(t *testing.T) {
	u := newUploadEnv(t)
	ctx := t.Context()
	a := u.putFile(u.alexSpace, "a.bin", []byte("0123456789"))
	b := u.putFile(u.alexSpace, "b.bin", []byte("abcdefghij"))
	newer := []byte("ABCDEFGHIJ")
	if _, err := u.srv.storage.Put(ctx, keyOf("a2"), bytes.NewReader(newer)); err != nil {
		t.Fatal(err)
	}
	changed := false
	u.srv.hashes.afterRead = func(id string) {
		if id == a && !changed {
			changed = true
			u.exec(`UPDATE nodes SET object_key = ? WHERE id = ?`, keyOf("a2"), a)
		}
	}
	locked := errors.New("database is locked")
	u.srv.hashes.failDelay = func() error { return locked }
	// a.bin is the older of the two queued jobs.
	u.exec(`UPDATE hash_jobs SET not_before = 0 WHERE node_id = ?`, a)
	u.exec(`UPDATE hash_jobs SET not_before = 1 WHERE node_id = ?`, b)

	if _, err := u.srv.runHashJob(ctx); !errors.Is(err, locked) {
		t.Fatalf("first runHashJob() error = %v, want the hand-back error", err)
	}
	for i := 0; i < 3; i++ {
		if worked, err := u.srv.runHashJob(ctx); worked || !errors.Is(err, locked) {
			t.Fatalf("try %d while refused = %v, %v; want false and the error", i, worked, err)
		}
	}
	if _, attempts, running, _ := u.hashJobOf(b); attempts != 0 || running != 0 {
		t.Errorf("b.bin job = %d attempts, running %d; want it untouched while a job is held", attempts, running)
	}
	u.srv.hashes.heldMu.Lock()
	held := len(u.srv.hashes.held)
	u.srv.hashes.heldMu.Unlock()
	if held != 1 {
		t.Errorf("%d jobs held, want 1", held)
	}
	if _, _, running, _ := u.hashJobOf(a); running != 1 {
		t.Fatalf("a.bin running = %d, want 1 (the held job)", running)
	}

	// Orrby stops and starts again: nothing of the memory remains.
	u.srv.hashes.heldMu.Lock()
	u.srv.hashes.held = nil
	u.srv.hashes.heldMu.Unlock()
	u.srv.hashes.failDelay = nil
	u.srv.ResetHashJobs(ctx)
	u.drainHashes()
	if got := u.nodeSum(a); got != sumOf(newer) {
		t.Errorf("hash of a.bin = %q, want %q", got, sumOf(newer))
	}
	if got := u.nodeSum(b); got != sumOf([]byte("abcdefghij")) {
		t.Errorf("hash of b.bin = %q", got)
	}
	if left, err := u.srv.HashJobsLeft(ctx, u.alexSpace); err != nil || left != 0 {
		t.Errorf("HashJobsLeft() = %d, %v; want 0", left, err)
	}
}

// A hand-back made again is forgotten: the held map is empty once the
// database accepts it. A job kept in it after a success would be handed back
// at each claim with its old due time and attempts, which would put a job
// that runs again back to waiting and reset its attempts.
func TestHashHeldJobIsForgottenOnceHandedBack(t *testing.T) {
	u := newUploadEnv(t)
	ctx := t.Context()
	a := u.putFile(u.alexSpace, "a.bin", []byte("0123456789"))
	u.putFile(u.alexSpace, "b.bin", []byte("abcdefghij"))
	if _, err := u.srv.storage.Put(ctx, keyOf("a2"), bytes.NewReader([]byte("ABCDEFGHIJ"))); err != nil {
		t.Fatal(err)
	}
	changed := false
	u.srv.hashes.afterRead = func(id string) {
		if id == a && !changed {
			changed = true
			u.exec(`UPDATE nodes SET object_key = ? WHERE id = ?`, keyOf("a2"), a)
		}
	}
	u.exec(`UPDATE hash_jobs SET not_before = 0 WHERE node_id = ?`, a)
	u.exec(`UPDATE hash_jobs SET not_before = 1 WHERE node_id <> ?`, a)
	refuse := true
	u.srv.hashes.failDelay = func() error {
		if refuse {
			return errors.New("database is locked")
		}
		return nil
	}
	if _, err := u.srv.runHashJob(ctx); err == nil {
		t.Fatal("the first hand-back was not refused")
	}
	refuse = false
	u.drainHashes()
	u.srv.hashes.heldMu.Lock()
	held := len(u.srv.hashes.held)
	u.srv.hashes.heldMu.Unlock()
	if held != 0 {
		t.Errorf("%d jobs still held after the hand-back was accepted", held)
	}
}

// A mounted file with no times in the index cannot be told from a changed
// one when the read ends: it is read, found changed, and given up after its
// attempts like any file that keeps changing, not put off for ever as if it
// had just changed.
func TestHashMountedFileWithoutTimesIsGivenUp(t *testing.T) {
	m, _, _, ids := hashMount(t, map[string][]byte{"a.bin": randomBytes(t, 4096), "b.bin": randomBytes(t, 4096)})
	a := ids["a.bin"]
	m.exec(`UPDATE nodes SET fs_mtime_ns = NULL, fs_ctime_ns = NULL WHERE id = ?`, a)
	for _, wait := range hashChangedWaits {
		m.drainHashes()
		m.clock = m.clock.Add(wait)
	}
	m.drainHashes()
	if _, _, _, ok := m.hashJobOf(a); ok {
		t.Error("the job of a file without times is still queued after its attempts")
	}
	if got := m.nodeSum(a); got != "" {
		t.Errorf("hash = %q, want none", got)
	}
}
