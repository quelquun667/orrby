// Package sysmem reads how much memory Orrby has, the machine's or, when
// lower, its container's (cgroup), and derives what depends on it: the soft
// limit of the Go runtime, and the memory and image size of the previews.
package sysmem

import (
	"bufio"
	"bytes"
	"os"
	"strconv"
	"strings"
)

const (
	mib = int64(1) << 20
	gib = int64(1) << 30
)

// The files Total reads.
var (
	meminfoPath  = "/proc/meminfo"
	cgroupPaths  = []string{"/sys/fs/cgroup/memory.max", "/sys/fs/cgroup/memory/memory.limit_in_bytes"}
	readFile     = os.ReadFile
	unlimitedMin = int64(1) << 60 // cgroup v1 says "no limit" with a huge number
)

// Total is the memory Orrby may use, in bytes: the machine's, or the
// container's when lower; 0 when neither can be read.
func Total() int64 {
	total := int64(0)
	if b, err := readFile(meminfoPath); err == nil {
		total = parseMeminfo(b)
	}
	for _, p := range cgroupPaths {
		b, err := readFile(p)
		if err != nil {
			continue
		}
		if lim := parseCgroup(b); lim > 0 && (total == 0 || lim < total) {
			total = lim
		}
		break
	}
	return total
}

// parseMeminfo reads MemTotal (in kB) of /proc/meminfo; 0 if absent.
func parseMeminfo(b []byte) int64 {
	sc := bufio.NewScanner(bytes.NewReader(b))
	for sc.Scan() {
		f := strings.Fields(sc.Text())
		if len(f) >= 2 && f[0] == "MemTotal:" {
			kb, err := strconv.ParseInt(f[1], 10, 64)
			if err != nil || kb <= 0 {
				return 0
			}
			return kb * 1024
		}
	}
	return 0
}

// parseCgroup reads a cgroup memory limit: "max" (v2) or a huge number
// (v1) is no limit, 0.
func parseCgroup(b []byte) int64 {
	s := strings.TrimSpace(string(b))
	n, err := strconv.ParseInt(s, 10, 64)
	if err != nil || n <= 0 || n >= unlimitedMin {
		return 0
	}
	return n
}

// GoLimit is the soft memory limit of the Go runtime (debug.SetMemoryLimit)
// for total bytes: three quarters, so the collector works harder before the
// machine or the container runs out; 0 when total is unknown.
func GoLimit(total int64) int64 {
	if total <= 0 {
		return 0
	}
	return total / 4 * 3
}

// PreviewMemory is the memory the preview workers together may use to
// decode images: a quarter of total, between 64 and 512 MiB; 512 MiB when
// total is unknown. 256 MiB on a machine of 1 GiB.
func PreviewMemory(total int64) int64 {
	if total <= 0 {
		return 512 * mib
	}
	return min(max(total/4, 64*mib), 512*mib)
}

// MaxPixels is the largest image the previews decode: 25 megapixels on a
// machine of 2 GiB or less, 50 above (and when total is unknown).
func MaxPixels(total int64) int64 {
	if total > 0 && total <= 2*gib {
		return 25_000_000
	}
	return 50_000_000
}

// MaxTriangles is the largest 3D model the previews draw: 1 000 000
// triangles on a machine of 2 GiB or less, 2 000 000 above (and when total
// is unknown).
func MaxTriangles(total int64) int {
	if total > 0 && total <= 2*gib {
		return 1_000_000
	}
	return 2_000_000
}
