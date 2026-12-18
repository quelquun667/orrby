package storage

import (
	"bytes"
	"errors"
	"io"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/quelquun667/orrby/internal/filecrypt"
)

// TestS3CryptMixedEmpty: an object of 0 bytes is plain, not an error
// (A-M1): during a pass Open, Stat and the read give 0 bytes; in state on
// it is refused like any plain object.
func TestS3CryptMixedEmpty(t *testing.T) {
	t.Parallel()
	e := newCryptEnv(t, filecrypt.StateEncrypting)
	key := uuid.NewString()
	e.fake.set(e.cfg.Prefix+key, nil)
	for _, st := range []filecrypt.State{filecrypt.StateEncrypting, filecrypt.StateDecrypting} {
		e.crypt.SetState(st)
		if got, info := readObject(t, e.s, key); len(got) != 0 || info.Size != 0 {
			t.Fatalf("%s: read %d bytes (Info %d)", st, len(got), info.Size)
		}
		if info, err := e.s.Stat(t.Context(), key); err != nil || info.Size != 0 {
			t.Fatalf("%s: Stat = %+v, %v", st, info, err)
		}
	}
	e.crypt.SetState(filecrypt.StateOn)
	if _, err := e.s.Open(t.Context(), key); !errors.Is(err, filecrypt.ErrNotOurs) {
		t.Fatalf("on: Open of an empty object = %v, want ErrNotOurs", err)
	}
	if n, ok := rangeTotal("bytes */0"); !ok || n != 0 {
		t.Fatalf("bytes */0 read as %d, %v", n, ok)
	}
}

// TestS3CryptSeekEnd: a read at or past the end is io.EOF without a
// request; a negative position is an error (A-F-b).
func TestS3CryptSeekEnd(t *testing.T) {
	t.Parallel()
	e := newCryptEnv(t, filecrypt.StateOn)
	key := uuid.NewString()
	if _, err := e.s.Put(t.Context(), key, bytes.NewReader(randomBytes(100_000))); err != nil {
		t.Fatal(err)
	}
	obj, err := e.s.Open(t.Context(), key)
	if err != nil {
		t.Fatal(err)
	}
	defer obj.Close() //nolint:errcheck // test
	e.fake.requests()
	for _, pos := range []int64{100_000, 100_001} {
		if _, err := obj.Seek(pos, io.SeekStart); err != nil {
			t.Fatal(err)
		}
		if n, err := obj.Read(make([]byte, 10)); n != 0 || !errors.Is(err, io.EOF) {
			t.Fatalf("Read at %d = %d, %v; want io.EOF", pos, n, err)
		}
	}
	if got := e.fake.requests(); len(got) != 0 {
		t.Fatalf("requests past the end: %q", got)
	}
	if _, err := obj.Seek(-1, io.SeekStart); err == nil {
		t.Fatal("Seek(-1) succeeded")
	}
}

// TestS3CryptOpenNoRange: a service that ignores Range and answers 200 is
// accepted (A-F-c): the size comes from Content-Length and an object in
// the first window reads; past it, a read fails rather than give other
// bytes.
func TestS3CryptOpenNoRange(t *testing.T) {
	t.Parallel()
	e := newCryptEnv(t, filecrypt.StateOn)
	small, big := randomBytes(30_000), randomBytes(200_000)
	smallKey, bigKey, plainKey := uuid.NewString(), uuid.NewString(), uuid.NewString()
	for k, d := range map[string][]byte{smallKey: small, bigKey: big} {
		if _, err := e.s.Put(t.Context(), k, bytes.NewReader(d)); err != nil {
			t.Fatal(err)
		}
	}
	e.fake.set(e.cfg.Prefix+plainKey, small)
	e.fake.noRange = true
	e.fake.requests()
	if got, info := readObject(t, e.s, smallKey); !bytes.Equal(got, small) || info.Size != 30_000 {
		t.Fatalf("read %d bytes (Info %d)", len(got), info.Size)
	}
	if got := e.fake.requests(); len(got) != 1 {
		t.Fatalf("requests = %q, want one", got)
	}
	obj, err := e.s.Open(t.Context(), bigKey)
	if err != nil {
		t.Fatalf("Open with a 200 answer: %v", err)
	}
	got, err := io.ReadAll(obj)
	_ = obj.Close()
	if err == nil || !bytes.Equal(got, big[:len(got)]) {
		t.Fatalf("read past the window: %d bytes, %v; want an error and no other bytes", len(got), err)
	}
	e.crypt.SetState(filecrypt.StateEncrypting)
	if got, _ := readObject(t, e.s, plainKey); !bytes.Equal(got, small) {
		t.Fatal("a plain object read through a 200 answer differs")
	}
}

// TestS3CryptPutSourceChanged: a file that changes while it is sealed in
// place fails the Put, and the object is deleted (A-F-d).
func TestS3CryptPutSourceChanged(t *testing.T) {
	t.Parallel()
	e := newCryptEnv(t, filecrypt.StateOn)
	p := filepath.Join(t.TempDir(), "upload")
	if err := os.WriteFile(p, randomBytes(1<<20), 0o600); err != nil {
		t.Fatal(err)
	}
	later := time.Now().Add(time.Hour)
	e.fake.onPut = func() { _ = os.Chtimes(p, later, later) }
	f, err := os.Open(p) //nolint:gosec // test file
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close() //nolint:errcheck // test
	key := uuid.NewString()
	if _, err := e.s.Put(t.Context(), key, f); err == nil {
		t.Fatal("Put of a file that changed during the send succeeded")
	}
	if _, ok := e.fake.get(e.cfg.Prefix + key); ok {
		t.Fatal("the object of a file that changed was kept")
	}
}
