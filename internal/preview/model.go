package preview

import (
	"context"
	"errors"
	"fmt"
	"image"
	"io"
	"sync"

	"github.com/quelquun667/orrby/internal/model3d"
)

// The drawing of a 3D model's thumbnail: a square of modelSize pixels, the
// model framed with a margin of modelMargin, then scaled down to Sizes by
// encodeAll (Lanczos, which smooths the edges).
const (
	modelSize   = 2048
	modelMargin = 0.08
)

// drawModel reads and draws the 3D model r (size bytes, format f); a
// variable so that tests can stand in a model without the readers.
var drawModel = func(ctx context.Context, r io.ReaderAt, size int64, f model3d.Format, lim model3d.Limits) (*image.NRGBA, error) {
	m, err := model3d.ReadContext(ctx, r, size, f, lim)
	if err != nil {
		return nil, err
	}
	box, err := m.Bounds()
	if err != nil {
		return nil, err
	}
	cam, err := model3d.Frame(box, modelSize, modelMargin)
	if err != nil {
		return nil, err
	}
	return model3d.Render(ctx, m, cam, model3d.DefaultStyle)
}

// modelLimits are the limits of model3d for lim: its defaults, with
// lim.MaxTriangles when set.
func modelLimits(lim Limits) model3d.Limits {
	ml := model3d.DefaultLimits
	if lim.MaxTriangles > 0 {
		ml.MaxTriangles = lim.MaxTriangles
	}
	return ml
}

// makeModel is MakeWith for a 3D model: the size of src against
// lim.MaxSourceBytes, then the memory the reading and the drawing need
// (model3d.MemoryNeed) from b, then the drawing in a goroutine of its own,
// under lim.Timeout and ctx, like an image.
func makeModel(ctx context.Context, src io.ReadSeeker, f model3d.Format, lim Limits, b *Budget) ([]Thumb, error) {
	size, err := src.Seek(0, io.SeekEnd)
	if err != nil {
		return nil, err
	}
	if size > lim.MaxSourceBytes {
		return nil, fmt.Errorf("%w: %d bytes", ErrTooLarge, size)
	}
	ml := modelLimits(lim)
	release, err := b.acquire(ctx, model3d.MemoryNeed(f, size, ml))
	if err != nil {
		return nil, err
	}
	// Canceled when MakeWith returns: a drawing given up on stops at its
	// next look at ctx, and its reads at once (the gate).
	dctx, cancel := context.WithCancel(ctx)
	defer cancel()
	g := &gateAt{src: src, size: size}
	stop := func() {
		cancel()
		g.close()
	}
	return run(ctx, lim.Timeout, release, stop, func() ([]Thumb, error) {
		img, err := drawModel(dctx, g, size, f, ml)
		if err != nil {
			return nil, modelError(err)
		}
		return encodeAll(img)
	})
}

// modelError is the error of Make for an error of model3d: a model too
// large is ErrTooLarge, one that cannot be read or is not supported is
// ErrCorrupt. Both keep err, so that a storage that went away
// (storage.ErrUnavailable) is still seen as such.
func modelError(err error) error {
	switch {
	case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
		return err
	case errors.Is(err, model3d.ErrTooLarge):
		return fmt.Errorf("%w: %w", ErrTooLarge, err)
	}
	return fmt.Errorf("%w: %w", ErrCorrupt, err)
}

// gateAt is the random access of a model's reader to its source: once
// closed (the drawing was given up on), the source is never read again,
// and close waits for a read under way. Reads end at size, the size
// measured before the budget was taken: a file that grows meanwhile is
// never read past it.
type gateAt struct {
	mu     sync.Mutex
	src    io.ReadSeeker
	size   int64
	closed bool
}

func (g *gateAt) ReadAt(p []byte, off int64) (int, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	switch {
	case g.closed:
		return 0, errGivenUp
	case off < 0:
		return 0, errors.New("preview: negative offset")
	case off >= g.size:
		return 0, io.EOF
	}
	want := len(p)
	if rest := g.size - off; int64(want) > rest {
		p = p[:rest]
	}
	if _, err := g.src.Seek(off, io.SeekStart); err != nil {
		return 0, err
	}
	n, err := io.ReadFull(g.src, p)
	switch {
	case err == io.ErrUnexpectedEOF:
		err = io.EOF
	case err == nil && n < want:
		err = io.EOF
	}
	return n, err
}

func (g *gateAt) close() {
	g.mu.Lock()
	g.closed = true
	g.mu.Unlock()
}
