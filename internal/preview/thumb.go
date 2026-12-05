package preview

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	_ "image/gif" // registers GIF for image.Decode (first frame)
	"image/jpeg"
	"image/png"
	"io"
	"sync"
	"time"

	"github.com/disintegration/imaging"
	_ "golang.org/x/image/webp" // registers WebP for image.Decode
	"golang.org/x/sync/semaphore"

	"github.com/quelquun667/orrby/internal/model3d"
)

// Thumbnail states, as nodes.thumb_state stores them and the JSON of a node
// carries them.
const (
	StateNone    = "none"    // not an image: no thumbnail is ever made
	StatePending = "pending" // in the queue, or waiting for the storage
	StateReady   = "ready"
	StateFailed  = "failed" // an image that could not be read (or HEIC, AVIF... for now)
)

// Sizes are the thumbnail sizes, the longest side in pixels.
var Sizes = []int{256, 1024}

// thumbable are the types Make reads: images, and 3D models (model.go).
var thumbable = map[string]bool{PNG: true, JPEG: true, GIF: true, WebP: true,
	STL: true, OBJ: true, ThreeMF: true, GLTF: true, GLB: true}

// Thumbable reports whether Make reads files of type t.
func Thumbable(t string) bool { return thumbable[bare(t)] }

// InitialState is the thumbnail state of a file of type t before any work:
// pending for an image Make reads, failed for another image (HEIC, AVIF,
// SVG... later), none otherwise.
func InitialState(t string) string {
	t = bare(t)
	switch {
	case thumbable[t]:
		return StatePending
	case len(t) > 6 && t[:6] == "image/":
		return StateFailed
	}
	return StateNone
}

// Errors of Make. None of them is worth more than a log line at info level:
// the thumbnail is simply "failed".
var (
	// ErrUnsupported: not a type Make reads.
	ErrUnsupported = errors.New("preview: no thumbnail for this type")
	// ErrTooLarge: the header announces more pixels than Limits allows, the
	// file is bigger than Limits.MaxSourceBytes, or a JPEG has more than
	// Limits.MaxScans scans.
	ErrTooLarge = errors.New("preview: image too large")
	// ErrCorrupt: the image could not be decoded (truncated, damaged, or
	// not what its first bytes say).
	ErrCorrupt = errors.New("preview: image cannot be read")
	// ErrTimeout: the image took longer than Limits.Timeout to decode.
	ErrTimeout = errors.New("preview: image too slow to read")
)

// Limits bound the work of one thumbnail.
type Limits struct {
	// MaxPixels is the most pixels (width × height, from the header) an
	// image may have to be decoded.
	MaxPixels int64
	// MaxSourceBytes is the most bytes read of a file: decoding stops
	// there, so a file that lies about its size, or is huge, is never read
	// whole.
	MaxSourceBytes int64
	// MaxScans is the most scans a JPEG may have (0: DefaultMaxScans). A
	// progressive JPEG can hold thousands of tiny scans, and each one costs
	// a pass over the whole image: 76 bytes of file for 25 ms of work.
	MaxScans int
	// Timeout bounds the decoding of one image (0: none). Past it, the
	// image is given up on (ErrTimeout) and its decoding left to end alone.
	Timeout time.Duration
	// MaxTriangles is the most triangles a 3D model may have to be drawn,
	// every instance expanded (0: model3d.DefaultLimits).
	MaxTriangles int
}

// DefaultMaxScans is libjpeg's max_scans: a JPEG with more scans is refused
// (ErrTooLarge).
const DefaultMaxScans = 64

// DefaultLimits suit a machine of more than 2 GiB: 50 megapixels (an
// 8192 × 6144 photo), 200 MiB of file, 64 scans, 30 seconds, 2 000 000
// triangles. On a smaller machine, MaxPixels is 25 megapixels and
// MaxTriangles 1 000 000 (internal/sysmem).
var DefaultLimits = Limits{MaxPixels: 50_000_000, MaxSourceBytes: 200 << 20, MaxScans: DefaultMaxScans,
	Timeout: 30 * time.Second, MaxTriangles: 2_000_000}

// BytesPerPixel is the memory one pixel of an 8-bit PNG that is not
// interlaced takes while its thumbnails are made. Other formats cost what
// memoryNeed says (cost.go).
const BytesPerPixel = 8

// Thumb is one encoded thumbnail.
type Thumb struct {
	Size        int // the size asked for (256 or 1024)
	Width       int
	Height      int
	ContentType string // image/jpeg, or image/png when the image has transparency
	Data        []byte
}

