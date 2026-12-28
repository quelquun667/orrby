package filecryptmove

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/quelquun667/orrby/internal/audit"
	"github.com/quelquun667/orrby/internal/db/store"
	"github.com/quelquun667/orrby/internal/filecrypt"
)

// noted tells whether key is in files_crypt_keys of the current pass.
func (v *env) noted(key string) bool {
	return v.count(`SELECT COUNT(*) FROM files_crypt_keys WHERE object_key = ? AND pass_id = (SELECT pass_id FROM files_crypt)`, key) == 1
}

// write writes key through the managed storage (in the form of WriteMode)
// the way an upload or a copy does: announced, written, named.
func (v *env) write(key string, plain []byte) {
	v.exec(`INSERT INTO upload_intents (object_key, upload_id, since) VALUES (?, 'u', 0)`, key)
	if _, err := v.h.holder.Put(v.ctx, key, bytes.NewReader(plain)); err != nil {
		v.t.Errorf("put %s: %v", key, err)
	}
	v.node(key, plain, nil, true)
	v.exec(`DELETE FROM upload_intents WHERE object_key = ?`, key)
}

// TestPassDecryptAll: on, then the pass that decrypts: each object in the
// clear with its bytes, the key gone from the row and the vault.
func TestPassDecryptAll(t *testing.T) {
	v := newEnv(t)
	v.s3.versioned = true
	for i, n := range sizes {
		v.file(fmt.Sprintf("%c-file", 'a'+i), n)
	}
	v.start(filecrypt.StateEncrypting)
	v.run(in("on"))
	v.checkAll(filecrypt.Ours)
	v.start(filecrypt.StateDecrypting)
	r := v.run(in("off"))
	v.checkAll(filecrypt.Plain)
	if r.KeyID != "" || v.h.crypt.State() != filecrypt.StateOff {
		t.Fatalf("row key %q, Crypt %v", r.KeyID, v.h.crypt.State())
	}
	if _, err := v.h.vault.Get(v.ctx, "files.key."+v.keyID); err == nil {
		t.Fatal("the files key is still in the vault")
	}
	if !slices.Contains(v.h.actions(), audit.StorageFilesDecryptionFinished) {
		t.Fatalf("journal %v", v.h.actions())
	}
}

// TestPassResumeAfterCrash: a stop at each step of an object, with two
// objects in progress; after Boot the pass ends: no object lost or
// doubled, no temporary nor upload of one left, no version in the clear,
// files_crypt_inflight empty.
func TestPassResumeAfterCrash(t *testing.T) {
	for _, step := range []string{"get", "put", "verify", "gone", "promote", "after", "versions", "note"} {
		t.Run(step, func(t *testing.T) {
			v := newEnv(t)
			v.s3.versioned = true
			for i := range 4 {
				v.file(fmt.Sprintf("k-%d", i), 70_000)
			}
			var hit atomic.Bool
			v.e.at = func(s, key string) bool { return s == step && key == "k-1" && hit.CompareAndSwap(false, true) }
			v.start(filecrypt.StateEncrypting)
			ctx, cancel := context.WithCancel(v.ctx)
			done := make(chan struct{})
			go func() {
				defer close(done)
				v.e.Run(ctx)
			}()
			deadline := time.Now().Add(limit())
			for !hit.Load() {
				if time.Now().After(deadline) {
					t.Fatal("the cut did not happen")
				}
				time.Sleep(time.Millisecond)
			}
			cancel()
			<-done
			_ = v.e.waitObjects(v.ctx)
			// What a stop leaves besides: a stray temporary, a cut upload.
			v.s3.mu.Lock()
			v.s3.temps["k-stray"] = fobj{data: []byte("x"), ver: "t0"}
			v.s3.multipart["k-cut"] = true
			v.s3.mu.Unlock()
			// The restart: a new engine, Crypt.Load, Boot.
			v.e = New(v.h, testTuning())
			v.load()
			v.e.Boot(v.ctx)
			r := v.run(settled)
			if r.State != "on" || len(v.problems()) != 0 {
				t.Fatalf("row %+v, problems %v", r, v.problems())
			}
			v.checkAll(filecrypt.Ours)
			for k, old := range v.s3.old {
				if len(old) != 0 {
					t.Errorf("%s: %d versions left", k, len(old))
				}
			}
			if r.VersionsRemoved != 4 {
				t.Errorf("versions_removed %d, want 4", r.VersionsRemoved)
			}
		})
	}
}

