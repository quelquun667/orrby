package model3d

import (
	"bytes"
	"runtime"
	"runtime/debug"
	"testing"
)

func TestMemoryNeed(t *testing.T) {
	lim := DefaultLimits
	cap := int64(48 * lim.MaxTriangles)
	for _, c := range []struct {
		f    Format
		size int64
		want int64
	}{
		{STL, 1 << 20, fixedBytes + 1<<20},
		{STL, 1 << 40, fixedBytes + cap},
		{OBJ, 1 << 20, fixedBytes + 6<<20},
		{GLB, 1 << 20, fixedBytes + 3<<20},
		{GLTF, 1 << 20, fixedBytes + 4<<20},
		{ThreeMF, 1 << 10, fixedBytes + cap},
		{STL, 1 << 62, fixedBytes + cap},
		{STL, -1, fixedBytes},
	} {
		if got := MemoryNeed(c.f, c.size, lim); got != c.want {
			t.Errorf("%v of %d: %d, want %d", c.f, c.size, got, c.want)
		}
	}
	// The million-triangle sphere needs more than a small machine's
	// 64 MiB budget: its thumbnail fails there as too large.
	if n := MemoryNeed(STL, 84+50*998_000, lim); n <= 64<<20 {
		t.Errorf("sphere-1M: %d", n)
	}
}

// measure is what Read, Frame and Render allocate for data, at 2 048
// pixels, the size of a thumbnail.
func measure(t *testing.T, data []byte, f Format) (used, need int64) {
	t.Helper()
	defer debug.SetGCPercent(debug.SetGCPercent(-1))
	runtime.GC()
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	m, err := Read(bytes.NewReader(data), int64(len(data)), f, DefaultLimits)
	if err != nil {
		t.Fatal(err)
	}
	b, err := m.Bounds()
	if err != nil {
		t.Fatal(err)
	}
	cam, err := Frame(b, 2048, 0.08)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Render(t.Context(), m, cam, DefaultStyle); err != nil {
		t.Fatal(err)
	}
	runtime.ReadMemStats(&after)
	return int64(after.TotalAlloc - before.TotalAlloc), MemoryNeed(f, int64(len(data)), DefaultLimits) //nolint:gosec // a few hundred MB
}

func allowed(need int64) int64 {
	if raceEnabled {
		return need*115/100 + 6<<20
	}
	return need
}

// Everything Read and Render allocate stays under MemoryNeed, garbage
// included (the collector is off), for the heaviest sample of each format.
func TestMemoryNeedCoversReading(t *testing.T) {
	for _, c := range []struct {
		file string
		f    Format
	}{{"sphere.stl", STL}, {"sphere-bin.stl", STL}, {"sphere.obj", OBJ}, {"sphere.3mf", ThreeMF},
		{"sphere.glb", GLB}, {"sphere.gltf", GLTF}} {
		used, need := measure(t, sample(t, c.file), c.f)
		if used > allowed(need) {
			t.Errorf("%s: allocates %d, MemoryNeed says %d", c.file, used, need)
		}
		t.Logf("%s: %d of %d", c.file, used, need)
	}
}

func TestMemoryNeedCoversMillionTriangles(t *testing.T) {
	if testing.Short() {
		t.Skip("reads a million triangles")
	}
	used, need := measure(t, sample(t, "sphere-1M.stl"), STL)
	if used > allowed(need) {
		t.Errorf("sphere-1M.stl: allocates %d, MemoryNeed says %d", used, need)
	}
	t.Logf("sphere-1M.stl: %d of %d", used, need)
}
