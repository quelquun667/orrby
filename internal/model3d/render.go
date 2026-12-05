package model3d

import (
	"context"
	"fmt"
	"image"
	"math"
)

// maxRender bounds Camera.Size: the raster and its z-buffer are Size² × 8
// bytes.
const maxRender = 4096

// checkEvery is how much work goes between two reads of ctx: a triangle
// counts one, and its clipped box one more per 4 096 pixels, so that a
// file of huge triangles is stopped as soon as one of small ones.
const checkEvery = 65_536

// light is the light of the shading, in camera space (right, up, toward
// the viewer): from the top left.
var light = func() [3]float64 {
	l := [3]float64{-0.4, 0.8, 0.6}
	n := math.Sqrt(dot(l, l))
	return [3]float64{l[0] / n, l[1] / n, l[2] / n}
}()

// Render draws m: z-buffer, flat shading, opaque.
//
// Each channel of a triangle is accent × (0.45 + 0.55·|n·L|): the absolute
// value keeps a face turned the wrong way, common in STL, from coming out
// black. A triangle without area is not drawn. Each triangle is clipped to
// the image before its pixels are visited.
func Render(ctx context.Context, m *Mesh, cam Camera, st Style) (*image.NRGBA, error) {
	size := cam.Size
	if m == nil || size <= 0 || size > maxRender || !finite(cam.Scale) {
		return nil, fmt.Errorf("model3d: render of %d pixels", size)
	}
	img := image.NewNRGBA(image.Rect(0, 0, size, size))
	bg := st.Background
	for i := 0; i < len(img.Pix); i += 4 {
		img.Pix[i], img.Pix[i+1], img.Pix[i+2], img.Pix[i+3] = bg.R, bg.G, bg.B, 0xff
	}
	depth := make([]float32, size*size)
	for i := range depth {
		depth[i] = float32(math.Inf(-1))
	}
	cr, cu, ct := dot(cam.Center, cam.Right), dot(cam.Center, cam.Up), dot(cam.Center, cam.Toward)
	half := float64(size) / 2
	work := 0
	var v [3][3]float64
	for t := 0; t+2 < len(m.Indices); t += 3 {
		if work++; work >= checkEvery {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			work = 0
		}
		if !m.triangle(t, &v) {
			continue
		}
		// Shade by the face normal, in model space then in camera space.
		e1 := [3]float64{v[1][0] - v[0][0], v[1][1] - v[0][1], v[1][2] - v[0][2]}
		e2 := [3]float64{v[2][0] - v[0][0], v[2][1] - v[0][1], v[2][2] - v[0][2]}
		n := [3]float64{e1[1]*e2[2] - e1[2]*e2[1], e1[2]*e2[0] - e1[0]*e2[2], e1[0]*e2[1] - e1[1]*e2[0]}
		ln := math.Sqrt(dot(n, n))
		if ln == 0 || !finite(ln) {
			continue
		}
		nc := [3]float64{dot(n, cam.Right) / ln, dot(n, cam.Up) / ln, dot(n, cam.Toward) / ln}
		k := 0.45 + 0.55*math.Abs(dot(nc, light))
		r, g, b := shade(st.Accent.R, k), shade(st.Accent.G, k), shade(st.Accent.B, k)

		var sx, sy, sz [3]float64
		ok := true
		for i := range 3 {
			sx[i] = half + cam.Scale*(dot(v[i], cam.Right)-cr)
			sy[i] = half - cam.Scale*(dot(v[i], cam.Up)-cu)
			sz[i] = dot(v[i], cam.Toward) - ct
			ok = ok && finite(sx[i]) && finite(sy[i]) && finite(sz[i])
		}
		area := (sx[1]-sx[0])*(sy[2]-sy[0]) - (sx[2]-sx[0])*(sy[1]-sy[0])
		if !ok || area == 0 || !finite(area) {
			continue
		}
		// Clip the triangle's box to the image before any loop.
		x0 := max(int(math.Floor(min(sx[0], sx[1], sx[2]))), 0)
		x1 := min(int(math.Ceil(max(sx[0], sx[1], sx[2]))), size-1)
		y0 := max(int(math.Floor(min(sy[0], sy[1], sy[2]))), 0)
		y1 := min(int(math.Ceil(max(sy[0], sy[1], sy[2]))), size-1)
		if x0 > x1 || y0 > y1 {
			continue
		}
		work += (x1 - x0 + 1) * (y1 - y0 + 1) / 4096
		inv := 1 / area
		for y := y0; y <= y1; y++ {
			py := float64(y) + 0.5
			for x := x0; x <= x1; x++ {
				px := float64(x) + 0.5
				w0 := ((sx[2]-sx[1])*(py-sy[1]) - (sy[2]-sy[1])*(px-sx[1])) * inv
				w1 := ((sx[0]-sx[2])*(py-sy[2]) - (sy[0]-sy[2])*(px-sx[2])) * inv
				w2 := 1 - w0 - w1
				if w0 < 0 || w1 < 0 || w2 < 0 {
					continue
				}
				z := float32(w0*sz[0] + w1*sz[1] + w2*sz[2])
				at := y*size + x
				if z <= depth[at] {
					continue
				}
				depth[at] = z
				p := img.Pix[4*at : 4*at+4 : 4*at+4]
				p[0], p[1], p[2], p[3] = r, g, b, 0xff
			}
		}
	}
	return img, nil
}

func shade(c uint8, k float64) uint8 {
	return uint8(min(math.Round(float64(c)*k), 255))
}