// TestPassNewWriteAfterList (V4): a write held during the freeze of the
// start goes out sealed; a key written after the list is found by the
// catch-up round, noted without rewriting, before the end's freeze.
func TestPassNewWriteAfterList(t *testing.T) {
	v := newEnv(t)
	v.file("k-1", 10)
	v.file("k-2", 10)
	_, release, err := v.h.holder.BeginWrite(v.ctx)
	if err != nil {
		t.Fatal(err)
	}
	started := make(chan error, 1)
	go func() { started <- v.e.Start(v.ctx, filecrypt.StateEncrypting, true) }()
	time.Sleep(20 * time.Millisecond)
	wrote := make(chan struct{})
	go func() {
		defer close(wrote)
		v.write("k-held", []byte("written during the freeze"))
	}()
	time.Sleep(20 * time.Millisecond)
	release()
	if err := <-started; err != nil {
		t.Fatal(err)
	}
	<-wrote
	if v.classOf("k-held").Class != filecrypt.Ours {
		t.Fatal("the write held by the freeze went out in the clear")
	}
	var once atomic.Bool
	v.s3.getHook = func(string) {
		if once.CompareAndSwap(false, true) {
			// Written and named after the page of nodes was read: it
			// sorts before the cursor, only the catch-up round sees it.
			b := []byte("written after the list")
			if _, err := v.h.holder.Put(v.ctx, "a-new", bytes.NewReader(b)); err != nil {
				t.Error(err)
			}
			v.node("a-new", b, nil, true)
		}
	}
	v.run(in("on"))
	if !v.noted("a-new") || v.s3.promotes["a-new"] != 0 {
		t.Fatalf("a-new noted %v, promoted %d times", v.noted("a-new"), v.s3.promotes["a-new"])
	}
	if n := v.e.finishFreezes.Load(); n != 1 {
		t.Fatalf("%d freezes at the end, want 1 (the catch-up found the key)", n)
	}
	v.checkAll(filecrypt.Ours)
}

// TestPassCopyDuringPass (B-B1): copies of keys not rewritten yet, one
// during a round, one just before the end: each destination is noted, in
// the target form, and reads back.
func TestPassCopyDuringPass(t *testing.T) {
	v := newEnv(t)
	v.file("k-a", 5000)
	v.file("k-b", 5000)
	var once, fin atomic.Bool
	v.s3.getHook = func(string) {
		if once.CompareAndSwap(false, true) {
			v.write("c-1", v.plain["k-a"])
		}
	}
	v.e.at = func(step, _ string) bool {
		if step == "finish" && fin.CompareAndSwap(false, true) {
			v.write("c-2", v.plain["k-b"])
		}
		return false
	}
	v.start(filecrypt.StateEncrypting)
	v.run(in("on"))
	for _, k := range []string{"k-a", "k-b", "c-1", "c-2"} {
		if !v.noted(k) {
			t.Errorf("%s not noted", k)
		}
	}
	v.checkAll(filecrypt.Ours)
}

