package model3d

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"strings"
	"testing"
)

// The cases both readers must answer the same: this package, and the
// viewer's readers in the browser (web/src/lib/preview/model3d), which read
// testdata/cross.json in cross.test.ts. The verdicts are written here by
// hand, never taken from a reader; -update rewrites the file from them.

const crossFile = "testdata/cross.json"

type crossCase struct {
	Name string `json:"name"`
	// Format is stl, obj, 3mf, gltf or glb.
	Format string `json:"format"`
	Data   []byte `json:"data"` // base64 in the file
	// Want is ok, corrupt, too_large or unsupported.
	Want      string `json:"want"`
	Triangles int    `json:"triangles"`
	// MaxTriangles replaces the default limit when it is not zero.
	MaxTriangles int `json:"max_triangles,omitempty"`
}

var crossFormats = map[string]Format{"stl": STL, "obj": OBJ, "3mf": ThreeMF, "gltf": GLTF, "glb": GLB}

const crossTri = "v 0 0 0\nv 1 0 0\nv 0 1 0\nf 1 2 3\n"

func crossSTL(head, vertex string) string {
	return head + " x\nfacet normal 0 0 1\nouter loop\n" + vertex + "vertex 1 0 0\nvertex 0 1 0\nendloop\nendfacet\nendsolid x\n"
}

const crossRels = `<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships">`

func crossRel(target string) string {
	return `<Relationship Target="` + target + `" Id="r` + target + `" Type="` + relModel + `"/>`
}

func crossModel(resources, build string) string {
	return `<?xml version="1.0"?><model xmlns="` + ns3MF + `"><resources>` + resources + `</resources><build>` + build + `</build></model>`
}

// twoTri3MF is an object of two triangles, to tell it from tri3MF.
const twoTri3MF = `<object id="1"><mesh><vertices><vertex x="0" y="0" z="0"/><vertex x="1" y="0" z="0"/><vertex x="0" y="1" z="0"/><vertex x="1" y="1" z="0"/></vertices>` +
	`<triangles><triangle v1="0" v2="1" v3="2"/><triangle v1="1" v2="3" v3="2"/></triangles></mesh></object>`

