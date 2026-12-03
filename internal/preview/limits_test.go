package preview

import (
	"bytes"
	"context"
	"errors"
	"image"
	"image/color"
	"image/gif"
	"image/jpeg"
	"image/png"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"sync/atomic"
	"testing"
	"testing/iotest"
	"time"
)

// ---- Scans of a JPEG ----

func scanCount(t *testing.T, data []byte) (int, *jpegFrame) {
	t.Helper()
	s := &jpegScanner{r: iotest.OneByteReader(bytes.NewReader(data))}
	if _, err := io.Copy(io.Discard, s); err != nil {
		t.Fatal(err)
	}
	whole := &jpegScanner{r: bytes.NewReader(data)}
	_, _ = io.Copy(io.Discard, whole)
	if whole.scans != s.scans {
		t.Errorf("read whole: %d scans, byte by byte: %d", whole.scans, s.scans)
	}
	return s.scans, s.frame
}

// Only real markers count: not the bytes of a segment (an EXIF block that
// holds FF DA), not a stuffed 0xFF or a restart marker in the data of a
// scan; fill bytes before a marker do not hide it.
func TestJPEGScannerCountsOnlyMarkers(t *testing.T) {
	base := progressiveJPEG(64, 48, 3, false, 5)
	if n, f := scanCount(t, base); n != 5 || f == nil || !f.progressive || f.samples != 3 {
		t.Fatalf("scans = %d, frame = %+v, want 5, progressive, 3 samples", n, f)
	}
	if _, f := scanCount(t, progressiveJPEG(64, 48, 3, true, 2)); f.samples != 1.5 {
		t.Errorf("4:2:0: samples = %v, want 1.5", f.samples)
	}
	var b bytes.Buffer
	_ = jpeg.Encode(&b, image.NewGray(image.Rect(0, 0, 40, 30)), nil)
	if n, f := scanCount(t, b.Bytes()); n != 1 || f.progressive || f.samples != 1 {
		t.Errorf("baseline grey: %d scans, %+v", n, f)
	}

	// An APP1 segment full of FF DA, before the frame.
	app := append([]byte{0xff, 0xe1, 0x00, 0x22}, bytes.Repeat([]byte{0xff, 0xda}, 16)...)
	withApp := append(append([]byte{0xff, 0xd8}, app...), base[2:]...)
	if n, _ := scanCount(t, withApp); n != 5 {
		t.Errorf("FF DA inside a segment counted: %d scans", n)
	}
	// Scan data with stuffed bytes and restart markers, and fill bytes
	// before the next marker.
	odd := []byte{0xff, 0xd8, 0xff, 0xda, 0x00, 0x08, 1, 1, 0, 1, 63, 0,
		0x12, 0xff, 0x00, 0x34, 0xff, 0xd0, 0x56, 0xff, 0xd7, 0xff, 0xff, 0xff, 0xda, 0x00, 0x08, 1, 1, 0, 1, 63, 0, 0x01, 0xff, 0xd9}
	if n, _ := scanCount(t, odd); n != 2 {
		t.Errorf("stuffed bytes and restarts: %d scans, want 2", n)
	}
}

// 64 scans are decoded; 65 are refused before the 65th is, and at once.
func TestMakeRefusesTooManyScans(t *testing.T) {
	if _, err := makeThumbs(t, progressiveJPEG(320, 240, 1, false, DefaultMaxScans), JPEG); err != nil {
		t.Fatalf("64 scans: %v", err)
	}
	for _, n := range []int{DefaultMaxScans + 1, 5000} {
		bomb := progressiveJPEG(2000, 2000, 1, false, n)
		start := time.Now()
		_, err := makeThumbs(t, bomb, JPEG)
		if !errors.Is(err, ErrTooLarge) {
			t.Errorf("%d scans: error = %v, want ErrTooLarge", n, err)
		}
		if d := time.Since(start); d > 5*time.Second {
			t.Errorf("%d scans: refused after %v", n, d)
		}
	}
	// Without the limit, the 5000 scans would be decoded one by one: a cap
	// of 0 means the default, not "none".
	lim := DefaultLimits
	lim.MaxScans = 0
	if _, err := Make(t.Context(), bytes.NewReader(progressiveJPEG(200, 200, 1, false, 100)), JPEG, lim, nil, 0); !errors.Is(err, ErrTooLarge) {
		t.Errorf("MaxScans 0: error = %v, want ErrTooLarge", err)
	}
}

// ---- Time ----

