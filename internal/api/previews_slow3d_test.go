package api

import (
	"archive/zip"
	"bytes"
	"compress/flate"
	"context"
	"fmt"
	"io"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/quelquun667/orrby/internal/preview"
)

// slowModel is a 3MF whose model part holds n bytes of empty elements of a
// thousand attributes each, around one triangle: a few kilobytes that
// encoding/xml decodes at about 30 ns a byte, so that no timeout of a
// thumbnail is long enough.
func slowModel(t *testing.T, n int) []byte {
	t.Helper()
	var out bytes.Buffer
	w := zip.NewWriter(&out)
	w.RegisterCompressor(zip.Deflate, func(o io.Writer) (io.WriteCloser, error) { return flate.NewWriter(o, flate.BestSpeed) })
	put := func(name string, parts ...string) {
		e, err := w.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		for _, p := range parts {
			if _, err := io.WriteString(e, p); err != nil {
				t.Fatal(err)
			}
		}
	}
	put("_rels/.rels", `<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships">`+
		`<Relationship Target="/3D/3dmodel.model" Id="r1" Type="http://schemas.microsoft.com/3dmanufacturing/2013/01/3dmodel"/></Relationships>`)
	e, err := w.Create("3D/3dmodel.model")
	if err != nil {
		t.Fatal(err)
	}
	head := `<model xmlns="http://schemas.microsoft.com/3dmanufacturing/core/2015/02"><resources>` +
		`<object id="1"><mesh><vertices><vertex x="0" y="0" z="0"/><vertex x="1" y="0" z="0"/><vertex x="0" y="1" z="0"/></vertices>` +
		`<triangles><triangle v1="0" v2="1" v3="2"/></triangles></mesh></object>`
	if _, err := io.WriteString(e, head); err != nil {
		t.Fatal(err)
	}
	chunk := strings.Repeat(`<a `+strings.Repeat(`b="" `, 1000)+`/>`, 200)
	for written := 0; written < n; written += len(chunk) {
		if _, err := io.WriteString(e, chunk); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := io.WriteString(e, `</resources><build><item objectid="1"/></build></model>`); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return out.Bytes()
}

// A file that is always too slow to draw is tried once, then failed: its
// job leaves the queue, and no later pass of the worker reads it again (the
// same processor burnt over and over). The thumbnail times out at once
// (preview.Limits.Timeout), the drawing stops with it, and the file stays a
// failed 3D model until its content changes.
func assertSlowFileGivenUp(t *testing.T, p *previewEnv, id string, tries *atomic.Int32) {
	t.Helper()
	for pass := range 2 * previewMaxAttempts {
		start := time.Now()
		p.runJobs()
		if d := time.Since(start); d > 20*time.Second {
			t.Fatalf("pass %d took %v", pass, d)
		}
		if pass == 0 {
			if got := tries.Load(); got != 1 {
				t.Fatalf("tried %d times in the first pass, want 1", got)
			}
			if n := p.node(id); n.ThumbState != preview.StateFailed || n.Mime != preview.ThreeMF {
				t.Fatalf("after the timeout: %q %q, want a failed 3D model", n.Mime, n.ThumbState)
			}
		}
		// The job is gone, and every wait of the queue has run out.
		p.clock = p.clock.Add(2 * previewMaxDelay)
	}
	if got := tries.Load(); got != 1 {
		t.Errorf("a file too slow was tried %d times, want once", got)
	}
	if c := p.count(`SELECT count(*) FROM preview_jobs`); c != 0 {
		t.Errorf("%d jobs left in the queue", c)
	}
	if n := p.node(id); n.ThumbState != preview.StateFailed || len(p.thumbKeys(id)) != 0 {
		t.Errorf("end state %q with %d thumbnails", n.ThumbState, len(p.thumbKeys(id)))
	}
}

// With the real readers: a 3MF of 40 MiB of attributes, a timeout of 100 ms.
func TestPreviewSlowModelIsGivenUp(t *testing.T) {
	p := newPreviewEnv(t)
	p.srv.previews.limits.Timeout = 100 * time.Millisecond
	var tries atomic.Int32
	old := makeThumbs
	makeThumbs = func(ctx context.Context, src io.ReadSeeker, typ string, lim preview.Limits, b *preview.Budget) ([]preview.Thumb, error) {
		tries.Add(1)
		start := time.Now()
		th, err := old(ctx, src, typ, lim, b)
		if d := time.Since(start); d > 5*time.Second {
			t.Errorf("the thumbnail of a file too slow took %v to give up", d)
		}
		return th, err
	}
	t.Cleanup(func() { makeThumbs = old })
	p.addImage("slow", p.alexSpace, "slow.3mf", slowModel(t, 40<<20), preview.ThreeMF)
	assertSlowFileGivenUp(t, p, "slow", &tries)
}

// With a drawing that ends only when it is cancelled, as the readers do:
// the timeout of the thumbnail gives up on it, and the queue does not try it
// again.
func TestPreviewDrawingThatNeverEndsIsGivenUp(t *testing.T) {
	p := newPreviewEnv(t)
	p.srv.previews.limits.Timeout = 50 * time.Millisecond
	var tries atomic.Int32
	old := makeThumbs
	makeThumbs = func(ctx context.Context, src io.ReadSeeker, typ string, lim preview.Limits, b *preview.Budget) ([]preview.Thumb, error) {
		tries.Add(1)
		cancelled := make(chan struct{})
		timer := time.AfterFunc(lim.Timeout, func() { close(cancelled) })
		defer timer.Stop()
		select {
		case <-cancelled:
			return nil, fmt.Errorf("%w: still decoding after %v", preview.ErrTimeout, lim.Timeout)
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	t.Cleanup(func() { makeThumbs = old })
	p.addImage("slow", p.alexSpace, "slow.3mf", slowModel(t, 1), preview.ThreeMF)
	assertSlowFileGivenUp(t, p, "slow", &tries)
}
