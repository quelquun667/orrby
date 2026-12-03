package api

import (
	"errors"
	"testing"
	"time"
)

// A statfs already past the disk timeout is not waited for again: each new
// home page would otherwise take the timeout longer while it hangs.
func TestStatDiskLateIsNotWaitedAgain(t *testing.T) {
	f := newFilesTest(t)
	release := make(chan struct{})
	t.Cleanup(func() { close(release) })
	f.srv.diskStats = func(string) (uint64, uint64, error) {
		<-release
		return 100 * gib, 30 * gib, nil
	}
	if f.srv.dataDir == "" {
		f.srv.dataDir = t.TempDir()
	}
	f.srv.diskTimeout = 200 * time.Millisecond
	if _, _, err := f.srv.statDisk(t.Context()); !errors.Is(err, errDiskSlow) {
		t.Fatalf("first: err = %v, want errDiskSlow", err)
	}
	start := time.Now()
	if _, _, err := f.srv.statDisk(t.Context()); !errors.Is(err, errDiskSlow) {
		t.Errorf("second: err = %v, want errDiskSlow", err)
	}
	if d := time.Since(start); d >= 100*time.Millisecond {
		t.Errorf("second call waited %v for a statfs already late", d)
	}
}
