package storage

import (
	"bytes"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/quelquun667/orrby/internal/filecrypt"
)

// readObject opens key and reads it whole.
func readObject(t *testing.T, s Storage, key string) ([]byte, Info) {
	t.Helper()
	obj, err := s.Open(t.Context(), key)
	if err != nil {
		t.Fatalf("Open %s: %v", key, err)
	}
	defer obj.Close() //nolint:errcheck // test
	b, err := io.ReadAll(obj)
	if err != nil {
		t.Fatalf("read %s: %v", key, err)
	}
	return b, obj.Info()
}

// TestS3CryptOffUnchanged: in state off the requests are those of 1.11.1,
// for an S3 of the factory and for one built by NewS3: a HEAD, then GETs
// from where the reads go (R10).
func TestS3CryptOffUnchanged(t *testing.T) {
	t.Parallel()
	e := newCryptEnv(t, filecrypt.StateOff)
	plain, err := NewS3(e.cfg)
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range []*S3{e.s, plain} {
		data := randomBytes(100_000)
		key := uuid.NewString()
		if n, err := s.Put(t.Context(), key, bytes.NewReader(data)); err != nil || n != 100_000 {
			t.Fatalf("Put = %d, %v", n, err)
		}
		if !bytes.Equal(e.raw(t, key), data) {
			t.Fatal("state off stored other bytes than the file's")
		}
		e.fake.requests()
		obj, err := s.Open(t.Context(), key)
		if err != nil {
			t.Fatal(err)
		}
		head := make([]byte, 10)
		if _, err := io.ReadFull(obj, head); err != nil {
			t.Fatal(err)
		}
		if _, err := obj.Seek(50_000, io.SeekStart); err != nil {
			t.Fatal(err)
		}
		rest, err := io.ReadAll(obj)
		if err != nil || !bytes.Equal(rest, data[50_000:]) || obj.Info().Size != 100_000 {
			t.Fatalf("read after Seek: %d bytes, %v", len(rest), err)
		}
		_ = obj.Close()
		if info, err := s.Stat(t.Context(), key); err != nil || info.Size != 100_000 {
			t.Fatalf("Stat = %+v, %v", info, err)
		}
		want := []string{"HEAD", "GET bytes=0-99999", "GET bytes=50000-99999", "HEAD"}
		if got := e.fake.requests(); !slices.Equal(got, want) {
			t.Fatalf("requests in state off = %q, want %q", got, want)
		}
		var sizes []int64
		if err := s.List(t.Context(), func(l Listed) error { sizes = append(sizes, l.Info.Size); return nil }); err != nil {
			t.Fatal(err)
		}
		if !slices.Contains(sizes, 100_000) {
			t.Fatalf("List sizes %v", sizes)
		}
		if s.MaxObjectSize() != 5497558138880 {
			t.Fatalf("MaxObjectSize in off = %d", s.MaxObjectSize())
		}
	}
}

