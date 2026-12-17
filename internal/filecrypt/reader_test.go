package filecrypt

import (
	"bytes"
	"context"
	"errors"
	"io"
	"testing"
)

func openCounted(t *testing.T, enc []byte, ring *Keyring, calls *int) *Reader {
	t.Helper()
	r, err := Open(context.Background(), enc[:min(len(enc), FirstWindow)], int64(len(enc)), fetchFrom(enc, calls), ring)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

// F9
func TestReaderRanges(t *testing.T) {
	ring := testRing(t)
	s := testSealer(t, ring)
	for _, n := range append(testSizes, 5*65536+10) {
		plain := randomBytes(t, n)
		enc := sealAll(t, s, plain)
		var offs []int64
		for b := int64(0); b <= n+ChunkSize; b += ChunkSize {
			offs = append(offs, b-1, b, b+1)
		}
		offs = append(offs, n-1)
		for _, off := range offs {
			if off < 0 || off >= n {
				continue
			}
			var calls int
			r := openCounted(t, enc, ring, &calls)
			if _, err := r.Seek(off, io.SeekStart); err != nil {
				t.Fatal(err)
			}
			got, err := io.ReadAll(r)
			if err != nil || !bytes.Equal(got, plain[off:]) {
				t.Fatalf("size %d, from %d: %d bytes, %v", n, off, len(got), err)
			}
			_ = r.Close()
		}
	}

	// Fetches: none for the first window, one for a jump.
	n := int64(5*65536 + 10)
	plain := randomBytes(t, n)
	enc := sealAll(t, s, plain)
	var calls int
	r := openCounted(t, enc, ring, &calls)
	defer func() { _ = r.Close() }()
	buf := make([]byte, ChunkSize)
	if _, err := io.ReadFull(r, buf); err != nil || !bytes.Equal(buf, plain[:ChunkSize]) || calls != 0 {
		t.Fatalf("first window: %v, %d fetches, want 0", err, calls)
	}
	if _, err := r.Seek(3*ChunkSize+5, io.SeekStart); err != nil {
		t.Fatal(err)
	}
	if _, err := io.ReadFull(r, buf[:100]); err != nil || !bytes.Equal(buf[:100], plain[3*ChunkSize+5:3*ChunkSize+105]) || calls != 1 {
		t.Fatalf("jump to chunk 3: %v, %d fetches, want 1", err, calls)
	}
	if r.Size() != n {
		t.Fatalf("Size %d, want %d", r.Size(), n)
	}
	for _, at := range []int64{n, n + 1} {
		before := calls
		if _, err := r.Seek(at, io.SeekStart); err != nil {
			t.Fatal(err)
		}
		if k, err := r.Read(buf); k != 0 || !errors.Is(err, io.EOF) || calls != before {
			t.Fatalf("Read at %d: %d, %v, %d fetches", at, k, err, calls-before)
		}
	}
	if _, err := r.Seek(-1, io.SeekStart); err == nil {
		t.Fatal("Seek(-1) accepted")
	}
	if _, err := r.Seek(-n-1, io.SeekEnd); err == nil {
		t.Fatal("Seek before the start accepted")
	}
}

// F10
func TestReaderIntegrity(t *testing.T) {
	ring := testRing(t)
	plain := randomBytes(t, 3*ChunkSize+5000) // chunks 0, 1, 2 full, 3 short
	enc := sealAll(t, testSealer(t, ring), plain)
	chunk := func(i int) int { return PayloadStart + i*SealedChunkSize }
	flip := func(at int) []byte {
		b := bytes.Clone(enc)
		b[at] ^= 0x01
		return b
	}
	swapped := bytes.Clone(enc)
	copy(swapped[chunk(1):chunk(2)], enc[chunk(2):chunk(3)])
	copy(swapped[chunk(2):chunk(3)], enc[chunk(1):chunk(2)])
	removed := append(bytes.Clone(enc[:chunk(1)]), enc[chunk(2):]...)
	for name, bad := range map[string][]byte{
		"header salt":    flip(80 - 10),
		"stanza body":    flip(90),
		"mac":            flip(140),
		"nonce":          flip(180),
		"first chunk":    flip(chunk(0) + 100),
		"middle chunk":   flip(chunk(2) + 100),
		"last tag":       flip(len(enc) - 1),
		"swapped":        swapped,
		"removed":        removed,
		"truncated":      enc[:chunk(2)+30000],
		"cut at a chunk": enc[:chunk(3)],
		"one byte more":  append(bytes.Clone(enc), 0),
	} {
		got, err := openAll(t, bad, ring)
		if !errors.Is(err, ErrDamaged) {
			t.Errorf("%s: %v, want ErrDamaged", name, err)
		}
		if !bytes.Equal(got, plain[:len(got)]) || len(got)%ChunkSize != 0 {
			t.Errorf("%s: %d bytes given out, not whole good chunks", name, len(got))
		}
	}
	// A damaged first chunk is refused by Open itself, before any read.
	for name, bad := range map[string][]byte{"nonce": flip(180), "first chunk": flip(chunk(0) + 100)} {
		var calls int
		if _, err := Open(context.Background(), bad[:FirstWindow], int64(len(bad)), fetchFrom(bad, &calls), ring); !errors.Is(err, ErrDamaged) {
			t.Errorf("%s: Open gave %v, want ErrDamaged", name, err)
		}
	}
	// A first window longer than the one chunk of the object it claims to be.
	small := append(sealAll(t, testSealer(t, ring), plain[:100]), 0)
	var calls int
	if _, err := Open(context.Background(), small, int64(len(small)-1), fetchFrom(small, &calls), ring); !errors.Is(err, ErrDamaged) {
		t.Errorf("byte after the only chunk: Open gave %v, want ErrDamaged", err)
	}
	// A chunk from another object of the same key does not pass either.
	other := sealAll(t, testSealer(t, ring), plain)
	mixed := bytes.Clone(enc)
	copy(mixed[chunk(1):chunk(2)], other[chunk(1):chunk(2)])
	if got, err := openAll(t, mixed, ring); !errors.Is(err, ErrDamaged) || len(got) != ChunkSize {
		t.Errorf("chunk of another object: %d bytes, %v", len(got), err)
	}
}

// F11
func TestReaderAllocs(t *testing.T) {
	ring := testRing(t)
	enc := sealAll(t, testSealer(t, ring), make([]byte, 64<<20))
	var calls int
	r := openCounted(t, enc, ring, &calls)
	defer func() { _ = r.Close() }()
	buf := make([]byte, ChunkSize)
	allocs := testing.AllocsPerRun(1, func() {
		if _, err := r.Seek(0, io.SeekStart); err != nil {
			t.Fatal(err)
		}
		for {
			if _, err := r.Read(buf); err != nil {
				if !errors.Is(err, io.EOF) {
					t.Fatal(err)
				}
				return
			}
		}
	})
	if allocs > 10 {
		t.Fatalf("%v allocations to read 64 MiB, want at most 10", allocs)
	}
}