// Budget is what the workers share: the memory of the images being
// decoded, and how many decodings may run at once. A decoding given up on
// (Limits.Timeout) keeps its share of both until it ends: once they are all
// taken, the next image waits instead of piling up goroutines.
type Budget struct {
	mem      *semaphore.Weighted
	memTotal int64
	decoders *semaphore.Weighted
}

// NewBudget is a budget of memory bytes, and of decoders decodings at once
// (given-up ones included).
func NewBudget(memory int64, decoders int) *Budget {
	return &Budget{
		mem: semaphore.NewWeighted(memory), memTotal: memory,
		decoders: semaphore.NewWeighted(int64(decoders)),
	}
}

// Make decodes the image src (of type t) and returns its thumbnails: 256,
// and 1024 when the image is larger than 256. JPEG orientation (EXIF) is
// applied, a GIF gives its first frame. The header is read first: an image
// announcing more than lim.MaxPixels is refused before anything is decoded
// (a decompression bomb). mem, if not nil, is the memory budget shared by
// the workers: Make waits for its share (memoryNeed), and an image needing
// more than the whole budget is ErrTooLarge.
func Make(ctx context.Context, src io.ReadSeeker, t string, lim Limits, mem *semaphore.Weighted, memTotal int64) ([]Thumb, error) {
	return MakeWith(ctx, src, t, lim, &Budget{mem: mem, memTotal: memTotal})
}

// MakeWith is Make with a Budget. The decoding runs in a goroutine of its
// own: past lim.Timeout it is given up on (ErrTimeout), and when ctx ends
// MakeWith returns at once (ctx.Err()). Either way src is not read any more
// once MakeWith returned, so the caller may close it, and the goroutine
// keeps its share of b until it ends.
func MakeWith(ctx context.Context, src io.ReadSeeker, t string, lim Limits, b *Budget) ([]Thumb, error) {
	t = bare(t)
	if !thumbable[t] {
		return nil, ErrUnsupported
	}
	if f, ok := model3d.FormatOf(t); ok {
		return makeModel(ctx, src, f, lim, b)
	}
	if lim.MaxScans <= 0 {
		lim.MaxScans = DefaultMaxScans
	}
	need, err := measure(src, t, lim)
	if err != nil {
		return nil, err
	}
	release, err := b.acquire(ctx, need)
	if err != nil {
		return nil, err
	}
	if _, err := src.Seek(0, io.SeekStart); err != nil {
		release()
		return nil, err
	}
	g := &gate{r: io.LimitReader(src, lim.MaxSourceBytes)}
	var in io.Reader = g
	var scans *jpegScanner
	if t == JPEG {
		// The scans are counted as the decoder reads them: the 65th stops
		// it before it is decoded, without reading the file twice.
		scans = &jpegScanner{r: g, maxScans: lim.MaxScans}
		in = scans
	}
	return run(ctx, lim.Timeout, release, g.close, func() ([]Thumb, error) {
		img, err := decode(in)
		switch {
		case err != nil && scans != nil && scans.tooMany:
			return nil, fmt.Errorf("%w: more than %d scans", ErrTooLarge, lim.MaxScans)
		case err != nil:
			return nil, fmt.Errorf("%w: %w", ErrCorrupt, err)
		}
		return encodeAll(img)
	})
}

// run runs work in a goroutine of its own and waits for it, at most
// timeout (0: no limit) and while ctx lasts. A panic of work is ErrCorrupt.
// release gives back the share of the budget work holds: it is called when
// work ends, given up on or not. stop is called when work is given up on,
// so that it reads nothing more.
func run(ctx context.Context, timeout time.Duration, release, stop func(), work func() ([]Thumb, error)) ([]Thumb, error) {
	type result struct {
		thumbs []Thumb
		err    error
	}
	done := make(chan result, 1)
	go func() {
		r := func() (r result) {
			defer func() {
				if p := recover(); p != nil {
					r = result{err: fmt.Errorf("%w: the decoder failed: %v", ErrCorrupt, p)}
				}
			}()
			th, err := work()
			return result{th, err}
		}()
		// Given back before the result is sent: once MakeWith returned it,
		// the budget is free again for the next image.
		release()
		done <- r
	}()
	var expired <-chan time.Time
	if timeout > 0 {
		tm := time.NewTimer(timeout)
		defer tm.Stop()
		expired = tm.C
	}
	select {
	case r := <-done:
		return r.thumbs, r.err
	case <-expired:
		stop()
		return nil, fmt.Errorf("%w: still decoding after %v", ErrTimeout, timeout)
	case <-ctx.Done():
		stop()
		return nil, ctx.Err()
	}
}

