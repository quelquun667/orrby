package model3d

import (
	"bytes"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"io"
	"math"
	"strings"
)

const (
	maxGLTFItems = 100_000   // meshes, nodes, accessors, each
	maxVisits    = 1_000_000 // node visits: a tree of shared children grows exponentially
	// maxPrimInstances bounds the primitives of the scene, every instance
	// counted: the sum, over each node visit, of the primitives of its mesh.
	// GLTFLoader makes one object per primitive instance on the page's main
	// thread, so a few nodes sharing a mesh of thousands of primitives could
	// freeze the tab. The viewer (gltf-check.ts) has the same limit.
	maxPrimInstances = 100_000
)

type gltfDoc struct {
	ExtensionsRequired []string `json:"extensionsRequired"`
	Scene              *int64   `json:"scene"`
	Scenes             []struct {
		Nodes []int64 `json:"nodes"`
	} `json:"scenes"`
	Nodes  []gltfNode `json:"nodes"`
	Meshes []struct {
		Primitives []gltfPrim `json:"primitives"`
	} `json:"meshes"`
	Accessors   []gltfAccessor `json:"accessors"`
	BufferViews []struct {
		Buffer     int64 `json:"buffer"`
		ByteOffset int64 `json:"byteOffset"`
		ByteLength int64 `json:"byteLength"`
		ByteStride int64 `json:"byteStride"`
	} `json:"bufferViews"`
	Buffers []struct {
		URI        *string `json:"uri"`
		ByteLength int64   `json:"byteLength"`
	} `json:"buffers"`
}

type gltfNode struct {
	Children    []int64      `json:"children"`
	Mesh        *int64       `json:"mesh"`
	Matrix      *[16]float64 `json:"matrix"`
	Translation *[3]float64  `json:"translation"`
	Rotation    *[4]float64  `json:"rotation"`
	Scale       *[3]float64  `json:"scale"`
}

type gltfPrim struct {
	Attributes struct {
		Position *int64 `json:"POSITION"`
	} `json:"attributes"`
	Indices *int64 `json:"indices"`
	Mode    *int64 `json:"mode"`
}

type gltfAccessor struct {
	BufferView    *int64    `json:"bufferView"`
	ByteOffset    int64     `json:"byteOffset"`
	ComponentType int64     `json:"componentType"`
	Count         int64     `json:"count"`
	Type          string    `json:"type"`
	Sparse        *struct{} `json:"sparse"`
}

// mat4 is a glTF matrix, column-major, for a column vector: p' = M·p.
type mat4 [16]float64

var ident4 = mat4{1, 0, 0, 0, 0, 1, 0, 0, 0, 0, 1, 0, 0, 0, 0, 1}

func (a mat4) mul(b mat4) mat4 {
	var r mat4
	for c := range 4 {
		for row := range 4 {
			v := 0.0
			for k := range 4 {
				v += a[4*k+row] * b[4*c+k]
			}
			r[4*c+row] = v
		}
	}
	return r
}

func (n *gltfNode) local() mat4 {
	if n.Matrix != nil {
		return mat4(*n.Matrix)
	}
	t, q, s := [3]float64{}, [4]float64{0, 0, 0, 1}, [3]float64{1, 1, 1}
	if n.Translation != nil {
		t = *n.Translation
	}
	if n.Rotation != nil {
		q = *n.Rotation
	}
	if n.Scale != nil {
		s = *n.Scale
	}
	x, y, z, w := q[0], q[1], q[2], q[3]
	return mat4{
		(1 - 2*(y*y+z*z)) * s[0], 2 * (x*y + z*w) * s[0], 2 * (x*z - y*w) * s[0], 0,
		2 * (x*y - z*w) * s[1], (1 - 2*(x*x+z*z)) * s[1], 2 * (y*z + x*w) * s[1], 0,
		2 * (x*z + y*w) * s[2], 2 * (y*z - x*w) * s[2], (1 - 2*(x*x+y*y)) * s[2], 0,
		t[0], t[1], t[2], 1,
	}
}

// view is an accessor checked against its bufferView and buffer.
type view struct {
	src         io.ReaderAt
	off, stride int64
	count, elem int64
}

