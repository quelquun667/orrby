package storage

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const key = "0b5c2e3a-9f1d-4c6b-8a7e-2d4f6a8c0e1b"

func newLocal(t *testing.T) *Local {
	t.Helper()
	l, err := NewLocal(t.TempDir())
	if err != nil {
		t.Fatalf("NewLocal() error = %v", err)
	}
	return l
}

func TestLocalPutOpenStatDelete(t *testing.T) {
	l := newLocal(t)
	ctx := t.Context()

	n, err := l.Put(ctx, key, strings.NewReader("hello, orrby"))
	if err != nil || n != 12 {
		t.Fatalf("Put() = %d, %v; want 12, nil", n, err)
	}
	if _, err := os.Stat(filepath.Join(l.root, "objects", "0b", key)); err != nil {
		t.Errorf("object not at objects/<2 chars>/<key>: %v", err)
	}
	info, err := l.Stat(ctx, key)
	if err != nil || info.Size != 12 {
		t.Fatalf("Stat() = %+v, %v", info, err)
	}

	obj, err := l.Open(ctx, key)
	if err != nil {
		t.Fatalf("Open() error = %v", err)
	}
	if obj.Info().Size != 12 {
		t.Errorf("Info().Size = %d, want 12", obj.Info().Size)
	}
	// Range reads go through Seek.
	if _, err := obj.Seek(7, io.SeekStart); err != nil {
		t.Fatal(err)
	}
	rest, _ := io.ReadAll(obj)
	_ = obj.Close()
	if string(rest) != "orrby" {
		t.Errorf("read after Seek(7) = %q, want orrby", rest)
	}

	// Putting the same key replaces the object.
	if _, err := l.Put(ctx, key, strings.NewReader("v2")); err != nil {
		t.Fatal(err)
	}
	if info, _ := l.Stat(ctx, key); info.Size != 2 {
		t.Errorf("size after replace = %d, want 2", info.Size)
	}

	if err := l.Delete(ctx, key); err != nil {
		t.Fatalf("Delete() error = %v", err)
	}
	if err := l.Delete(ctx, key); err != nil {
		t.Errorf("Delete() of a missing key = %v, want nil", err)
	}
	if _, err := l.Open(ctx, key); !errors.Is(err, ErrNotFound) {
		t.Errorf("Open() after Delete = %v, want ErrNotFound", err)
	}
	if _, err := l.Stat(ctx, key); !errors.Is(err, ErrNotFound) {
		t.Errorf("Stat() after Delete = %v, want ErrNotFound", err)
	}
}

func TestLocalRefusesBadKeys(t *testing.T) {
	l := newLocal(t)
	ctx := t.Context()
	for _, bad := range []string{
		"", "../../etc/passwd", "0B5C2E3A-9F1D-4C6B-8A7E-2D4F6A8C0E1B", key + "/x", "/" + key, key[:35], "ab",
	} {
		if _, err := l.Put(ctx, bad, strings.NewReader("x")); !errors.Is(err, ErrInvalidKey) {
			t.Errorf("Put(%q) = %v, want ErrInvalidKey", bad, err)
		}
		if _, err := l.Open(ctx, bad); !errors.Is(err, ErrInvalidKey) {
			t.Errorf("Open(%q) = %v, want ErrInvalidKey", bad, err)
		}
		if _, err := l.Stat(ctx, bad); !errors.Is(err, ErrInvalidKey) {
			t.Errorf("Stat(%q) = %v, want ErrInvalidKey", bad, err)
		}
		if err := l.Delete(ctx, bad); !errors.Is(err, ErrInvalidKey) {
			t.Errorf("Delete(%q) = %v, want ErrInvalidKey", bad, err)
		}
	}
	if _, err := NewLocal("relative/path"); err == nil {
		t.Error("NewLocal(relative) = nil error, want one")
	}
}

// failingReader fails after some bytes, like a client that drops.
type failingReader struct{ left int }

func (f *failingReader) Read(p []byte) (int, error) {
	if f.left == 0 {
		return 0, errors.New("connection reset")
	}
	n := min(len(p), f.left)
	f.left -= n
	return n, nil
}

