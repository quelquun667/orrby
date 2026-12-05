package model3d

import (
	"archive/zip"
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"strings"
	"testing"
)

var unit = [2][3]float64{{-1, -1, -1}, {1, 1, 1}}

func TestFormatOf(t *testing.T) {
	for mime, want := range map[string]Format{"model/stl": STL, "model/obj": OBJ, "model/3mf": ThreeMF,
		"model/gltf+json": GLTF, "model/gltf-binary": GLB} {
		if f, ok := FormatOf(mime); !ok || f != want {
			t.Errorf("%s: %v %v", mime, f, ok)
		}
	}
	if _, ok := FormatOf("text/plain"); ok {
		t.Error("text/plain is a 3D format")
	}
}

// Every sample reads, with its count of triangles, Y up: the samples write
// STL and 3MF Z up, so a wrong turn would move the box.
func TestSamplesRead(t *testing.T) {
	formats := map[string]Format{".stl": STL, ".obj": OBJ, ".3mf": ThreeMF, ".glb": GLB, ".gltf": GLTF}
	for _, name := range []string{"cube", "sphere"} {
		want := map[string]int{"cube": 12, "sphere": 3968}[name]
		for _, file := range []string{name + ".stl", name + "-bin.stl", name + ".obj", name + ".3mf", name + ".glb", name + ".gltf"} {
			f := formats[file[strings.LastIndex(file, "."):]]
			m := mustRead(t, sample(t, file), f, DefaultLimits)
			if m.Triangles() != want || m.Dropped != 0 {
				t.Errorf("%s: %d triangles, %d dropped", file, m.Triangles(), m.Dropped)
			}
			wantBox(t, m, unit[0], unit[1])
		}
	}
	// A .gltf whose buffer is another file has no thumbnail.
	_, err := read(sample(t, "textured/model.gltf"), GLTF, DefaultLimits)
	wantErr(t, err, ErrUnsupported)
}

func TestTraps(t *testing.T) {
	lim := DefaultLimits
	lim.MaxInflated = 8 << 20
	for name, c := range map[string]struct {
		f    Format
		want error
	}{
		"traps/stl-count.stl":        {STL, ErrCorrupt},
		"traps/obj-out-of-range.obj": {OBJ, ErrCorrupt},
		"traps/obj-zero.obj":         {OBJ, ErrCorrupt},
		"traps/3mf-cycle.3mf":        {ThreeMF, ErrCorrupt},
		"traps/3mf-bomb.3mf":         {ThreeMF, ErrTooLarge},
		"traps/glb-offset.glb":       {GLB, ErrCorrupt},
		"traps/glb-cycle.glb":        {GLB, ErrCorrupt},
		"traps/nan.stl":              {STL, ErrCorrupt},
		"traps/nan.obj":              {OBJ, ErrCorrupt},
		"traps/draco.glb":            {GLB, ErrUnsupported},
		"traps/external.gltf":        {GLTF, ErrUnsupported},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := read(sample(t, name), c.f, lim)
			wantErr(t, err, c.want)
		})
	}
}

// The large samples, with the default limits: the bomb stops at its
// decompressed limit or its count of tokens, 100 000 entries are refused
// before any is read, and the million triangles read.
func TestLargeSamples(t *testing.T) {
	if testing.Short() {
		t.Skip("builds a zip bomb and a million triangles")
	}
	_, err := read(sample(t, "traps/3mf-bomb.3mf"), ThreeMF, DefaultLimits)
	wantErr(t, err, ErrTooLarge)
	_, err = read(sample(t, "traps/3mf-entries.3mf"), ThreeMF, DefaultLimits)
	wantErr(t, err, ErrTooLarge)
	m := mustRead(t, sample(t, "sphere-1M.stl"), STL, DefaultLimits)
	if m.Triangles() != 998_000 {
		t.Fatalf("%d triangles", m.Triangles())
	}
}

// headerOnly is a binary STL that announces n triangles and is as large as
// they are, without holding them; it records how far it was read.
type headerOnly struct {
	n    uint32
	read int64
}

func (h *headerOnly) ReadAt(p []byte, off int64) (int, error) {
	h.read = max(h.read, off+int64(len(p)))
	clear(p)
	if off <= 80 && off+int64(len(p)) >= 84 {
		binary.LittleEndian.PutUint32(p[80-off:], h.n)
	}
	return len(p), nil
}