type gltfReader struct {
	doc     gltfDoc
	lim     Limits
	b       *budget
	bin     io.ReaderAt // the BIN chunk of a GLB
	binLen  int64
	glb     bool
	data    map[int64][]byte // decoded data: buffers
	m       *Mesh
	tris    int64
	verts   int64
	dropped int
	visits  int
	onPath  []bool
	buf     []byte
	infos   map[int64]*meshInfo
	insts   int64     // primitive instances of the first pass, those left out included
	rec     *recorder // its steps: the node visits, the blocks of a buffer
}

// meshInfo is what one instance of a mesh adds, worked out at its first
// visit: a node visit then costs the same whatever the number of
// primitives of its mesh (100 000 primitives under 1 000 000 visits took
// minutes). live is the primitives the second pass fills, those that have
// vertices: each of their instances adds vertices, which are charged.
type meshInfo struct {
	tris, verts int64
	dropped     int
	live        []int
}

func readGLTF(r *recorder, size int64, f Format, lim Limits) (*Mesh, error) {
	g := &gltfReader{lim: lim, b: newBudget(f, size, lim), glb: f == GLB, data: map[int64][]byte{},
		infos: map[int64]*meshInfo{}, rec: r}
	var js []byte
	if g.glb {
		var h [20]byte
		if size < 20 {
			return nil, corrupt("glb: too short")
		}
		if err := readFull(r, h[:], 0); err != nil {
			return nil, err
		}
		if string(h[:4]) != "glTF" || binary.LittleEndian.Uint32(h[4:]) != 2 {
			return nil, corrupt("glb: not a glTF 2 binary")
		}
		length := int64(binary.LittleEndian.Uint32(h[8:]))
		jl := int64(binary.LittleEndian.Uint32(h[12:]))
		if length > size || binary.LittleEndian.Uint32(h[16:]) != 0x4E4F534A {
			return nil, corrupt("glb: bad header")
		}
		if jl > lim.MaxJSON {
			return nil, tooLarge("glb: JSON of %d bytes", jl)
		}
		if 20+jl > length {
			return nil, corrupt("glb: JSON out of the file")
		}
		if err := g.b.take(jl); err != nil {
			return nil, err
		}
		js = make([]byte, jl)
		if err := readFull(r, js, 20); err != nil {
			return nil, err
		}
		if at := 20 + jl; at+8 <= length {
			var c [8]byte
			if err := readFull(r, c[:], at); err != nil {
				return nil, err
			}
			bl := int64(binary.LittleEndian.Uint32(c[:]))
			if binary.LittleEndian.Uint32(c[4:]) == 0x004E4942 {
				if at+8+bl > length {
					return nil, corrupt("glb: BIN out of the file")
				}
				g.bin, g.binLen = io.NewSectionReader(r, at+8, bl), bl
			}
		}
	} else {
		if size > lim.MaxJSON {
			return nil, tooLarge("gltf: %d bytes", size)
		}
		if err := g.b.take(size); err != nil {
			return nil, err
		}
		js = make([]byte, size)
		if err := readFull(r, js, 0); err != nil {
			return nil, err
		}
	}
	if err := g.decode(js); err != nil {
		return nil, err
	}
	return g.build()
}

// decode charges what decoding js may allocate, from a scan that counts its
// objects and its commas, then decodes it.
func (g *gltfReader) decode(js []byte) error {
	objects, commas := int64(0), int64(0)
	in, esc := false, false
	for _, c := range js {
		switch {
		case esc:
			esc = false
		case in:
			esc, in = c == '\\', c != '"'
		case c == '"':
			in = true
		case c == '{':
			objects++
		case c == ',':
			commas++
		}
	}
	if err := g.b.take(2*int64(len(js)) + 512*objects + 32*commas); err != nil {
		return err
	}
	if err := json.Unmarshal(js, &g.doc); err != nil {
		return corrupt("gltf: %v", err)
	}
	for _, e := range g.doc.ExtensionsRequired {
		if !strings.HasPrefix(e, "KHR_materials_") && e != "KHR_texture_transform" {
			return unsupported("gltf: extension %s required", e)
		}
	}
	d := &g.doc
	if len(d.Nodes) > maxGLTFItems || len(d.Meshes) > maxGLTFItems || len(d.Accessors) > maxGLTFItems {
		return tooLarge("gltf: more than %d nodes, meshes or accessors", maxGLTFItems)
	}
	return nil
}

