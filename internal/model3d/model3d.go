// Package model3d reads the geometry of 3D files (STL, OBJ, 3MF, glTF 2.0)
// and draws a thumbnail of it, with the standard library only.
//
// Every reader treats its input as hostile: a size or a count announced by
// the file never sizes an allocation before it is checked against the real
// size and Limits, offsets are added in int64 and checked for overflow, and
// a 3MF is decompressed in a stream behind a shared counter.
//
// The readers are stl.go, obj.go, threemf.go and gltf.go; the framing, the
// raster and the memory bound are frame.go, render.go and memory.go.
package model3d

import (
	"context"
	"errors"
	"fmt"
	"image/color"
	"io"
	"math"
)

// Format is a 3D file format.
type Format int

// The formats, one per MIME type of FormatOf.
const (
	STL Format = iota + 1
	OBJ
	ThreeMF
	GLTF
	GLB
)

// FormatOf reads the MIME types Orrby stores for 3D files; ok is false for
// any other type.
func FormatOf(mime string) (f Format, ok bool) {
	switch mime {
	case "model/stl":
		return STL, true
	case "model/obj":
		return OBJ, true
	case "model/3mf":
		return ThreeMF, true
	case "model/gltf+json":
		return GLTF, true
	case "model/gltf-binary":
		return GLB, true
	}
	return 0, false
}

// Mesh is indexed geometry, already in Y-up model space.
type Mesh struct {
	Positions []float32 // x, y, z per vertex
	Indices   []uint32  // 3 per triangle, each < len(Positions)/3
	Dropped   int       // triangles left out: a non-finite coordinate, an unsupported primitive
}

// Triangles is the number of triangles of m.
func (m *Mesh) Triangles() int { return len(m.Indices) / 3 }

// Bounds is the box of the finite triangles of m; ErrCorrupt when there is
// none.
func (m *Mesh) Bounds() (Box, error) {
	b := Box{
		Min: [3]float64{math.Inf(1), math.Inf(1), math.Inf(1)},
		Max: [3]float64{math.Inf(-1), math.Inf(-1), math.Inf(-1)},
	}
	found := false
	var v [3][3]float64
	for t := 0; t+2 < len(m.Indices); t += 3 {
		if !m.triangle(t, &v) {
			continue
		}
		found = true
		for _, p := range v {
			for k := range 3 {
				b.Min[k] = min(b.Min[k], p[k])
				b.Max[k] = max(b.Max[k], p[k])
			}
		}
	}
	if !found {
		return Box{}, corrupt("no finite triangle")
	}
	return b, nil
}

// triangle reads the vertices of the triangle whose first index is at t; it
// is false when an index is out of range or a coordinate is not finite.
func (m *Mesh) triangle(t int, v *[3][3]float64) bool {
	n := uint64(len(m.Positions) / 3)
	for i := range 3 {
		j := uint64(m.Indices[t+i])
		if j >= n {
			return false
		}
		for k := range 3 {
			c := float64(m.Positions[3*j+uint64(k)])
			if math.IsNaN(c) || math.IsInf(c, 0) {
				return false
			}
			v[i][k] = c
		}
	}
	return true
}

// Box is an axis-aligned box in model space.
type Box struct{ Min, Max [3]float64 }

// Limits bound what a reader accepts.
type Limits struct {
	MaxTriangles  int   // after every instance is expanded
	MaxInflated   int64 // 3MF: bytes decompressed in all, all parts together
	MaxJSON       int64 // glTF: the JSON chunk, or the whole .gltf
	MaxZipEntries int   // 3MF: entries of the central directory
	MaxDepth      int   // 3MF components, glTF nodes
}

// DefaultLimits are the limits of a thumbnail.
var DefaultLimits = Limits{MaxTriangles: 2_000_000, MaxInflated: 1 << 30,
	MaxJSON: 64 << 20, MaxZipEntries: 10_000, MaxDepth: 32}

// The errors of a reader.
var (
	ErrCorrupt     = errors.New("model3d: file cannot be read")
	ErrTooLarge    = errors.New("model3d: model too large")
	ErrUnsupported = errors.New("model3d: unsupported content") // Draco, meshopt, quantized, external buffers
)

// Read reads the geometry of a file of size bytes. Positions only: no
// normals, colours, textures or materials.
//
// An error is one of ErrCorrupt, ErrTooLarge and ErrUnsupported or, when r
// itself fails (other than at its end), that failure wrapped.
func Read(r io.ReaderAt, size int64, f Format, lim Limits) (*Mesh, error) {
	return ReadContext(context.Background(), r, size, f, lim)
}

// ReadContext is Read, stopped once ctx is done: it looks at ctx at every
// read of r and every few steps of a loop that does not read (XML tokens,
// node visits, instances), and then returns ctx.Err(), wrapped. Decoding
// the JSON of a glTF, at most MaxJSON bytes, is the one step it does not
// cut.
func ReadContext(ctx context.Context, r io.ReaderAt, size int64, f Format, lim Limits) (*Mesh, error) {
	if size < 0 {
		return nil, corrupt("negative size")
	}
	rec := &recorder{r: r, ctx: ctx}
	var (
		m   *Mesh
		err error
	)
	switch f {
	case STL:
		m, err = readSTL(rec, size, lim)
	case OBJ:
		m, err = readOBJ(rec, size, lim)
	case ThreeMF:
		m, err = read3MF(rec, size, lim)
	case GLB, GLTF:
		m, err = readGLTF(rec, size, f, lim)
	default:
		return nil, unsupported("format %d", f)
	}
	if err := ctx.Err(); err != nil {
		return nil, fmt.Errorf("model3d: %w", err)
	}
	if rec.err != nil {
		return nil, fmt.Errorf("model3d: read: %w", rec.err)
	}
	if err != nil {
		if !errors.Is(err, ErrCorrupt) && !errors.Is(err, ErrTooLarge) && !errors.Is(err, ErrUnsupported) {
			err = fmt.Errorf("%w: %v", ErrCorrupt, err) //nolint:errorlint // any other failure is the file's
		}
		return nil, err
	}
	return m, nil
}

// Camera is an orthographic camera that looks at the model.
type Camera struct {
	Right, Up, Toward [3]float64 // unit vectors, model space; Toward points at the viewer
	Center            [3]float64
	Scale             float64 // pixels per model unit
	Size              int
}

// Style is the colours of a thumbnail.
type Style struct{ Accent, Background color.NRGBA }

// DefaultStyle is the theme's accent on its muted background.
var DefaultStyle = Style{
	Accent:     color.NRGBA{0x0e, 0x74, 0x90, 0xff}, // --primary
	Background: color.NRGBA{0xee, 0xf1, 0xf5, 0xff}, // --muted
}
