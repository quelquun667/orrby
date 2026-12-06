package model3d

import (
	"bufio"
	"encoding/xml"
	"errors"
	"io"
	"math"
	"strconv"
	"strings"
)

const (
	ns3MF       = "http://schemas.microsoft.com/3dmanufacturing/core/2015/02"
	relModel    = "http://schemas.microsoft.com/3dmanufacturing/2013/01/3dmodel"
	maxRels     = 1 << 20  // _rels/.rels
	maxToken    = 64 << 10 // one XML token: encoding/xml has no bound of its own
	maxXMLDepth = 64
	maxObjects  = 100_000 // objects, components and build items, each
	maxInstance = 1_000_000
)

// affine is a 3MF transform, in its order: m00 m01 m02 m10 m11 m12 m20 m21
// m22 m30 m31 m32, for a row vector: p' = p·M.
type affine [12]float64

var identity = affine{1, 0, 0, 0, 1, 0, 0, 0, 1, 0, 0, 0}

// then is a followed by b.
func (a affine) then(b affine) affine {
	var r affine
	for i := range 4 {
		for j := range 3 {
			v := 0.0
			for k := range 3 {
				v += a[3*i+k] * b[3*k+j]
			}
			if i == 3 {
				v += b[9+j]
			}
			r[3*i+j] = v
		}
	}
	return r
}

func (a affine) apply(x, y, z float64) (float64, float64, float64) {
	return x*a[0] + y*a[3] + z*a[6] + a[9],
		x*a[1] + y*a[4] + z*a[7] + a[10],
		x*a[2] + y*a[5] + z*a[8] + a[11]
}

type object3 struct {
	verts []float32 // as in the file, Z-up
	tris  []uint32
	comps []ref3
	// filled by count
	state                byte // 0 new, 1 being counted, 2 counted
	height               int
	nTris, nVerts, nInst int64
}

type ref3 struct {
	id uint32
	m  affine
}

func read3MF(r *recorder, size int64, lim Limits) (*Mesh, error) {
	z, err := openZip(r, size, lim)
	if err != nil {
		return nil, err
	}
	target, err := modelPart(z)
	if err != nil {
		return nil, err
	}
	e, ok, err := z.find(target)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, corrupt("3mf: no part %q", target)
	}
	rd, err := z.open(e)
	if err != nil {
		return nil, err
	}
	b := newBudget(ThreeMF, size, lim)
	p := &parse3MF{objs: map[uint32]*object3{}, lim: lim, b: b, rec: r}
	if err := p.run(rd, z); err != nil {
		return nil, err
	}
	return p.expand()
}

// modelPart reads _rels/.rels for the target of the 3D model relationship.
func modelPart(z *zipDir) (string, error) {
	e, ok, err := z.find("_rels/.rels")
	if err != nil {
		return "", err
	}
	if !ok {
		return "", corrupt("3mf: no _rels/.rels")
	}
	rd, err := z.open(e)
	if err != nil {
		return "", err
	}
	data, err := io.ReadAll(io.LimitReader(rd, maxRels+1))
	if err != nil {
		return "", err
	}
	if len(data) > maxRels {
		return "", tooLarge("3mf: _rels/.rels larger than 1 MiB")
	}
	tl := newTokenLimit(strings.NewReader(string(data)))
	d := xml.NewDecoder(tl)
	d.Strict = true
	target, secure := "", false
	for {
		tok, err := tl.next(d)
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			if tl.hit {
				return "", err
			}
			return "", corrupt("3mf: _rels/.rels: %v", err)
		}
		s, ok := tok.(xml.StartElement)
		if !ok || s.Name.Local != "Relationship" {
			continue
		}
		typ := attr(s, "Type")
		switch {
		case typ == relModel && target == "":
			target = attr(s, "Target")
		case strings.HasSuffix(typ, "/keystore"):
			secure = true
		}
	}
	if secure {
		return "", unsupported("3mf: secure content")
	}
	if target == "" {
		return "", corrupt("3mf: no 3D model relationship")
	}
	return target, nil
}

func attr(s xml.StartElement, name string) string {
	for _, a := range s.Attr {
		if a.Name.Space == "" && a.Name.Local == name {
			return a.Value
		}
	}
	return ""
}

// tokenLimit bounds the bytes encoding/xml reads for one token: a token of a
// gigabyte would otherwise be buffered whole. It is an io.ByteReader, so the
// decoder reads it byte by byte, without a buffer of its own: what one token
// reads is that token, within a byte (the one the decoder reads ahead and
// keeps for the next). The viewer refuses the same tokens (XmlStream).
type tokenLimit struct {
	r    *bufio.Reader
	left int
	hit  bool
}

func newTokenLimit(r io.Reader) *tokenLimit { return &tokenLimit{r: bufio.NewReader(r)} }

func (t *tokenLimit) ReadByte() (byte, error) {
	if t.left <= 0 {
		t.hit = true
		return 0, errLongToken
	}
	t.left--
	return t.r.ReadByte()
}