// TestS3CryptPutOpen: in state on, each size of F1 is stored sealed, read
// back whole and from each chunk boundary; Info().Size is the plain size.
func TestS3CryptPutOpen(t *testing.T) {
	t.Parallel()
	e := newCryptEnv(t, filecrypt.StateOn)
	dir := t.TempDir()
	for i, size := range []int{0, 1, 65535, 65536, 65537, 196608} {
		data := randomBytes(size)
		key := uuid.NewString()
		var r io.Reader = bytes.NewReader(data)
		switch i % 3 {
		case 1: // a file of known size, sealed in place
			p := filepath.Join(dir, key)
			if err := os.WriteFile(p, data, 0o600); err != nil {
				t.Fatal(err)
			}
			f, err := os.Open(p) //nolint:gosec // test file
			if err != nil {
				t.Fatal(err)
			}
			defer f.Close() //nolint:errcheck // test
			r = f
		case 2: // a stream of unknown size
			r = io.MultiReader(bytes.NewReader(data))
		}
		n, err := e.s.Put(t.Context(), key, r)
		if err != nil || n != int64(size) {
			t.Fatalf("Put %d bytes = %d, %v", size, n, err)
		}
		raw := e.raw(t, key)
		if !isSealed(raw) || int64(len(raw)) != filecrypt.EncSize(int64(size)) {
			t.Fatalf("%d bytes stored as %d bytes, sealed %v", size, len(raw), isSealed(raw))
		}
		got, info := readObject(t, e.s, key)
		if !bytes.Equal(got, data) || info.Size != int64(size) {
			t.Fatalf("%d bytes read back as %d (Info %d)", size, len(got), info.Size)
		}
		for _, off := range []int{1, 65535, 65536, 65537, 131071, 131072, 131073, size - 1} {
			if off < 0 || off >= size {
				continue
			}
			obj, err := e.s.Open(t.Context(), key)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := obj.Seek(int64(off), io.SeekStart); err != nil {
				t.Fatal(err)
			}
			rest, err := io.ReadAll(obj)
			_ = obj.Close()
			if err != nil || !bytes.Equal(rest, data[off:]) {
				t.Fatalf("size %d from %d: %d bytes, %v", size, off, len(rest), err)
			}
		}
		if info, err := e.s.Stat(t.Context(), key); err != nil || info.Size != int64(size) {
			t.Fatalf("Stat = %+v, %v", info, err)
		}
	}
	var sizes []int64
	if err := e.s.List(t.Context(), func(l Listed) error { sizes = append(sizes, l.Info.Size); return nil }); err != nil {
		t.Fatal(err)
	}
	slices.Sort(sizes)
	if !slices.Equal(sizes, []int64{0, 1, 65535, 65536, 65537, 196608}) {
		t.Fatalf("List in state on gives %v, want the plain sizes", sizes)
	}
}

// TestS3CryptOpenOneRequest: in state on, opening and reading an object
// of 60 KiB is one GET of the first window, bytes=0-65738.
func TestS3CryptOpenOneRequest(t *testing.T) {
	t.Parallel()
	e := newCryptEnv(t, filecrypt.StateOn)
	data := randomBytes(60 << 10)
	key := uuid.NewString()
	if _, err := e.s.Put(t.Context(), key, bytes.NewReader(data)); err != nil {
		t.Fatal(err)
	}
	e.fake.requests()
	if got, _ := readObject(t, e.s, key); !bytes.Equal(got, data) {
		t.Fatal("other bytes read")
	}
	if got := e.fake.requests(); !slices.Equal(got, []string{"GET bytes=0-65738"}) {
		t.Fatalf("requests = %q, want one GET bytes=0-65738", got)
	}
}

// TestS3CryptParallelPut: a file of 40 MiB is sealed in place and sent in
// 3 parts, 2 at once (s3PutThreads), as in state off. The fake holds the
// first part until the second arrives (10 s at most): one part at a time
// leaves it alone for those 10 s, and the count says 1.
func TestS3CryptParallelPut(t *testing.T) {
	t.Parallel()
	e := newCryptEnv(t, filecrypt.StateOn)
	e.fake.holdFirstPart = 10 * time.Second
	data := randomBytes(40 << 20)
	p := filepath.Join(t.TempDir(), "upload")
	if err := os.WriteFile(p, data, 0o600); err != nil {
		t.Fatal(err)
	}
	f, err := os.Open(p) //nolint:gosec // test file
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close() //nolint:errcheck // test
	key := uuid.NewString()
	if n, err := e.s.Put(t.Context(), key, f); err != nil || n != 40<<20 {
		t.Fatalf("Put = %d, %v", n, err)
	}
	if e.fake.parts != 3 || e.fake.maxRunning != 2 {
		t.Fatalf("%d parts, %d at once; want 3 parts, 2 at once", e.fake.parts, e.fake.maxRunning)
	}
	if got, _ := readObject(t, e.s, key); !bytes.Equal(got, data) {
		t.Fatal("the file read back differs")
	}
}

