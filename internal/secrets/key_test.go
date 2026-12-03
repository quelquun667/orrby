package secrets

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

// withSecret opens a store, stores one secret and returns the key file's
// content.
func withSecret(t *testing.T, e *env) []byte {
	t.Helper()
	if err := e.open(t).Put(context.Background(), "s3.main.secret", NewValue(plain)); err != nil {
		t.Fatal(err)
	}
	key, err := os.ReadFile(e.keyPath)
	if err != nil {
		t.Fatal(err)
	}
	return key
}

func checkRow(t *testing.T, e *env) []byte {
	t.Helper()
	var v []byte
	err := e.db.QueryRowContext(context.Background(), "SELECT value FROM secrets WHERE name = ?", checkName).Scan(&v)
	if err != nil {
		return nil
	}
	return v
}

func wantLog(t *testing.T, e *env, parts ...string) {
	t.Helper()
	logs := e.logs.String()
	for _, p := range parts {
		if !strings.Contains(logs, p) {
			t.Errorf("logs miss %q: %s", p, logs)
		}
	}
}

func TestKeyCreatedWhenOnlyTheCheckIsStored(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	e.open(t)
	oldCheck := checkRow(t, e)
	if err := os.Remove(e.keyPath); err != nil {
		t.Fatal(err)
	}

	s := e.open(t)
	if s.Locked() {
		t.Fatalf("Locked() with only the check stored, reason %q", s.LockReason())
	}
	if _, err := os.Stat(e.keyPath); err != nil {
		t.Fatalf("no new key: %v", err)
	}
	if bytes.Equal(checkRow(t, e), oldCheck) {
		t.Error("the check was not rewritten with the new key")
	}
	wantLog(t, e, "but no secret was stored: recorded the current key")
	if err := s.Put(ctx, "s3.main.secret", NewValue(plain)); err != nil {
		t.Fatal(err)
	}

	// The same with a key replaced rather than lost.
	e2 := newEnv(t)
	e2.open(t)
	writeKey(t, e2.keyPath, keySize)
	if s := e2.open(t); s.Locked() {
		t.Errorf("Locked() with a replaced key and only the check, reason %q", s.LockReason())
	}
	wantLog(t, e2, "recorded the current key")
	if s := e2.open(t); s.Locked() {
		t.Error("locked at the next start")
	}
}

func TestMissingKeyWithSecretsLocks(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	key := withSecret(t, e)
	if err := os.Remove(e.keyPath); err != nil {
		t.Fatal(err)
	}

	s := e.open(t)
	if !s.Locked() || s.LockReason() != ReasonKeyMissing {
		t.Fatalf("Locked() = %v, LockReason() = %q; want missing", s.Locked(), s.LockReason())
	}
	if _, err := os.Lstat(e.keyPath); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("a key was created although secrets are stored: %v", err)
	}
	_, err := s.Get(ctx, "s3.main.secret")
	if !errors.Is(err, ErrKeyUnavailable) || !errors.Is(err, ErrLocked) {
		t.Errorf("Get() error = %v, want ErrKeyUnavailable", err)
	}
	if err := s.Put(ctx, "s3.main.other", NewValue("x")); !errors.Is(err, ErrLocked) {
		t.Errorf("Put() error = %v, want ErrLocked", err)
	}
	wantLog(t, e, "secret.key is missing but orrby.db holds 1 secret: restore it from your backup, then restart Orrby")

	// Restoring the backup unlocks it.
	if err := os.WriteFile(e.keyPath, key, 0o600); err != nil {
		t.Fatal(err)
	}
	s = e.open(t)
	if got, err := s.Get(ctx, "s3.main.secret"); s.Locked() || err != nil || got.Reveal() != plain {
		t.Errorf("after restore: locked %v, Get() = %v", s.Locked(), err)
	}
	wantLog(t, e, "secret key matches 1 stored secret")
}