// slowDecode stands in a decoder that blocks until release is closed,
// then reads its source once (as a decoder that resumes would).
func slowDecode(t *testing.T) (started chan struct{}, release chan struct{}, ended *atomic.Int32, readErr chan error) {
	t.Helper()
	started, release, readErr = make(chan struct{}, 8), make(chan struct{}), make(chan error, 8)
	ended = &atomic.Int32{}
	old := decode
	decode = func(r io.Reader) (image.Image, error) {
		started <- struct{}{}
		<-release
		_, err := r.Read(make([]byte, 16))
		// Counted before the error is sent: a test that has read the error
		// has then seen this decoding end.
		ended.Add(1)
		readErr <- err
		return nil, err
	}
	t.Cleanup(func() { decode = old })
	return started, release, ended, readErr
}

// A decoding past the timeout is given up on: the thumbnail fails, the
// source is not read again, and the goroutine keeps its share of the budget
// until it ends. With every decoder taken, the next image waits.
func TestMakeGivesUpAfterTimeout(t *testing.T) {
	started, release, ended, readErr := slowDecode(t)
	data := pngFile(t, 100, 100, 0xff)
	lim := DefaultLimits
	lim.Timeout = 20 * time.Millisecond
	b := NewBudget(1<<20, 2)
	for range 2 {
		start := time.Now()
		_, err := MakeWith(t.Context(), bytes.NewReader(data), PNG, lim, b)
		if !errors.Is(err, ErrTimeout) {
			t.Fatalf("error = %v, want ErrTimeout", err)
		}
		if d := time.Since(start); d > time.Second {
			t.Errorf("given up after %v", d)
		}
		<-started
	}
	if b.mem.TryAcquire(1 << 20) {
		t.Error("the memory of the given-up decodings was given back while they run")
	}
	// Both decoders are taken: the third image waits, and never starts.
	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()
	if _, err := MakeWith(ctx, bytes.NewReader(data), PNG, lim, b); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("third image: error = %v, want to wait", err)
	}
	select {
	case <-started:
		t.Error("a third decoding started")
	default:
	}
	close(release)
	for range 2 {
		if err := <-readErr; !errors.Is(err, errGivenUp) {
			t.Errorf("a given-up decoding read its source: %v", err)
		}
	}
	if ended.Load() != 2 {
		t.Fatal("decodings did not end")
	}
	// Once they ended, the budget is whole again.
	deadline := time.Now().Add(2 * time.Second)
	for !b.mem.TryAcquire(1<<20) || !b.decoders.TryAcquire(2) {
		if time.Now().After(deadline) {
			t.Fatal("the budget was not given back")
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// When Orrby stops, Make returns at once, without waiting for the decoding.
func TestMakeReturnsWhenStopped(t *testing.T) {
	started, release, _, _ := slowDecode(t)
	defer close(release)
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() {
		_, err := MakeWith(ctx, bytes.NewReader(pngFile(t, 50, 50, 0xff)), PNG, DefaultLimits, NewBudget(1<<20, 1))
		done <- err
	}()
	<-started
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Errorf("error = %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Make waited for the decoding")
	}
}

// The defaults the decisions name: 30 seconds, 64 scans.
func TestDefaultLimits(t *testing.T) {
	if DefaultLimits.Timeout != 30*time.Second || DefaultLimits.MaxScans != 64 {
		t.Errorf("DefaultLimits = %+v", DefaultLimits)
	}
}

// ---- Memory ----

// All that Make allocates for an image (the garbage too) stays within
// memoryNeed, format by format. The old 8 bytes a pixel for every image
// was 2.7 times too little for a progressive colour JPEG.
func TestMemoryNeedCoversDecoding(t *testing.T) {
	if testing.Short() {
		t.Skip("decodes large images")
	}
	const w, h = 2400, 1600
	noise := func(deep bool) image.Image {
		if deep {
			im := image.NewNRGBA64(image.Rect(0, 0, w, h))
			for i := range im.Pix {
				im.Pix[i] = byte(i * 7919 >> 3) //nolint:gosec // noise, the low byte
			}
			return im
		}
		im := image.NewNRGBA(image.Rect(0, 0, w, h))
		for i := range im.Pix {
			im.Pix[i] = byte(i * 7919 >> 3) //nolint:gosec // noise, the low byte
			if i%4 == 3 {
				im.Pix[i] = 0xff
			}
		}
		return im
	}
	enc := func(f func(io.Writer) error) []byte {
		var b bytes.Buffer
		if err := f(&b); err != nil {
			t.Fatal(err)
		}
		return b.Bytes()
	}
	pal := image.NewPaletted(image.Rect(0, 0, w, h), color.Palette{color.Black, color.White})
	cases := []struct {
		name, t string
		data    []byte
	}{
		{"baseline JPEG 4:2:0", JPEG, withOrientation(enc(func(b io.Writer) error { return jpeg.Encode(b, noise(false), nil) }), 6)},
		{"baseline JPEG grey", JPEG, withOrientation(enc(func(b io.Writer) error { return jpeg.Encode(b, image.NewGray(image.Rect(0, 0, w, h)), nil) }), 6)},
		{"progressive JPEG 4:4:4", JPEG, withOrientation(progressiveJPEG(w, h, 3, false, 10), 6)},
		{"progressive JPEG 4:2:0", JPEG, withOrientation(progressiveJPEG(w, h, 3, true, 10), 6)},
		{"progressive JPEG grey", JPEG, withOrientation(progressiveJPEG(w, h, 1, false, 10), 6)},
		{"PNG 8 bits", PNG, enc(func(b io.Writer) error { return png.Encode(b, noise(false)) })},
		{"PNG 16 bits", PNG, enc(func(b io.Writer) error { return png.Encode(b, noise(true)) })},
		{"PNG 8 bits interlaced", PNG, interlacedPNG(w, h, 8)},
		{"PNG 16 bits interlaced", PNG, interlacedPNG(w, h, 16)},
		{"GIF", GIF, enc(func(b io.Writer) error { return gif.Encode(b, pal, nil) })},
		{"lossless WebP", WebP, losslessWebP(w, h)},
	}
	for _, name := range []string{"lossy.webp", "lossless.webp"} {
		data, err := os.ReadFile(filepath.Join("testdata", name)) //nolint:gosec // fixed test files
		if err != nil {
			t.Fatal(err)
		}
		cases = append(cases, struct {
			name, t string
			data    []byte
		}{name, WebP, data})
	}
	lim := DefaultLimits
	lim.Timeout = 0
	defer debug.SetGCPercent(debug.SetGCPercent(-1))
	for _, c := range cases {
		cfg, _, err := image.DecodeConfig(bytes.NewReader(c.data))
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		px := int64(cfg.Width) * int64(cfg.Height)
		hd, err := readHeader(bytes.NewReader(c.data), c.t)
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		need := memoryNeed(hd, px)
		runtime.GC()
		var before, after runtime.MemStats
		runtime.ReadMemStats(&before)
		if _, err := MakeWith(t.Context(), bytes.NewReader(c.data), c.t, lim, &Budget{}); err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		runtime.ReadMemStats(&after)
		used := int64(after.TotalAlloc - before.TotalAlloc) //nolint:gosec // a few hundred MB
		// 2 MiB for the decoders' own tables and buffers, whatever the size.
		// The race detector (the CI) adds about a tenth, and fixed costs.
		allowed := need + 2<<20
		if raceEnabled {
			allowed = need*115/100 + 6<<20
		}
		if used > allowed {
			t.Errorf("%s (%d × %d): allocates %.1f bytes a pixel, memoryNeed says %.1f",
				c.name, cfg.Width, cfg.Height, float64(used)/float64(px), float64(need)/float64(px))
		}
		if c.name == "progressive JPEG 4:4:4" && used <= 8*px {
			t.Errorf("a progressive JPEG allocates %d, the old 8 bytes a pixel would do", used)
		}
	}
}

// The reservation follows the header: a 16-bit or interlaced PNG, a
// progressive JPEG, a lossless WebP cost more than their simple sorts, and
// a header that cannot be read is refused before any reservation.
func TestMemoryNeedOrders(t *testing.T) {
	const px = 4 << 20
	n := func(h header) int64 { return memoryNeed(h, px) }
	for _, c := range []struct {
		name       string
		less, more header
	}{
		{"PNG depth", header{t: PNG}, header{t: PNG, deep: true}},
		{"PNG interlace", header{t: PNG}, header{t: PNG, interlaced: true}},
		{"JPEG progressive", header{t: JPEG, samples: 3}, header{t: JPEG, samples: 3, progressive: true}},
		{"JPEG sampling", header{t: JPEG, samples: 1.5, progressive: true}, header{t: JPEG, samples: 3, progressive: true}},
		{"JPEG unknown sampling", header{t: JPEG, samples: 3}, header{t: JPEG}},
		{"WebP lossless", header{t: WebP}, header{t: WebP, lossless: true}},
	} {
		if n(c.less) >= n(c.more) {
			t.Errorf("%s: %d >= %d", c.name, n(c.less), n(c.more))
		}
	}
	// The 1024 thumbnail is counted on its own past 1 Mpx only.
	if got := memoryNeed(header{t: PNG}, largeImage); got != 8*largeImage {
		t.Errorf("1 Mpx PNG: %d", got)
	}
	if got := memoryNeed(header{t: PNG}, largeImage+1); got != 8*(largeImage+1)+memoryOutput {
		t.Errorf("1 Mpx + 1 PNG: %d", got)
	}
	if _, err := readHeader(bytes.NewReader([]byte{0xff, 0xd8, 0xff, 0xe0}), JPEG); !errors.Is(err, ErrCorrupt) {
		t.Errorf("JPEG without a frame: %v", err)
	}
}
