package model3d

import (
	"context"
	"errors"
	"image"
	"image/png"
	"math"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// project is where cam puts p, in pixels.
func project(cam Camera, p [3]float64) (float64, float64) {
	d := [3]float64{p[0] - cam.Center[0], p[1] - cam.Center[1], p[2] - cam.Center[2]}
	return float64(cam.Size)/2 + cam.Scale*dot(d, cam.Right), float64(cam.Size)/2 - cam.Scale*dot(d, cam.Up)
}

func corners(b Box) [][3]float64 {
	var out [][3]float64
	for c := range 8 {
		p := b.Min
		for k := range 3 {
			if c&(1<<k) != 0 {
				p[k] = b.Max[k]
			}
		}
		out = append(out, p)
	}
	return out
}

func TestFrame(t *testing.T) {
	const size, margin = 2048, 0.08
	boxes := []Box{
		{Min: [3]float64{-1, -1, -1}, Max: [3]float64{1, 1, 1}},
		{Min: [3]float64{0, 0, 0}, Max: [3]float64{120, 80, 45}},
		{Min: [3]float64{-3, 0, 2}, Max: [3]float64{5, 0, 9}}, // flat
		{Min: [3]float64{-1e30, -1e30, -1e30}, Max: [3]float64{1e30, 1e30, 1e30}},
		{Min: [3]float64{1e30, 1e30, 1e30}, Max: [3]float64{2e30, 1.5e30, 1e30}},
	}
	for _, b := range boxes {
		cam, err := Frame(b, size, margin)
		if err != nil {
			t.Fatalf("%v: %v", b, err)
		}
		lo, hi := margin*size-1e-6*size, (1-margin)*size+1e-6*size
		var minX, maxX, minY, maxY = math.Inf(1), math.Inf(-1), math.Inf(1), math.Inf(-1)
		for _, p := range corners(b) {
			x, y := project(cam, p)
			if x < lo || x > hi || y < lo || y > hi {
				t.Errorf("%v: corner %v at (%v, %v)", b, p, x, y)
			}
			minX, maxX, minY, maxY = min(minX, x), max(maxX, x), min(minY, y), max(maxY, y)
		}
		// Centred, and the larger side fills the frame.
		if !near(minX+maxX, size) || !near(minY+maxY, size) || !near(max(maxX-minX, maxY-minY), size*(1-2*margin)) {
			t.Errorf("%v: x %v..%v, y %v..%v", b, minX, maxX, minY, maxY)
		}
	}
	// A translation or a scaling of the model gives the same image.
	base := boxes[1]
	camA, _ := Frame(base, size, margin)
	for _, f := range []func(float64) float64{
		func(v float64) float64 { return v + 1000 },
		func(v float64) float64 { return v*37 - 4 },
		func(v float64) float64 { return v * 1e-3 },
	} {
		var b Box
		for k := range 3 {
			b.Min[k], b.Max[k] = f(base.Min[k]), f(base.Max[k])
		}
		camB, _ := Frame(b, size, margin)
		for _, p := range corners(base) {
			q := [3]float64{f(p[0]), f(p[1]), f(p[2])}
			xa, ya := project(camA, p)
			xb, yb := project(camB, q)
			if math.Abs(xa-xb) > 1e-6 || math.Abs(ya-yb) > 1e-6 {
				t.Errorf("corner %v: (%v, %v) then (%v, %v)", p, xa, ya, xb, yb)
			}
		}
	}
	// A point, and a segment along the view: scale 1, no division by zero.
	for _, b := range []Box{{Min: [3]float64{2, 3, 4}, Max: [3]float64{2, 3, 4}}, {Min: [3]float64{0, 0, 0}, Max: [3]float64{1, 1, 1}}} {
		if b.Max[0] == 1 {
			continue // not a segment: (1, 1, 1) is a box
		}
		cam, err := Frame(b, size, margin)
		if err != nil || cam.Scale != 1 {
			t.Errorf("point: %v %v", cam.Scale, err)
		}
		if x, y := project(cam, b.Min); !near(x, size/2) || !near(y, size/2) {
			t.Errorf("point at (%v, %v)", x, y)
		}
	}
	for _, b := range []Box{
		{Min: [3]float64{math.NaN(), 0, 0}, Max: [3]float64{1, 1, 1}},
		{Min: [3]float64{0, 0, 0}, Max: [3]float64{math.Inf(1), 1, 1}},
		{Min: [3]float64{-1e308, -1e308, -1e308}, Max: [3]float64{1e308, 1e308, 1e308}},
	} {
		if _, err := Frame(b, size, margin); !errors.Is(err, ErrCorrupt) {
			t.Errorf("%v: %v", b, err)
		}
	}
}

// oneTriangle is a mesh of one triangle facing the isometric camera.
func oneTriangle(scale float64) *Mesh {
	a := [3]float64{isoRight[0] * scale, isoRight[1] * scale, isoRight[2] * scale}
	b := [3]float64{isoUp[0] * scale, isoUp[1] * scale, isoUp[2] * scale}
	return &Mesh{Positions: []float32{
		float32(-a[0] - b[0]), float32(-a[1] - b[1]), float32(-a[2] - b[2]),
		float32(a[0] - b[0]), float32(a[1] - b[1]), float32(a[2] - b[2]),
		float32(b[0]), float32(b[1]), float32(b[2]),
	}, Indices: []uint32{0, 1, 2}}
}

func TestRenderShading(t *testing.T) {
	m := oneTriangle(1)
	b, _ := m.Bounds()
	cam, err := Frame(b, 64, 0.08)
	if err != nil {
		t.Fatal(err)
	}
	img, err := Render(t.Context(), m, cam, DefaultStyle)
	if err != nil {
		t.Fatal(err)
	}
	// The face looks at the viewer: n = Toward, n·L = 0.6 / |L|.
	k := 0.45 + 0.55*0.6/math.Sqrt(0.16+0.64+0.36)
	c := img.NRGBAAt(32, 36)
	want := [3]uint8{shade(0x0e, k), shade(0x74, k), shade(0x90, k)}
	if [3]uint8{c.R, c.G, c.B} != want || c.A != 0xff {
		t.Errorf("centre %v, want %v", c, want)
	}
	if c := img.NRGBAAt(0, 0); c != DefaultStyle.Background {
		t.Errorf("corner %v", c)
	}
	// A triangle without area is not drawn.
	flat := &Mesh{Positions: []float32{0, 0, 0, 1, 1, 1, 2, 2, 2}, Indices: []uint32{0, 1, 2}}
	img, err = Render(t.Context(), flat, cam, DefaultStyle)
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < len(img.Pix); i += 4 {
		if img.Pix[i] != DefaultStyle.Background.R {
			t.Fatal("a flat triangle was drawn")
		}
	}
}

// Triangles far larger than the image are clipped before their pixels are
// visited: unclipped, these 2 000 triangles of 1 500 pixels a side would
// visit 2.4 million pixels each, instead of the 4 096 of the image.
func TestRenderClipsGiantTriangles(t *testing.T) {
	m := &Mesh{}
	for i := range 2000 {
		g := oneTriangle(100)
		base := uint32(len(m.Positions) / 3) //nolint:gosec // a few hundred thousand
		g.Positions[2] += float32(i)
		m.Positions = append(m.Positions, g.Positions...)
		m.Indices = append(m.Indices, base, base+1, base+2)
	}
	cam, err := Frame(Box{Min: [3]float64{-1, -1, -1}, Max: [3]float64{1, 1, 1}}, 64, 0.08)
	if err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	if _, err := Render(t.Context(), m, cam, DefaultStyle); err != nil {
		t.Fatal(err)
	}
	if d := time.Since(start); d > 2*time.Second {
		t.Fatalf("took %v", d)
	}
}

func TestRenderStopsOnCancel(t *testing.T) {
	m := &Mesh{}
	for range 70_000 {
		base := uint32(len(m.Positions) / 3) //nolint:gosec // a few hundred thousand
		m.Positions = append(m.Positions, oneTriangle(1).Positions...)
		m.Indices = append(m.Indices, base, base+1, base+2)
	}
	cam, _ := Frame(Box{Min: [3]float64{-1, -1, -1}, Max: [3]float64{1, 1, 1}}, 2048, 0.08)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := Render(ctx, m, cam, DefaultStyle); !errors.Is(err, context.Canceled) {
		t.Fatalf("got %v", err)
	}
	if _, err := Render(t.Context(), m, Camera{Size: 0}, DefaultStyle); err == nil {
		t.Fatal("a camera of 0 pixels drew")
	}
}

// The golden images: the sphere in each format, at 256 pixels, compared
// before JPEG. A channel may differ by 8, on 0.5 % of the pixels at most:
// arm64 fuses multiply-adds that amd64 does not.
func TestGolden(t *testing.T) {
	for _, c := range []struct {
		file string
		f    Format
	}{{"sphere-bin.stl", STL}, {"sphere.obj", OBJ}, {"sphere.3mf", ThreeMF}, {"sphere.glb", GLB}, {"sphere.gltf", GLTF}} {
		m := mustRead(t, sample(t, c.file), c.f, DefaultLimits)
		b, err := m.Bounds()
		if err != nil {
			t.Fatal(err)
		}
		cam, err := Frame(b, 256, 0.08)
		if err != nil {
			t.Fatal(err)
		}
		img, err := Render(t.Context(), m, cam, DefaultStyle)
		if err != nil {
			t.Fatal(err)
		}
		path := filepath.Join("testdata", "golden", c.file+".png")
		if *update {
			if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
				t.Fatal(err)
			}
			f, err := os.Create(path) //nolint:gosec // a fixed test path
			if err != nil {
				t.Fatal(err)
			}
			if err := png.Encode(f, img); err != nil {
				t.Fatal(err)
			}
			if err := f.Close(); err != nil {
				t.Fatal(err)
			}
			continue
		}
		f, err := os.Open(path) //nolint:gosec // a fixed test path
		if err != nil {
			t.Fatal(err)
		}
		want, err := png.Decode(f)
		_ = f.Close()
		if err != nil {
			t.Fatal(err)
		}
		if n := differing(img, want); n > len(img.Pix)/4/200 {
			t.Errorf("%s: %d pixels differ by more than 8", c.file, n)
		}
	}
}

func differing(got *image.NRGBA, want image.Image) int {
	n := 0
	r := got.Bounds()
	if want.Bounds() != r {
		return r.Dx() * r.Dy()
	}
	for y := r.Min.Y; y < r.Max.Y; y++ {
		for x := r.Min.X; x < r.Max.X; x++ {
			a := got.NRGBAAt(x, y)
			wr, wg, wb, _ := want.At(x, y).RGBA()
			d := max(absDiff(a.R, uint8(wr>>8)), absDiff(a.G, uint8(wg>>8)), absDiff(a.B, uint8(wb>>8))) //nolint:gosec // 16 bits to 8
			if d > 8 {
				n++
			}
		}
	}
	return n
}

func absDiff(a, b uint8) uint8 {
	if a > b {
		return a - b
	}
	return b - a
}
