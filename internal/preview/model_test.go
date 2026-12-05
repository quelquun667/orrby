package preview

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"image"
	"image/color"
	"image/png"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/quelquun667/orrby/internal/model3d"
)

// glbHead is the start of a binary glTF of version v.
func glbHead(v uint32) []byte {
	b := []byte("glTF\x00\x00\x00\x00\x40\x00\x00\x00")
	binary.LittleEndian.PutUint32(b[4:8], v)
	return b
}

func zipBytes(t *testing.T) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	w, err := zw.Create("3D/3dmodel.model")
	if err != nil {
		t.Fatal(err)
	}
	_, _ = w.Write([]byte("<model/>"))
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func pngBytes(t *testing.T) []byte {
	t.Helper()
	var buf bytes.Buffer
	if err := png.Encode(&buf, image.NewNRGBA(image.Rect(0, 0, 2, 2))); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// One line per line of the table of 3D types, and what must not change.
func TestDetectModels(t *testing.T) {
	binSTL := make([]byte, 84+50)
	binary.LittleEndian.PutUint32(binSTL[80:], 1)
	binSTL[90] = 0x80 // a float's bytes: not text
	zipped := zipBytes(t)
	for _, c := range []struct {
		name string
		head []byte
		want string
	}{
		{"cube.stl", []byte("solid cube\n facet normal 0 0 1\n"), STL},
		{"CUBE.STL", binSTL, STL},
		{"cube.obj", []byte("# made by hand\nv 0 0 0\nv 1 0 0\nv 0 1 0\nf 1 2 3\n"), OBJ},
		{"cube.3mf", zipped, ThreeMF},
		{"cube.gltf", []byte(`{"asset":{"version":"2.0"}}`), GLTF},
		{"cube.glb", glbHead(2), GLB},
		{"anything.bin", glbHead(2), GLB},
		{"noext", glbHead(2), GLB},
		// A GLB of another version is not one.
		{"old.glb", glbHead(1), Octet},
		// The extension names only the content it fits.
		{"tool.obj", binSTL, Octet},
		{"cube.gltf", binSTL, Octet},
		{"cube.3mf", binSTL, Octet},
		{"cube.stl", zipped, "application/zip"},
		{"cube.glb", []byte(`{"asset":{}}`), Text},
		// The content first: a PNG named .stl stays a PNG, HTML stays HTML.
		{"cube.stl", pngBytes(t), PNG},
		{"page.obj", []byte("<!DOCTYPE html><html><body>x</body></html>"), HTML},
		// An empty file is named by its extension.
		{"empty.stl", nil, STL},
		{"empty.glb", nil, GLB},
	} {
		if got := Detect(c.name, c.head); got != c.want {
			t.Errorf("Detect(%q, %.12q) = %q, want %q", c.name, c.head, got, c.want)
		}
	}
	// Other types are unchanged by the 3D extensions.
	if got := Detect("a.zip", zipped); got != "application/zip" {
		t.Errorf("a zip = %q", got)
	}
	if got := Detect("notes.txt", []byte("solid")); got != Text {
		t.Errorf("a text named .txt = %q", got)
	}
}

func TestIsModelName(t *testing.T) {
	for name, want := range map[string]bool{
		"a.stl": true, "B.OBJ": true, "c.3mf": true, "d.gltf": true, "e.Glb": true,
		"f.stl.txt": false, "stl": false, "g.png": false, "": false,
	} {
		if got := IsModelName(name); got != want {
			t.Errorf("IsModelName(%q) = %v", name, got)
		}
	}
}

// A .gltf is JSON: text, shown as text/plain under the sandbox; the other
// 3D types are bytes, an attachment.
func TestModelTypesView(t *testing.T) {
	if !IsText(GLTF) {
		t.Error("model/gltf+json is not text")
	}
	if ct, inline := View(GLTF); ct != "text/plain; charset=utf-8" || !inline {
		t.Errorf("View(gltf) = %q, %v", ct, inline)
	}
	for _, m := range []string{STL, OBJ, ThreeMF, GLB} {
		if IsText(m) {
			t.Errorf("%s is text", m)
		}
		if ct, inline := View(m); ct != Octet || inline {
			t.Errorf("View(%s) = %q, %v", m, ct, inline)
		}
	}
}

func TestModelsThumbable(t *testing.T) {
	for _, m := range []string{STL, OBJ, ThreeMF, GLTF, GLB} {
		if !Thumbable(m) || InitialState(m) != StatePending {
			t.Errorf("%s: Thumbable %v, InitialState %q", m, Thumbable(m), InitialState(m))
		}
	}
	if InitialState("model/vrml") != StateNone {
		t.Error("another model type is pending")
	}
	if DefaultLimits.MaxTriangles != 2_000_000 {
		t.Errorf("DefaultLimits.MaxTriangles = %d", DefaultLimits.MaxTriangles)
	}
}

// fakeDraw stands in for the readers and the drawing (internal/model3d is
// filled by its own builder): an opaque square, or err.
func fakeDraw(t *testing.T, fn func(ctx context.Context, r io.ReaderAt, size int64, f model3d.Format, lim model3d.Limits) (*image.NRGBA, error)) {
	t.Helper()
	old := drawModel
	drawModel = fn
	t.Cleanup(func() { drawModel = old })
}

func square(size int) *image.NRGBA {
	img := image.NewNRGBA(image.Rect(0, 0, size, size))
	for i := 0; i < len(img.Pix); i += 4 {
		img.Pix[i], img.Pix[i+1], img.Pix[i+2], img.Pix[i+3] = 0xee, 0xf1, 0xf5, 0xff
	}
	img.Set(size/2, size/2, color.NRGBA{0x0e, 0x74, 0x90, 0xff})
	return img
}

func TestMakeModelThumbnails(t *testing.T) {
	src := []byte("solid cube\nendsolid cube\n")
	var gotSize int64
	var gotFormat model3d.Format
	var gotLim model3d.Limits
	var read []byte
	fakeDraw(t, func(_ context.Context, r io.ReaderAt, size int64, f model3d.Format, lim model3d.Limits) (*image.NRGBA, error) {
		gotSize, gotFormat, gotLim = size, f, lim
		read = make([]byte, size)
		if _, err := r.ReadAt(read, 0); err != nil && err != io.EOF {
			return nil, err
		}
		return square(modelSize), nil
	})
	lim := DefaultLimits
	lim.MaxTriangles = 1_000_000
	b := NewBudget(512<<20, 2)
	thumbs, err := MakeWith(t.Context(), bytes.NewReader(src), STL, lim, b)
	if err != nil {
		t.Fatal(err)
	}
	if gotSize != int64(len(src)) || gotFormat != model3d.STL || gotLim.MaxTriangles != 1_000_000 || !bytes.Equal(read, src) {
		t.Errorf("drawn with size %d, format %v, limits %+v, read %q", gotSize, gotFormat, gotLim, read)
	}
	if len(thumbs) != 2 || thumbs[0].Size != 256 || thumbs[1].Size != 1024 ||
		thumbs[0].Width != 256 || thumbs[1].Width != 1024 || thumbs[0].ContentType != JPEG || thumbs[1].ContentType != JPEG {
		t.Fatalf("thumbs = %+v", thumbs)
	}
	// The budget is whole again.
	if !b.mem.TryAcquire(512<<20) || !b.decoders.TryAcquire(2) {
		t.Error("the budget was not given back")
	}
}

func TestMakeModelErrors(t *testing.T) {
	for _, c := range []struct {
		draw error
		want error
	}{
		{model3d.ErrTooLarge, ErrTooLarge},
		{model3d.ErrCorrupt, ErrCorrupt},
		{model3d.ErrUnsupported, ErrCorrupt},
		{io.ErrUnexpectedEOF, ErrCorrupt},
	} {
		fakeDraw(t, func(context.Context, io.ReaderAt, int64, model3d.Format, model3d.Limits) (*image.NRGBA, error) {
			return nil, c.draw
		})
		_, err := MakeWith(t.Context(), strings.NewReader("x"), GLB, DefaultLimits, NewBudget(512<<20, 1))
		if !errors.Is(err, c.want) || !errors.Is(err, c.draw) {
			t.Errorf("draw error %v: MakeWith = %v, want %v", c.draw, err, c.want)
		}
	}
	// A panic of the readers is a file that cannot be read.
	fakeDraw(t, func(context.Context, io.ReaderAt, int64, model3d.Format, model3d.Limits) (*image.NRGBA, error) {
		panic("index out of range")
	})
	if _, err := MakeWith(t.Context(), strings.NewReader("x"), OBJ, DefaultLimits, NewBudget(512<<20, 1)); !errors.Is(err, ErrCorrupt) {
		t.Errorf("a panic = %v", err)
	}
}

// A file past MaxSourceBytes, or a model needing more than the whole
// budget, is refused before anything is drawn.
func TestMakeModelTooLarge(t *testing.T) {
	fakeDraw(t, func(context.Context, io.ReaderAt, int64, model3d.Format, model3d.Limits) (*image.NRGBA, error) {
		t.Error("drawn")
		return square(8), nil
	})
	lim := DefaultLimits
	lim.MaxSourceBytes = 10
	if _, err := MakeWith(t.Context(), bytes.NewReader(make([]byte, 11)), STL, lim, NewBudget(512<<20, 1)); !errors.Is(err, ErrTooLarge) {
		t.Errorf("11 bytes of 10 = %v", err)
	}
	need := model3d.MemoryNeed(model3d.STL, 4, modelLimits(DefaultLimits))
	if _, err := MakeWith(t.Context(), bytes.NewReader(make([]byte, 4)), STL, DefaultLimits, NewBudget(need-1, 1)); !errors.Is(err, ErrTooLarge) {
		t.Errorf("a budget of %d for a need of %d = %v", need-1, need, err)
	}
}

// Past the timeout, the drawing is given up on: its context ends, its
// reads stop, and it keeps its share of the budget until it ends.
func TestMakeModelTimeout(t *testing.T) {
	started, finish := make(chan struct{}), make(chan struct{})
	readErr := make(chan error, 1)
	fakeDraw(t, func(ctx context.Context, r io.ReaderAt, _ int64, _ model3d.Format, _ model3d.Limits) (*image.NRGBA, error) {
		close(started)
		<-ctx.Done()
		<-finish
		_, err := r.ReadAt(make([]byte, 1), 0)
		readErr <- err
		return nil, ctx.Err()
	})
	lim := DefaultLimits
	lim.Timeout = 50 * time.Millisecond
	b := NewBudget(512<<20, 1)
	_, err := MakeWith(t.Context(), strings.NewReader("solid"), STL, lim, b)
	<-started
	if !errors.Is(err, ErrTimeout) {
		t.Fatalf("MakeWith = %v, want ErrTimeout", err)
	}
	if b.decoders.TryAcquire(1) {
		t.Error("the decoder was given back before the drawing ended")
	}
	close(finish)
	if err := <-readErr; !errors.Is(err, errGivenUp) {
		t.Errorf("a read after the timeout = %v", err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	if err := b.decoders.Acquire(ctx, 1); err != nil {
		t.Errorf("the decoder never came back: %v", err)
	}
}

func TestGateAtReadsWithinSize(t *testing.T) {
	g := &gateAt{src: strings.NewReader("0123456789"), size: 6}
	p := make([]byte, 4)
	if n, err := g.ReadAt(p, 4); n != 2 || !errors.Is(err, io.EOF) || string(p[:n]) != "45" {
		t.Errorf("ReadAt(4) = %d %v %q", n, err, p[:n])
	}
	if n, err := g.ReadAt(p, 1); n != 4 || err != nil || string(p) != "1234" {
		t.Errorf("ReadAt(1) = %d %v %q", n, err, p)
	}
	if _, err := g.ReadAt(p, 6); !errors.Is(err, io.EOF) {
		t.Errorf("ReadAt(6) = %v", err)
	}
	if _, err := g.ReadAt(p, -1); err == nil {
		t.Error("a negative offset was read")
	}
	g.close()
	if _, err := g.ReadAt(p, 0); !errors.Is(err, errGivenUp) {
		t.Errorf("ReadAt after close = %v", err)
	}
}

// countingAt counts the reads of a model's source.
type countingAt struct {
	r     io.ReaderAt
	reads int
}

func (c *countingAt) ReadAt(p []byte, off int64) (int, error) {
	c.reads++
	return c.r.ReadAt(p, off)
}

// drawModel hands its context to the reader: a drawing given up on stops
// its reading too, even in a loop that no longer reads the file (the gate
// stops only the reads).
func TestDrawModelStopsTheReader(t *testing.T) {
	stl := []byte("solid t\nfacet normal 0 0 1\nouter loop\nvertex 0 0 0\nvertex 1 0 0\nvertex 0 1 0\nendloop\nendfacet\nendsolid t\n")
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	src := &countingAt{r: bytes.NewReader(stl)}
	_, err := drawModel(ctx, src, int64(len(stl)), model3d.STL, modelLimits(DefaultLimits))
	if !errors.Is(err, context.Canceled) || src.reads != 0 {
		t.Fatalf("drawModel = %v after %d reads, want context.Canceled before any", err, src.reads)
	}
	if _, err := drawModel(t.Context(), &countingAt{r: bytes.NewReader(stl)}, int64(len(stl)), model3d.STL, modelLimits(DefaultLimits)); err != nil {
		t.Fatalf("drawModel of a live context = %v", err)
	}
}