func TestSTLCountBeforeAnyRead(t *testing.T) {
	h := &headerOnly{n: uint32(DefaultLimits.MaxTriangles + 1)} //nolint:gosec // 2 000 001
	_, err := Read(h, 84+50*int64(h.n), STL, DefaultLimits)
	wantErr(t, err, ErrTooLarge)
	if h.read > 84 {
		t.Fatalf("read up to %d before refusing", h.read)
	}
}

func TestSTLText(t *testing.T) {
	facet := "facet normal 0 0 1\nouter loop\nvertex 0 0 0\nvertex 1 0 0\nvertex 0 1 0\nendloop\nendfacet\n"
	m := mustRead(t, []byte("  \n solid x\n"+facet+facet+"endsolid x\n"), STL, DefaultLimits)
	if m.Triangles() != 2 {
		t.Fatalf("%d triangles", m.Triangles())
	}
	// Z up: (0, 1, 0) in the file is (0, 0, -1) in the Mesh.
	wantBox(t, m, [3]float64{0, 0, -1}, [3]float64{1, 0, 0})
	for name, c := range map[string]struct {
		text string
		want error
	}{
		"two vertices":  {"solid x\nfacet\nvertex 0 0 0\nvertex 1 0 0\nendfacet\n", ErrCorrupt},
		"four vertices": {"solid x\nfacet\nvertex 0 0 0\nvertex 1 0 0\nvertex 1 0 0\nvertex 1 0 0\nendfacet\n", ErrCorrupt},
		"not closed":    {"solid x\nfacet\nvertex 0 0 0\nvertex 1 0 0\nvertex 0 1 0\n", ErrCorrupt},
		"stray vertex":  {"solid x\nvertex 0 0 0\n", ErrCorrupt},
		"no facet":      {"solid x\nendsolid x\n", ErrCorrupt},
		"bad number":    {"solid x\nfacet\nvertex 0 0 zero\nvertex 1 0 0\nvertex 0 1 0\nendfacet\n", ErrCorrupt},
		"long line":     {"solid x\n" + strings.Repeat(" ", 70_000) + "\n" + facet, ErrCorrupt},
		"not an stl":    {"hello", ErrCorrupt},
		"too many":      {"solid x\n" + facet + facet + facet, ErrTooLarge},
	} {
		lim := DefaultLimits
		lim.MaxTriangles = 2
		_, err := read([]byte(c.text), STL, lim)
		if !errorsIs(err, c.want) {
			t.Errorf("%s: %v, want %v", name, err, c.want)
		}
	}
	// A binary whose header starts with "solid" but whose size does not
	// match is read as text, and fails cleanly.
	bin := sample(t, "cube-bin.stl")
	copy(bin, "solid cube")
	if _, err := read(bin[:len(bin)-1], STL, DefaultLimits); !errorsIs(err, ErrCorrupt) {
		t.Errorf("binary of the wrong size: %v", err)
	}
	if m := mustRead(t, bin, STL, DefaultLimits); m.Triangles() != 12 {
		t.Errorf("binary that starts with solid: %d triangles", m.Triangles())
	}
}

func errorsIs(err, want error) bool { return errors.Is(err, want) }

func TestDroppedNonFinite(t *testing.T) {
	text := "solid x\nfacet\nvertex 0 0 0\nvertex 1 0 0\nvertex 0 1 0\nendfacet\n" +
		"facet\nvertex -1e999 0 0\nvertex 1 0 0\nvertex 0 1 0\nendfacet\n" +
		"facet\nvertex 1e39 0 0\nvertex 1 0 0\nvertex 0 1 0\nendfacet\n"
	m := mustRead(t, []byte(text), STL, DefaultLimits)
	if m.Triangles() != 1 || m.Dropped != 2 {
		t.Fatalf("%d triangles, %d dropped", m.Triangles(), m.Dropped)
	}
}