// roots is scene, or scenes[0], or every node that is no one's child.
func (g *gltfReader) roots() ([]int64, error) {
	d := &g.doc
	switch {
	case d.Scene != nil:
		if *d.Scene < 0 || *d.Scene >= int64(len(d.Scenes)) {
			return nil, corrupt("gltf: scene %d", *d.Scene)
		}
		return d.Scenes[*d.Scene].Nodes, nil
	case len(d.Scenes) > 0:
		return d.Scenes[0].Nodes, nil
	}
	child := make([]bool, len(d.Nodes))
	for _, n := range d.Nodes {
		for _, c := range n.Children {
			if c >= 0 && c < int64(len(child)) {
				child[c] = true
			}
		}
	}
	var roots []int64
	for i, c := range child {
		if !c {
			roots = append(roots, int64(i))
		}
	}
	return roots, nil
}

// build walks the scene twice: once to check every primitive and count its
// triangles, so that the Mesh is charged and allocated once; once to fill it.
func (g *gltfReader) build() (*Mesh, error) {
	roots, err := g.roots()
	if err != nil {
		return nil, err
	}
	g.onPath = make([]bool, len(g.doc.Nodes))
	for _, fill := range []bool{false, true} {
		g.visits = 0
		for _, n := range roots {
			if err := g.walk(n, ident4, 0, fill); err != nil {
				return nil, err
			}
		}
		if fill {
			break
		}
		switch {
		case g.tris > int64(g.lim.MaxTriangles):
			return nil, tooLarge("gltf: %d triangles with instances", g.tris)
		case g.verts > math.MaxUint32:
			return nil, tooLarge("gltf: %d vertices", g.verts)
		case g.tris == 0:
			return nil, corrupt("gltf: no triangle")
		}
		if err := g.b.take(12*g.verts + 12*g.tris); err != nil {
			return nil, err
		}
		g.m = &Mesh{Positions: make([]float32, 0, 3*g.verts), Indices: make([]uint32, 0, 3*g.tris), Dropped: g.dropped}
		g.buf = make([]byte, 64<<10)
	}
	return g.m.finish()
}

func (g *gltfReader) walk(i int64, parent mat4, depth int, fill bool) error {
	d := &g.doc
	switch {
	case i < 0 || i >= int64(len(d.Nodes)):
		return corrupt("gltf: node %d", i)
	case g.onPath[i]:
		return corrupt("gltf: node %d in a cycle", i)
	case depth >= g.lim.MaxDepth:
		return corrupt("gltf: nodes deeper than %d", g.lim.MaxDepth)
	}
	if g.visits++; g.visits > maxVisits {
		return tooLarge("gltf: more than %d node visits", maxVisits)
	}
	if err := g.rec.step(); err != nil {
		return err
	}
	n := &d.Nodes[i]
	world := parent.mul(n.local())
	if n.Mesh != nil {
		if *n.Mesh < 0 || *n.Mesh >= int64(len(d.Meshes)) {
			return corrupt("gltf: mesh %d", *n.Mesh)
		}
		mi, err := g.mesh(*n.Mesh)
		if err != nil {
			return err
		}
		if !fill {
			g.tris, g.verts, g.dropped = sat(g.tris, mi.tris), sat(g.verts, mi.verts), g.dropped+mi.dropped
			if g.insts += int64(len(d.Meshes[*n.Mesh].Primitives)); g.insts > maxPrimInstances {
				return tooLarge("gltf: more than %d primitive instances", maxPrimInstances)
			}
		}
		for _, k := range mi.live {
			if !fill {
				break
			}
			if err := g.primitive(&d.Meshes[*n.Mesh].Primitives[k], world); err != nil {
				return err
			}
		}
	}
	g.onPath[i] = true
	for _, c := range n.Children {
		if err := g.walk(c, world, depth+1, fill); err != nil {
			return err
		}
	}
	g.onPath[i] = false
	return nil
}

// mesh is the meshInfo of mesh i, worked out at its first visit: every
// primitive is checked, its triangles and vertices counted.
func (g *gltfReader) mesh(i int64) (*meshInfo, error) {
	if mi := g.infos[i]; mi != nil {
		return mi, nil
	}
	mi := &meshInfo{}
	prims := g.doc.Meshes[i].Primitives
	for k := range prims {
		pc, err := g.check(&prims[k])
		if err != nil {
			return nil, err
		}
		if !pc.ok {
			mi.dropped++
			continue
		}
		mi.tris, mi.verts = sat(mi.tris, pc.tris), sat(mi.verts, pc.pos.count)
		switch {
		case pc.pos.count > 0:
			mi.live = append(mi.live, k)
		case pc.indexed && pc.idx.count > 0:
			// Every index is out of a POSITION of no vertex.
			return nil, corrupt("gltf: index out of 0 vertices")
		}
	}
	g.infos[i] = mi
	return mi, nil
}

