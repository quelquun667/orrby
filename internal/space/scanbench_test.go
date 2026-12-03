//go:build unix

package space

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// TestScanTimeOfALargeTree measures a first full scan of ORRBY_SCAN_NODES
// files (100 per folder) on a real disk and a real database, and prints its
// wall time and processor time. It only runs when the variable is set: it
// is a measure, not a check (the triggers on nodes of v0.2 must cost at
// most 30 % on 100,000 files, issue #112). Run it on both trees, the same
// way, in turns:
//
//	ORRBY_SCAN_NODES=100000 go test ./internal/space -run TestScanTimeOfALargeTree -count=1 -v
func TestScanTimeOfALargeTree(t *testing.T) {
	s := os.Getenv("ORRBY_SCAN_NODES")
	if s == "" {
		t.Skip("set ORRBY_SCAN_NODES to measure")
	}
	n, err := strconv.Atoi(s)
	if err != nil || n < 1 {
		t.Fatalf("ORRBY_SCAN_NODES=%q: want a positive number", s)
	}
	f := newMountFixture(t)
	// To find what a trigger costs: ORRBY_SCAN_DROP_TRIGGERS="a b" drops
	// those triggers before the scan.
	for _, name := range strings.Fields(os.Getenv("ORRBY_SCAN_DROP_TRIGGERS")) {
		if _, err := f.db.ExecContext(f.ctx, `DROP TRIGGER `+name); err != nil { //nolint:gosec // G701: trigger names given by whoever runs the measure
			t.Fatal(err)
		}
	}
	for i := range n {
		dir := filepath.Join(f.root, fmt.Sprintf("Dossier %04d", i/100))
		if i%100 == 0 {
			if err := os.Mkdir(dir, 0o750); err != nil {
				t.Fatal(err)
			}
		}
		if err := os.WriteFile(filepath.Join(dir, fmt.Sprintf("Été %06d.txt", i)), nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	start, cpu := time.Now(), cpuTime(t)
	if err := f.sc.Run(f.ctx); err != nil {
		t.Fatal(err)
	}
	took, cpuTook := time.Since(start), cpuTime(t)-cpu
	got, err := f.q.MountIndexCount(f.ctx, f.spaceID)
	if err != nil {
		t.Fatal(err)
	}
	if want := int64(n + (n+99)/100); got != want {
		t.Fatalf("indexed %d items, want %d", got, want)
	}
	t.Logf("first scan of %d files in %d folders: %v, processor time %v", n, (n+99)/100, took, cpuTook)
}

// cpuTime is the processor time this process used so far: less shaken
// than the wall time by the other programs of a busy machine.
func cpuTime(t *testing.T) time.Duration {
	t.Helper()
	var ru syscall.Rusage
	if err := syscall.Getrusage(syscall.RUSAGE_SELF, &ru); err != nil {
		t.Fatal(err)
	}
	return time.Duration(ru.Utime.Nano() + ru.Stime.Nano())
}
