// Package model3d reads the geometry of 3D files (STL, OBJ, 3MF, glTF 2.0)
// and draws a thumbnail of it, with the standard library only.
//
// Every reader treats its input as hostile: a size or a count announced by
// the file never sizes an allocation before it is checked against the real
// size and Limits, offsets are added in int64 and checked for overflow, and
// a 3MF is decompressed in a stream behind a shared counter.
//
// This file is the skeleton shared by the builders of the 1.5.0 (issue #55):
// its exported names are the contract; the bodies are filled in by the
// readers' builder.
package model3d

import (
	"context"
	"errors"
	"image"
	"image/color"
	"io"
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
	return Box{}, ErrUnsupported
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
func Read(r io.ReaderAt, size int64, f Format, lim Limits) (*Mesh, error) {
	return nil, ErrUnsupported
}

// MemoryNeed is the most memory Read and Render take for such a file, for
// the shared budget, before anything is read.
func MemoryNeed(f Format, size int64, lim Limits) int64 {
	return 48 << 20
}

// Camera is an orthographic camera that looks at the model.
type Camera struct {
	Right, Up, Toward [3]float64 // unit vectors, model space; Toward points at the viewer
	Center            [3]float64
	Scale             float64 // pixels per model unit
	Size              int
}

// Frame is the pure framing: an orthographic camera, isometric, that fits b
// into a square of size pixels with a margin (a fraction of size).
func Frame(b Box, size int, margin float64) (Camera, error) {
	return Camera{}, ErrUnsupported
}

// Style is the colours of a thumbnail.
type Style struct{ Accent, Background color.NRGBA }

// DefaultStyle is the theme's accent on its muted background.
var DefaultStyle = Style{
	Accent:     color.NRGBA{0x0e, 0x74, 0x90, 0xff}, // --primary
	Background: color.NRGBA{0xee, 0xf1, 0xf5, 0xff}, // --muted
}

// Render draws m: z-buffer, flat shading, opaque.
func Render(ctx context.Context, m *Mesh, cam Camera, st Style) (*image.NRGBA, error) {
	return nil, ErrUnsupported
}