func crossZip(t *testing.T, parts ...[2]string) []byte {
	t.Helper()
	var buf bytes.Buffer
	w := zip.NewWriter(&buf)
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

// sharedNodes is a .gltf of depth levels of empty nodes, each holding the
// next one twice: 2^depth paths in a few hundred bytes.
func sharedNodes(depth int) []byte {
	nodes := make([]any, depth)
	for i := range nodes {
		if i+1 < depth {
			nodes[i] = map[string]any{"children": []int{i + 1, i + 1}}
		} else {
			nodes[i] = map[string]any{}
		}
	}
	doc, _ := json.Marshal(map[string]any{
		"asset": map[string]any{"version": "2.0"}, "scene": 0,
		"scenes": []any{map[string]any{"nodes": []int{0}}}, "nodes": nodes,
	})
	return doc
}

// primInstances is a .gltf of one triangle in a mesh of 500 primitives, the
// other 499 being points (left out, so that they cost no memory): meshes 0
// and 1 hold 500 and 1 primitives, and the scene visits mesh 0 big times and
// mesh 1 small times, for 500*big + small primitive instances and big+small
// triangles, in a few kilobytes.
func primInstances(big, small int) []byte {
	prim := `{"attributes":{"POSITION":0}}`
	point := `{"mode":0,"attributes":{}}`
	var nodes []string
	for range big {
		nodes = append(nodes, `{"mesh":0}`)
	}
	for range small {
		nodes = append(nodes, `{"mesh":1}`)
	}
	roots := make([]int, len(nodes))
	for i := range roots {
		roots[i] = i
	}
	list, _ := json.Marshal(roots)
	return []byte(`{"asset":{"version":"2.0"},"scene":0,"scenes":[{"nodes":` + string(list) + `}],"nodes":[` + strings.Join(nodes, ",") +
		`],"meshes":[{"primitives":[` + strings.Repeat(point+",", 499) + prim + `]},{"primitives":[` + prim + `]}],` +
		`"accessors":[{"bufferView":0,"componentType":5126,"count":3,"type":"VEC3"}],` +
		`"bufferViews":[{"buffer":0,"byteLength":36}],"buffers":[{"byteLength":36,` +
		`"uri":"data:application/octet-stream;base64,AAAAAAAAAAAAAAAAAACAPwAAAAAAAAAAAAAAAAAAgD8AAAAA"}]}`)
}

func crossCases(t *testing.T) []crossCase {
	model := func(resources, build string) []byte {
		return crossZip(t, [2]string{"_rels/.rels", crossRels + crossRel("/3D/3dmodel.model") + `</Relationships>`},
			[2]string{"3D/3dmodel.model", crossModel(resources, build)})
	}
	item := `<item objectid="1"/>`
	cs := []crossCase{
		// The gaps the security review found: blanks, numbers, the STL header.
		{Name: "stl header in capitals", Format: "stl", Data: []byte(crossSTL("SOLID", "vertex 0 0 0\n")), Want: "ok", Triangles: 1},
		{Name: "stl header after a byte 0xA0", Format: "stl", Data: []byte(crossSTL("\xa0solid", "vertex 0 0 0\n")), Want: "corrupt"},
		{Name: "stl header after the blanks", Format: "stl", Data: []byte(crossSTL(" \t\r\n\v\fsolid", "vertex 0 0 0\n")), Want: "ok", Triangles: 1},
		{Name: "obj 0xA0 between coordinates", Format: "obj", Data: []byte("v 0\xa00 0\nv 1 0 0\nv 0 1 0\nf 1 2 3\n"), Want: "corrupt"},
		{Name: "obj 0xA0 after the keyword", Format: "obj", Data: []byte("v\xa00 0 0\nv 1 0 0\nv 0 1 0\nf 1 2 3\n"), Want: "corrupt"},
		{Name: "obj blanks tab VT FF CR", Format: "obj", Data: []byte("v\t0\v0\f0\r\nv 1 0 0\nv 0 1 0\nf 1 2 3\n"), Want: "ok", Triangles: 1},
		{Name: "obj hexadecimal number", Format: "obj", Data: []byte("v 0x1p0 0 0\nv 1 0 0\nv 0 1 0\nf 1 2 3\n"), Want: "corrupt"},
		{Name: "obj digit separator", Format: "obj", Data: []byte("v 1_0 0 0\nv 1 0 0\nv 0 1 0\nf 1 2 3\n"), Want: "corrupt"},
		// Numbers JavaScript's Number() reads and a decimal grammar does not.
		{Name: "obj hexadecimal integer", Format: "obj", Data: []byte("v 0x10 0 0\nv 1 0 0\nv 0 1 0\nf 1 2 3\n"), Want: "corrupt"},
		{Name: "obj binary literal", Format: "obj", Data: []byte("v 0b11 0 0\nv 1 0 0\nv 0 1 0\nf 1 2 3\n"), Want: "corrupt"},
		{Name: "obj Infinity", Format: "obj", Data: []byte("v Infinity 0 0\n" + crossTri), Want: "corrupt"},
		{Name: "obj +nan", Format: "obj", Data: []byte("v +nan 0 0\n" + crossTri), Want: "corrupt"},
		{Name: "obj NaN", Format: "obj", Data: []byte("v NaN 0 0\n" + crossTri), Want: "corrupt"},
		{Name: "obj inf", Format: "obj", Data: []byte("v inf 0 0\n" + crossTri), Want: "corrupt"},
		{Name: "obj -Infinity", Format: "obj", Data: []byte("v -Infinity 0 0\n" + crossTri), Want: "corrupt"},
		{Name: "stl nan", Format: "stl", Data: []byte(crossSTL("solid", "vertex nan 0 0\n")), Want: "corrupt"},
		{Name: "obj exponent without digits", Format: "obj", Data: []byte("v 1e 0 0\n" + crossTri), Want: "corrupt"},
		{Name: "obj lone dot", Format: "obj", Data: []byte("v . 0 0\n" + crossTri), Want: "corrupt"},
		{Name: "obj decimal forms", Format: "obj", Data: []byte("v +.5 1. -0\nv 1E+2 0 0\nv 0 1e-3 0\nf 1 2 3\n"), Want: "ok", Triangles: 1},
		{Name: "obj 1e999 drops its triangle", Format: "obj", Data: []byte("v 1e999 0 0\nv 0 0 0\nv 1 0 0\nv 0 1 0\nf 1 2 3\nf 2 3 4\n"), Want: "ok", Triangles: 1},
		{Name: "3mf transform in hexadecimal", Format: "3mf", Data: model(tri3MF, `<item objectid="1" transform="0x1p0 0 0 0 1 0 0 0 1 0 0 0"/>`), Want: "corrupt"},
		{Name: "3mf vertex nan", Format: "3mf", Data: model(strings.Replace(tri3MF, `x="1"`, `x="nan"`, 1), item), Want: "corrupt"},
		// Edge files of the first comparison of the two readers.
		{Name: "obj face before its vertices", Format: "obj", Data: []byte("f 1 2 3\nv 0 0 0\nv 1 0 0\nv 0 1 0\n"), Want: "ok", Triangles: 1},
		{Name: "obj index with a plus sign", Format: "obj", Data: []byte("v 0 0 0\nv 1 0 0\nv 0 1 0\nf +1 +2 +3\n"), Want: "ok", Triangles: 1},
		{Name: "obj index minus zero", Format: "obj", Data: []byte("v 0 0 0\nv 1 0 0\nv 0 1 0\nf -0 1 2\n"), Want: "corrupt"},
		{Name: "obj negative index", Format: "obj", Data: []byte("v 0 0 0\nv 1 0 0\nv 0 1 0\nf -3 -2 -1\n"), Want: "ok", Triangles: 1},
		{Name: "3mf without _rels/.rels", Format: "3mf", Data: crossZip(t, [2]string{"3D/3dmodel.model", crossModel(tri3MF, item)}), Want: "corrupt"},
		{Name: "3mf empty _rels/.rels", Format: "3mf", Data: crossZip(t, [2]string{"_rels/.rels", crossRels + `</Relationships>`},
			[2]string{"3D/3dmodel.model", crossModel(tri3MF, item)}), Want: "corrupt"},
		{Name: "3mf two model relationships, the first wins", Format: "3mf", Data: crossZip(t,
			[2]string{"_rels/.rels", crossRels + crossRel("/3D/a.model") + crossRel("/3D/b.model") + `</Relationships>`},
			[2]string{"3D/a.model", crossModel(tri3MF, item)}, [2]string{"3D/b.model", crossModel(twoTri3MF, item)}), Want: "ok", Triangles: 1},
		{Name: "3mf key store", Format: "3mf", Data: crossZip(t,
			[2]string{"_rels/.rels", crossRels + crossRel("/3D/3dmodel.model") +
				`<Relationship Target="/Secure/keystore.xml" Id="k" Type="http://schemas.microsoft.com/3dmanufacturing/2019/04/keystore"/></Relationships>`},
			[2]string{"3D/3dmodel.model", crossModel(tri3MF, item)}), Want: "unsupported"},
		{Name: "3mf part name in another case", Format: "3mf", Data: crossZip(t,
			[2]string{"_rels/.rels", crossRels + crossRel("/3D/3DModel.MODEL") + `</Relationships>`},
			[2]string{"3D/3dmodel.model", crossModel(tri3MF, item)}), Want: "ok", Triangles: 1},
		{Name: "3mf two parts of the same name, the first wins", Format: "3mf", Data: crossZip(t,
			[2]string{"_rels/.rels", crossRels + crossRel("/3D/3dmodel.model") + `</Relationships>`},
			[2]string{"3D/3dmodel.model", crossModel(tri3MF, item)}, [2]string{"3D/3dmodel.model", crossModel(twoTri3MF, item)}), Want: "ok", Triangles: 1},
		{Name: "3mf object id with a leading zero", Format: "3mf", Data: model(tri3MF, `<item objectid="01"/>`), Want: "ok", Triangles: 1},
		{Name: "3mf object id not a number", Format: "3mf", Data: model(strings.Replace(tri3MF, `id="1"`, `id="a"`, 1), `<item objectid="a"/>`), Want: "corrupt"},
		{Name: "3mf object twice", Format: "3mf", Data: model(tri3MF+tri3MF, item), Want: "corrupt"},
		{Name: "3mf vertex outside an object", Format: "3mf", Data: model(`<vertex x="0" y="0" z="0"/>`+tri3MF, item), Want: "corrupt"},
		// One XML token of 64 KiB at most, a tag or a run of text.
		{Name: "3mf attribute of 60 000 bytes", Format: "3mf", Data: model(tri3MF+`<x a="`+strings.Repeat("a", 60_000)+`"/>`, item), Want: "ok", Triangles: 1},
		{Name: "3mf attribute of 70 000 bytes", Format: "3mf", Data: model(tri3MF+`<x a="`+strings.Repeat("a", 70_000)+`"/>`, item), Want: "corrupt"},
		{Name: "3mf text of 70 000 bytes", Format: "3mf", Data: model(tri3MF+`<x>`+strings.Repeat("a", 70_000)+`</x>`, item), Want: "corrupt"},
		{Name: "3mf relationship of 70 000 bytes", Format: "3mf", Data: crossZip(t,
			[2]string{"_rels/.rels", crossRels + crossRel("/3D/3dmodel.model") + `<x a="` + strings.Repeat("a", 70_000) + `"/></Relationships>`},
			[2]string{"3D/3dmodel.model", crossModel(tri3MF, item)}), Want: "corrupt"},
		// The tokens of the model part: 16 per triangle allowed and 2^20 more.
		// 600 000 empty tags are 1 200 000 tokens, more than 16 x 1 000 + 2^20.
		{Name: "3mf bomb of empty tags", Format: "3mf", Data: model(tri3MF+strings.Repeat("<a/>", 600_000), item), Want: "too_large", MaxTriangles: 1000},
		{Name: "3mf empty tags under the token limit", Format: "3mf", Data: model(tri3MF+strings.Repeat("<a/>", 500_000), item), Want: "ok", Triangles: 1, MaxTriangles: 1000},
		// glTF: every node visit counts, shared or not.
		{Name: "gltf 32 levels of shared empty nodes", Format: "gltf", Data: sharedNodes(32), Want: "too_large"},
		// glTF: every primitive instance counts too, the ones left out as well: the
		// limit is maxPrimInstances (100 000), whatever the triangles.
		{Name: "gltf 100 000 primitive instances", Format: "gltf", Data: primInstances(200, 0), Want: "ok", Triangles: 200},
		{Name: "gltf 100 001 primitive instances", Format: "gltf", Data: primInstances(200, 1), Want: "too_large"},
		{Name: "gltf 1.5 billion primitive instances of points", Format: "gltf", Data: sharedPrimitives(19, 3000), Want: "too_large"},
		// No triangle is corrupt, not an empty model: a scene of one empty node, and a
		// mesh of lines only.
		{Name: "gltf scene of one empty node", Format: "gltf", Data: sharedNodes(1), Want: "corrupt"},
		{Name: "gltf mesh of lines only", Format: "gltf", Data: []byte(`{"asset":{"version":"2.0"},"scene":0,"scenes":[{"nodes":[0]}],` +
			`"nodes":[{"mesh":0}],"meshes":[{"primitives":[{"attributes":{"POSITION":0},"mode":1}]}],` +
			`"accessors":[{"count":8,"componentType":5126,"type":"VEC3"}]}`), Want: "corrupt"},
	}
	for _, name := range []string{"cube.stl", "cube-bin.stl", "cube.obj", "cube.3mf", "cube.glb", "cube.gltf"} {
		f := name[strings.LastIndex(name, ".")+1:]
		cs = append(cs, crossCase{Name: "sample " + name, Format: f, Data: sample(t, name), Want: "ok", Triangles: 12})
	}
	return cs
}

func verdict(err error) string {
	switch {
	case err == nil:
		return "ok"
	case errors.Is(err, ErrCorrupt):
		return "corrupt"
	case errors.Is(err, ErrTooLarge):
		return "too_large"
	case errors.Is(err, ErrUnsupported):
		return "unsupported"
	}
	return err.Error()
}

// TestCrossTable reads every case of testdata/cross.json, the table the
// viewer's readers read too, and checks the file is the one the cases make.
func TestCrossTable(t *testing.T) {
	want := crossCases(t)
	if *update {
		data, err := json.MarshalIndent(want, "", "\t")
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(crossFile, append(data, '\n'), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	data, err := os.ReadFile(crossFile)
	if err != nil {
		t.Fatal(err)
	}
	var got []crossCase
	if err := json.Unmarshal(data, &got); err != nil {
		t.Fatal(err)
	}
	if len(got) != len(want) || len(got) < 20 {
		t.Fatalf("%d cases in %s, %d written here: run with -update", len(got), crossFile, len(want))
	}
	for i, c := range got {
		if c.Name != want[i].Name || !bytes.Equal(c.Data, want[i].Data) || c.Want != want[i].Want {
			t.Fatalf("%s differs from the cases written here (%q): run with -update", crossFile, c.Name)
		}
		lim := DefaultLimits
		if c.MaxTriangles != 0 {
			lim.MaxTriangles = c.MaxTriangles
		}
		m, err := read(c.Data, crossFormats[c.Format], lim)
		if v := verdict(err); v != c.Want {
			t.Errorf("%s: %s (%v), want %s", c.Name, v, err, c.Want)
			continue
		}
		if err == nil && m.Triangles() != c.Triangles {
			t.Errorf("%s: %d triangles, want %d", c.Name, m.Triangles(), c.Triangles)
		}
	}
}
