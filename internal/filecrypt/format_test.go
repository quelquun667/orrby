package filecrypt

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"strings"
	"sync"
	"testing"

	"filippo.io/age"
)

// The sizes of F1: empty, one byte, around one chunk, three exact chunks.
var testSizes = []int64{0, 1, 65535, 65536, 65537, 196608}

func randomBytes(t testing.TB, n int64) []byte {
	t.Helper()
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		t.Fatal(err)
	}
	return b
}

// testRing is a ring with one random key.
func testRing(t testing.TB) *Keyring {
	t.Helper()
	k := randomBytes(t, 32)
	r, err := NewKeyring(map[string][]byte{KeyID(k): k})
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func testSealer(t testing.TB, ring *Keyring) *Sealer {
	t.Helper()
	s, err := NewSealer(ring)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func sealAll(t testing.TB, s *Sealer, plain []byte) []byte {
	t.Helper()
	enc, err := io.ReadAll(s.Reader(bytes.NewReader(plain)))
	if err != nil {
		t.Fatal(err)
	}
	return enc
}

func sealAllAt(t testing.TB, s *Sealer, plain []byte) []byte {
	t.Helper()
	ra := s.ReaderAt(bytes.NewReader(plain), int64(len(plain)))
	enc, err := io.ReadAll(io.NewSectionReader(ra, 0, ra.Size()))
	if err != nil {
		t.Fatal(err)
	}
	return enc
}

// fetchFrom serves enc like a ranged GET, and counts the calls.
func fetchFrom(enc []byte, calls *int) Fetch {
	return func(_ context.Context, off int64) (io.ReadCloser, error) {
		*calls++
		return io.NopCloser(bytes.NewReader(enc[min(off, int64(len(enc))):])), nil
	}
}

func openAll(t testing.TB, enc []byte, ring *Keyring) ([]byte, error) {
	t.Helper()
	var calls int
	first := enc[:min(len(enc), FirstWindow)]
	r, err := Open(context.Background(), first, int64(len(enc)), fetchFrom(enc, &calls), ring)
	if err != nil {
		return nil, err
	}
	defer func() { _ = r.Close() }()
	return io.ReadAll(r)
}

// F1
func TestCrossAgeDecrypt(t *testing.T) {
	ring := testRing(t)
	s := testSealer(t, ring)
	for _, n := range testSizes {
		plain := randomBytes(t, n)
		for form, enc := range map[string][]byte{"Reader": sealAll(t, s, plain), "ReaderAt": sealAllAt(t, s, plain)} {
			r, err := age.Decrypt(bytes.NewReader(enc), Identity(ring))
			if err != nil {
				t.Fatalf("%s %d: age.Decrypt: %v", form, n, err)
			}
			got, err := io.ReadAll(r)
			if err != nil || !bytes.Equal(got, plain) {
				t.Fatalf("%s %d: age.Decrypt read %d bytes, err %v", form, n, len(got), err)
			}
			ra, size, err := age.DecryptReaderAt(bytes.NewReader(enc), int64(len(enc)), Identity(ring))
			if err != nil || size != n {
				t.Fatalf("%s %d: age.DecryptReaderAt: size %d, %v", form, n, size, err)
			}
			got, err = io.ReadAll(io.NewSectionReader(ra, 0, size))
			if err != nil || !bytes.Equal(got, plain) {
				t.Fatalf("%s %d: age.DecryptReaderAt read %d bytes, err %v", form, n, len(got), err)
			}
		}
	}
}

// F2
func TestCrossAgeEncrypt(t *testing.T) {
	ring := testRing(t)
	for _, n := range testSizes {
		plain := randomBytes(t, n)
		var buf bytes.Buffer
		w, err := age.Encrypt(&buf, Recipient(ring))
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write(plain); err != nil {
			t.Fatal(err)
		}
		if err := w.Close(); err != nil {
			t.Fatal(err)
		}
		got, err := openAll(t, buf.Bytes(), ring)
		if err != nil || !bytes.Equal(got, plain) {
			t.Fatalf("%d: Open read %d bytes, err %v", n, len(got), err)
		}
	}
}

// F3
func TestHeaderSize(t *testing.T) {
	if HeaderSize != 171 || PayloadStart != 187 || ChunkSize != 65536 || SealedChunkSize != 65552 || FirstWindow != 65739 {
		t.Fatalf("constants %d %d %d %d %d", HeaderSize, PayloadStart, ChunkSize, SealedChunkSize, FirstWindow)
	}
	s := testSealer(t, testRing(t))
	for _, n := range testSizes {
		enc := sealAll(t, s, randomBytes(t, n))
		if int64(len(enc)) != EncSize(n) {
			t.Fatalf("%d: %d bytes, EncSize %d", n, len(enc), EncSize(n))
		}
		lines := strings.SplitAfter(string(enc[:171]), "\n")
		if len(lines) != 5 || lines[4] != "" {
			t.Fatalf("%d: header lines %q", n, lines)
		}
		if lines[0] != "age-encryption.org/v1\n" || len(lines[1]) != 57 || len(lines[2]) != 44 ||
			len(lines[3]) != 48 || !strings.HasPrefix(lines[1], "-> orrby-files 1 ") || !strings.HasPrefix(lines[3], "--- ") {
			t.Fatalf("%d: header lines %q", n, lines)
		}
	}
}

// F4
func TestSizes(t *testing.T) {
	for _, c := range []struct{ plain, enc int64 }{
		{0, 203}, {1, 204}, {65535, 65738}, {65536, 65739}, {65537, 65756},
		{196608, 196843}, {1 << 20, 1049019}, {1 << 30, 1074004155},
	} {
		if got := EncSize(c.plain); got != c.enc {
			t.Errorf("EncSize(%d) = %d, want %d", c.plain, got, c.enc)
		}
		if got, err := PlainSize(c.enc); err != nil || got != c.plain {
			t.Errorf("PlainSize(%d) = %d, %v; want %d", c.enc, got, err, c.plain)
		}
	}
	if EncSize(-1) != -1 {
		t.Error("EncSize(-1) != -1")
	}
	impossible := func(from, to int64) {
		for e := from; e <= to; e++ {
			if _, err := PlainSize(e); !errors.Is(err, ErrImpossibleSize) {
				t.Errorf("PlainSize(%d): %v, want ErrImpossibleSize", e, err)
			}
		}
	}
	impossible(-5, 202)
	impossible(65740, 65755)
	impossible(131292, 131307)
	roundTrip := func(p int64) {
		if got, err := PlainSize(EncSize(p)); err != nil || got != p {
			t.Errorf("PlainSize(EncSize(%d)) = %d, %v", p, got, err)
		}
	}
	for p := int64(0); p <= 200000; p++ {
		roundTrip(p)
	}
	for k := int64(1); k <= 10; k++ {
		for d := int64(-17); d <= 17; d++ {
			roundTrip(k*65536 + d)
		}
	}
}

// F5
func TestSealerFormsAgree(t *testing.T) {
	ring := testRing(t)
	const part = 16 << 20
	plain := randomBytes(t, 2*part+1000)
	seed := randomBytes(t, 48)
	s := testSealer(t, ring)
	s.rand = bytes.NewReader(seed)
	want := sealAll(t, s, plain)
	s.rand = bytes.NewReader(seed)
	ra := s.ReaderAt(bytes.NewReader(plain), int64(len(plain)))
	if ra.Size() != int64(len(want)) {
		t.Fatalf("Size %d, want %d", ra.Size(), len(want))
	}
	got := make([]byte, ra.Size())
	var wg sync.WaitGroup
	errs := make(chan error, 3)
	for i := 2; i >= 0; i-- { // the parts in disorder, in parallel
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			end := min(int64(i+1)*part, ra.Size())
			n, err := ra.ReadAt(got[int64(i)*part:end], int64(i)*part)
			if err != nil && (!errors.Is(err, io.EOF) || int64(n) != end-int64(i)*part) {
				errs <- err
			}
		}(i)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatal(err)
	}
	if !bytes.Equal(got, want) {
		t.Fatal("Reader and ReaderAt differ")
	}
}

// F6
func TestSpan(t *testing.T) {
	for _, c := range []struct{ off, chunk, enc, skip int64 }{
		{0, 0, 187, 0}, {65535, 0, 187, 65535}, {65536, 1, 65739, 0}, {65537, 1, 65739, 1},
		{1 << 32, 65536, 187 + 65536*65552, 0},
	} {
		chunk, enc, skip := Span(c.off)
		if chunk != c.chunk || enc != c.enc || skip != c.skip {
			t.Errorf("Span(%d) = %d, %d, %d; want %d, %d, %d", c.off, chunk, enc, skip, c.chunk, c.enc, c.skip)
		}
	}
}

// F7
func TestStanzaNeverRepeats(t *testing.T) {
	s := testSealer(t, testRing(t))
	salts, bodies := map[string]bool{}, map[string]bool{}
	for range 1000 {
		lines := strings.Split(string(sealAll(t, s, nil)[:HeaderSize]), "\n")
		salts[strings.Fields(lines[1])[4]] = true
		bodies[lines[2]] = true
	}
	if len(salts) != 1000 || len(bodies) != 1000 {
		t.Fatalf("%d salts, %d bodies for 1000 objects", len(salts), len(bodies))
	}
}

// F12: inputs and outputs computed outside this code (with age as the
// reader), written here as they were given.
func TestKnownVector(t *testing.T) {
	filesKey := seq(0x00, 32)
	ring, err := NewKeyring(map[string][]byte{"9e4d0b08ef4dbef7": filesKey})
	if err != nil {
		t.Fatal(err)
	}
	inputs := append(append(seq(0x20, 16), seq(0x30, 16)...), seq(0x40, 16)...) // file key, salt, nonce
	s := testSealer(t, ring)
	big := make([]byte, 65537)
	for i := range big {
		big[i] = byte(i % 251)
	}
	for _, c := range []struct {
		plain []byte
		size  int
		sum   string
	}{
		{[]byte("Orrby\n"), 209, "f73879637ef3119ea0eb01bcb723cfb3ebdbc45a79c2afb4ae784b03b9491ddc"},
		{big, 65756, "cb5e0dc6ba12f080de4a9103a9423f6581304a2a02b3b572e6e88ef5fb8b8ecc"},
	} {
		for form, seal := range map[string]func(testing.TB, *Sealer, []byte) []byte{"Reader": sealAll, "ReaderAt": sealAllAt} {
			s.rand = bytes.NewReader(inputs)
			enc := seal(t, s, c.plain)
			sum := sha256.Sum256(enc)
			if len(enc) != c.size || hex.EncodeToString(sum[:]) != c.sum {
				t.Fatalf("%s, %d plain bytes: %d bytes, SHA-256 %x", form, len(c.plain), len(enc), sum)
			}
			r, err := age.Decrypt(bytes.NewReader(enc), Identity(ring))
			if err != nil {
				t.Fatal(err)
			}
			if got, err := io.ReadAll(r); err != nil || !bytes.Equal(got, c.plain) {
				t.Fatalf("%s: age.Decrypt: %v", form, err)
			}
		}
	}
	s.rand = bytes.NewReader(inputs)
	head := string(sealAll(t, s, []byte("Orrby\n"))[:HeaderSize])
	want := "age-encryption.org/v1\n" +
		"-> orrby-files 1 9e4d0b08ef4dbef7 MDEyMzQ1Njc4OTo7PD0+Pw\n" +
		"Em1Ls9AVqAwzuR5rgY6whGAKQhuOBv1dTB5BwGiyj2s\n" +
		"--- PkCyfnER7COhXxOplcx8XKfkKYN2TBluZsk6FXfP6TE\n"
	if head != want {
		t.Fatalf("header\n%s\nwant\n%s", head, want)
	}
}

func seq(from byte, n int) []byte {
	b := make([]byte, n)
	for i := range b {
		b[i] = from + byte(i)
	}
	return b
}