// TestPassAnnouncedMissingNotProblem (B-B1, V4): a key announced without
// its object is no problem; one whose object comes later is taken.
func TestPassAnnouncedMissingNotProblem(t *testing.T) {
	v := newEnv(t)
	v.file("k-1", 10)
	v.exec(`INSERT INTO upload_intents (object_key, upload_id, since) VALUES ('k-ann', 'u1', 0), ('k-late', 'u2', 0)`)
	var once atomic.Bool
	v.s3.getHook = func(key string) {
		if key == "k-late" && once.CompareAndSwap(false, true) {
			if _, err := v.h.holder.Put(v.ctx, key, bytes.NewReader([]byte("late"))); err != nil {
				t.Error(err)
			}
		}
	}
	v.start(filecrypt.StateEncrypting)
	r := v.run(in("on"))
	if p := v.problems(); len(p) != 0 || r.ProblemsCount != 0 {
		t.Fatalf("problems %v (%d)", p, r.ProblemsCount)
	}
	if !v.noted("k-late") || v.classOf("k-late").Class != filecrypt.Ours {
		t.Fatal("k-late not taken")
	}
}

// TestPassTurnBackFromProblems (B-B4): encrypting paused on problems, then
// disable: decrypting, ends off. The inverse with start: ends on.
func TestPassTurnBackFromProblems(t *testing.T) {
	v := newEnv(t)
	orig := v.file("k-1", 1000)
	v.file("k-2", 1000)
	v.s3.corruptTemp["k-1"] = true
	v.start(filecrypt.StateEncrypting)
	v.run(pausedFor("problems"))
	if !bytes.Equal(v.s3.raw("k-1"), orig) || v.problems()["k-1"] != "mismatch" {
		t.Fatalf("k-1 not kept: problems %v", v.problems())
	}
	if err := v.e.Disable(v.ctx); err != nil {
		t.Fatalf("disable from a pause on problems: %v", err)
	}
	v.run(in("off"))
	v.checkAll(filecrypt.Plain)

	w := newEnv(t)
	w.file("k-1", 1000)
	w.file("k-2", 1000)
	w.start(filecrypt.StateEncrypting)
	w.run(in("on"))
	w.s3.corruptTemp["k-1"] = true
	w.start(filecrypt.StateDecrypting)
	w.run(pausedFor("problems"))
	w.s3.mu.Lock()
	clear(w.s3.corruptTemp)
	w.s3.mu.Unlock()
	w.start(filecrypt.StateEncrypting)
	w.run(in("on"))
	w.checkAll(filecrypt.Ours)
}

// TestPassApproveDecrypting: damaged, unknown_key and foreign_header ask
// the approval before off; a count that changed is refused.
func TestPassApproveDecrypting(t *testing.T) {
	v := newEnv(t)
	v.start(filecrypt.StateEncrypting) // empty: on
	p := randBytes(70_000)
	s := v.sealed(p)
	v.node("d-damaged", p, s[:filecrypt.PayloadStart+5], true) // a size no object of ours has
	x := randBytes(3000)
	v.node("d-unknown", x, otherSealed(t, x), true)
	v.node("d-foreign", []byte("the file"), v.sealed([]byte("other content")), true)
	ok := randBytes(100)
	v.node("d-ok", ok, v.sealed(ok), true)
	v.start(filecrypt.StateDecrypting)
	v.run(pausedFor("problems"))
	want := map[string]string{"d-damaged": "damaged", "d-unknown": "unknown_key", "d-foreign": "foreign_header"}
	if got := v.problems(); fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("problems %v, want %v", got, want)
	}
	if err := v.e.Approve(v.ctx, 2); !errors.Is(err, ErrProblemsChanged) {
		t.Fatalf("approve 2 = %v", err)
	}
	if err := v.e.Approve(v.ctx, 3); err != nil {
		t.Fatal(err)
	}
	v.run(in("off"))
	if !bytes.Equal(v.s3.raw("d-ok"), ok) {
		t.Fatal("d-ok not decrypted")
	}
	if !slices.Contains(v.h.actions(), audit.StorageFilesCryptProblemsApproved) {
		t.Fatalf("journal %v", v.h.actions())
	}
}

