// Package samples writes the 3D sample files of Orrby's tests and of its
// manual trial: a cube and a UV sphere in every format, a sphere of about a
// million triangles, a textured .gltf with its neighbour files, and hostile
// files that every reader must refuse cleanly. Nothing is downloaded.
package samples

import (
	"archive/zip"
	"bytes"
	"compress/flate"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"hash/crc32"
	"image"
	"image/color"
	"image/png"
	"math"
	"os"
	"path/filepath"
	"strings"
)

// Sample is one file Write writes.
type Sample struct {
	Name  string // path under the output folder, with /
	Trap  bool   // hostile: every reader must refuse it cleanly
	Large bool   // slow to build or large: the million-triangle sphere, the zip bomb, 100 000 zip entries
	Make  func() ([]byte, error)
}

// List is every sample, in a fixed order.
func List() []Sample {
	cube, sphere := Cube(), Sphere(64, 32)
	var out []Sample
	for _, s := range []struct {
		name string
		m    Model
	}{{"cube", cube}, {"sphere", sphere}} {
		m := s.m
		out = append(out,
			Sample{Name: s.name + ".stl", Make: func() ([]byte, error) { return STLText(s.name, m), nil }},
			Sample{Name: s.name + "-bin.stl", Make: func() ([]byte, error) { return STLBinary(m), nil }},
			Sample{Name: s.name + ".obj", Make: func() ([]byte, error) { return OBJ(m), nil }},
			Sample{Name: s.name + ".3mf", Make: func() ([]byte, error) { return ThreeMF(m) }},
			Sample{Name: s.name + ".glb", Make: func() ([]byte, error) { return GLB(m) }},
			Sample{Name: s.name + ".gltf", Make: func() ([]byte, error) { return GLTF(m) }},
		)
	}
	out = append(out,
		Sample{Name: "sphere-1M.stl", Large: true, Make: func() ([]byte, error) { return STLBinary(Sphere(1000, 500)), nil }},
		Sample{Name: "textured/model.gltf", Make: texturedGLTF},
		Sample{Name: "textured/model.bin", Make: func() ([]byte, error) { return texturedBin(), nil }},
		Sample{Name: "textured/textures/damier.png", Make: checkerPNG},

		Sample{Name: "traps/stl-count.stl", Trap: true, Make: trapSTLCount},
		Sample{Name: "traps/obj-out-of-range.obj", Trap: true, Make: func() ([]byte, error) {
			return []byte("v 0 0 0\nv 1 0 0\nv 0 1 0\nf 1 2 4\n"), nil
		}},
		Sample{Name: "traps/obj-zero.obj", Trap: true, Make: func() ([]byte, error) {
			return []byte("v 0 0 0\nv 1 0 0\nv 0 1 0\nf 0 1 2\n"), nil
		}},
		Sample{Name: "traps/3mf-bomb.3mf", Trap: true, Large: true, Make: trap3MFBomb},
		Sample{Name: "traps/3mf-entries.3mf", Trap: true, Large: true, Make: trap3MFEntries},
		Sample{Name: "traps/3mf-cycle.3mf", Trap: true, Make: trap3MFCycle},
		Sample{Name: "traps/glb-offset.glb", Trap: true, Make: trapGLBOffset},
		Sample{Name: "traps/glb-cycle.glb", Trap: true, Make: trapGLBCycle},
		Sample{Name: "traps/nan.stl", Trap: true, Make: trapNaNSTL},
		Sample{Name: "traps/nan.obj", Trap: true, Make: func() ([]byte, error) {
			return []byte("v nan 0 0\nv 1 inf 0\nv 0 1 -inf\nf 1 2 3\n"), nil
		}},
		Sample{Name: "traps/draco.glb", Trap: true, Make: trapDraco},
		Sample{Name: "traps/external.gltf", Trap: true, Make: trapExternal},
	)
	return out
}

// Write writes every sample under dir.
func Write(dir string) error {
	for _, s := range List() {
		data, err := s.Make()
		if err != nil {
			return fmt.Errorf("%s: %w", s.Name, err)
		}
		p := filepath.Join(dir, filepath.FromSlash(s.Name))
		if err := os.MkdirAll(filepath.Dir(p), 0o750); err != nil {
			return err
		}
		if err := os.WriteFile(p, data, 0o600); err != nil {
			return err
		}
	}
	return nil
}

