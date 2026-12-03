package space

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"testing"
	"time"
)

func vmHWM() string {
	b, _ := os.ReadFile("/proc/self/status")
	for _, l := range strings.Split(string(b), "\n") {
		if strings.HasPrefix(l, "VmHWM") || strings.HasPrefix(l, "VmRSS") {
			fmt.Print(l, "  ")
		}
	}
	return ""
}

func TestTrialTenThousand(t *testing.T) {
	if os.Getenv("ORRBY_TRIAL") == "" {
		t.Skip("trial only")
	}
	f := newMountFixture(t)
	for i := 0; i < 10; i++ {
		for j := 0; j < 10; j++ {
			dir := f.abs(fmt.Sprintf("y%d/m%02d", 2015+i, j))
			must(t, os.MkdirAll(dir, 0o750))
			for k := 0; k < 100; k++ {
				must(t, os.WriteFile(fmt.Sprintf("%s/IMG_%04d.jpg", dir, k), []byte(strings.Repeat("x", 100+k)), 0o600))
			}
		}
	}
	runtime.GC()
	var m0, m1 runtime.MemStats
	runtime.ReadMemStats(&m0)
	vmHWM()
	fmt.Println("before")
	start := time.Now()
	f.full()
	first := time.Since(start)
	runtime.ReadMemStats(&m1)
	vmHWM()
	fmt.Println("after first scan")
	p := f.sc.Progress()
	fmt.Printf("first scan: %s, files %d dirs %d, index %d, heap now %d MiB, allocated during %d MiB\n",
		first, p.Files, p.Dirs, f.count(), m1.HeapAlloc>>20, (m1.TotalAlloc-m0.TotalAlloc)>>20)
	start = time.Now()
	f.full()
	fmt.Printf("rescan, nothing changed: %s\n", time.Since(start))

	m := NewManager(ManagerConfig{DB: f.db, MountsDir: f.mounts, DataDir: f.data})
	ctx, cancel := context.WithCancel(f.ctx)
	defer cancel()
	go func() { _ = m.Start(ctx) }()
	waitFor(t, time.Minute, "ready", func() bool {
		st, _ := m.Status(f.spaceID)
		return st.Progress.State == StateReady && st.Watch == WatchOn
	})
	st, _ := m.Status(f.spaceID)
	fmt.Printf("watching %d folders\n", st.Watches)
	sh := func(cmd string) {
		out, err := exec.CommandContext(ctx, "sh", "-c", cmd).CombinedOutput() //nolint:gosec // the trial's own commands
		if err != nil {
			t.Fatalf("%s: %v %s", cmd, err, out)
		}
	}
	mod := f.mustNode("y2020/m05/IMG_0010.jpg")
	ren := f.mustNode("y2020/m05/IMG_0011.jpg")
	r := f.root
	sh("echo >> " + r + "/y2020/m05/IMG_0010.jpg")
	fmt.Printf("modified: %s\n", waitFor(t, 30*time.Second, "modified", func() bool {
		n := f.node("y2020/m05/IMG_0010.jpg")
		return n.ID == mod.ID && n.Size == mod.Size+1
	}))
	sh("mv " + r + "/y2020/m05/IMG_0011.jpg " + r + "/y2021/m01/renamed.jpg")
	fmt.Printf("renamed (other folder): %s\n", waitFor(t, 30*time.Second, "renamed", func() bool {
		return f.node("y2021/m01/renamed.jpg").ID == ren.ID
	}))
	sh("rm " + r + "/y2022/m03/IMG_0050.jpg")
	fmt.Printf("deleted: %s\n", waitFor(t, 30*time.Second, "deleted", func() bool {
		return f.node("y2022/m03/IMG_0050.jpg").ID == ""
	}))
	sh("echo new > " + r + "/y2023/m09/added.jpg")
	fmt.Printf("added: %s\n", waitFor(t, 30*time.Second, "added", func() bool {
		return f.node("y2023/m09/added.jpg").ID != ""
	}))
	vmHWM()
	fmt.Println("end")
}