func TestOBJ(t *testing.T) {
	text := "# c\nmtllib a.mtl\no x\nv 0 0 0\nv 1 0 0 1\nv 1 1 0\nv 0 1 0\nvt 0 0\nvn 0 0 1\ng y\ns off\nusemtl m\n" +
		"f 1/1/1 2/1/1 3/1/1 4/1/1\nf -4//1 -3//1 -2//1\nf 1/1 2/1 3/1\n"
	m := mustRead(t, []byte(text), OBJ, DefaultLimits)
	if m.Triangles() != 4 {
		t.Fatalf("%d triangles", m.Triangles())
	}
	wantBox(t, m, [3]float64{0, 0, 0}, [3]float64{1, 1, 0})
	// Faces may come before their vertices.
	if m := mustRead(t, []byte("f 1 2 3\nv 0 0 0\nv 1 0 0\nv 0 1 0\n"), OBJ, DefaultLimits); m.Triangles() != 1 {
		t.Fatalf("forward indices: %d triangles", m.Triangles())
	}
	lim := DefaultLimits
	lim.MaxTriangles = 1
	for name, c := range map[string]struct {
		text string
		want error
	}{
		"zero":           {"v 0 0 0\nv 1 0 0\nv 0 1 0\nf 0 1 2\n", ErrCorrupt},
		"out of range":   {"v 0 0 0\nv 1 0 0\nv 0 1 0\nf 1 2 4\n", ErrCorrupt},
		"negative":       {"v 0 0 0\nv 1 0 0\nv 0 1 0\nf -1 -2 -4\n", ErrCorrupt},
		"two vertices":   {"v 0 0 0\nv 1 0 0\nf 1 2\n", ErrCorrupt},
		"bad index":      {"v 0 0 0\nv 1 0 0\nv 0 1 0\nf 1 2 x\n", ErrCorrupt},
		"huge index":     {"v 0 0 0\nv 1 0 0\nv 0 1 0\nf 1 2 99999999999999999999\n", ErrCorrupt},
		"long line":      {"v 0 0 0\n# " + strings.Repeat("x", 70_000) + "\n", ErrCorrupt},
		"many vertices":  {"v 0 0 0\nv 0 0 0\nv 0 0 0\nv 0 0 0\n", ErrTooLarge},
		"many triangles": {"v 0 0 0\nv 1 0 0\nv 0 1 0\nv 1 1 0\nf 1 2 3 4\n", ErrTooLarge},
		"no face":        {"v 0 0 0\n", ErrCorrupt},
	} {
		_, err := read([]byte(c.text), OBJ, lim)
		if !errorsIs(err, c.want) {
			t.Errorf("%s: %v, want %v", name, err, c.want)
		}
	}
}