// Model is a triangle mesh, Y up.
type Model struct {
	Pos   [][3]float32
	Faces [][]int // 0-based polygons; triangles everywhere but the cube's OBJ
}

func (m Model) triangles() [][3]int {
	var t [][3]int
	for _, f := range m.Faces {
		for i := 2; i < len(f); i++ {
			t = append(t, [3]int{f[0], f[i-1], f[i]})
		}
	}
	return t
}

// Cube is a cube of side 2 centred on the origin, as 6 quads (12 triangles).
func Cube() Model {
	var m Model
	for i := range 8 {
		m.Pos = append(m.Pos, [3]float32{float32(i&1)*2 - 1, float32(i>>1&1)*2 - 1, float32(i>>2&1)*2 - 1})
	}
	m.Faces = [][]int{{0, 2, 3, 1}, {4, 5, 7, 6}, {0, 1, 5, 4}, {2, 6, 7, 3}, {0, 4, 6, 2}, {1, 3, 7, 5}}
	return m
}

// Sphere is a UV sphere of radius 1: lon segments, lat rings, single
// vertices at the poles; 2·lon·(lat−1) triangles.
func Sphere(lon, lat int) Model {
	var m Model
	m.Pos = append(m.Pos, [3]float32{0, 1, 0})
	for i := 1; i < lat; i++ {
		th := math.Pi * float64(i) / float64(lat)
		for j := range lon {
			ph := 2 * math.Pi * float64(j) / float64(lon)
			m.Pos = append(m.Pos, [3]float32{
				float32(math.Sin(th) * math.Cos(ph)), float32(math.Cos(th)), float32(math.Sin(th) * math.Sin(ph))})
		}
	}
	bottom := len(m.Pos)
	m.Pos = append(m.Pos, [3]float32{0, -1, 0})
	at := func(ring, j int) int { return 1 + ring*lon + (j % lon) }
	for j := range lon {
		m.Faces = append(m.Faces, []int{0, at(0, j+1), at(0, j)})
		m.Faces = append(m.Faces, []int{bottom, at(lat-2, j), at(lat-2, j+1)})
	}
	for r := 0; r+1 < lat-1; r++ {
		for j := range lon {
			m.Faces = append(m.Faces, []int{at(r, j), at(r, j+1), at(r+1, j+1)}, []int{at(r, j), at(r+1, j+1), at(r+1, j)})
		}
	}
	return m
}

// zUp is a Y-up point written for a Z-up format (STL, 3MF): the readers
// turn it back with (x, y, z) → (x, z, −y).
func zUp(p [3]float32) [3]float32 { return [3]float32{p[0], -p[2], p[1]} }

// STLText is m as a text STL.
func STLText(name string, m Model) []byte {
	var b strings.Builder
	fmt.Fprintf(&b, "solid %s\n", name)
	for _, t := range m.triangles() {
		b.WriteString("  facet normal 0 0 0\n    outer loop\n")
		for _, i := range t {
			p := zUp(m.Pos[i])
			fmt.Fprintf(&b, "      vertex %g %g %g\n", p[0], p[1], p[2])
		}
		b.WriteString("    endloop\n  endfacet\n")
	}
	fmt.Fprintf(&b, "endsolid %s\n", name)
	return []byte(b.String())
}

// STLBinary is m as a binary STL.
func STLBinary(m Model) []byte {
	tris := m.triangles()
	out := make([]byte, 84+50*len(tris))
	copy(out, "binary STL written by Orrby's samples")
	binary.LittleEndian.PutUint32(out[80:], uint32(len(tris))) //nolint:gosec // a few million
	for k, t := range tris {
		b := out[84+50*k+12:]
		for v, i := range t {
			p := zUp(m.Pos[i])
			for c := range 3 {
				binary.LittleEndian.PutUint32(b[12*v+4*c:], math.Float32bits(p[c]))
			}
		}
	}
	return out
}

// OBJ is m as an OBJ, its polygons kept.
func OBJ(m Model) []byte {
	var b strings.Builder
	b.WriteString("# Orrby sample\no model\n")
	for _, p := range m.Pos {
		fmt.Fprintf(&b, "v %g %g %g\n", p[0], p[1], p[2])
	}
	for _, f := range m.Faces {
		b.WriteString("f")
		for _, i := range f {
			fmt.Fprintf(&b, " %d", i+1)
		}
		b.WriteString("\n")
	}
	return []byte(b.String())
}

