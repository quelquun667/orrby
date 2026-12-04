package serverbackup

import (
	"context"
	"errors"
	"io"
	"runtime"
	"sync"
	"testing"

	"github.com/google/uuid"

	"github.com/quelquun667/orrby/internal/storage"
)

// bigStorage serves one large object made on the fly, and the others from
// a real storage.
type bigStorage struct {
	storage.Storage
	key  string
	size int64
}

func (b bigStorage) Open(ctx context.Context, key string) (storage.Object, error) {
	if key == b.key {
		return &genObject{size: b.size}, nil
	}
	return b.Storage.Open(ctx, key)
}

func (b bigStorage) Stat(ctx context.Context, key string) (storage.Info, error) {
	if key == b.key {
		return storage.Info{Size: b.size}, nil
	}
	return b.Storage.Stat(ctx, key)
}

// genObject yields size bytes of a pattern, never held.
type genObject struct {
	size, off int64
}

func (g *genObject) Read(p []byte) (int, error) {
	if g.off >= g.size {
		return 0, io.EOF
	}
	n := int(min(int64(len(p)), g.size-g.off))
	for i := range n {
		p[i] = byte((g.off + int64(i)) * 31) //nolint:gosec // G115: a pattern, truncation wanted
	}
	g.off += int64(n)
	return n, nil
}

func (g *genObject) Seek(int64, int) (int64, error) { return 0, errors.New("no seek") }
func (g *genObject) Close() error                   { return nil }
func (g *genObject) Info() storage.Info             { return storage.Info{Size: g.size} }

// A large object goes from the storage through age to a reader and back
// with a bounded memory: nothing is held whole.
func TestLargeObjectMemoryIsBounded(t *testing.T) {
	size := int64(256 << 20)
	if testing.Short() {
		size = 32 << 20
	}
	s := newServer(t)
	key := uuid.NewString()
	s.exec(`INSERT INTO nodes (id, space_id, name, is_dir, size, object_key) VALUES (?, 1, 'big.bin', 0, ?, ?)`,
		uuid.NewString(), size, key)
	copyPath := s.snapshot()

	runtime.GC()
	var base runtime.MemStats
	runtime.ReadMemStats(&base)
	var mu sync.Mutex
	var peak uint64
	sample := func(Progress) {
		var ms runtime.MemStats
		runtime.ReadMemStats(&ms)
		mu.Lock()
		peak = max(peak, ms.HeapAlloc)
		mu.Unlock()
	}

	pr, pw := io.Pipe()
	errc := make(chan error, 1)
	go func() {
		_, _, err := Write(t.Context(), pw, testPassphrase, Source{DatabaseCopy: copyPath, SecretKey: s.key,
			Storage: bigStorage{Storage: s.st, key: key, size: size}}, sample)
		_ = pw.CloseWithError(err)
		errc <- err
	}()
	_, e, err := Check(t.Context(), pr, testPassphrase, sample)
	if werr := <-errc; werr != nil {
		t.Fatal(werr)
	}
	if err != nil {
		t.Fatal(err)
	}
	if e.ObjectBytes < size {
		t.Fatalf("the archive holds %d bytes of objects", e.ObjectBytes)
	}
	grew := int64(peak) - int64(base.HeapAlloc) //nolint:gosec // G115: heap sizes fit
	t.Logf("object of %d MiB: heap %d KiB before, peak %d KiB (+%d KiB)",
		size>>20, base.HeapAlloc>>10, peak>>10, grew>>10)
	if grew > 32<<20 {
		t.Errorf("the heap grew by %d MiB for an object of %d MiB", grew>>20, size>>20)
	}
}