// TestS3CryptMixed: during a pass a plain object and a sealed one both
// read; Stat gives their plain size; List gives -1. The form of a Put is
// read at each call, from the shared Crypt (R3).
func TestS3CryptMixed(t *testing.T) {
	t.Parallel()
	e := newCryptEnv(t, filecrypt.StateOff)
	plainKey, sealedKey := uuid.NewString(), uuid.NewString()
	plain, sealed := randomBytes(70_000), randomBytes(70_000)
	if _, err := e.s.Put(t.Context(), plainKey, bytes.NewReader(plain)); err != nil {
		t.Fatal(err)
	}
	e.crypt.SetState(filecrypt.StateEncrypting)
	if _, err := e.s.Put(t.Context(), sealedKey, bytes.NewReader(sealed)); err != nil {
		t.Fatal(err)
	}
	if isSealed(e.raw(t, plainKey)) || !isSealed(e.raw(t, sealedKey)) {
		t.Fatal("the form of a Put does not follow the state of the moment")
	}
	for _, st := range []filecrypt.State{filecrypt.StateEncrypting, filecrypt.StateDecrypting} {
		e.crypt.SetState(st)
		for key, data := range map[string][]byte{plainKey: plain, sealedKey: sealed} {
			if got, info := readObject(t, e.s, key); !bytes.Equal(got, data) || info.Size != 70_000 {
				t.Fatalf("%s: read %d bytes (Info %d)", st, len(got), info.Size)
			}
			if info, err := e.s.Stat(t.Context(), key); err != nil || info.Size != 70_000 {
				t.Fatalf("%s: Stat = %+v, %v", st, info, err)
			}
		}
		if err := e.s.List(t.Context(), func(l Listed) error {
			if l.Info.Size != -1 {
				t.Errorf("%s: List gives %d for %s, want -1", st, l.Info.Size, l.Key)
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
	}
	key := uuid.NewString()
	if _, err := e.s.Put(t.Context(), key, bytes.NewReader(plain)); err != nil || isSealed(e.raw(t, key)) {
		t.Fatalf("decrypting wrote a sealed object (%v)", err)
	}
}

// TestS3CryptOnRefusesPlain: in state on an object without our header is
// refused (R5), never served.
func TestS3CryptOnRefusesPlain(t *testing.T) {
	t.Parallel()
	e := newCryptEnv(t, filecrypt.StateOn)
	key := uuid.NewString()
	e.fake.set(e.cfg.Prefix+key, []byte("plain bytes, never served in state on"))
	if _, err := e.s.Open(t.Context(), key); !errors.Is(err, filecrypt.ErrNotOurs) {
		t.Fatalf("Open of a plain object in state on = %v, want ErrNotOurs", err)
	}
}

// TestS3CryptLocked: with the ring locked a sealed object answers
// ErrKeyLocked, a Put in state on too; a plain object still reads during a
// pass.
func TestS3CryptLocked(t *testing.T) {
	t.Parallel()
	e := newCryptEnv(t, filecrypt.StateEncrypting)
	sealedKey, plainKey := uuid.NewString(), uuid.NewString()
	if _, err := e.s.Put(t.Context(), sealedKey, bytes.NewReader([]byte("sealed"))); err != nil {
		t.Fatal(err)
	}
	e.fake.set(e.cfg.Prefix+plainKey, []byte("plain"))
	e.crypt.SetRing(nil)
	if _, err := e.s.Open(t.Context(), sealedKey); !errors.Is(err, filecrypt.ErrKeyLocked) {
		t.Fatalf("Open locked = %v", err)
	}
	if _, err := e.s.Stat(t.Context(), sealedKey); !errors.Is(err, filecrypt.ErrKeyLocked) {
		t.Fatalf("Stat locked = %v", err)
	}
	if got, _ := readObject(t, e.s, plainKey); string(got) != "plain" {
		t.Fatalf("plain object read as %q", got)
	}
	if _, err := e.s.Put(t.Context(), uuid.NewString(), bytes.NewReader([]byte("x"))); !errors.Is(err, filecrypt.ErrKeyLocked) {
		t.Fatalf("Put locked = %v", err)
	}
}

// TestS3CryptCopy: in state on a copy keeps the sealed bytes, returns the
// plain size, and the copy reads.
func TestS3CryptCopy(t *testing.T) {
	t.Parallel()
	e := newCryptEnv(t, filecrypt.StateOn)
	data := randomBytes(100_000)
	src, dst := uuid.NewString(), uuid.NewString()
	if _, err := e.s.Put(t.Context(), src, bytes.NewReader(data)); err != nil {
		t.Fatal(err)
	}
	n, err := e.s.Copy(t.Context(), src, dst)
	if err != nil || n != 100_000 {
		t.Fatalf("Copy = %d, %v; want the plain size", n, err)
	}
	if !bytes.Equal(e.raw(t, src), e.raw(t, dst)) {
		t.Fatal("a copy in state on did not keep the bytes as they are")
	}
	if got, _ := readObject(t, e.s, dst); !bytes.Equal(got, data) {
		t.Fatal("the copy reads other bytes")
	}
}

// TestS3CryptCopyTakesWriteMode: during a pass the copy takes the form of
// WriteMode (B-B1): encrypting seals a plain source, decrypting opens a
// sealed one.
func TestS3CryptCopyTakesWriteMode(t *testing.T) {
	t.Parallel()
	e := newCryptEnv(t, filecrypt.StateEncrypting)
	data := randomBytes(80_000)
	plainSrc, sealedSrc := uuid.NewString(), uuid.NewString()
	e.fake.set(e.cfg.Prefix+plainSrc, data)
	if _, err := e.s.Put(t.Context(), sealedSrc, bytes.NewReader(data)); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		st     filecrypt.State
		src    string
		sealed bool
	}{
		{filecrypt.StateEncrypting, plainSrc, true},
		{filecrypt.StateEncrypting, sealedSrc, true},
		{filecrypt.StateDecrypting, sealedSrc, false},
		{filecrypt.StateDecrypting, plainSrc, false},
	} {
		e.crypt.SetState(tc.st)
		dst := uuid.NewString()
		n, err := e.s.Copy(t.Context(), tc.src, dst)
		if err != nil || n != 80_000 {
			t.Fatalf("%s: Copy = %d, %v", tc.st, n, err)
		}
		if isSealed(e.raw(t, dst)) != tc.sealed {
			t.Fatalf("%s: the copy is sealed %v, want %v", tc.st, !tc.sealed, tc.sealed)
		}
		if got, _ := readObject(t, e.s, dst); !bytes.Equal(got, data) {
			t.Fatalf("%s: the copy reads other bytes", tc.st)
		}
	}
}

// TestS3CopyChanged: a copy refused on the source's ETag is
// ErrObjectChanged when the source is still there, ErrNotFound when it is
// gone (V3), in state off too.
func TestS3CopyChanged(t *testing.T) {
	t.Parallel()
	e := newCryptEnv(t, filecrypt.StateOff)
	src := uuid.NewString()
	e.fake.set(e.cfg.Prefix+src, []byte("first"))
	e.fake.beforeCopy = func() { e.fake.set(e.cfg.Prefix+src, []byte("second")) }
	if _, err := e.s.Copy(t.Context(), src, uuid.NewString()); !errors.Is(err, ErrObjectChanged) || errors.Is(err, ErrUnavailable) {
		t.Fatalf("Copy of a replaced source = %v, want ErrObjectChanged", err)
	}
	e.fake.beforeCopy = func() {
		e.fake.mu.Lock()
		delete(e.fake.objs, e.cfg.Prefix+src)
		e.fake.mu.Unlock()
	}
	e.fake.set(e.cfg.Prefix+src, []byte("third"))
	if _, err := e.s.Copy(t.Context(), src, uuid.NewString()); !errors.Is(err, ErrNotFound) {
		t.Fatalf("Copy of a source gone = %v, want ErrNotFound", err)
	}
}

// TestS3ObjectChanged: a read whose object is replaced between two GETs
// fails with ErrObjectChanged, not ErrUnavailable, in state off and on.
func TestS3ObjectChanged(t *testing.T) {
	t.Parallel()
	for _, st := range []filecrypt.State{filecrypt.StateOff, filecrypt.StateOn} {
		e := newCryptEnv(t, st)
		key := uuid.NewString()
		if _, err := e.s.Put(t.Context(), key, bytes.NewReader(randomBytes(300_000))); err != nil {
			t.Fatal(err)
		}
		obj, err := e.s.Open(t.Context(), key)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := e.s.Put(t.Context(), key, bytes.NewReader(randomBytes(300_000))); err != nil {
			t.Fatal(err)
		}
		if _, err := obj.Seek(200_000, io.SeekStart); err != nil {
			t.Fatal(err)
		}
		_, err = io.ReadAll(obj)
		_ = obj.Close()
		if !errors.Is(err, ErrObjectChanged) || errors.Is(err, ErrUnavailable) {
			t.Fatalf("%s: read of a replaced object = %v, want ErrObjectChanged", st, err)
		}
	}
}

// TestS3CryptDamagedFirstChunk: a first chunk that does not authenticate
// fails Open, before any read, after one GET.
func TestS3CryptDamagedFirstChunk(t *testing.T) {
	t.Parallel()
	e := newCryptEnv(t, filecrypt.StateOn)
	key := uuid.NewString()
	if _, err := e.s.Put(t.Context(), key, bytes.NewReader(randomBytes(100_000))); err != nil {
		t.Fatal(err)
	}
	raw := e.raw(t, key)
	raw[filecrypt.PayloadStart+10] ^= 1
	e.fake.set(e.cfg.Prefix+key, raw)
	e.fake.requests()
	_, err := e.s.Open(t.Context(), key)
	if !errors.Is(err, filecrypt.ErrDamaged) {
		t.Fatalf("Open of a damaged first chunk = %v", err)
	}
	// The journal line of the refusal names the object of the bucket.
	var oe *ObjectError
	if !errors.As(err, &oe) || oe.Name != e.cfg.Prefix+key {
		t.Fatalf("Open of a damaged first chunk does not name its object: %#v", err)
	}
	if got := e.fake.requests(); len(got) != 1 {
		t.Fatalf("requests = %q, want the first window only", got)
	}
}

// TestS3CryptPutChecked: PutChecked takes the plain size, sends
// EncSize(size) bytes, and returns the plain size.
func TestS3CryptPutChecked(t *testing.T) {
	t.Parallel()
	e := newCryptEnv(t, filecrypt.StateOn)
	data := randomBytes(200_000)
	key := uuid.NewString()
	n, err := e.s.PutChecked(t.Context(), key, bytes.NewReader(data), 200_000)
	if err != nil || n != 200_000 {
		t.Fatalf("PutChecked = %d, %v", n, err)
	}
	if raw := e.raw(t, key); !isSealed(raw) || len(raw) != 200_000+203+3*16 {
		t.Fatalf("stored %d bytes, sealed %v", len(raw), isSealed(raw))
	}
	if got, _ := readObject(t, e.s, key); !bytes.Equal(got, data) {
		t.Fatal("other bytes read back")
	}
}

// TestS3CryptMaxObjectSize: outside state off the largest plain size whose
// sealed form fits in S3's 5 TiB (B-B13).
func TestS3CryptMaxObjectSize(t *testing.T) {
	t.Parallel()
	e := newCryptEnv(t, filecrypt.StateOn)
	const fiveTiB = 5497558138880
	for _, st := range []filecrypt.State{filecrypt.StateOn, filecrypt.StateEncrypting, filecrypt.StateDecrypting} {
		e.crypt.SetState(st)
		m := e.s.MaxObjectSize()
		if filecrypt.EncSize(m) > fiveTiB || filecrypt.EncSize(m+1) <= fiveTiB {
			t.Fatalf("%s: MaxObjectSize %d: EncSize %d, next %d", st, m, filecrypt.EncSize(m), filecrypt.EncSize(m+1))
		}
	}
	e.crypt.SetState(filecrypt.StateOff)
	if e.s.MaxObjectSize() != fiveTiB {
		t.Fatalf("off: MaxObjectSize %d", e.s.MaxObjectSize())
	}
}

// TestFactoryS3Plain: in state on, the S3 of S3Plain writes in the clear
// and reads without classifying (A-M4).
func TestFactoryS3Plain(t *testing.T) {
	t.Parallel()
	e := newCryptEnv(t, filecrypt.StateOn)
	s, err := e.f.S3Plain(e.cfg)
	if err != nil {
		t.Fatal(err)
	}
	data := randomBytes(1000)
	key := uuid.NewString()
	if _, err := s.Put(t.Context(), key, bytes.NewReader(data)); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(e.raw(t, key), data) {
		t.Fatal("S3Plain sealed the object")
	}
	e.fake.requests()
	if got, _ := readObject(t, s, key); !bytes.Equal(got, data) {
		t.Fatal("S3Plain read other bytes")
	}
	if got := e.fake.requests(); !slices.Equal(got, []string{"HEAD", "GET bytes=0-999"}) {
		t.Fatalf("requests = %q, want those of 1.11.1", got)
	}
}