const (
	ns3MF        = "http://schemas.microsoft.com/3dmanufacturing/core/2015/02"
	contentTypes = `<?xml version="1.0" encoding="UTF-8"?>
<Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types"><Default Extension="rels" ContentType="application/vnd.openxmlformats-package.relationships+xml"/><Default Extension="model" ContentType="application/vnd.ms-package.3dmanufacturing-3dmodel+xml"/></Types>`
	rels = `<?xml version="1.0" encoding="UTF-8"?>
<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Target="/3D/3dmodel.model" Id="rel0" Type="http://schemas.microsoft.com/3dmanufacturing/2013/01/3dmodel"/></Relationships>`
)

func modelXML(m Model) string {
	var b strings.Builder
	fmt.Fprintf(&b, `<?xml version="1.0" encoding="UTF-8"?>`+"\n"+`<model unit="millimeter" xml:lang="en-US" xmlns="%s"><resources><object id="1" type="model"><mesh><vertices>`, ns3MF)
	for _, p := range m.Pos {
		p = zUp(p)
		fmt.Fprintf(&b, `<vertex x="%g" y="%g" z="%g"/>`, p[0], p[1], p[2])
	}
	b.WriteString("</vertices><triangles>")
	for _, t := range m.triangles() {
		fmt.Fprintf(&b, `<triangle v1="%d" v2="%d" v3="%d"/>`, t[0], t[1], t[2])
	}
	b.WriteString(`</triangles></mesh></object></resources><build><item objectid="1"/></build></model>`)
	return b.String()
}