// primCheck is a primitive checked: ok is false for one that is left out
// (another mode, no POSITION, a sparse accessor or one without bufferView).
type primCheck struct {
	ok       bool
	pos, idx view
	indexed  bool
	mode     int64
	tris     int64
}

func (g *gltfReader) check(p *gltfPrim) (primCheck, error) {
	c := primCheck{mode: 4, indexed: p.Indices != nil}
	if p.Mode != nil {
		c.mode = *p.Mode
	}
	if (c.mode != 4 && c.mode != 5 && c.mode != 6) || p.Attributes.Position == nil {
		return c, nil
	}
	var err error
	if c.pos, c.ok, err = g.accessor(*p.Attributes.Position, true); err != nil || !c.ok {
		return c, err
	}
	n := c.pos.count
	if c.indexed {
		if c.idx, c.ok, err = g.accessor(*p.Indices, false); err != nil || !c.ok {
			return c, err
		}
		n = c.idx.count
	}
	c.tris = n / 3
	if c.mode != 4 {
		c.tris = max(n-2, 0)
	}
	return c, nil
}

// primitive fills one instance of a live primitive, checked by mesh.
func (g *gltfReader) primitive(p *gltfPrim, world mat4) error {
	c, err := g.check(p)
	if err != nil {
		return err
	}
	return g.fill(c.pos, c.idx, c.indexed, c.mode, world)
}

// accessor checks accessor i before any read: its type, its stride, and
// that its last element lies in its bufferView, which lies in its buffer.
// ok is false for an accessor that is left out (sparse, no bufferView).
func (g *gltfReader) accessor(i int64, position bool) (view, bool, error) {
	d := &g.doc
	if i < 0 || i >= int64(len(d.Accessors)) {
		return view{}, false, corrupt("gltf: accessor %d", i)
	}
	a := &d.Accessors[i]
	var elem int64
	switch {
	case position && a.ComponentType == 5126 && a.Type == "VEC3":
		elem = 12
	case !position && a.Type == "SCALAR" && a.ComponentType == 5121:
		elem = 1
	case !position && a.Type == "SCALAR" && a.ComponentType == 5123:
		elem = 2
	case !position && a.Type == "SCALAR" && a.ComponentType == 5125:
		elem = 4
	default:
		return view{}, false, corrupt("gltf: accessor %d of type %s/%d", i, a.Type, a.ComponentType)
	}
	if a.Sparse != nil || a.BufferView == nil {
		return view{}, false, nil
	}
	if *a.BufferView < 0 || *a.BufferView >= int64(len(d.BufferViews)) {
		return view{}, false, corrupt("gltf: bufferView %d", *a.BufferView)
	}
	bv := &d.BufferViews[*a.BufferView]
	stride := bv.ByteStride
	if stride == 0 {
		stride = elem
	} else if stride < elem || stride > 252 || stride%4 != 0 {
		return view{}, false, corrupt("gltf: byteStride %d", stride)
	}
	if a.Count < 0 {
		return view{}, false, corrupt("gltf: count %d", a.Count)
	}
	if a.Count == 0 {
		return view{count: 0, elem: elem, stride: stride}, true, nil
	}
	span, ok1 := mul(a.Count-1, stride)
	last, ok2 := add(span, elem)
	last, ok3 := add(last, a.ByteOffset)
	end, ok4 := add(bv.ByteOffset, bv.ByteLength)
	start, ok5 := add(bv.ByteOffset, a.ByteOffset)
	if !ok1 || !ok2 || !ok3 || !ok4 || !ok5 || last > bv.ByteLength {
		return view{}, false, corrupt("gltf: accessor %d out of its bufferView", i)
	}
	src, n, err := g.buffer(bv.Buffer)
	if err != nil {
		return view{}, false, err
	}
	if end > d.Buffers[bv.Buffer].ByteLength || d.Buffers[bv.Buffer].ByteLength > n {
		return view{}, false, corrupt("gltf: bufferView out of its buffer")
	}
	return view{src: src, off: start, stride: stride, count: a.Count, elem: elem}, true, nil
}

