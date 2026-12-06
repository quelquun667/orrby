package model3d

import (
	"archive/zip"
	"bytes"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/quelquun667/orrby/internal/model3d/samples"
)

// fuzzLimits are small, so that a run explores more files; MemoryNeed
// follows them.
var fuzzLimits = Limits{MaxTriangles: 1 << 16, MaxInflated: 16 << 20, MaxJSON: 1 << 20, MaxZipEntries: 256, MaxDepth: 16}

// slowRead is the longest a reader may take on one input under fuzzLimits:
// Go's fuzzing has no time limit per input, so a reader that stalls would
// only lower the rate. The race detector slows every step down.
func slowRead() time.Duration {
	if raceEnabled {
		return 20 * time.Second
	}
	return 2 * time.Second
}

// timedRead is Read, failing t when it takes longer than slowRead.
func timedRead(t *testing.T, data []byte, f Format) (*Mesh, error) {
	t.Helper()
	start := time.Now()
	m, err := Read(bytes.NewReader(data), int64(len(data)), f, fuzzLimits)
	if d := time.Since(start); d > slowRead() {
		t.Fatalf("format %d: an input of %d bytes read in %v", f, len(data), d)
	}
	return m, err
}

// fuzzRead checks the properties of every reader: no panic, an error among
// the three of the package, a coherent Mesh, and allocations under
// MemoryNeed.
func fuzzRead(f *testing.F, formats ...Format) {
	f.Fuzz(func(t *testing.T, data []byte) {
		for _, ft := range formats {
			var before, after runtime.MemStats
			runtime.ReadMemStats(&before)
			m, err := timedRead(t, data, ft)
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

// FuzzRead3MFModel fuzzes the model part of a 3MF inside a valid zip: a
// mutated zip rarely gets past its own checks to the XML.
func FuzzRead3MFModel(f *testing.F) {
	for _, s := range []string{
		`<model xmlns="` + ns3MF + `"><resources>` + tri3MF + `</resources><build><item objectid="1"/></build></model>`,
		`<model xmlns="` + ns3MF + `" xmlns:p="urn:p"><resources>` + tri3MF +
			`<object id="2"><components><component objectid="1" transform="1 0 0 0 1 0 0 0 1 0 0 5"/>` +
			`<component objectid="2" p:path="/x.model"/></components></object></resources>` +
			`<build><item objectid="2" transform="2 0 0 0 2 0 0 0 2 1 1 1"/></build></model>`,
	} {
		f.Add([]byte(s))
	}
	rels := `<Relationships xmlns="r"><Relationship Target="/3D/3dmodel.model" Type="` + relModel + `"/></Relationships>`
	f.Fuzz(func(t *testing.T, model []byte) {
		var buf bytes.Buffer
		w := zip.NewWriter(&buf)
		for _, p := range [][2][]byte{{[]byte("_rels/.rels"), []byte(rels)}, {[]byte("3D/3dmodel.model"), model}} {
			e, err := w.Create(string(p[0]))
			if err != nil {
				t.Fatal(err)
			}
			if _, err := e.Write(p[1]); err != nil {
				t.Fatal(err)
			}
		}
		if err := w.Close(); err != nil {
			t.Fatal(err)
		}
		data := buf.Bytes()
		var before, after runtime.MemStats
		runtime.ReadMemStats(&before)
		m, err := timedRead(t, data, ThreeMF)
		runtime.ReadMemStats(&after)
		need := MemoryNeed(ThreeMF, int64(len(data)), fuzzLimits)
		if used := int64(after.TotalAlloc - before.TotalAlloc); used > allowed(need) { //nolint:gosec // small
			t.Fatalf("allocates %d, MemoryNeed says %d", used, need)
		}
		if err != nil {
			if !errors.Is(err, ErrCorrupt) && !errors.Is(err, ErrTooLarge) && !errors.Is(err, ErrUnsupported) {
				t.Fatalf("error %v", err)
			}
			return
		}
		checkMesh(t, m, fuzzLimits)
	})
}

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