func (t *tokenLimit) Read(p []byte) (int, error) {
	if t.left <= 0 {
		t.hit = true
		return 0, errLongToken
	}
	n, err := t.r.Read(p[:min(len(p), t.left)])
	t.left -= n
	return n, err
}

// errLongToken is a token of more than 64 KiB: corrupt, as a line of more
// than 64 KiB of the other text formats.
var errLongToken = corrupt("3mf: XML token longer than 64 KiB")

// next is the next token of d, at most maxToken bytes long.
func (t *tokenLimit) next(d *xml.Decoder) (xml.Token, error) {
	t.left = maxToken + 1 // the byte read ahead for this token by the last one
	tok, err := d.Token()
	if err != nil && t.hit {
		return nil, errLongToken
	}
	return tok, err
}

type parse3MF struct {
	objs        map[uint32]*object3
	items       []ref3
	nComps      int
	verts, tris int64
	dropped     int
	lim         Limits
	b           *budget
	m           *Mesh
	rec         *recorder // its steps: the tokens, the instances
}

func (p *parse3MF) run(rd io.Reader, z *zipDir) error {
	tl := newTokenLimit(rd)
	d := xml.NewDecoder(tl)
	d.Strict = true
	var cur *object3
	depth := 0
	tokens, maxTokens := int64(0), 16*int64(p.lim.MaxTriangles)+1<<20
	for {
		tok, err := tl.next(d)
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			switch {
			case tl.hit:
				return err
			case z.inflatedLeft <= 0:
				return errInflated
			}
			return corrupt("3mf: %v", err)
		}
		if err := p.rec.step(); err != nil {
			return err
		}
		if tokens++; tokens > maxTokens {
			return tooLarge("3mf: more than %d XML tokens", maxTokens)
		}
		switch t := tok.(type) {
		case xml.EndElement:
			depth--
			if t.Name.Space == ns3MF && t.Name.Local == "object" {
				cur = nil
			}
		case xml.StartElement:
			if depth++; depth > maxXMLDepth {
				return corrupt("3mf: XML deeper than %d", maxXMLDepth)
			}
			if t.Name.Space != ns3MF {
				continue
			}
			if err := p.element(t, &cur); err != nil {
				return err
			}
		}
	}
	return nil
}

func (p *parse3MF) element(t xml.StartElement, cur **object3) error {
	switch t.Name.Local {
	case "object":
		id, err := uintAttr(t, "id")
		if err != nil {
			return err
		}
		if p.objs[id] != nil {
			return corrupt("3mf: object %d twice", id)
		}
		if len(p.objs) >= maxObjects {
			return tooLarge("3mf: more than %d objects", maxObjects)
		}
		*cur = &object3{}
		p.objs[id] = *cur
	case "vertex":
		o := *cur
		if o == nil {
			return corrupt("3mf: vertex outside an object")
		}
		var v [3]float64
		for i, n := range [3]string{"x", "y", "z"} {
			x, err := number([]byte(attr(t, n)))
			if err != nil {
				return err
			}
			v[i] = x
		}
		if p.verts++; p.verts > 3*int64(p.lim.MaxTriangles) {
			return tooLarge("3mf: more than %d vertices", 3*p.lim.MaxTriangles)
		}
		if err := growF(&o.verts, 3, p.b); err != nil {
			return err
		}
		o.verts = append(o.verts, f32(v[0]), f32(v[1]), f32(v[2]))
	case "triangle":
		o := *cur
		if o == nil {
			return corrupt("3mf: triangle outside an object")
		}
		var v [3]uint32
		for i, n := range [3]string{"v1", "v2", "v3"} {
			x, err := uintAttr(t, n)
			if err != nil {
				return err
			}
			v[i] = x
		}
		if p.tris++; p.tris > int64(p.lim.MaxTriangles) {
			return tooLarge("3mf: more than %d triangles", p.lim.MaxTriangles)
		}
		if err := growU(&o.tris, 3, p.b); err != nil {
			return err
		}
		o.tris = append(o.tris, v[0], v[1], v[2])
	case "component", "item":
		if t.Name.Local == "component" && *cur == nil {
			return corrupt("3mf: component outside an object")
		}
		for _, a := range t.Attr {
			if a.Name.Space != "" && a.Name.Local == "path" {
				// Another model file (Production extension): not followed.
				p.dropped++
				return nil
			}
		}
		id, err := uintAttr(t, "objectid")
		if err != nil {
			return err
		}
		m, err := transform(attr(t, "transform"))
		if err != nil {
			return err
		}
		if p.nComps++; p.nComps > 2*maxObjects {
			return tooLarge("3mf: more than %d components and items", 2*maxObjects)
		}
		if t.Name.Local == "item" {
			p.items = append(p.items, ref3{id, m})
		} else {
			(*cur).comps = append((*cur).comps, ref3{id, m})
		}
	}
	return nil
}