// TestPassEndAbortsStale (A-F-f): the end towards on aborts the unfinished
// uploads (gone out in the clear before the start).
func TestPassEndAbortsStale(t *testing.T) {
	v := newEnv(t)
	v.file("k-1", 10)
	v.start(filecrypt.StateEncrypting)
	if n := v.s3.staleAborts.Load(); n != 0 {
		t.Fatalf("aborted at the start: %d", n)
	}
	v.run(in("on"))
	if n := v.s3.staleAborts.Load(); n != 1 {
		t.Fatalf("AbortStale called %d times, want 1", n)
	}
}

// cancelAfterExec runs the statements of the database and, once the one
// holding match is written, ends the run's context before answering, as
// modernc.org/sqlite does when the context ends between the step that
// committed and the return of the call: the row is written, and the call
// answers ctx.Err() (#171).
type cancelAfterExec struct {
	store.DBTX
	match  string
	cancel context.CancelFunc
}

func (c *cancelAfterExec) ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error) {
	r, err := c.DBTX.ExecContext(ctx, query, args...)
	if err == nil && strings.Contains(query, c.match) {
		c.cancel()
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
	}
	return r, err
}

// TestPassEndWrittenThenStopped (#171): the server stops just after the row
// says on, while the database still answers: the end goes on all the same
// (state on in memory, the unfinished uploads aborted, the end in the
// journal), as a restart would not do it again.
func TestPassEndWrittenThenStopped(t *testing.T) {
	v := newEnv(t)
	v.file("k-1", 10)
	v.start(filecrypt.StateEncrypting)
	ctx, cancel := context.WithCancel(v.ctx)
	defer cancel()
	v.h.q = store.New(&cancelAfterExec{DBTX: v.h.sqlDB, match: "-- name: FinishFilesCryptPassUnpaused ", cancel: cancel})
	finished := make(chan struct{})
	go func() {
		defer close(finished)
		v.e.Run(ctx)
	}()
	select {
	case <-finished:
	case <-time.After(limit()):
		t.Fatal("the pass never wrote its end")
	}
	_ = v.e.waitObjects(v.ctx)
	if r := v.row(); r.State != string(filecrypt.StateOn) {
		t.Fatalf("row %+v, want on", r)
	}
	if got := v.h.crypt.State(); got != filecrypt.StateOn {
		t.Fatalf("state in memory %s, want on", got)
	}
	if n := v.s3.staleAborts.Load(); n != 1 {
		t.Fatalf("AbortStale called %d times, want 1", n)
	}
	if !slices.Contains(v.h.actions(), audit.StorageFilesEncryptionFinished) {
		t.Fatalf("journal %v", v.h.actions())
	}
}

// TestFinishFreezeTimeout (B-B10): the end's freeze times out three times
// (a long upload holds the gate): each new try at 30 s, no pause, the row
// unchanged; the fourth gets it.
func TestFinishFreezeTimeout(t *testing.T) {
	v := newEnv(t)
	c := newClock()
	v.h.clock = c.now
	tu := testTuning()
	tu.FinishFreezeRetry = DefaultTuning().FinishFreezeRetry
	tu.FreezeWait = 5 * time.Millisecond
	v.e = New(v.h, tu)
	v.e.sleep = c.sleep
	v.file("k-1", 10)
	v.start(filecrypt.StateEncrypting)
	_, release, err := v.h.holder.BeginWrite(v.ctx)
	if err != nil {
		t.Fatal(err)
	}
	for i := range 3 {
		if d := v.e.step(v.ctx); d != 30*time.Second {
			t.Fatalf("try %d: next in %v, want 30s", i+1, d)
		}
		if r := v.row(); r.State != "encrypting" || r.Paused != 0 {
			t.Fatalf("try %d: row %+v", i+1, r)
		}
	}
	release()
	if d := v.e.step(v.ctx); d != 0 {
		t.Fatalf("after the release: next in %v", d)
	}
	if r := v.row(); r.State != "on" || v.h.crypt.State() != filecrypt.StateOn {
		t.Fatalf("row %s, Crypt %v", r.State, v.h.crypt.State())
	}
}