// unusableKeys turns the key path into something Orrby cannot use.
var unusableKeys = map[string]struct {
	make   func(t *testing.T, path string)
	reason LockReason
	hint   string
}{
	"directory": {func(t *testing.T, p string) { mustDo(t, os.Mkdir(p, 0o700)) }, ReasonKeyNotRegular, dockerMove},
	"fifo":      {func(t *testing.T, p string) { mustDo(t, syscall.Mkfifo(p, 0o600)) }, ReasonKeyNotRegular, dockerMove},
	"symlink to a valid key": {func(t *testing.T, p string) {
		target := p + ".real"
		writeKey(t, target, keySize)
		mustDo(t, os.Symlink(target, p))
	}, ReasonKeyNotRegular, dockerMove},
	"dangling symlink": {func(t *testing.T, p string) { mustDo(t, os.Symlink(p+".nowhere", p)) }, ReasonKeyNotRegular, dockerMove},
	"no read permission": {func(t *testing.T, p string) {
		if os.Geteuid() == 0 {
			t.Skip("root reads a file whatever its mode")
		}
		writeKey(t, p, keySize)
		mustDo(t, os.Chmod(p, 0o000))
		t.Cleanup(func() { _ = os.Chmod(p, 0o600) })
	}, ReasonKeyUnreadable, dockerChown},
	"malformed": {func(t *testing.T, p string) { mustDo(t, os.WriteFile(p, []byte("not a key\n"), 0o600)) }, ReasonKeyInvalid, dockerMove},
}

