package storage

import (
	"bytes"
	"errors"
	"io"
	"os"
	"path/filepath"
	"testing"
)

// A restore gives Put the reader of an object straight from the archive: a
// damaged block further on makes that reader fail after its first blocks
// (age checks each 64 KiB block before handing it out). Such a Put must
// leave no object behind: the restore's resume skips an object "already
// there, of the same size", and would never mend a partial one.

// failingReader gives n bytes, then err.
type failingReader struct {
	n   int
	err error
}

func (f *failingReader) Read(p []byte) (int, error) {
	if f.n == 0 {
		return 0, f.err
	}
	k := min(len(p), f.n)
	copy(p, bytes.Repeat([]byte{'a'}, k))
	f.n -= k
	return k, nil
}

var errDamagedBlock = errors.New("damaged block")

func TestLocalPutOfAFailingReaderLeavesNothing(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	l, err := NewLocal(root)
	if err != nil {
		t.Fatal(err)
	}
	key := guardKey
	if _, err := l.Put(t.Context(), key, &failingReader{n: 3 << 16, err: errDamagedBlock}); !errors.Is(err, errDamagedBlock) {
		t.Fatalf("Put = %v, want the reader's error", err)
	}
	if _, err := l.Stat(t.Context(), key); !errors.Is(err, ErrNotFound) {
		t.Errorf("Stat after a failed Put = %v, want ErrNotFound", err)
	}
	if left, _ := os.ReadDir(filepath.Join(root, "tmp")); len(left) != 0 {
		t.Errorf("temporary files left: %d", len(left))
	}
	// The resume: the whole object goes in.
	if n, err := l.Put(t.Context(), key, io.LimitReader(&failingReader{n: 3 << 16}, 3<<16)); err != nil || n != 3<<16 {
		t.Fatalf("Put again = %d, %v", n, err)
	}
}

// The same with S3 (minio-go against the recording fake): the object's
// bytes never complete an upload, and what was started is aborted.
func TestS3PutOfAFailingReaderLeavesNothing(t *testing.T) {
	t.Parallel()
	s, rec := newRecordedS3(t)
	if _, err := s.Put(t.Context(), guardKey, &failingReader{n: 3 << 16, err: errDamagedBlock}); err == nil {
		t.Fatal("Put of a failing reader succeeded")
	}
	rec.mu.Lock()
	reqs := append([]string(nil), rec.reqs...)
	rec.mu.Unlock()
	for _, r := range reqs {
		// "PUT " with an empty query is a whole object; "POST uploadId=…" a
		// multipart upload completed.
		if r == "PUT " || (len(r) > 5 && r[:5] == "POST " && bytes.Contains([]byte(r), []byte("uploadId="))) {
			t.Errorf("an object was stored: %q (all: %v)", r, reqs)
		}
	}
	if rec.count("GET ") == 0 {
		t.Errorf("the failed Put did not look for its upload to abort (requests %v)", reqs)
	}
}