// model3MF is a 3MF of the given resources and build.
func model3MF(t *testing.T, resources, build string, extra ...[2]string) []byte {
	t.Helper()
	var buf bytes.Buffer
	w := zip.NewWriter(&buf)
	rels := `<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Target="/3D/3dmodel.model" Id="r" Type="` + relModel + `"/></Relationships>`
	parts := append([][2]string{{"_rels/.rels", rels}, {"3D/3dmodel.model",
		`<?xml version="1.0"?><model xmlns="` + ns3MF + `" xmlns:p="http://schemas.microsoft.com/3dmanufacturing/production/2015/06"><resources>` +
			resources + `</resources><build>` + build + `</build></model>`}}, extra...)
	for _, p := range parts {
		f, err := w.Create(p[0])
		if err != nil {
			t.Fatal(err)
		}
		if _, err := f.Write([]byte(p[1])); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

const tri3MF = `<object id="1"><mesh><vertices><vertex x="0" y="0" z="0"/><vertex x="1" y="0" z="0"/><vertex x="0" y="1" z="0"/></vertices>` +
	`<triangles><triangle v1="0" v2="1" v3="2"/></triangles></mesh></object>`

func Test3MF(t *testing.T) {
	// Components and transforms, composed: object 2 holds object 1 twice,
	// the build item moves it all by 10 on X.
	res := tri3MF + `<object id="2"><components><component objectid="1"/><component objectid="1" transform="1 0 0 0 1 0 0 0 1 0 0 5"/>` +
		`<component objectid="1" p:path="/3D/other.model"/></components></object>`
	m := mustRead(t, model3MF(t, res, `<item objectid="2" transform="1 0 0 0 1 0 0 0 1 10 0 0"/>`), ThreeMF, DefaultLimits)
	if m.Triangles() != 2 || m.Dropped != 1 {
		t.Fatalf("%d triangles, %d dropped", m.Triangles(), m.Dropped)
	}
	// Z up turned Y up: z 0..5 becomes y 0..5, y 0..1 becomes z -1..0.
	wantBox(t, m, [3]float64{10, 0, -1}, [3]float64{11, 5, 0})

	chain := tri3MF
	for i := 2; i <= 40; i++ {
		chain += fmt.Sprintf(`<object id="%d"><components><component objectid="%d"/></components></object>`, i, i-1)
	}
	deep := strings.Repeat("<x>", 70) + strings.Repeat("</x>", 70)
	lim := DefaultLimits
	lim.MaxZipEntries = 1
	small := DefaultLimits
	small.MaxInflated = 4 << 20
	for name, c := range map[string]struct {
		data []byte
		lim  Limits
		want error
	}{
		"unknown object": {model3MF(t, tri3MF, `<item objectid="7"/>`), DefaultLimits, ErrCorrupt},
		"bad index": {model3MF(t, strings.Replace(tri3MF, `v3="2"`, `v3="3"`, 1), `<item objectid="1"/>`),
			DefaultLimits, ErrCorrupt},
		"too deep":       {model3MF(t, chain, `<item objectid="40"/>`), DefaultLimits, ErrCorrupt},
		"deep XML":       {model3MF(t, tri3MF+deep, `<item objectid="1"/>`), DefaultLimits, ErrCorrupt},
		"long attribute": {model3MF(t, tri3MF+`<x a="`+strings.Repeat("a", 2<<20)+`"/>`, `<item objectid="1"/>`), DefaultLimits, ErrCorrupt},
		"entity":         {model3MF(t, tri3MF+`<x a="&ent;"/>`, `<item objectid="1"/>`), DefaultLimits, ErrCorrupt},
		"entries":        {model3MF(t, tri3MF, `<item objectid="1"/>`), lim, ErrTooLarge},
		// Few tokens, each under 64 KiB, 5.4 MiB in all: only the shared
		// counter of decompressed bytes stops it.
		"inflated": {model3MF(t, tri3MF+strings.Repeat(`<x a="`+strings.Repeat("a", 60<<10)+`"/>`, 90), `<item objectid="1"/>`),
			small, ErrTooLarge},
		"no build":  {model3MF(t, tri3MF, ``), DefaultLimits, ErrCorrupt},
		"not a zip": {[]byte("PK not really"), DefaultLimits, ErrCorrupt},
	} {
		_, err := read(c.data, ThreeMF, c.lim)
		if !errorsIs(err, c.want) {
			t.Errorf("%s: %v, want %v", name, err, c.want)
		}
	}
}

// A package with a keystore (3MF Secure Content) is not read.
func Test3MFKeystoreFirst(t *testing.T) {
	var buf bytes.Buffer
	w := zip.NewWriter(&buf)
	for _, p := range [][2]string{{"_rels/.rels", `<Relationships xmlns="x"><Relationship Target="/3D/3dmodel.model" Type="` + relModel + `"/>` +
		`<Relationship Target="/Secure/keystore.xml" Type="http://schemas.microsoft.com/3dmanufacturing/2019/04/keystore"/></Relationships>`}} {
		f, _ := w.Create(p[0])
		_, _ = f.Write([]byte(p[1]))
	}
	_ = w.Close()
	_, err := read(buf.Bytes(), ThreeMF, DefaultLimits)
	wantErr(t, err, ErrUnsupported)
}

func TestGLTF(t *testing.T) {
	// A translated node, three vertices.
	doc, bin := triangleDoc(3, nil, map[string]any{"translation": []float64{0, 0, 7}})
	m := mustRead(t, glbOf(t, doc, bin), GLB, DefaultLimits)
	wantBox(t, m, [3]float64{0, 0, 7}, [3]float64{2, 1, 7})

	// Strip and fan: n − 2 triangles; lines and sparse are dropped.
	for mode, want := range map[int]int{5: 4, 6: 4, 4: 2} {
		doc, bin := triangleDoc(6, map[string]any{"mode": mode}, nil)
		m := mustRead(t, glbOf(t, doc, bin), GLB, DefaultLimits)
		if m.Triangles() != want {
			t.Errorf("mode %d: %d triangles", mode, m.Triangles())
		}
	}
	doc, bin = triangleDoc(3, nil, nil)
	meshes := doc["meshes"].([]any)
	prims := meshes[0].(map[string]any)["primitives"].([]any)
	meshes[0].(map[string]any)["primitives"] = append(prims, map[string]any{"attributes": map[string]any{"POSITION": 0}, "mode": 1})
	if m := mustRead(t, glbOf(t, doc, bin), GLB, DefaultLimits); m.Triangles() != 1 || m.Dropped != 1 {
		t.Errorf("lines: %d triangles, %d dropped", m.Triangles(), m.Dropped)
	}

	// The same mesh in 3 nodes: instances count against MaxTriangles.
	doc, bin = triangleDoc(3, nil, nil)
	doc["nodes"] = []any{map[string]any{"children": []int{1, 2, 3}}, map[string]any{"mesh": 0}, map[string]any{"mesh": 0}, map[string]any{"mesh": 0}}
	lim := DefaultLimits
	lim.MaxTriangles = 2
	_, err := read(glbOf(t, doc, bin), GLB, lim)
	wantErr(t, err, ErrTooLarge)
	// A tree of shared children: 2^30 paths, stopped by the visits.
	var nodes []any
	for i := range 30 {
		nodes = append(nodes, map[string]any{"children": []int{i + 1, i + 1}})
	}
	doc["nodes"] = append(nodes, map[string]any{"mesh": 0})
	doc["scenes"] = []any{map[string]any{"nodes": []int{0}}}
	_, err = read(glbOf(t, doc, bin), GLB, DefaultLimits)
	wantErr(t, err, ErrTooLarge)

	bad := func(edit func(doc map[string]any)) []byte {
		doc, bin := triangleDoc(3, nil, nil)
		edit(doc)
		return glbOf(t, doc, bin)
	}
	acc := func(doc map[string]any) map[string]any { return doc["accessors"].([]any)[0].(map[string]any) }
	for name, c := range map[string]struct {
		data []byte
		want error
	}{
		"stride 2":    {bad(func(d map[string]any) { d["bufferViews"].([]any)[0].(map[string]any)["byteStride"] = 14 }), ErrCorrupt},
		"stride 256":  {bad(func(d map[string]any) { d["bufferViews"].([]any)[0].(map[string]any)["byteStride"] = 256 }), ErrCorrupt},
		"past view":   {bad(func(d map[string]any) { acc(d)["count"] = 4 }), ErrCorrupt},
		"past buffer": {bad(func(d map[string]any) { d["bufferViews"].([]any)[0].(map[string]any)["byteOffset"] = 4 }), ErrCorrupt},
		"int16 pos":   {bad(func(d map[string]any) { acc(d)["componentType"] = 5122 }), ErrCorrupt},
		"overflow":    {bad(func(d map[string]any) { acc(d)["byteOffset"] = int64(math.MaxInt64) }), ErrCorrupt},
		"negative":    {bad(func(d map[string]any) { acc(d)["byteOffset"] = -4 }), ErrCorrupt},
		"no scene":    {bad(func(d map[string]any) { d["scene"] = 3 }), ErrCorrupt},
		"quantized":   {bad(func(d map[string]any) { d["extensionsRequired"] = []string{"KHR_mesh_quantization"} }), ErrUnsupported},
		"materials ok": {bad(func(d map[string]any) {
			d["extensionsRequired"] = []string{"KHR_materials_unlit", "KHR_texture_transform"}
		}), nil},
		"external": {bad(func(d map[string]any) {
			d["buffers"].([]any)[0].(map[string]any)["uri"] = "x.bin"
		}), ErrUnsupported},
		"not json": {glbOf(t, "{", nil), ErrCorrupt},
	} {
		_, err := read(c.data, GLB, DefaultLimits)
		if c.want == nil && err != nil || c.want != nil && !errorsIs(err, c.want) {
			t.Errorf("%s: %v, want %v", name, err, c.want)
		}
	}

	// Indices: out of range is corrupt.
	doc, bin = triangleDoc(3, map[string]any{"indices": 1}, nil)
	bin = append(bin, 0, 1, 3, 0)
	doc["bufferViews"] = append(doc["bufferViews"].([]any), map[string]any{"buffer": 0, "byteOffset": 36, "byteLength": 3})
	doc["accessors"] = append(doc["accessors"].([]any), map[string]any{"bufferView": 1, "componentType": 5121, "count": 3, "type": "SCALAR"})
	doc["buffers"].([]any)[0].(map[string]any)["byteLength"] = 40
	_, err = read(glbOf(t, doc, bin), GLB, DefaultLimits)
	wantErr(t, err, ErrCorrupt)

	// Depth: a chain longer than MaxDepth is corrupt.
	doc, bin = triangleDoc(3, nil, nil)
	nodes = nil
	for i := range 40 {
		nodes = append(nodes, map[string]any{"children": []int{i + 1}})
	}
	doc["nodes"] = append(nodes, map[string]any{"mesh": 0})
	_, err = read(glbOf(t, doc, bin), GLB, DefaultLimits)
	wantErr(t, err, ErrCorrupt)
}
