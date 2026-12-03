package preview

import (
	"bytes"
	"context"
	"errors"
	"image"
	"io"
	"math"
	"testing"
	"time"
)

// A decoding given up on because Orrby stops never reads its source again
// either: the caller closes it as soon as Make returns.
func TestMakeStoppedClosesTheSource(t *testing.T) {
	started, release, _, readErr := slowDecode(t)
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() {
		_, err := MakeWith(ctx, bytes.NewReader(pngFile(t, 50, 50, 0xff)), PNG, DefaultLimits, NewBudget(1<<20, 1))
		done <- err
	}()
	<-started
	cancel()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatalf("error = %v", err)
	}
	close(release)
	select {
	case err := <-readErr:
		if !errors.Is(err, errGivenUp) {
			t.Errorf("the abandoned decoding read its source: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("the decoding did not end")
	}
}

// A decoder that panics on a damaged file is a failed thumbnail, not a
// crash of the server.
func TestMakeSurvivesADecoderPanic(t *testing.T) {
	old := decode
	decode = func(io.Reader) (image.Image, error) { panic("test: decoder bug") }
	t.Cleanup(func() { decode = old })
	_, err := MakeWith(t.Context(), bytes.NewReader(pngFile(t, 20, 20, 0xff)), PNG, DefaultLimits, NewBudget(1<<20, 1))
	if !errors.Is(err, ErrCorrupt) {
		t.Fatalf("error = %v, want ErrCorrupt", err)
	}
}

// An image that waits for memory and gives up gives its decoder place back.
func TestMakeGivesTheDecoderBackWhenMemoryWaitEnds(t *testing.T) {
	b := NewBudget(1<<20, 1)
	if !b.mem.TryAcquire(1 << 20) {
		t.Fatal("budget not whole")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Millisecond)
	defer cancel()
	_, err := MakeWith(ctx, bytes.NewReader(pngFile(t, 20, 20, 0xff)), PNG, DefaultLimits, b)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("error = %v, want to wait for memory", err)
	}
	if !b.decoders.TryAcquire(1) {
		t.Error("the decoder place was kept by an image that never decoded")
	}
}

// seekFailing fails its n-th Seek.
type seekFailing struct {
	*bytes.Reader
	seeks, failAt int
}

func (s *seekFailing) Seek(off int64, whence int) (int64, error) {
	s.seeks++
	if s.seeks == s.failAt {
		return 0, errors.New("test: seek failed")
	}
	return s.Reader.Seek(off, whence)
}

// When the source cannot be rewound after the budget was taken, the budget is
// given back.
func TestMakeGivesTheBudgetBackWhenTheSourceCannotRewind(t *testing.T) {
	b := NewBudget(1<<20, 1)
	// measure seeks twice; the third seek is the one before the decoding.
	src := &seekFailing{Reader: bytes.NewReader(pngFile(t, 20, 20, 0xff)), failAt: 3}
	if _, err := MakeWith(t.Context(), src, PNG, DefaultLimits, b); err == nil {
		t.Fatal("no error")
	}
	if !b.decoders.TryAcquire(1) || !b.mem.TryAcquire(1<<20) {
		t.Error("the budget was not given back")
	}
}

// The samples a JPEG header announces are bounded where the cost is
// computed too, not only where the header is read.
func TestMemoryNeedBoundsJPEGSamples(t *testing.T) {
	px := int64(1_000_000)
	capped := memoryNeed(header{t: JPEG, samples: jpegHeaderMaxSamples}, px)
	for _, s := range []float64{jpegHeaderMaxSamples + 1, 1000, math.Inf(1), 0, -3} {
		if got := memoryNeed(header{t: JPEG, samples: s}, px); got != capped {
			t.Errorf("samples %v: need %d, want the cap %d", s, got, capped)
		}
	}
}

// A frame header with zero sampling factors is read as the worst case, not
// as NaN.
func TestParseFrameZeroSamplingFactors(t *testing.T) {
	seg := []byte{8, 0, 8, 0, 8, 1, 1, 0x00, 0}
	f := parseFrame(0xc0, seg)
	if f.samples != jpegHeaderMaxSamples || math.IsNaN(f.samples) {
		t.Errorf("samples = %v, want %d", f.samples, jpegHeaderMaxSamples)
	}
}

// A frame segment as long as the format allows is not kept whole: only the
// part a frame header can fill.
func TestJPEGScannerKeepsALimitedFrameSegment(t *testing.T) {
	var b bytes.Buffer
	b.Write([]byte{0xff, 0xd8})
	segment(&b, 0xc0, make([]byte, 60000))
	s := &jpegScanner{r: &b}
	if _, err := io.Copy(io.Discard, s); err != nil {
		t.Fatal(err)
	}
	if len(s.seg) > 6+3*255 {
		t.Errorf("kept %d bytes of a frame segment", len(s.seg))
	}
	if s.frame == nil {
		t.Error("no frame")
	}
}
