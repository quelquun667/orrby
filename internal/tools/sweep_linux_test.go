package tools

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// Non-regression tests of the security review of 2026-11-18: code that a
// crafted file runs inside ffmpeg can leave the job's process group (setsid)
// and, as every program of the container runs as the same user, read the
// next job's environment (its proxy credential) and arguments, then its file.

// sweepOnlyMarked narrows the sweep to the processes whose command line
// holds marker: a test must never sweep the machine it runs on.
func sweepOnlyMarked(t *testing.T, marker string) {
	t.Helper()
	old := sweepOnly
	sweepOnly = func(pid int) bool {
		b, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/cmdline") //nolint:gosec // G304: a file of /proc
		return err == nil && bytes.Contains(b, []byte(marker))
	}
	t.Cleanup(func() { sweepOnly = old })
}

// strayScript writes a script that records its pid in pidFile and runs until
// killed; its path, in its command line, is the marker of the sweep.
func strayScript(t *testing.T) (path, pidFile string) {
	t.Helper()
	pidFile = filepath.Join(t.TempDir(), "pid")
	fileWritesAllowed(t)
	path = script(t, "stray.sh", `echo $$ > `+pidFile+`
while :; do sleep 0.2; done`)
	sweepOnlyMarked(t, path)
	return path, pidFile
}

func readPid(t *testing.T, p string) int {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if b, err := os.ReadFile(p); err == nil { //nolint:gosec // a test file
			if pid, err := strconv.Atoi(strings.TrimSpace(string(b))); err == nil && pid > 0 {
				return pid
			}
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("no pid in %s", p)
	return 0
}

func sweepServer(t *testing.T, ffprobe string) *httptest.Server {
	t.Helper()
	return newServer(t, "unused", ffprobe, func(c *Config) { c.MaxJobs, c.Sweep = 1, true })
}

// A process that left its job's group is stopped when the job ends.
func TestSweepStopsAProcessThatLeftItsJob(t *testing.T) {
	stray, pidFile := strayScript(t)
	probe := script(t, "ffprobe", `/usr/bin/setsid /bin/sh `+stray+` </dev/null >/dev/null 2>&1 &
while [ ! -s `+pidFile+` ]; do sleep 0.05; done
cat <<'EOF'
`+probeJSON+`
EOF`)
	ts := sweepServer(t, probe)
	resp, b := post(t, ts, "/v1/probe", `{"url":"`+okURL+`"}`)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status %d body %s", resp.StatusCode, b)
	}
	pid := readPid(t, pidFile)
	t.Cleanup(func() { _ = syscall.Kill(pid, syscall.SIGKILL) })
	// The sweep ran before the answer ended; its parent (not this test)
	// reaps it.
	deadline := time.Now().Add(2 * time.Second)
	for alive(pid) && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	if alive(pid) {
		t.Errorf("process %d left by the job is still running after it", pid)
	}
}

// A process that cannot be stopped makes the server refuse jobs, before
// any program runs: 503 "unavailable", which Orrby counts as Tools being
// unavailable.
func TestSweepRefusesTheJobWhenAProcessSurvives(t *testing.T) {
	stray, pidFile := strayScript(t)
	cmd := exec.CommandContext(t.Context(), "/bin/sh", stray) //nolint:gosec // a test script
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cmd.Process.Kill(); _ = cmd.Wait() })
	readPid(t, pidFile)
	old := killPID
	killPID = func(int) error { return nil }
	t.Cleanup(func() { killPID = old })

	ran := filepath.Join(t.TempDir(), "ran")
	probe := script(t, "ffprobe", `touch `+ran+`
cat <<'EOF'
`+probeJSON+`
EOF`)
	ts := sweepServer(t, probe)
	resp, b := post(t, ts, "/v1/probe", `{"url":"`+okURL+`"}`)
	if resp.StatusCode != http.StatusServiceUnavailable || errCode(t, b) != "unavailable" {
		t.Fatalf("status %d body %s, want 503 unavailable", resp.StatusCode, b)
	}
	if _, err := os.Stat(ran); err == nil {
		t.Error("ffprobe ran beside a process left by an earlier job")
	}
}

// With the sweep, no job ever runs beside another: the second is refused.
func TestSweepOneJobAtATime(t *testing.T) {
	if _, err := New(Config{FFmpeg: "a", FFprobe: "b", Allow: []string{allowedHost}, MaxJobs: 2, Timeout: time.Second, Sweep: true}); err == nil {
		t.Fatal("New accepted the sweep with two job slots")
	}
	sweepOnlyMarked(t, "orrby-test-no-process-has-this-in-its-command-line")
	started := filepath.Join(t.TempDir(), "started")
	probe := script(t, "ffprobe", `touch `+started+`
sleep 1
cat <<'EOF'
`+probeJSON+`
EOF`)
	ts := sweepServer(t, probe)
	done := make(chan int, 1)
	go func() {
		resp, _ := post(t, ts, "/v1/probe", `{"url":"`+okURL+`"}`)
		done <- resp.StatusCode
	}()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if _, err := os.Stat(started); err == nil {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	resp, b := post(t, ts, "/v1/probe", `{"url":"`+okURL+`"}`)
	if resp.StatusCode != http.StatusServiceUnavailable || errCode(t, b) != "busy" {
		t.Errorf("second job: status %d body %s, want 503 busy", resp.StatusCode, b)
	}
	if got := <-done; got != http.StatusOK {
		t.Errorf("first job: status %d", got)
	}
}
