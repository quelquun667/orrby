package model3d

import (
	"fmt"
	"math"
)

// The isometric view: from (1, 1, 1), Y up. Right × Up = Toward.
var (
	isoToward = [3]float64{1 / math.Sqrt(3), 1 / math.Sqrt(3), 1 / math.Sqrt(3)}
	isoUp     = [3]float64{-1 / math.Sqrt(6), 2 / math.Sqrt(6), -1 / math.Sqrt(6)}
	isoRight  = [3]float64{1 / math.Sqrt(2), 0, -1 / math.Sqrt(2)}
)

func dot(a, b [3]float64) float64 { return a[0]*b[0] + a[1]*b[1] + a[2]*b[2] }

func finite(v float64) bool { return !math.IsNaN(v) && !math.IsInf(v, 0) }

// Frame is the pure framing: an orthographic camera, isometric, that fits b
// into a square of size pixels with a margin (a fraction of size).
//
// The scale is size·(1 − 2·margin) over the larger side of the box of the 8
// projected corners, whose centre falls at the centre of the image. A box
// that projects to a point has a scale of 1. A box that is not finite, or
// whose projection is not, is ErrCorrupt.
func Frame(b Box, size int, margin float64) (Camera, error) {
	if size <= 0 || !(margin >= 0 && margin < 0.5) {
		return Camera{}, fmt.Errorf("model3d: frame of %d pixels, margin %v", size, margin)
	}
	for k := range 3 {
		if !finite(b.Min[k]) || !finite(b.Max[k]) || b.Min[k] > b.Max[k] {
			return Camera{}, corrupt("box not finite")
		}
	}
	minX, maxX := math.Inf(1), math.Inf(-1)
	minY, maxY := math.Inf(1), math.Inf(-1)
	for c := range 8 {
		p := [3]float64{b.Min[0], b.Min[1], b.Min[2]}
		for k := range 3 {
			if c&(1<<k) != 0 {
				p[k] = b.Max[k]
			}
		}
		x, y := dot(p, isoRight), dot(p, isoUp)
		minX, maxX = min(minX, x), max(maxX, x)
		minY, maxY = min(minY, y), max(maxY, y)
	}
	side := max(maxX-minX, maxY-minY)
	mid := [3]float64{}
	for k := range 3 {
		mid[k] = b.Min[k]/2 + b.Max[k]/2
	}
	cx, cy, cz := minX/2+maxX/2, minY/2+maxY/2, dot(mid, isoToward)
	if !finite(side) || !finite(cx) || !finite(cy) || !finite(cz) {
		return Camera{}, corrupt("box projection not finite")
	}
	scale := float64(size) * (1 - 2*margin) / side
	if side <= 0 || !finite(scale) {
		scale = 1
	}
	cam := Camera{Right: isoRight, Up: isoUp, Toward: isoToward, Scale: scale, Size: size}
	for k := range 3 {
		cam.Center[k] = cx*isoRight[k] + cy*isoUp[k] + cz*isoToward[k]
	}
	return cam, nil
}
