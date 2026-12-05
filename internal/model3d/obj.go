package model3d

import (
	"errors"
	"io"
	"math"
)

// readOBJ reads the v and f lines of an OBJ in two passes: the first counts
// vertices and triangles and checks every index, so that the Mesh is
// allocated once, at its size; the second fills it.
func readOBJ(r io.ReaderAt, size int64, lim Limits) (*Mesh, error) {
	c, err := scanOBJ(r, size, lim, nil, objCount{})
	if err != nil {
		return nil, err
	}
	if c.verts > math.MaxUint32 {
		return nil, tooLarge("obj: %d vertices", c.verts)
	}
	m := &Mesh{Positions: make([]float32, 0, 3*c.verts), Indices: make([]uint32, 0, 3*c.tris)}
	again, err := scanOBJ(r, size, lim, m, c)
	if err != nil {
		return nil, err
	}
	if again != c {
		return nil, corrupt("obj: changed while read")
	}
	return m.finish()
}

type objCount struct{ verts, tris int64 }

// scanOBJ counts, or fills m when it is not nil; want is the count of the
// first pass, which bounds the indices of the second.
func scanOBJ(r io.ReaderAt, size int64, lim Limits, m *Mesh, want objCount) (objCount, error) {
	var c objCount
	maxVerts := 3 * int64(lim.MaxTriangles)
	var top int64 // the largest positive index, checked at the end
	ls := newLines(r, size)
	for {
		line, err := ls.next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return c, err
		}
		tok, rest := field(line)
		switch string(tok) {
		case "v":
			c.verts++
			if c.verts > maxVerts {
				return c, tooLarge("obj: more than %d vertices", maxVerts)
			}
			if m != nil {
				x, y, z, err := numbers3(rest)
				if err != nil {
					return c, err
				}
				if len(m.Positions)+3 > cap(m.Positions) {
					return c, corrupt("obj: changed while read")
				}
				m.Positions = append(m.Positions, f32(x), f32(y), f32(z))
			}
		case "f":
			var first, prev uint32
			k := int64(0)
			for {
				var t []byte
				t, rest = field(rest)
				if len(t) == 0 {
					break
				}
				i, err := objIndex(t, c.verts)
				if err != nil {
					return c, err
				}
				top = max(top, i+1)
				if m != nil && i >= want.verts {
					return c, corrupt("obj: changed while read")
				}
				v := uint32(i) //nolint:gosec // i < verts ≤ MaxUint32
				switch k {
				case 0:
					first = v
				case 1:
				default:
					c.tris++
					if c.tris > int64(lim.MaxTriangles) {
						return c, tooLarge("obj: more than %d triangles", lim.MaxTriangles)
					}
					if m != nil {
						if len(m.Indices)+3 > cap(m.Indices) {
							return c, corrupt("obj: changed while read")
						}
						m.Indices = append(m.Indices, first, prev, v)
					}
				}
				prev = v
				k++
			}
			if k < 3 {
				return c, corrupt("obj: face with %d vertices", k)
			}
		}
	}
	if top > c.verts {
		return c, corrupt("obj: index %d out of range", top)
	}
	return c, nil
}

// objIndex reads the vertex part of a face index ("a", "a/b", "a//c",
// "a/b/c"), 1-based or negative (relative to the verts read so far), and
// returns it 0-based. Zero is corrupt, and so is a negative index before
// the first vertex; a positive one is checked against the total later.
func objIndex(t []byte, verts int64) (int64, error) {
	neg := false
	if len(t) > 0 && (t[0] == '-' || t[0] == '+') {
		neg = t[0] == '-'
		t = t[1:]
	}
	var v int64
	n := 0
	for ; n < len(t) && t[n] != '/'; n++ {
		d := t[n]
		if d < '0' || d > '9' || v > (math.MaxInt64-9)/10 {
			return 0, corrupt("obj: bad index")
		}
		v = v*10 + int64(d-'0')
	}
	if n == 0 || v == 0 {
		return 0, corrupt("obj: index zero or missing")
	}
	if neg {
		if v > verts {
			return 0, corrupt("obj: index -%d before the first vertex", v)
		}
		return verts - v, nil
	}
	return v - 1, nil
}