// decode decodes an image; a variable so that tests can stand in a slow one.
var decode = func(r io.Reader) (image.Image, error) {
	return imaging.Decode(r, imaging.AutoOrientation(true))
}

// acquire takes a decoder and need bytes of b; release gives them back.
func (b *Budget) acquire(ctx context.Context, need int64) (release func(), err error) {
	if b.mem != nil && need > b.memTotal {
		return nil, fmt.Errorf("%w: needs %d bytes of a budget of %d", ErrTooLarge, need, b.memTotal)
	}
	if b.decoders != nil {
		if err := b.decoders.Acquire(ctx, 1); err != nil {
			return nil, err
		}
	}
	if b.mem != nil {
		if err := b.mem.Acquire(ctx, need); err != nil {
			if b.decoders != nil {
				b.decoders.Release(1)
			}
			return nil, err
		}
	}
	// The decoder is given back before the memory: whoever sees the memory
	// whole again can count on every decoder being free too.
	return func() {
		if b.decoders != nil {
			b.decoders.Release(1)
		}
		if b.mem != nil {
			b.mem.Release(need)
		}
	}, nil
}

// measure reads the header of src: its size against lim, and the memory
// its decoding needs.
func measure(src io.ReadSeeker, t string, lim Limits) (int64, error) {
	if _, err := src.Seek(0, io.SeekStart); err != nil {
		return 0, err
	}
	cfg, _, err := image.DecodeConfig(io.LimitReader(src, lim.MaxSourceBytes))
	if err != nil {
		return 0, fmt.Errorf("%w: header: %w", ErrCorrupt, err)
	}
	if cfg.Width <= 0 || cfg.Height <= 0 {
		return 0, fmt.Errorf("%w: %d × %d", ErrCorrupt, cfg.Width, cfg.Height)
	}
	px := int64(cfg.Width) * int64(cfg.Height)
	if px > lim.MaxPixels {
		return 0, fmt.Errorf("%w: %d × %d pixels", ErrTooLarge, cfg.Width, cfg.Height)
	}
	if _, err := src.Seek(0, io.SeekStart); err != nil {
		return 0, err
	}
	h, err := readHeader(io.LimitReader(src, lim.MaxSourceBytes), t)
	if err != nil {
		return 0, err
	}
	return memoryNeed(h, px), nil
}

// gate is the source of a decoding: once closed (the decoding was given up
// on), it is never read again, and close waits for a read under way.
type gate struct {
	mu     sync.Mutex
	r      io.Reader
	closed bool
}

var errGivenUp = errors.New("preview: decoding given up")

func (g *gate) Read(p []byte) (int, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.closed {
		return 0, errGivenUp
	}
	return g.r.Read(p)
}

func (g *gate) close() {
	g.mu.Lock()
	g.closed = true
	g.mu.Unlock()
}

func encodeAll(img image.Image) ([]Thumb, error) {
	b := img.Bounds()
	longest := max(b.Dx(), b.Dy())
	var out []Thumb
	// The larger one first: the smaller is made from it, which is cheaper.
	src := img
	for i := len(Sizes) - 1; i >= 0; i-- {
		size := Sizes[i]
		if size > Sizes[0] && longest <= Sizes[0] {
			continue // the small one already is the whole image
		}
		small := imaging.Fit(src, size, size, imaging.Lanczos)
		th, err := encode(small)
		if err != nil {
			return nil, err
		}
		th.Size = size
		out = append([]Thumb{th}, out...)
		src = small
	}
	return out, nil
}

// encode writes img as JPEG, or as PNG when some pixel is not opaque.
func encode(img *image.NRGBA) (Thumb, error) {
	var buf bytes.Buffer
	th := Thumb{Width: img.Rect.Dx(), Height: img.Rect.Dy()}
	if opaque(img) {
		th.ContentType = JPEG
		if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: 82}); err != nil {
			return Thumb{}, err
		}
	} else {
		th.ContentType = PNG
		enc := png.Encoder{CompressionLevel: png.BestSpeed}
		if err := enc.Encode(&buf, img); err != nil {
			return Thumb{}, err
		}
	}
	th.Data = buf.Bytes()
	return th, nil
}

func opaque(img *image.NRGBA) bool {
	for y := range img.Rect.Dy() {
		row := img.Pix[y*img.Stride : y*img.Stride+img.Rect.Dx()*4]
		for i := 3; i < len(row); i += 4 {
			if row[i] != 0xff {
				return false
			}
		}
	}
	return true
}
