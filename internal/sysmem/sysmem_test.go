package sysmem

import (
	"os"
	"testing"
)

func fakeFiles(t *testing.T, files map[string]string) {
	t.Helper()
	old := readFile
	readFile = func(p string) ([]byte, error) {
		if s, ok := files[p]; ok {
			return []byte(s), nil
		}
		return nil, os.ErrNotExist
	}
	t.Cleanup(func() { readFile = old })
}

const meminfo4G = "MemTotal:        4194304 kB\nMemFree:          100000 kB\n"

// The container's limit wins when lower than the machine; "max", the v1
// "no limit" number, or a limit above the machine leave the machine's.
func TestTotal(t *testing.T) {
	v1, v2 := cgroupPaths[1], cgroupPaths[0]
	for _, c := range []struct {
		name  string
		files map[string]string
		want  int64
	}{
		{"machine only", map[string]string{meminfoPath: meminfo4G}, 4 * gib},
		{"cgroup v2 lower", map[string]string{meminfoPath: meminfo4G, v2: "1073741824\n"}, gib},
		{"cgroup v2 max", map[string]string{meminfoPath: meminfo4G, v2: "max\n"}, 4 * gib},
		{"cgroup v2 higher", map[string]string{meminfoPath: meminfo4G, v2: "17179869184\n"}, 4 * gib},
		{"cgroup v1 unlimited", map[string]string{meminfoPath: meminfo4G, v1: "9223372036854771712\n"}, 4 * gib},
		{"cgroup v1 lower", map[string]string{meminfoPath: meminfo4G, v1: "536870912"}, 512 * mib},
		{"v2 before v1", map[string]string{meminfoPath: meminfo4G, v2: "max", v1: "536870912"}, 4 * gib},
		{"cgroup without meminfo", map[string]string{v2: "1073741824"}, gib},
		{"nothing", nil, 0},
		{"garbage", map[string]string{meminfoPath: "MemTotal: lots kB", v2: "-1"}, 0},
	} {
		fakeFiles(t, c.files)
		if got := Total(); got != c.want {
			t.Errorf("%s: Total() = %d, want %d", c.name, got, c.want)
		}
	}
}

// Each threshold, on both sides.
func TestDerived(t *testing.T) {
	for _, c := range []struct {
		total, preview, pixels, golimit int64
	}{
		{0, 512 * mib, 50_000_000, 0},
		{256 * mib, 64 * mib, 25_000_000, 192 * mib},
		{gib, 256 * mib, 25_000_000, 768 * mib},
		{2 * gib, 512 * mib, 25_000_000, 1536 * mib},
		{2*gib + 1, 512 * mib, 50_000_000, (2*gib + 1) / 4 * 3},
		{64 * gib, 512 * mib, 50_000_000, 48 * gib},
	} {
		if got := PreviewMemory(c.total); got != c.preview {
			t.Errorf("PreviewMemory(%d) = %d, want %d", c.total, got, c.preview)
		}
		if got := MaxPixels(c.total); got != c.pixels {
			t.Errorf("MaxPixels(%d) = %d, want %d", c.total, got, c.pixels)
		}
		if got := GoLimit(c.total); got != c.golimit {
			t.Errorf("GoLimit(%d) = %d, want %d", c.total, got, c.golimit)
		}
	}
}
