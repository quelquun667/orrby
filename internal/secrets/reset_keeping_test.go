package secrets

import (
	"context"
	"os"
	"strings"
	"testing"
)

// fakeFilesKey is a made-up value standing for a files key in base64.
const fakeFilesKey = "AAECAwQFBgcICQoLDA0ODxAREhMUFRYXGBkaGxwdHh8="

func countRows(t *testing.T, e *env, name string) int {
	t.Helper()
	var n int
	if err := e.db.QueryRowContext(context.Background(), "SELECT COUNT(*) FROM secrets WHERE name = ?", name).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// TestResetKeepingOneTransaction: the kept secrets are written in the
// transaction that erases the others. A failure while writing one of them
// leaves every secret as it was; a success leaves only the kept ones,
// readable, on an open store and on a store locked by a lost key.
func TestResetKeepingOneTransaction(t *testing.T) {
	ctx := context.Background()
	const kept = "files.key.9e4d0b08ef4dbef7"

	t.Run("failure keeps everything", func(t *testing.T) {
		e := newEnv(t)
		s := e.open(t)
		mustDo(t, s.Put(ctx, "s3.main.secret", NewValue(plain)))
		mustDo(t, s.Put(ctx, kept, NewValue(fakeFilesKey)))
		// The disk is full when the kept secret is written again.
		_, err := e.db.ExecContext(ctx, `CREATE TRIGGER refuse_kept BEFORE INSERT ON secrets
			WHEN NEW.name = '`+kept+`' BEGIN SELECT RAISE(ABORT, 'refused'); END`)
		mustDo(t, err)

		err = s.ResetKeeping(ctx, map[string]Value{kept: NewValue(fakeFilesKey)})
		if err == nil {
			t.Fatal("ResetKeeping() error = nil, want the transaction's")
		}
		if strings.Contains(err.Error(), fakeFilesKey) {
			t.Errorf("the error shows the kept value: %v", err)
		}
		if countRows(t, e, "s3.main.secret") != 1 {
			t.Error("the other secret was erased although the reset failed")
		}
		if v, err := s.Get(ctx, kept); err != nil || v.Reveal() != fakeFilesKey {
			t.Errorf("kept secret after a failed reset: err = %v", err)
		}
	})

	t.Run("open store", func(t *testing.T) {
		e := newEnv(t)
		s := e.open(t)
		mustDo(t, s.Put(ctx, "s3.main.secret", NewValue(plain)))
		mustDo(t, s.ResetKeeping(ctx, map[string]Value{kept: NewValue(fakeFilesKey)}))
		if countRows(t, e, "s3.main.secret") != 0 {
			t.Error("the other secret survived the reset")
		}
		if v, err := s.Get(ctx, kept); err != nil || v.Reveal() != fakeFilesKey {
			t.Errorf("Get(kept) err = %v, value kept = %v", err, v.Reveal() == fakeFilesKey)
		}
	})

	t.Run("locked store", func(t *testing.T) {
		e := newEnv(t)
		withSecret(t, e)
		mustDo(t, os.Remove(e.keyPath))
		s := e.open(t)
		if !s.Locked() {
			t.Fatal("not locked")
		}
		mustDo(t, s.ResetKeeping(ctx, map[string]Value{kept: NewValue(fakeFilesKey)}))
		if s.Locked() {
			t.Fatal("still locked")
		}
		if countRows(t, e, "s3.main.secret") != 0 {
			t.Error("the other secret survived the reset")
		}
		// Read back from a fresh open: the kept secret is sealed under the
		// new key now in secret.key.
		again := e.open(t)
		if v, err := again.Get(ctx, kept); err != nil || v.Reveal() != fakeFilesKey {
			t.Errorf("Get(kept) after reopening: err = %v", err)
		}
		if strings.Contains(e.logs.String(), fakeFilesKey) {
			t.Error("the logs show the kept value")
		}
	})

	t.Run("bad names refused before anything changes", func(t *testing.T) {
		e := newEnv(t)
		s := e.open(t)
		mustDo(t, s.Put(ctx, "s3.main.secret", NewValue(plain)))
		for _, name := range []string{"", checkName} {
			if err := s.ResetKeeping(ctx, map[string]Value{name: NewValue("x")}); err == nil {
				t.Errorf("ResetKeeping(%q) error = nil", name)
			}
		}
		if countRows(t, e, "s3.main.secret") != 1 {
			t.Error("a refused reset erased a secret")
		}
	})
}