func mustDo(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

// snapshot describes the key path without following it.
func snapshot(path string) string {
	info, err := os.Lstat(path)
	if err != nil {
		return err.Error()
	}
	switch {
	case info.Mode().IsRegular():
		content, _ := os.ReadFile(path) // #nosec G304 -- a test file
		return info.Mode().String() + string(content)
	case info.Mode()&fs.ModeSymlink != 0:
		target, _ := os.Readlink(path)
		return info.Mode().String() + target
	}
	return info.Mode().String() // never read a pipe

}

func TestUnusableKeyFileLocksWithoutRewriting(t *testing.T) {
	ctx := context.Background()
	for name, c := range unusableKeys {
		t.Run(name, func(t *testing.T) {
			e := newEnv(t)
			withSecret(t, e)
			check := checkRow(t, e)
			mustDo(t, os.Remove(e.keyPath))
			c.make(t, e.keyPath)
			before := snapshot(e.keyPath)

			done := make(chan *Store, 1)
			go func() {
				s, err := Open(ctx, e.db, slog.New(slog.NewJSONHandler(e.logs, nil)), e.keyPath)
				if err != nil {
					t.Errorf("Open() error = %v", err)
				}
				done <- s
			}()
			var s *Store
			select {
			case s = <-done:
			case <-time.After(5 * time.Second):
				t.Fatal("Open() blocked on the key path")
			}
			if s == nil {
				return
			}
			if !s.Locked() || s.LockReason() != c.reason {
				t.Errorf("Locked() = %v, LockReason() = %q; want %q", s.Locked(), s.LockReason(), c.reason)
			}
			if _, err := s.Get(ctx, "s3.main.secret"); !errors.Is(err, ErrKeyUnavailable) {
				t.Errorf("Get() error = %v, want ErrKeyUnavailable", err)
			}
			if snapshot(e.keyPath) != before {
				t.Error("the key path was changed")
			}
			if !bytes.Equal(checkRow(t, e), check) {
				t.Error("the check was rewritten")
			}
			wantLog(t, e, c.hint, "orrby.db holds 1 secret")
			noPlain(t, "logs", e.logs.String())
		})
	}
}

func TestMalformedKeyWithoutSecretsLocks(t *testing.T) {
	e := newEnv(t)
	mustDo(t, os.WriteFile(e.keyPath, []byte("short\n"), 0o600))
	s := e.open(t)
	if s.LockReason() != ReasonKeyInvalid {
		t.Errorf("LockReason() = %q, want invalid", s.LockReason())
	}
	if got, _ := os.ReadFile(e.keyPath); string(got) != "short\n" {
		t.Error("the malformed key was replaced")
	}
	wantLog(t, e, "no secret is stored yet", "which creates a new key", dockerMove)
}

func TestDamagedCheckRewrittenWhenSecretsOpen(t *testing.T) {
	ctx := context.Background()
	for name, damage := range map[string]string{
		"deleted": "DELETE FROM secrets WHERE name = '_key_check'",
		"altered": "UPDATE secrets SET value = x'01' WHERE name = '_key_check'",
	} {
		t.Run(name, func(t *testing.T) {
			e := newEnv(t)
			withSecret(t, e)
			if _, err := e.db.ExecContext(ctx, damage); err != nil {
				t.Fatal(err)
			}
			s := e.open(t)
			if s.Locked() {
				t.Fatalf("Locked(), reason %q", s.LockReason())
			}
			wantLog(t, e, "the key check was missing or damaged", `"level":"WARN"`)
			if got, err := s.Get(ctx, "s3.main.secret"); err != nil || got.Reveal() != plain {
				t.Errorf("Get() = %v", err)
			}
			e.logs = &syncBuffer{}
			if s := e.open(t); s.Locked() || strings.Contains(e.logs.String(), "missing or damaged") {
				t.Error("the check was not rewritten")
			}
		})
	}
}

func TestMissingCheckAndWrongKeyLocks(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	withSecret(t, e)
	if _, err := e.db.ExecContext(ctx, "DELETE FROM secrets WHERE name = ?", checkName); err != nil {
		t.Fatal(err)
	}
	writeKey(t, e.keyPath, keySize)
	s := e.open(t)
	if s.LockReason() != ReasonWrongKey {
		t.Fatalf("LockReason() = %q, want does not match", s.LockReason())
	}
	_, err := s.Get(ctx, "s3.main.secret")
	if !errors.Is(err, ErrWrongKey) || errors.Is(err, ErrCorrupt) {
		t.Errorf("Get() error = %v, want ErrWrongKey", err)
	}
	if checkRow(t, e) != nil {
		t.Error("a check was written with the wrong key")
	}
}

func TestResetLeavesEveryLock(t *testing.T) {
	ctx := context.Background()
	cases := map[string]func(t *testing.T, e *env){
		"missing":   func(t *testing.T, e *env) { mustDo(t, os.Remove(e.keyPath)) },
		"wrong key": func(t *testing.T, e *env) { writeKey(t, e.keyPath, keySize) },
	}
	for name, c := range unusableKeys {
		cases[name] = func(t *testing.T, e *env) { mustDo(t, os.Remove(e.keyPath)); c.make(t, e.keyPath) }
	}
	for name, damage := range cases {
		t.Run(name, func(t *testing.T) {
			e := newEnv(t)
			withSecret(t, e)
			damage(t, e)
			before := snapshot(e.keyPath)
			s := e.open(t)
			if !s.Locked() {
				t.Fatal("not locked")
			}
			if err := s.Reset(ctx); err != nil {
				t.Fatal(err)
			}
			if s.Locked() || s.LockReason() != "" {
				t.Errorf("after Reset: Locked() = %v, %q", s.Locked(), s.LockReason())
			}
			old, _ := filepath.Glob(e.keyPath + ".old-*")
			if name == "missing" {
				if len(old) != 0 {
					t.Errorf("set aside %v with no key file", old)
				}
			} else if len(old) != 1 || snapshot(old[0]) != before {
				t.Errorf("old key not set aside intact: %v", old)
			}
			if _, err := readKey(e.keyPath, slog.New(slog.DiscardHandler)); err != nil {
				t.Errorf("new key: %v", err)
			}
			if _, err := s.Get(ctx, "s3.main.secret"); !errors.Is(err, ErrNotFound) {
				t.Errorf("Get() after Reset error = %v, want ErrNotFound", err)
			}
			mustDo(t, s.Put(ctx, "s3.main.secret", NewValue("new")))
			if s := e.open(t); s.Locked() {
				t.Errorf("locked at the next start, reason %q", s.LockReason())
			}
		})
	}
}

func TestResetTwiceKeepsBothOldKeys(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	for range 2 {
		withSecret(t, e)
		writeKey(t, e.keyPath, keySize)
		mustDo(t, e.open(t).Reset(ctx))
	}
	if old, _ := filepath.Glob(e.keyPath + ".old-*"); len(old) != 2 {
		t.Errorf("old keys = %v, want 2", old)
	}
}

func TestResetOnUnlockedStoreKeepsTheKey(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	key := withSecret(t, e)
	mustDo(t, e.open(t).Reset(ctx))
	if got, _ := os.ReadFile(e.keyPath); !bytes.Equal(got, key) {
		t.Error("Reset replaced a matching key")
	}
	if old, _ := filepath.Glob(e.keyPath + ".old-*"); len(old) != 0 {
		t.Errorf("set aside %v", old)
	}
}

func TestLinkFallback(t *testing.T) {
	noLinks := func(string, string) error { return &os.LinkError{Op: "link", Err: syscall.EPERM} }
	logger := slog.New(slog.DiscardHandler)

	t.Run("creates the key", func(t *testing.T) {
		linkFile = noLinks
		t.Cleanup(func() { linkFile = os.Link })
		path := filepath.Join(t.TempDir(), "secret.key")
		key, created, err := loadOrCreateKey(path, logger)
		if err != nil || !created {
			t.Fatalf("loadOrCreateKey() = %v, %v", created, err)
		}
		if onDisk, err := readKey(path, logger); err != nil || !bytes.Equal(onDisk, key) {
			t.Errorf("key on disk differs: %v", err)
		}
		if entries, _ := os.ReadDir(filepath.Dir(path)); len(entries) != 1 {
			t.Errorf("%d files left, want only secret.key", len(entries))
		}
	})

	t.Run("keeps a key created meanwhile", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "secret.key")
		var first []byte
		linkFile = func(string, string) error {
			// Another start creates the key between our read and our write.
			writeKey(t, path, keySize)
			first, _ = os.ReadFile(path) // #nosec G304 -- a test file
			return noLinks("", "")
		}
		t.Cleanup(func() { linkFile = os.Link })
		key, created, err := loadOrCreateKey(path, logger)
		if err != nil || created {
			t.Fatalf("loadOrCreateKey() = %v, %v; want the existing key", created, err)
		}
		got, _ := os.ReadFile(path) // #nosec G304 -- a test file
		if !bytes.Equal(got, first) {
			t.Error("the key created meanwhile was replaced")
		}
		if onDisk, _ := readKey(path, logger); !bytes.Equal(onDisk, key) {
			t.Error("returned a key other than the one on disk")
		}
	})
}

