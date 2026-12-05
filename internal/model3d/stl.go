package model3d

import (
	"bytes"
	"encoding/binary"
	"errors"
	"io"
	"math"
)

// readSTL reads a binary STL when the size is exactly that of its count of
// triangles, a text STL when it starts with "solid", and fails otherwise.
func readSTL(r io.ReaderAt, size int64, lim Limits) (*Mesh, error) {
	if size >= 84 {
		var h [84]byte
		if err := readFull(r, h[:], 0); err != nil {
			return nil, err
		}
		n := int64(binary.LittleEndian.Uint32(h[80:]))
		if size == 84+50*n {
			return readBinarySTL(r, n, lim)
		}
	}
	var head [512]byte
	k, _ := r.ReadAt(head[:min(size, int64(len(head)))], 0)
	b := bytes.TrimLeft(head[:k], " \t\r\n\v\f")
	if len(b) < 5 || !bytes.EqualFold(b[:5], []byte("solid")) {
		return nil, corrupt("stl: neither binary nor text")
	}
	return readTextSTL(r, size, lim)
}

func readBinarySTL(r io.ReaderAt, n int64, lim Limits) (*Mesh, error) {
	if n > int64(lim.MaxTriangles) || 3*n > math.MaxUint32 {
		return nil, tooLarge("stl: %d triangles", n)
	}
	if n == 0 {
		return nil, corrupt("stl: no triangle")
	}
	m := &Mesh{Positions: make([]float32, 0, 9*n), Indices: make([]uint32, 0, 3*n)}
	const per = 1024
	buf := make([]byte, 50*per)
	for done := int64(0); done < n; {
		k := min(per, n-done)
		chunk := buf[:50*k]
		if err := readFull(r, chunk, 84+50*done); err != nil {
			return nil, err
		}
		for t := range k {
			b := chunk[50*t+12:]
			for v := range 3 {
				c := b[12*v:]
				m.Positions = zUp(m.Positions,
					float64(math.Float32frombits(binary.LittleEndian.Uint32(c))),
					float64(math.Float32frombits(binary.LittleEndian.Uint32(c[4:]))),
					float64(math.Float32frombits(binary.LittleEndian.Uint32(c[8:]))))
			}
			i := uint32(3 * (done + t)) //nolint:gosec // 3n ≤ MaxUint32, checked above
			m.Indices = append(m.Indices, i, i+1, i+2)
		}
		done += k
	}
	return m.finish()
}

// readTextSTL reads a text STL in two passes: the first counts the facets
// and checks their shape, so that the Mesh is allocated once, at its size;
// the second fills it, and fails if the file no longer matches.
func readTextSTL(r io.ReaderAt, size int64, lim Limits) (*Mesh, error) {
	n, err := scanTextSTL(r, size, lim, nil)
	if err != nil {
		return nil, err
	}
	if 3*int64(n) > math.MaxUint32 {
		return nil, tooLarge("stl: %d triangles", n)
	}
	m := &Mesh{Positions: make([]float32, 0, 9*n), Indices: make([]uint32, 0, 3*n)}
	again, err := scanTextSTL(r, size, lim, m)
	if err != nil {
		return nil, err
	}
	if again != n {
		return nil, corrupt("stl: changed while read")
	}
	return m.finish()
}

func scanTextSTL(r io.ReaderAt, size int64, lim Limits, m *Mesh) (int, error) {
	ls := newLines(r, size)
	facets, verts, open := 0, 0, false
	for {
		line, err := ls.next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return 0, err
		}
		tok, rest := field(line)
		switch {
		case bytes.EqualFold(tok, []byte("facet")):
			if open {
				return 0, corrupt("stl: facet inside a facet")
			}
			open, verts = true, 0
		case bytes.EqualFold(tok, []byte("vertex")):
			if !open || verts == 3 {
				return 0, corrupt("stl: vertex outside a facet, or a fourth one")
			}
			verts++
			if m != nil {
				x, y, z, err := numbers3(rest)
				if err != nil {
					return 0, err
				}
				if len(m.Positions)+3 > cap(m.Positions) {
					return 0, corrupt("stl: changed while read")
				}
				m.Positions = zUp(m.Positions, x, y, z)
			}
		case bytes.EqualFold(tok, []byte("endfacet")):
			if !open || verts != 3 {
				return 0, corrupt("stl: facet without 3 vertices")
			}
			open = false
			if facets >= lim.MaxTriangles {
				return 0, tooLarge("stl: more than %d triangles", lim.MaxTriangles)
			}
			if m != nil {
				if len(m.Indices)+3 > cap(m.Indices) {
					return 0, corrupt("stl: changed while read")
				}
				i := uint32(3 * facets) //nolint:gosec // 3n ≤ MaxUint32, checked by the caller
				m.Indices = append(m.Indices, i, i+1, i+2)
			}
			facets++
		}
	}
	if open {
		return 0, corrupt("stl: facet not closed")
	}
	if facets == 0 {
		return 0, corrupt("stl: no facet")
	}
	return facets, nil
}
