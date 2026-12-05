package model3d

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"errors"
	"flag"
	"math"
	"testing"

	"github.com/quelquun667/orrby/internal/model3d/samples"
)

var update = flag.Bool("update", false, "rewrite the golden images and the fuzz corpus (never in CI)")

// sample builds the named sample of package samples.
func sample(t testing.TB, name string) []byte {
	t.Helper()
	for _, s := range samples.List() {
		if s.Name == name {
			data, err := s.Make()
			if err != nil {
				t.Fatalf("%s: %v", name, err)
			}
			return data
		}
	}
	t.Fatalf("no sample %s", name)
	return nil
}

func read(data []byte, f Format, lim Limits) (*Mesh, error) {
	return Read(bytes.NewReader(data), int64(len(data)), f, lim)
}

func mustRead(t *testing.T, data []byte, f Format, lim Limits) *Mesh {
	t.Helper()
	m, err := read(data, f, lim)
	if err != nil {
		t.Fatalf("Read: %v", err)
	}
	return m
}

func wantErr(t *testing.T, err, want error) {
	t.Helper()
	if !errors.Is(err, want) {
		t.Fatalf("got %v, want %v", err, want)
	}
}

func near(a, b float64) bool { return math.Abs(a-b) <= 1e-5*max(1, math.Abs(a), math.Abs(b)) }

func wantBox(t *testing.T, m *Mesh, lo, hi [3]float64) {
	t.Helper()
	b, err := m.Bounds()
	if err != nil {
		t.Fatal(err)
	}
	for k := range 3 {
		if !near(b.Min[k], lo[k]) || !near(b.Max[k], hi[k]) {
			t.Fatalf("box %v, want %v %v", b, lo, hi)
		}
	}
}

// glbOf packs a glTF document and a BIN chunk, as package samples does.
func glbOf(t testing.TB, doc any, bin []byte) []byte {
	t.Helper()
	js, err := json.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	for len(js)%4 != 0 {
		js = append(js, ' ')
	}
	for len(bin)%4 != 0 {
		bin = append(bin, 0)
	}
	out := []byte("glTF")
	out = binary.LittleEndian.AppendUint32(out, 2)
	out = binary.LittleEndian.AppendUint32(out, uint32(12+8+len(js)+8+len(bin))) //nolint:gosec // small
	out = binary.LittleEndian.AppendUint32(out, uint32(len(js)))                 //nolint:gosec // small
	out = append(append(out, "JSON"...), js...)
	out = binary.LittleEndian.AppendUint32(out, uint32(len(bin))) //nolint:gosec // small
	return append(append(out, "BIN\x00"...), bin...)
}

// triangleDoc is a glTF of one triangle (or a strip, a fan) of n vertices
// along X, with the given primitive and node fields merged in.
func triangleDoc(n int, prim, node map[string]any) (map[string]any, []byte) {
	var bin []byte
	for i := range n {
		for _, v := range []float32{float32(i), float32(i % 2), 0} {
			bin = binary.LittleEndian.AppendUint32(bin, math.Float32bits(v))
		}
	}
	p := map[string]any{"attributes": map[string]any{"POSITION": 0}}
	for k, v := range prim {
		p[k] = v
	}
	nd := map[string]any{"mesh": 0}
	for k, v := range node {
		nd[k] = v
	}
	return map[string]any{
		"asset":       map[string]any{"version": "2.0"},
		"nodes":       []any{nd},
		"meshes":      []any{map[string]any{"primitives": []any{p}}},
		"buffers":     []any{map[string]any{"byteLength": len(bin)}},
		"bufferViews": []any{map[string]any{"buffer": 0, "byteLength": len(bin)}},
		"accessors":   []any{map[string]any{"bufferView": 0, "componentType": 5126, "count": n, "type": "VEC3"}},
	}, bin
}