// A failed or cancelled Put leaves no object and no temporary file.
func TestLocalPutIsAllOrNothing(t *testing.T) {
	l := newLocal(t)

	if _, err := l.Put(t.Context(), key, &failingReader{left: 1000}); err == nil {
		t.Fatal("Put() with a failing reader = nil error")
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := l.Put(ctx, key, bytes.NewReader(make([]byte, 64<<10))); !errors.Is(err, context.Canceled) {
		t.Fatalf("Put() with a cancelled context = %v, want context.Canceled", err)
	}

	if _, err := l.Stat(t.Context(), key); !errors.Is(err, ErrNotFound) {
		t.Errorf("Stat() after failed Puts = %v, want ErrNotFound", err)
	}
	tmp, _ := os.ReadDir(filepath.Join(l.root, "tmp"))
	if len(tmp) != 0 {
		t.Errorf("%d temporary files left behind", len(tmp))
	}
}

func TestLocalAdopt(t *testing.T) {
	l := newLocal(t)
	src := filepath.Join(t.TempDir(), "upload.bin")
	if err := os.WriteFile(src, []byte("finished upload"), 0o600); err != nil {
		t.Fatal(err)
	}
	n, err := l.Adopt(t.Context(), key, src)
	if err != nil || n != 15 {
		t.Fatalf("Adopt() = %d, %v; want 15, nil", n, err)
	}
	// The source stays until the caller has recorded the object.
	if got, err := os.ReadFile(src); err != nil || string(got) != "finished upload" { //nolint:gosec // G304: a test file
		t.Errorf("source after Adopt = %q, %v; want it untouched", got, err)
	}
	if err := os.Remove(src); err != nil {
		t.Fatal(err)
	}
	obj, err := l.Open(t.Context(), key)
	if err != nil {
		t.Fatal(err)
	}
	got, _ := io.ReadAll(obj)
	_ = obj.Close()
	if string(got) != "finished upload" {
		t.Errorf("adopted content = %q", got)
	}

	if _, err := l.Adopt(t.Context(), key, filepath.Dir(src)); err == nil {
		t.Error("Adopt() of a folder = nil error, want one")
	}
	if _, err := l.Adopt(t.Context(), "bad", src); !errors.Is(err, ErrInvalidKey) {
		t.Errorf("Adopt() with a bad key = %v, want ErrInvalidKey", err)
	}
}

// recordSyncs replaces syncPath for the test and returns what it synced.
func recordSyncs(t *testing.T) *[]string {
	t.Helper()
	var synced []string
	orig := syncPath
	syncPath = func(p string) error {
		synced = append(synced, p)
		return orig(p)
	}
	t.Cleanup(func() { syncPath = orig })
	return &synced
}

func wantSynced(t *testing.T, synced []string, want ...string) {
	t.Helper()
	if strings.Join(synced, "|") != strings.Join(want, "|") {
		t.Fatalf("synced %v, want %v", synced, want)
	}
}

// TestLocalSyncsWhatItPlaces checks that an object survives a power cut once
// Put or Adopt returns: the adopted file itself (tusd never syncs it), the
// folder it lands in, and that folder's parent when it was just created.
func TestLocalSyncsWhatItPlaces(t *testing.T) {
	l := newLocal(t)
	objects := filepath.Join(l.root, "objects")
	synced := recordSyncs(t)

	src := filepath.Join(t.TempDir(), "upload.bin")
	if err := os.WriteFile(src, []byte("data"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := l.Adopt(t.Context(), key, src); err != nil {
		t.Fatal(err)
	}
	wantSynced(t, *synced, src, filepath.Join(objects, "0b"), objects)

	// Same two-letter folder: only that folder.
	*synced = nil
	if _, err := l.Put(t.Context(), "0b000000-0000-4000-8000-000000000000", strings.NewReader("x")); err != nil {
		t.Fatal(err)
	}
	wantSynced(t, *synced, filepath.Join(objects, "0b"))

	// A new two-letter folder: it and objects/.
	*synced = nil
	if _, err := l.Put(t.Context(), "ff000000-0000-4000-8000-000000000000", strings.NewReader("x")); err != nil {
		t.Fatal(err)
	}
	wantSynced(t, *synced, filepath.Join(objects, "ff"), objects)
}

// A new Local deletes the put-* and copy-* files of its tmp folder older
// than a day, left by a stop during a write, and nothing else: not a
// recent one, not another name, not a folder.
func TestNewLocalSweepsOldTempFiles(t *testing.T) {
	root := t.TempDir()
	if _, err := NewLocal(root); err != nil {
		t.Fatal(err)
	}
	tmp := filepath.Join(root, "tmp")
	old := time.Now().Add(-tempMaxAge - time.Hour)
	for _, name := range []string{"copy-old", "put-old", "copy-new", "other-old"} {
		p := filepath.Join(tmp, name)
		if err := os.WriteFile(p, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
		if strings.HasSuffix(name, "-old") {
			if err := os.Chtimes(p, old, old); err != nil {
				t.Fatal(err)
			}
		}
	}
	dir := filepath.Join(tmp, "copy-dir")
	if err := os.Mkdir(dir, 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(dir, old, old); err != nil {
		t.Fatal(err)
	}
	if _, err := NewLocal(root); err != nil {
		t.Fatal(err)
	}
	for name, kept := range map[string]bool{"copy-old": false, "put-old": false, "copy-new": true, "other-old": true, "copy-dir": true} {
		_, err := os.Stat(filepath.Join(tmp, name))
		if got := err == nil; got != kept {
			t.Errorf("%s kept: %v, want %v (%v)", name, got, kept, err)
		}
	}
}
