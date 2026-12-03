package secrets

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

// leftovers lists the set-aside and temporary key files next to the key.
func leftovers(t *testing.T, e *env) []string {
	t.Helper()
	old, _ := filepath.Glob(e.keyPath + ".old-*")
	tmp, _ := filepath.Glob(filepath.Join(e.dir, tempPrefix(e.keyPath)+"*"))
	return append(old, tmp...)
}

func TestResetTransactionFailureChangesNothing(t *testing.T) {
	ctx := context.Background()
	cases := map[string]func(t *testing.T, e *env){
		"missing":   func(t *testing.T, e *env) { mustDo(t, os.Remove(e.keyPath)) },
		"wrong key": func(t *testing.T, e *env) { writeKey(t, e.keyPath, keySize) },
	}
	for name, damage := range cases {
		t.Run(name, func(t *testing.T) {
			e := newEnv(t)
			withSecret(t, e)
			damage(t, e)
			before := snapshot(e.keyPath)
			s := e.open(t)
			reason := s.LockReason()
			if reason == "" {
				t.Fatal("not locked")
			}
			// The disk is full, or the database busy, when the check is written.
			_, err := e.db.ExecContext(ctx, `CREATE TRIGGER refuse_check BEFORE INSERT ON secrets
				WHEN NEW.name = '`+checkName+`' BEGIN SELECT RAISE(ABORT, 'refused'); END`)
			mustDo(t, err)

			if err := s.Reset(ctx); err == nil {
				t.Fatal("Reset() error = nil, want the transaction's")
			}
			if got := snapshot(e.keyPath); got != before {
				t.Errorf("secret.key changed: %q, was %q", got, before)
			}
			if l := leftovers(t, e); len(l) != 0 {
				t.Errorf("files left: %v", l)
			}
			if v := e.raw(t, "s3.main.secret"); len(v) == 0 {
				t.Error("the stored secret was erased")
			}
			if s.LockReason() != reason {
				t.Errorf("lock reason = %q, want %q", s.LockReason(), reason)
			}
		})
	}
}

func TestResetFailureAfterCommitRepairedAtNextStart(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	withSecret(t, e)
	writeKey(t, e.keyPath, keySize)
	wrong, err := os.ReadFile(e.keyPath)
	mustDo(t, err)
	s := e.open(t)
	if !s.Locked() {
		t.Fatal("not locked")
	}

	linkFile = func(string, string) error { return &os.LinkError{Op: "link", Err: syscall.EEXIST} }
	t.Cleanup(func() { linkFile = os.Link })
	if err := s.Reset(ctx); err == nil {
		t.Fatal("Reset() error = nil, want the failed link's")
	}
	linkFile = os.Link
	if !s.Locked() {
		t.Error("unlocked with a key that is not on disk")
	}
	if tmp, _ := filepath.Glob(filepath.Join(e.dir, tempPrefix(e.keyPath)+"*")); len(tmp) != 0 {
		t.Errorf("temporary key left: %v", tmp)
	}
	old, _ := filepath.Glob(e.keyPath + ".old-*")
	if len(old) != 1 {
		t.Fatalf("set-aside keys = %v, want 1", old)
	}
	if got, _ := os.ReadFile(old[0]); !bytes.Equal(got, wrong) { // #nosec G304 -- a test file
		t.Error("the old key was not set aside intact")
	}

	s = e.open(t)
	if s.Locked() {
		t.Fatalf("locked at the next start, reason %q", s.LockReason())
	}
	mustDo(t, s.Put(ctx, "s3.main.secret", NewValue("new")))
	if s := e.open(t); s.Locked() {
		t.Errorf("locked at the start after, reason %q", s.LockReason())
	}
}

func TestLockMessageNamesSetAsideKey(t *testing.T) {
	cases := map[string]func(t *testing.T, e *env){
		"missing":   func(t *testing.T, e *env) { mustDo(t, os.Remove(e.keyPath)) },
		"wrong key": func(t *testing.T, e *env) { writeKey(t, e.keyPath, keySize) },
	}
	for name, damage := range cases {
		t.Run(name, func(t *testing.T) {
			e := newEnv(t)
			withSecret(t, e)
			damage(t, e)
			e.open(t)
			if strings.Contains(e.logs.String(), "set aside as") {
				t.Errorf("names a set-aside key while there is none: %s", e.logs.String())
			}

			for _, suffix := range []string{"20260101T000000Z", "20261115T120000Z", "20261115T120000Z-2", "20261115T120000Z-10", "notes"} {
				writeKey(t, e.keyPath+".old-"+suffix, keySize)
			}
			e.open(t)
			wantLog(t, e, "A previous key was set aside as secret.key.old-20261115T120000Z-10: "+
				"if it is the right one, put it back as secret.key, then restart Orrby")
		})
	}
}