// buffer is the data of buffer i: the BIN chunk of a GLB, or a data: URI
// decoded, charged first. Any other URI is unsupported: no thumbnail reads
// another file.
func (g *gltfReader) buffer(i int64) (io.ReaderAt, int64, error) {
	d := &g.doc
	if i < 0 || i >= int64(len(d.Buffers)) {
		return nil, 0, corrupt("gltf: buffer %d", i)
	}
	b := &d.Buffers[i]
	if b.URI == nil {
		if !g.glb || i != 0 || g.bin == nil {
			return nil, 0, corrupt("gltf: buffer %d without data", i)
		}
		return g.bin, g.binLen, nil
	}
	if data, ok := g.data[i]; ok {
		return bytes.NewReader(data), int64(len(data)), nil
	}
	uri := *b.URI
	k := strings.Index(uri, ";base64,")
	if !strings.HasPrefix(uri, "data:") || k < 0 {
		return nil, 0, unsupported("gltf: buffer %d is another file", i)
	}
	payload := uri[k+len(";base64,"):]
	if err := g.b.take(int64(base64.StdEncoding.DecodedLen(len(payload)))); err != nil {
		return nil, 0, err
	}
	data, err := base64.StdEncoding.DecodeString(payload)
	if err != nil {
		if data, err = base64.RawStdEncoding.DecodeString(payload); err != nil {
			return nil, 0, corrupt("gltf: buffer %d: bad base64", i)
		}
	}
	g.data[i] = data
	return bytes.NewReader(data), int64(len(data)), nil
}

// each reads the elements of v in blocks, through one shared buffer.
func (g *gltfReader) each(v view, fn func(b []byte) error) error {
	per := max(int64(len(g.buf))/v.stride, 1)
	for i := int64(0); i < v.count; i += per {
		k := min(per, v.count-i)
		if err := g.rec.step(); err != nil {
			return err
		}
		chunk := g.buf[:(k-1)*v.stride+v.elem]
		if err := readFull(v.src, chunk, v.off+i*v.stride); err != nil {
			return err
		}
		for j := range k {
			if err := fn(chunk[j*v.stride : j*v.stride+v.elem]); err != nil {
				return err
			}
		}
	}
	return nil
}

func (g *gltfReader) fill(pos, idx view, indexed bool, mode int64, w mat4) error {
	m := g.m
	base := int64(len(m.Positions) / 3)
	err := g.each(pos, func(b []byte) error {
		x := float64(math.Float32frombits(binary.LittleEndian.Uint32(b)))
		y := float64(math.Float32frombits(binary.LittleEndian.Uint32(b[4:])))
		z := float64(math.Float32frombits(binary.LittleEndian.Uint32(b[8:])))
		m.Positions = append(m.Positions,
			f32(w[0]*x+w[4]*y+w[8]*z+w[12]),
			f32(w[1]*x+w[5]*y+w[9]*z+w[13]),
			f32(w[2]*x+w[6]*y+w[10]*z+w[14]))
		return nil
	})
	if err != nil {
		return err
	}
	// One index at a time, through a small state: a list, a strip or a fan.
	var first, a, b int64
	k := int64(0)
	put := func(v int64) error {
		if v >= pos.count {
			return corrupt("gltf: index %d out of %d", v, pos.count)
		}
		switch {
		case k == 0:
			first, a = v, v
		case k == 1:
			b = v
		case mode == 4 && k%3 == 0:
			a = v
		case mode == 4 && k%3 == 1:
			b = v
		default:
			// The first pass counted these triangles: the appends stay
			// within the capacity, the data is only read here.
			p0 := a
			if mode == 6 {
				p0 = first
			}
			m.Indices = append(m.Indices, uint32(base+p0), uint32(base+b), uint32(base+v)) //nolint:gosec // verts ≤ MaxUint32
			if mode == 5 || mode == 6 {
				a, b = b, v
			}
		}
		k++
		return nil
	}
	if !indexed {
		for v := range pos.count {
			if err := put(v); err != nil {
				return err
			}
		}
		return nil
	}
	return g.each(idx, func(e []byte) error {
		switch idx.elem {
		case 1:
			return put(int64(e[0]))
		case 2:
			return put(int64(binary.LittleEndian.Uint16(e)))
		}
		return put(int64(binary.LittleEndian.Uint32(e)))
	})
}