func TestStaleTempKeysRemoved(t *testing.T) {
	e := newEnv(t)
	stale := filepath.Join(e.dir, ".secret.key.tmp-OLD")
	fresh := filepath.Join(e.dir, ".secret.key.tmp-NEW")
	other := filepath.Join(e.dir, ".other.tmp-OLD")
	for _, p := range []string{stale, fresh, other} {
		mustDo(t, os.WriteFile(p, []byte("x"), 0o600))
	}
	past := time.Now().Add(-2 * time.Minute)
	mustDo(t, os.Chtimes(stale, past, past))
	mustDo(t, os.Chtimes(other, past, past))

	e.open(t)
	if _, err := os.Stat(stale); !errors.Is(err, fs.ErrNotExist) {
		t.Error("a stale temporary key was kept")
	}
	for _, p := range []string{fresh, other} {
		if _, err := os.Stat(p); err != nil {
			t.Errorf("%s removed: %v", filepath.Base(p), err)
		}
	}
}

func TestKeyFileFormats(t *testing.T) {
	k := make([]byte, keySize)
	_, _ = rand.Read(k)
	std := base64.StdEncoding.EncodeToString(k)
	raw := base64.RawStdEncoding.EncodeToString(k)
	for name, content := range map[string]string{
		"padded":           std,
		"newline":          std + "\n",
		"spaces and lines": "  " + std + " \n\n",
		"CRLF":             std + "\r\n",
		"unpadded":         raw,
		"unpadded newline": raw + "\n\n",
	} {
		path := filepath.Join(t.TempDir(), "secret.key")
		mustDo(t, os.WriteFile(path, []byte(content), 0o600))
		got, err := readKey(path, slog.New(slog.DiscardHandler))
		if err != nil || !bytes.Equal(got, k) {
			t.Errorf("%s: readKey() error = %v, same key %v", name, err, bytes.Equal(got, k))
		}
	}
}

func TestMatchingKeyLogsCount(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	s := e.open(t)
	if strings.Contains(e.logs.String(), "secret key matches") {
		t.Error("count logged with no secret")
	}
	mustDo(t, s.Put(ctx, "s3.a.key", NewValue("1")))
	mustDo(t, s.Put(ctx, "s3.a.secret", NewValue("2")))
	e.open(t)
	wantLog(t, e, "secret key matches 2 stored secrets")
}
