package secrets

import (
	"bytes"
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/quelquun667/orrby/internal/db"
)

const plain = "s3-SECRET-access-key-0123456789"

// syncBuffer collects logs from several goroutines.
type syncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.b.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.b.String()
}

type env struct {
	db      *sql.DB
	dir     string
	keyPath string
	logs    *syncBuffer
}

func newEnv(t *testing.T) *env {
	t.Helper()
	dir := t.TempDir()
	database, err := db.Open(filepath.Join(dir, "orrby.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = database.Close() })
	if _, err := db.Migrate(context.Background(), database, t.TempDir(), nil); err != nil {
		t.Fatal(err)
	}
	return &env{db: database, dir: dir, keyPath: filepath.Join(dir, "secret.key"), logs: &syncBuffer{}}
}

func (e *env) open(t *testing.T) *Store {
	t.Helper()
	s, err := Open(context.Background(), e.db, slog.New(slog.NewJSONHandler(e.logs, nil)), e.keyPath)
	if err != nil {
		t.Fatalf("Open() error = %v", err)
	}
	return s
}

func (e *env) raw(t *testing.T, name string) []byte {
	t.Helper()
	var v []byte
	if err := e.db.QueryRowContext(context.Background(), "SELECT value FROM secrets WHERE name = ?", name).Scan(&v); err != nil {
		t.Fatal(err)
	}
	return v
}

func writeKey(t *testing.T, path string, n int) {
	t.Helper()
	k := make([]byte, n)
	_, _ = rand.Read(k)
	if err := os.WriteFile(path, []byte(base64.StdEncoding.EncodeToString(k)+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
}

func noPlain(t *testing.T, where, s string) {
	t.Helper()
	if strings.Contains(s, plain) {
		t.Errorf("%s contains the secret: %s", where, s)
	}
}

func TestRoundTrip(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	s := e.open(t)

	if _, err := s.Get(ctx, "s3.secret"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("Get(missing) error = %v, want ErrNotFound", err)
	}
	if err := s.Put(ctx, "s3.secret", NewValue(plain)); err != nil {
		t.Fatal(err)
	}
	got, err := s.Get(ctx, "s3.secret")
	if err != nil || got.Reveal() != plain {
		t.Fatalf("Get() = %q, %v; want the stored value", got.Reveal(), err)
	}
	if bytes.Contains(e.raw(t, "s3.secret"), []byte(plain)) {
		t.Error("the database holds the secret in clear")
	}
	first := e.raw(t, "s3.secret")

	// Replacing it; the same value is sealed under a new nonce.
	if err := s.Put(ctx, "s3.secret", NewValue(plain)); err != nil {
		t.Fatal(err)
	}
	if bytes.Equal(first, e.raw(t, "s3.secret")) {
		t.Error("two seals of the same value are identical: the nonce is reused")
	}
	if err := s.Put(ctx, "s3.secret", NewValue("other")); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.Get(ctx, "s3.secret"); got.Reveal() != "other" {
		t.Errorf("after replace: Get() = %q, want other", got.Reveal())
	}

	// Reopening with the same key reads it back.
	if got, err := e.open(t).Get(ctx, "s3.secret"); err != nil || got.Reveal() != "other" {
		t.Errorf("after reopen: Get() = %q, %v", got.Reveal(), err)
	}

	if err := s.Delete(ctx, "s3.secret"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Get(ctx, "s3.secret"); !errors.Is(err, ErrNotFound) {
		t.Errorf("Get(deleted) error = %v, want ErrNotFound", err)
	}
	if err := s.Delete(ctx, "s3.secret"); !errors.Is(err, ErrNotFound) {
		t.Errorf("Delete(deleted) error = %v, want ErrNotFound", err)
	}
	noPlain(t, "logs", e.logs.String())
}

func TestValueMovedToAnotherNameRejected(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	s := e.open(t)
	if err := s.Put(ctx, "ldap.password", NewValue(plain)); err != nil {
		t.Fatal(err)
	}
	if _, err := e.db.ExecContext(context.Background(), "INSERT INTO secrets (name, value) VALUES ('oidc.secret', ?)", e.raw(t, "ldap.password")); err != nil {
		t.Fatal(err)
	}
	got, err := s.Get(ctx, "oidc.secret")
	if !errors.Is(err, ErrCorrupt) {
		t.Fatalf("Get(moved) = %q, %v; want ErrCorrupt", got.Reveal(), err)
	}
	noPlain(t, "error", err.Error())
}

func TestAlteredValueRejected(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	s := e.open(t)
	if err := s.Put(ctx, "s3.secret", NewValue(plain)); err != nil {
		t.Fatal(err)
	}
	orig := e.raw(t, "s3.secret")
	for _, i := range []int{0, 1, 13, len(orig) - 1} { // version, nonce, ciphertext, tag
		v := bytes.Clone(orig)
		v[i] ^= 0x01
		if _, err := e.db.ExecContext(context.Background(), "UPDATE secrets SET value = ? WHERE name = 's3.secret'", v); err != nil {
			t.Fatal(err)
		}
		got, err := s.Get(ctx, "s3.secret")
		if !errors.Is(err, ErrCorrupt) {
			t.Errorf("byte %d flipped: Get() = %q, %v; want ErrCorrupt", i, got.Reveal(), err)
			continue
		}
		noPlain(t, "error", err.Error())
	}
	for _, v := range [][]byte{{}, {formatV1}, orig[:20]} {
		if _, err := e.db.ExecContext(context.Background(), "UPDATE secrets SET value = ? WHERE name = 's3.secret'", v); err != nil {
			t.Fatal(err)
		}
		if _, err := s.Get(ctx, "s3.secret"); !errors.Is(err, ErrCorrupt) {
			t.Errorf("value of %d bytes: Get() error = %v, want ErrCorrupt", len(v), err)
		}
	}
}

func TestWrongKeyLocksUntilReset(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	s := e.open(t)
	if err := s.Put(ctx, "s3.secret", NewValue(plain)); err != nil {
		t.Fatal(err)
	}

	writeKey(t, e.keyPath, keySize) // the key is replaced
	s = e.open(t)
	if !s.Locked() {
		t.Fatal("Locked() = false with another key")
	}
	if _, err := s.Get(ctx, "s3.secret"); !errors.Is(err, ErrWrongKey) {
		t.Errorf("Get() error = %v, want ErrWrongKey", err)
	}
	if err := s.Put(ctx, "s3.other", NewValue("x")); !errors.Is(err, ErrWrongKey) {
		t.Errorf("Put() error = %v, want ErrWrongKey", err)
	}
	logs := e.logs.String()
	for _, want := range []string{"does not match", "Restore secret.key from the backup", "then restart Orrby"} {
		if !strings.Contains(logs, want) {
			t.Errorf("logs miss %q: %s", want, logs)
		}
	}

	if err := s.Reset(ctx); err != nil {
		t.Fatal(err)
	}
	if s.Locked() {
		t.Error("Locked() = true after Reset")
	}
	if _, err := s.Get(ctx, "s3.secret"); !errors.Is(err, ErrNotFound) {
		t.Errorf("after Reset: Get() error = %v, want ErrNotFound", err)
	}
	if err := s.Put(ctx, "s3.secret", NewValue("new")); err != nil {
		t.Fatal(err)
	}
	// The next start, with this key, is not locked.
	s = e.open(t)
	if got, err := s.Get(ctx, "s3.secret"); s.Locked() || err != nil || got.Reveal() != "new" {
		t.Errorf("after Reset and reopen: locked %v, Get() = %q, %v", s.Locked(), got.Reveal(), err)
	}
}

func TestKeyCreatedPrivateAndNeverReplaced(t *testing.T) {
	e := newEnv(t)
	e.open(t)
	info, err := os.Stat(e.keyPath)
	if err != nil {
		t.Fatal(err)
	}
	if perm := info.Mode().Perm(); perm != 0o600 {
		t.Errorf("key mode = %#o, want 0600", perm)
	}
	content, err := os.ReadFile(e.keyPath)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.HasSuffix(content, []byte("\n")) {
		t.Error("key file does not end with a newline")
	}
	if k, err := base64.StdEncoding.DecodeString(strings.TrimSuffix(string(content), "\n")); err != nil || len(k) != keySize {
		t.Errorf("key file decodes to %d bytes, %v; want %d", len(k), err, keySize)
	}
	if !strings.Contains(e.logs.String(), "back it up with orrby.db") {
		t.Errorf("no backup advice logged: %s", e.logs.String())
	}

	e.open(t)
	again, _ := os.ReadFile(e.keyPath)
	if !bytes.Equal(content, again) {
		t.Error("a second Open replaced the key")
	}
}

func TestConcurrentKeyCreationKeepsOneKey(t *testing.T) {
	for range 20 {
		dir := t.TempDir()
		path := filepath.Join(dir, "secret.key")
		const n = 8
		keys := make([][]byte, n)
		errs := make([]error, n)
		var wg sync.WaitGroup
		for i := range n {
			wg.Go(func() { keys[i], _, errs[i] = loadOrCreateKey(path, slog.New(slog.DiscardHandler)) })
		}
		wg.Wait()
		onDisk, err := readKey(path, slog.New(slog.DiscardHandler))
		if err != nil {
			t.Fatal(err)
		}
		for i := range n {
			if errs[i] != nil {
				t.Fatalf("opener %d: %v", i, errs[i])
			}
			if !bytes.Equal(keys[i], onDisk) {
				t.Fatalf("opener %d got a key other than the one on disk", i)
			}
		}
		entries, _ := os.ReadDir(dir)
		if len(entries) != 1 {
			t.Fatalf("%d files left in the directory, want only secret.key", len(entries))
		}
	}
}

func TestBadKeyFileLocks(t *testing.T) {
	cases := map[string][]byte{
		"16 bytes":   []byte(base64.StdEncoding.EncodeToString(make([]byte, 16)) + "\n"),
		"33 bytes":   []byte(base64.StdEncoding.EncodeToString(make([]byte, 33)) + "\n"),
		"not base64": []byte("this-is-not-base64-PRIVATEKEYMATERIAL!!\n"),
		"empty":      nil,
		"huge":       bytes.Repeat([]byte("A"), 4096),
	}
	for name, content := range cases {
		e := newEnv(t)
		if err := os.WriteFile(e.keyPath, content, 0o600); err != nil {
			t.Fatal(err)
		}
		s, err := Open(context.Background(), e.db, slog.New(slog.NewJSONHandler(e.logs, nil)), e.keyPath)
		if err != nil {
			t.Errorf("%s: Open() error = %v, want a locked store", name, err)
			continue
		}
		if !s.Locked() || s.LockReason() != ReasonKeyInvalid {
			t.Errorf("%s: Locked() = %v, LockReason() = %q", name, s.Locked(), s.LockReason())
		}
		logs := e.logs.String()
		if !strings.Contains(logs, "is not valid") {
			t.Errorf("%s: logs = %s, want a clear message", name, logs)
		}
		if len(content) > 0 && strings.Contains(logs, strings.TrimSpace(string(content[:min(len(content), 40)]))) {
			t.Errorf("%s: logs show the key file content: %s", name, logs)
		}
		again, _ := os.ReadFile(e.keyPath)
		if !bytes.Equal(again, content) {
			t.Errorf("%s: the bad key file was replaced", name)
		}
	}
}

func TestReadableKeyWarns(t *testing.T) {
	e := newEnv(t)
	writeKey(t, e.keyPath, keySize)
	if err := os.Chmod(e.keyPath, 0o640); err != nil { // #nosec G302 -- the case under test
		t.Fatal(err)
	}
	e.open(t)
	if !strings.Contains(e.logs.String(), "chmod 600") {
		t.Errorf("no warning for a group-readable key: %s", e.logs.String())
	}
}

func TestValueRedacted(t *testing.T) {
	v := NewValue(plain)
	type holder struct {
		Name   string
		Secret Value
		Ptr    *Value
	}
	h := holder{Name: "s3", Secret: v, Ptr: &v}

	for _, f := range []string{"%v", "%+v", "%#v", "%s", "%q", "%x", "%X", "%d", "%T %v"} {
		noPlain(t, "fmt "+f, fmt.Sprintf(f, v))
		noPlain(t, "fmt "+f+" (in a struct)", fmt.Sprintf(f, h))
	}
	noPlain(t, "fmt.Sprint", fmt.Sprint(v, h, &v))
	noPlain(t, "Error wrap", fmt.Errorf("failed with %v", v).Error())

	var logs bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&logs, nil))
	logger.Info("x", "secret", v, "holder", h, "ptr", &v)
	logger.Info("y", slog.Any("secret", v), slog.Group("g", "s", v))
	noPlain(t, "slog JSON", logs.String())
	if !strings.Contains(logs.String(), redacted) {
		t.Errorf("slog JSON shows no %q: %s", redacted, logs.String())
	}
	logs.Reset()
	slog.New(slog.NewTextHandler(&logs, nil)).Info("x", "secret", v, "holder", h)
	noPlain(t, "slog text", logs.String())

	out, err := json.Marshal(h)
	if err != nil {
		t.Fatal(err)
	}
	noPlain(t, "json.Marshal", string(out))
	if !strings.Contains(string(out), `"Secret":"[redacted]"`) {
		t.Errorf("json.Marshal = %s, want the secret redacted", out)
	}
	if v.Reveal() != plain {
		t.Errorf("Reveal() = %q", v.Reveal())
	}
}

func TestNames(t *testing.T) {
	ctx := context.Background()
	s := newEnv(t).open(t)
	for _, name := range []string{"", "S3", "-a", ".a", "a b", "a/b", "a:b", "é", "a\n", strings.Repeat("a", 65)} {
		if err := s.Put(ctx, name, NewValue("x")); !errors.Is(err, ErrInvalidName) {
			t.Errorf("Put(%q) error = %v, want ErrInvalidName", name, err)
		}
		if _, err := s.Get(ctx, name); !errors.Is(err, ErrInvalidName) {
			t.Errorf("Get(%q) error = %v, want ErrInvalidName", name, err)
		}
	}
	for _, name := range []string{checkName, "_x", "_"} {
		if err := s.Put(ctx, name, NewValue("x")); !errors.Is(err, ErrReservedName) {
			t.Errorf("Put(%q) error = %v, want ErrReservedName", name, err)
		}
		if _, err := s.Get(ctx, name); !errors.Is(err, ErrReservedName) {
			t.Errorf("Get(%q) error = %v, want ErrReservedName", name, err)
		}
		if err := s.Delete(ctx, name); !errors.Is(err, ErrReservedName) {
			t.Errorf("Delete(%q) error = %v, want ErrReservedName", name, err)
		}
	}
	for _, name := range []string{"s3.access-key_1", "0", strings.Repeat("a", 64)} {
		if err := s.Put(ctx, name, NewValue("x")); err != nil {
			t.Errorf("Put(%q) error = %v", name, err)
		}
	}
}