// growF and growU make room for n more values, the new array charged to b
// first: the vertices of a 3MF are not counted before they are read.
func growF(s *[]float32, n int, b *budget) error {
	if len(*s)+n <= cap(*s) {
		return nil
	}
	c := max(2*cap(*s), 3<<10)
	if err := b.take(4 * int64(c)); err != nil {
		return err
	}
	g := make([]float32, len(*s), c)
	copy(g, *s)
	*s = g
	return nil
}

func growU(s *[]uint32, n int, b *budget) error {
	if len(*s)+n <= cap(*s) {
		return nil
	}
	c := max(2*cap(*s), 3<<10)
	if err := b.take(4 * int64(c)); err != nil {
		return err
	}
	g := make([]uint32, len(*s), c)
	copy(g, *s)
	*s = g
	return nil
}

func uintAttr(t xml.StartElement, name string) (uint32, error) {
	v, err := strconv.ParseUint(attr(t, name), 10, 32)
	if err != nil {
		return 0, corrupt("3mf: %s %q", name, attr(t, name))
	}
	return uint32(v), nil
}

func transform(s string) (affine, error) {
	if s == "" {
		return identity, nil
	}
	var m affine
	rest := []byte(s)
	for i := range m {
		var tok []byte
		tok, rest = field(rest)
		v, err := number(tok)
		if err != nil || len(tok) == 0 {
			return m, corrupt("3mf: bad transform")
		}
		m[i] = v
	}
	if tok, _ := field(rest); len(tok) != 0 {
		return m, corrupt("3mf: bad transform")
	}
	return m, nil
}

// sat adds counts that a deep tree of components could overflow.
func sat(a, b int64) int64 { return min(a+b, 1<<40) }

// count fills the totals of o and checks its tree: a cycle, a depth beyond
// MaxDepth or an unknown object is corrupt.
func (p *parse3MF) count(o *object3, depth int) error {
	switch {
	case o.state == 1:
		return corrupt("3mf: components in a cycle")
	case o.state == 2:
		return nil
	case depth > p.lim.MaxDepth:
		return corrupt("3mf: components deeper than %d", p.lim.MaxDepth)
	}
	o.state = 1
	nv := int64(len(o.verts) / 3)
	for _, i := range o.tris {
		if int64(i) >= nv {
			return corrupt("3mf: vertex index %d out of range", i)
		}
	}
	o.nTris, o.nInst = int64(len(o.tris)/3), 1
	if o.nTris > 0 {
		o.nVerts = nv
	}
	for _, c := range o.comps {
		k := p.objs[c.id]
		if k == nil {
			return corrupt("3mf: unknown object %d", c.id)
		}
		if err := p.count(k, depth+1); err != nil {
			return err
		}
		o.nTris, o.nVerts, o.nInst = sat(o.nTris, k.nTris), sat(o.nVerts, k.nVerts), sat(o.nInst, k.nInst)
		o.height = max(o.height, k.height+1)
	}
	if o.height > p.lim.MaxDepth {
		return corrupt("3mf: components deeper than %d", p.lim.MaxDepth)
	}
	o.state = 2
	return nil
}

func (p *parse3MF) expand() (*Mesh, error) {
	var tris, verts, inst int64
	for _, it := range p.items {
		o := p.objs[it.id]
		if o == nil {
			return nil, corrupt("3mf: unknown object %d", it.id)
		}
		if err := p.count(o, 0); err != nil {
			return nil, err
		}
		tris, verts, inst = sat(tris, o.nTris), sat(verts, o.nVerts), sat(inst, o.nInst)
	}
	switch {
	case tris > int64(p.lim.MaxTriangles):
		return nil, tooLarge("3mf: %d triangles with instances", tris)
	case inst > maxInstance || verts > math.MaxUint32:
		return nil, tooLarge("3mf: %d instances, %d vertices", inst, verts)
	case tris == 0:
		return nil, corrupt("3mf: no triangle to build")
	}
	if err := p.b.take(12*verts + 12*tris); err != nil {
		return nil, err
	}
	p.m = &Mesh{Positions: make([]float32, 0, 3*verts), Indices: make([]uint32, 0, 3*tris), Dropped: p.dropped}
	for _, it := range p.items {
		if err := p.emit(p.objs[it.id], it.m); err != nil {
			return nil, err
		}
	}
	return p.m.finish()
}

func (p *parse3MF) emit(o *object3, m affine) error {
	if err := p.rec.step(); err != nil {
		return err
	}
	if len(o.tris) > 0 {
		base := uint32(len(p.m.Positions) / 3) //nolint:gosec // verts ≤ MaxUint32, checked
		for v := 0; v+2 < len(o.verts); v += 3 {
			x, y, z := m.apply(float64(o.verts[v]), float64(o.verts[v+1]), float64(o.verts[v+2]))
			p.m.Positions = zUp(p.m.Positions, x, y, z)
		}
		for _, i := range o.tris {
			p.m.Indices = append(p.m.Indices, base+i)
		}
	}
	for _, c := range o.comps {
		if err := p.emit(p.objs[c.id], c.m.then(m)); err != nil {
			return err
		}
	}
	return nil
}