// zipOf is a zip of the given parts, deflated, in order.
func zipOf(parts ...[2]string) ([]byte, error) {
	var buf bytes.Buffer
	w := zip.NewWriter(&buf)
	for _, p := range parts {
		f, err := w.Create(p[0])
		if err != nil {
			return nil, err
		}
		if _, err := f.Write([]byte(p[1])); err != nil {
			return nil, err
		}
	}
	if err := w.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// ThreeMF is m as a 3MF.
func ThreeMF(m Model) ([]byte, error) {
	return zipOf([2]string{"[Content_Types].xml", contentTypes}, [2]string{"_rels/.rels", rels},
		[2]string{"3D/3dmodel.model", modelXML(m)})
}

// gltfParts is the JSON and the binary buffer of m: positions, then
// uint32 indices.
func gltfParts(m Model, uri string) (map[string]any, []byte) {
	tris := m.triangles()
	bin := make([]byte, 0, 12*len(m.Pos)+12*len(tris))
	lo := [3]float32{float32(math.Inf(1)), float32(math.Inf(1)), float32(math.Inf(1))}
	hi := [3]float32{float32(math.Inf(-1)), float32(math.Inf(-1)), float32(math.Inf(-1))}
	for _, p := range m.Pos {
		for c := range 3 {
			bin = binary.LittleEndian.AppendUint32(bin, math.Float32bits(p[c]))
			lo[c], hi[c] = min(lo[c], p[c]), max(hi[c], p[c])
		}
	}
	for _, t := range tris {
		for _, i := range t {
			bin = binary.LittleEndian.AppendUint32(bin, uint32(i)) //nolint:gosec // small
		}
	}
	buffer := map[string]any{"byteLength": len(bin)}
	if uri != "" {
		buffer["uri"] = uri + base64.StdEncoding.EncodeToString(bin)
	}
	return map[string]any{
		"asset":   map[string]any{"version": "2.0", "generator": "Orrby samples"},
		"scene":   0,
		"scenes":  []any{map[string]any{"nodes": []int{0}}},
		"nodes":   []any{map[string]any{"mesh": 0}},
		"meshes":  []any{map[string]any{"primitives": []any{map[string]any{"attributes": map[string]any{"POSITION": 0}, "indices": 1}}}},
		"buffers": []any{buffer},
		"bufferViews": []any{
			map[string]any{"buffer": 0, "byteOffset": 0, "byteLength": 12 * len(m.Pos), "target": 34962},
			map[string]any{"buffer": 0, "byteOffset": 12 * len(m.Pos), "byteLength": 12 * len(tris), "target": 34963},
		},
		"accessors": []any{
			map[string]any{"bufferView": 0, "componentType": 5126, "count": len(m.Pos), "type": "VEC3", "min": lo, "max": hi},
			map[string]any{"bufferView": 1, "componentType": 5125, "count": 3 * len(tris), "type": "SCALAR"},
		},
	}, bin
}

// glb packs a JSON document and an optional BIN chunk.
func glb(doc any, bin []byte) ([]byte, error) {
	js, err := json.Marshal(doc)
	if err != nil {
		return nil, err
	}
	for len(js)%4 != 0 {
		js = append(js, ' ')
	}
	for len(bin)%4 != 0 {
		bin = append(bin, 0)
	}
	n := 12 + 8 + len(js)
	if bin != nil {
		n += 8 + len(bin)
	}
	out := make([]byte, 0, n)
	out = append(out, "glTF"...)
	out = binary.LittleEndian.AppendUint32(out, 2)
	out = binary.LittleEndian.AppendUint32(out, uint32(n))       //nolint:gosec // small
	out = binary.LittleEndian.AppendUint32(out, uint32(len(js))) //nolint:gosec // small
	out = append(out, "JSON"...)
	out = append(out, js...)
	if bin != nil {
		out = binary.LittleEndian.AppendUint32(out, uint32(len(bin))) //nolint:gosec // small
		out = append(out, "BIN\x00"...)
		out = append(out, bin...)
	}
	return out, nil
}

// GLB is m as a GLB.
func GLB(m Model) ([]byte, error) {
	doc, bin := gltfParts(m, "")
	return glb(doc, bin)
}

// GLTF is m as a .gltf with its buffer in a data: URI.
func GLTF(m Model) ([]byte, error) {
	doc, _ := gltfParts(m, "data:application/octet-stream;base64,")
	return json.MarshalIndent(doc, "", "  ")
}

// texturedCube is a cube with 4 vertices per face, for its texture
// coordinates: positions, then UVs, then uint16 indices.
func texturedBin() []byte {
	var pos, uv []byte
	var idx []byte
	c := Cube()
	for f, face := range c.Faces {
		for k, i := range face {
			for _, v := range c.Pos[i] {
				pos = binary.LittleEndian.AppendUint32(pos, math.Float32bits(v))
			}
			u := [4][2]float32{{0, 0}, {1, 0}, {1, 1}, {0, 1}}[k]
			uv = binary.LittleEndian.AppendUint32(uv, math.Float32bits(u[0]))
			uv = binary.LittleEndian.AppendUint32(uv, math.Float32bits(u[1]))
		}
		for _, i := range []int{0, 1, 2, 0, 2, 3} {
			idx = binary.LittleEndian.AppendUint16(idx, uint16(4*f+i)) //nolint:gosec // < 24
		}
	}
	return append(append(pos, uv...), idx...)
}

func texturedGLTF() ([]byte, error) {
	doc := map[string]any{
		"asset":   map[string]any{"version": "2.0", "generator": "Orrby samples"},
		"scene":   0,
		"scenes":  []any{map[string]any{"nodes": []int{0}}},
		"nodes":   []any{map[string]any{"mesh": 0}},
		"meshes":  []any{map[string]any{"primitives": []any{map[string]any{"attributes": map[string]any{"POSITION": 0, "TEXCOORD_0": 1}, "indices": 2, "material": 0}}}},
		"buffers": []any{map[string]any{"uri": "model.bin", "byteLength": 552}},
		"bufferViews": []any{
			map[string]any{"buffer": 0, "byteOffset": 0, "byteLength": 288},
			map[string]any{"buffer": 0, "byteOffset": 288, "byteLength": 192},
			map[string]any{"buffer": 0, "byteOffset": 480, "byteLength": 72},
		},
		"accessors": []any{
			map[string]any{"bufferView": 0, "componentType": 5126, "count": 24, "type": "VEC3", "min": []int{-1, -1, -1}, "max": []int{1, 1, 1}},
			map[string]any{"bufferView": 1, "componentType": 5126, "count": 24, "type": "VEC2"},
			map[string]any{"bufferView": 2, "componentType": 5123, "count": 36, "type": "SCALAR"},
		},
		"materials": []any{map[string]any{"pbrMetallicRoughness": map[string]any{"baseColorTexture": map[string]any{"index": 0}, "metallicFactor": 0}}},
		"textures":  []any{map[string]any{"source": 0, "sampler": 0}},
		"samplers":  []any{map[string]any{"magFilter": 9728, "minFilter": 9728}},
		"images":    []any{map[string]any{"uri": "textures/damier.png"}},
	}
	return json.MarshalIndent(doc, "", "  ")
}

func checkerPNG() ([]byte, error) {
	im := image.NewNRGBA(image.Rect(0, 0, 64, 64))
	for y := range 64 {
		for x := range 64 {
			c := color.NRGBA{0xf5, 0xf5, 0xf0, 0xff}
			if (x/8+y/8)%2 == 1 {
				c = color.NRGBA{0x0e, 0x74, 0x90, 0xff}
			}
			im.SetNRGBA(x, y, c)
		}
	}
	var b bytes.Buffer
	err := png.Encode(&b, im)
	return b.Bytes(), err
}

// trapSTLCount announces 0xFFFFFFFF triangles in a binary header.
func trapSTLCount() ([]byte, error) {
	out := make([]byte, 84+50)
	binary.LittleEndian.PutUint32(out[80:], 0xFFFFFFFF)
	return out, nil
}

// trapNaNSTL is a binary STL whose every triangle has a NaN or an infinity.
func trapNaNSTL() ([]byte, error) {
	m := Model{Pos: [][3]float32{
		{float32(math.NaN()), 0, 0}, {1, 0, 0}, {0, 1, 0},
		{float32(math.Inf(1)), 0, 0}, {1, float32(math.Inf(-1)), 0}, {0, 0, 1},
	}, Faces: [][]int{{0, 1, 2}, {3, 4, 5}}}
	return STLBinary(m), nil
}

// trap3MFBomb is a 3MF of about 1 MiB whose model part inflates to more
// than 1 GiB of valid XML: it must stop at MaxInflated (or before).
func trap3MFBomb() ([]byte, error) {
	head := `<?xml version="1.0" encoding="UTF-8"?><model unit="millimeter" xmlns="` + ns3MF + `"><resources>`
	tail := `</resources><build/></model>`
	chunk := bytes.Repeat([]byte("<a/>"), 1<<18) // 1 MiB
	const n = 1100
	var buf bytes.Buffer
	w, err := flate.NewWriter(&buf, flate.BestCompression)
	if err != nil {
		return nil, err
	}
	for _, p := range [][]byte{[]byte(head), chunk} {
		if _, err := w.Write(p); err != nil {
			return nil, err
		}
	}
	if err := w.Flush(); err != nil {
		return nil, err
	}
	a := buf.Len()
	if _, err := w.Write(chunk); err != nil {
		return nil, err
	}
	if err := w.Flush(); err != nil {
		return nil, err
	}
	seg := bytes.Clone(buf.Bytes()[a:])
	if _, err := w.Write([]byte(tail)); err != nil {
		return nil, err
	}
	if err := w.Close(); err != nil {
		return nil, err
	}
	end := bytes.Clone(buf.Bytes()[a+len(seg):])
	// Each segment inflates to one chunk after a window of chunks, so the
	// stream can repeat it: head, n chunks, tail.
	var comp bytes.Buffer
	comp.Write(buf.Bytes()[:a])
	crc := crc32.Update(crc32.ChecksumIEEE([]byte(head)), crc32.IEEETable, chunk)
	for range n - 1 {
		comp.Write(seg)
		crc = crc32.Update(crc, crc32.IEEETable, chunk)
	}
	comp.Write(end)
	crc = crc32.Update(crc, crc32.IEEETable, []byte(tail))
	size := uint64(len(head)) + n*uint64(len(chunk)) + uint64(len(tail))

	var out bytes.Buffer
	zw := zip.NewWriter(&out)
	for _, p := range [][2]string{{"[Content_Types].xml", contentTypes}, {"_rels/.rels", rels}} {
		f, err := zw.Create(p[0])
		if err != nil {
			return nil, err
		}
		if _, err := f.Write([]byte(p[1])); err != nil {
			return nil, err
		}
	}
	f, err := zw.CreateRaw(&zip.FileHeader{Name: "3D/3dmodel.model", Method: zip.Deflate, CRC32: crc,
		CompressedSize64: uint64(comp.Len()), UncompressedSize64: size}) //nolint:gosec // about 1 MiB
	if err != nil {
		return nil, err
	}
	if _, err := f.Write(comp.Bytes()); err != nil {
		return nil, err
	}
	if err := zw.Close(); err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}

// trap3MFEntries is a valid cube with 100 000 more empty entries.
func trap3MFEntries() ([]byte, error) {
	var out bytes.Buffer
	zw := zip.NewWriter(&out)
	for _, p := range [][2]string{{"[Content_Types].xml", contentTypes}, {"_rels/.rels", rels}, {"3D/3dmodel.model", modelXML(Cube())}} {
		f, err := zw.Create(p[0])
		if err != nil {
			return nil, err
		}
		if _, err := f.Write([]byte(p[1])); err != nil {
			return nil, err
		}
	}
	for i := range 100_000 {
		if _, err := zw.CreateHeader(&zip.FileHeader{Name: fmt.Sprintf("x/%05d", i), Method: zip.Store}); err != nil {
			return nil, err
		}
	}
	if err := zw.Close(); err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}

// trap3MFCycle has two objects that are each other's component.
func trap3MFCycle() ([]byte, error) {
	model := `<?xml version="1.0" encoding="UTF-8"?><model unit="millimeter" xmlns="` + ns3MF + `"><resources>` +
		`<object id="1"><components><component objectid="2"/></components></object>` +
		`<object id="2"><components><component objectid="1" transform="1 0 0 0 1 0 0 0 1 5 0 0"/></components></object>` +
		`</resources><build><item objectid="1"/></build></model>`
	return zipOf([2]string{"[Content_Types].xml", contentTypes}, [2]string{"_rels/.rels", rels}, [2]string{"3D/3dmodel.model", model})
}

// trapGLBOffset has offsets whose sums overflow int64, and a count beyond
// int32 and uint32.
func trapGLBOffset() ([]byte, error) {
	doc, bin := gltfParts(Cube(), "")
	doc["meshes"] = []any{map[string]any{"primitives": []any{
		map[string]any{"attributes": map[string]any{"POSITION": 2}},
		map[string]any{"attributes": map[string]any{"POSITION": 3}},
	}}}
	doc["bufferViews"] = append(doc["bufferViews"].([]any),
		map[string]any{"buffer": 0, "byteOffset": int64(math.MaxInt64 - 100), "byteLength": int64(math.MaxInt64 - 100)})
	doc["accessors"] = append(doc["accessors"].([]any),
		map[string]any{"bufferView": 2, "byteOffset": int64(math.MaxInt64 - 100), "componentType": 5126, "count": 3, "type": "VEC3"},
		map[string]any{"bufferView": 0, "byteOffset": 0, "componentType": 5126, "count": int64(1)<<32 + 1, "type": "VEC3"})
	return glb(doc, bin)
}

// trapGLBCycle has two nodes that are each other's child.
func trapGLBCycle() ([]byte, error) {
	doc, bin := gltfParts(Cube(), "")
	doc["nodes"] = []any{map[string]any{"mesh": 0, "children": []int{1}}, map[string]any{"children": []int{0}}}
	return glb(doc, bin)
}

func trapDraco() ([]byte, error) {
	doc, bin := gltfParts(Cube(), "")
	doc["extensionsUsed"] = []string{"KHR_draco_mesh_compression"}
	doc["extensionsRequired"] = []string{"KHR_draco_mesh_compression"}
	return glb(doc, bin)
}

// trapExternal points at a file above its folder and at a remote one.
func trapExternal() ([]byte, error) {
	doc, _ := gltfParts(Cube(), "")
	doc["buffers"] = []any{
		map[string]any{"uri": "../secret.bin", "byteLength": 240},
		map[string]any{"uri": "https://exemple.invalid/x.bin", "byteLength": 240},
	}
	doc["bufferViews"] = []any{
		map[string]any{"buffer": 0, "byteOffset": 0, "byteLength": 96},
		map[string]any{"buffer": 1, "byteOffset": 96, "byteLength": 144},
	}
	return json.MarshalIndent(doc, "", "  ")
}
