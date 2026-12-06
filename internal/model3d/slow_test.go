package model3d

import (
	"archive/zip"
	"bytes"
	"compress/flate"
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"testing"
	"time"
)

// sharedPrimitives is a .gltf whose scene visits 2^depth − 1 nodes, each
// holding the same mesh of prims points primitives (left out), next to one
// triangle: every node is shared at every level.
func sharedPrimitives(depth, prims int) []byte {
	nodes := []string{`{"mesh":1}`}
	for i := 1; i <= depth; i++ {
		if i == depth {
			nodes = append(nodes, `{"mesh":0}`)
		} else {
			nodes = append(nodes, fmt.Sprintf(`{"mesh":0,"children":[%d,%d]}`, i+1, i+1))
		}
	}
	points := strings.TrimSuffix(strings.Repeat(`{"mode":0,"attributes":{}},`, prims), ",")
	return []byte(`{"asset":{"version":"2.0"},"scene":0,"scenes":[{"nodes":[0,1]}],"nodes":[` + strings.Join(nodes, ",") +
		`],"meshes":[{"primitives":[` + points + `]},{"primitives":[{"attributes":{"POSITION":0}}]}],` +
		`"accessors":[{"bufferView":0,"componentType":5126,"count":3,"type":"VEC3"}],` +
		`"bufferViews":[{"buffer":0,"byteLength":36}],"buffers":[{"byteLength":36,` +
		`"uri":"data:application/octet-stream;base64,AAAAAAAAAAAAAAAAAACAPwAAAAAAAAAAAAAAAAAAgD8AAAAA"}]}`)
}

// A node visit costs the same whatever the number of primitives of its
// mesh: 524 287 visits of 3 000 primitives each took 12 s, the 1.5 billion
// primitive instances of two passes. Under the limit of primitive instances
// (45 000 here, of 100 000), the mesh is worked out once, whatever the visits.
func TestReadSharedPrimitivesIsFast(t *testing.T) {
	data := sharedPrimitives(4, 3000)
	start := time.Now()
	m, err := Read(bytes.NewReader(data), int64(len(data)), GLTF, DefaultLimits)
	d := time.Since(start)
	if err != nil {
		t.Fatal(err)
	}
	if m.Triangles() != 1 || m.Dropped != (1<<4-1)*3000 {
		t.Fatalf("%d triangles, %d dropped", m.Triangles(), m.Dropped)
	}
	if d > slowRead() {
		t.Fatalf("%d bytes read in %v", len(data), d)
	}
}

// The file that took 17 s (19 levels of shared nodes, 3 000 primitives
// each) is over the limit of primitive instances: refused at once, without
// a walk of its 524 287 visits.
func TestReadSharedPrimitivesIsTooLarge(t *testing.T) {
	data := sharedPrimitives(19, 3000)
	start := time.Now()
	_, err := Read(bytes.NewReader(data), int64(len(data)), GLTF, DefaultLimits)
	if !errors.Is(err, ErrTooLarge) {
		t.Fatalf("error %v", err)
	}
	if d := time.Since(start); d > slowRead() {
		t.Fatalf("refused after %v", d)
	}
}

// The primitive instances are counted per visit, the ones left out too:
// maxPrimInstances is allowed, one more is not.
func TestReadPrimitiveInstancesLimit(t *testing.T) {
	for _, c := range []struct {
		big, small int
		ok         bool
	}{{big: 200, ok: true}, {big: 200, small: 1}, {big: 199, small: 500, ok: true}, {big: 199, small: 501}} {
		data := primInstances(c.big, c.small)
		m, err := Read(bytes.NewReader(data), int64(len(data)), GLTF, DefaultLimits)
		switch {
		case c.ok && (err != nil || m.Triangles() != c.big+c.small):
			t.Errorf("%d+%d: %v", c.big, c.small, err)
		case !c.ok && !errors.Is(err, ErrTooLarge):
			t.Errorf("%d+%d: error %v, want too large", c.big, c.small, err)
		}
	}
}

// attributeBomb is a 3MF whose model part holds n bytes of empty elements
// of a thousand attributes each, around one triangle: a few megabytes
// that encoding/xml decodes at about 30 ns a byte.
func attributeBomb(t *testing.T, n int) []byte {
	t.Helper()
	var out bytes.Buffer
	w := zip.NewWriter(&out)
	w.RegisterCompressor(zip.Deflate, func(o io.Writer) (io.WriteCloser, error) { return flate.NewWriter(o, flate.BestSpeed) })
	chunk := []byte(strings.Repeat(`<a `+strings.Repeat(`b="" `, 1000)+`/>`, 200))
	for _, p := range []struct {
		name  string
		parts [][]byte
	}{
		{"_rels/.rels", [][]byte{[]byte(`<Relationships xmlns="r"><Relationship Target="/3D/3dmodel.model" Type="` + relModel + `"/></Relationships>`)}},
		{"3D/3dmodel.model", [][]byte{[]byte(`<model xmlns="` + ns3MF + `"><resources>` + tri3MF + `</resources>`)}},
	} {
		e, err := w.Create(p.name)
		if err != nil {
			t.Fatal(err)
		}
		for _, b := range p.parts {
			if _, err := e.Write(b); err != nil {
				t.Fatal(err)
			}
		}
		if p.name != "3D/3dmodel.model" {
			continue
		}
		for written := 0; written < n; written += len(chunk) {
			if _, err := e.Write(chunk); err != nil {
				t.Fatal(err)
			}
		}
		if _, err := e.Write([]byte(`<build><item objectid="1"/></build></model>`)); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return out.Bytes()
}

// ReadContext gives up on a file that takes long once its context is
// done: a thumbnail given up on no longer burns the processor.
func TestReadContextStops(t *testing.T) {
	data := attributeBomb(t, 128<<20)
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	start := time.Now()
	_, err := ReadContext(ctx, bytes.NewReader(data), int64(len(data)), ThreeMF, DefaultLimits)
	d := time.Since(start)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("error %v after %v", err, d)
	}
	if d > time.Second {
		t.Fatalf("stopped after %v", d)
	}
}

// A context done before the read stops it at once, whatever the format,
// and the error is the context's, not a corrupt file.
func TestReadContextCancelled(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	for _, c := range []struct {
		f    Format
		data []byte
	}{
		{GLTF, sharedPrimitives(4, 2)},
		{ThreeMF, attributeBomb(t, 1)},
	} {
		_, err := ReadContext(ctx, bytes.NewReader(c.data), int64(len(c.data)), c.f, DefaultLimits)
		if !errors.Is(err, context.Canceled) || errors.Is(err, ErrCorrupt) {
			t.Fatalf("format %d: error %v", c.f, err)
		}
	}
}
