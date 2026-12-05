package model3d

import (
	"bytes"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/quelquun667/orrby/internal/model3d/samples"
)

// fuzzLimits are small, so that a run explores more files; MemoryNeed
// follows them.
var fuzzLimits = Limits{MaxTriangles: 1 << 16, MaxInflated: 16 << 20, MaxJSON: 1 << 20, MaxZipEntries: 256, MaxDepth: 16}

// fuzzRead checks the properties of every reader: no panic, an error among
// the three of the package, a coherent Mesh, and allocations under
// MemoryNeed.
func fuzzRead(f *testing.F, formats ...Format) {
	f.Fuzz(func(t *testing.T, data []byte) {
		for _, ft := range formats {
			var before, after runtime.MemStats
			runtime.ReadMemStats(&before)
			m, err := Read(bytes.NewReader(data), int64(len(data)), ft, fuzzLimits)
			runtime.ReadMemStats(&after)
			need := MemoryNeed(ft, int64(len(data)), fuzzLimits)
			if used := int64(after.TotalAlloc - before.TotalAlloc); used > allowed(need) { //nolint:gosec // small
				t.Fatalf("format %d: allocates %d, MemoryNeed says %d", ft, used, need)
			}
			if err != nil {
				if !errors.Is(err, ErrCorrupt) && !errors.Is(err, ErrTooLarge) && !errors.Is(err, ErrUnsupported) {
					t.Fatalf("format %d: error %v", ft, err)
				}
				continue
			}
			checkMesh(t, m, fuzzLimits)
		}
	})
}

func checkMesh(t *testing.T, m *Mesh, lim Limits) {
	t.Helper()
	n := uint32(len(m.Positions) / 3) //nolint:gosec // bounded by the limits
	if len(m.Positions)%3 != 0 || len(m.Indices)%3 != 0 || m.Triangles() == 0 || m.Triangles() > lim.MaxTriangles {
		t.Fatalf("mesh of %d positions, %d indices", len(m.Positions), len(m.Indices))
	}
	for _, i := range m.Indices {
		if i >= n {
			t.Fatalf("index %d of %d vertices", i, n)
		}
		for k := range 3 {
			if v := float64(m.Positions[3*i+uint32(k)]); math.IsNaN(v) || math.IsInf(v, 0) {
				t.Fatalf("vertex %d not finite", i)
			}
		}
	}
	if _, err := m.Bounds(); err != nil {
		t.Fatal(err)
	}
}

func FuzzReadSTL(f *testing.F) { fuzzRead(f, STL) }
func FuzzReadOBJ(f *testing.F) { fuzzRead(f, OBJ) }
func FuzzRead3MF(f *testing.F) { fuzzRead(f, ThreeMF) }
func FuzzReadGLB(f *testing.F) { fuzzRead(f, GLB, GLTF) }

// TestFuzzCorpus writes testdata/fuzz/<Fuzz…>/ from the samples and the
// traps, with -update. Its files are the seed corpus every `go test` runs.
func TestFuzzCorpus(t *testing.T) {
	if !*update {
		t.Skip("-update writes the corpus")
	}
	target := map[string]string{".stl": "FuzzReadSTL", ".obj": "FuzzReadOBJ", ".3mf": "FuzzRead3MF", ".glb": "FuzzReadGLB", ".gltf": "FuzzReadGLB"}
	for _, s := range samples.List() {
		name, ok := target[filepath.Ext(s.Name)]
		if !ok || s.Large {
			continue
		}
		data, err := s.Make()
		if err != nil {
			t.Fatal(err)
		}
		if len(data) > 64<<10 {
			continue
		}
		dir := filepath.Join("testdata", "fuzz", name)
		if err := os.MkdirAll(dir, 0o750); err != nil {
			t.Fatal(err)
		}
		file := filepath.Join(dir, strings.ReplaceAll(s.Name, "/", "-"))
		if err := os.WriteFile(file, fmt.Appendf(nil, "go test fuzz v1\n[]byte(%q)\n", data), 0o600); err != nil {
			t.Fatal(err)
		}
	}
}
