package tools

import (
	"bytes"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"golang.org/x/sys/unix"
)

// In the Tools container every program runs as the same user, so a process
// that a crafted file started (code run inside ffmpeg can call setsid and
// leave the job's process group, which is all run kills) could outlive its
// job and read the next job's environment and arguments (/proc/<pid>/environ
// holds the proxy's credential, cmdline the input URL), then the next job's
// file through that proxy. With Config.Sweep the server runs one job at a
// time and, before and after each, kills every process of the container but
// its own: nothing of an earlier job is left when the next one starts.

// Variables for the tests, which must never sweep the machine they run on:
// procRoot lists the processes, sweepOnly narrows the sweep to some of them,
// killPID stops one.
var (
	procRoot  = "/proc"
	sweepOnly = func(int) bool { return true }
	killPID   = func(pid int) error { return unix.Kill(pid, unix.SIGKILL) }
)

// sweepWait is how long a sweep waits for the processes it killed to end.
const sweepWait = time.Second

type procInfo struct {
	pid, ppid int
	zombie    bool
}

// listProcs reads the pid, parent pid and state of every process.
func listProcs() ([]procInfo, error) {
	entries, err := os.ReadDir(procRoot)
	if err != nil {
		return nil, err
	}
	out := make([]procInfo, 0, len(entries))
	for _, e := range entries {
		pid, err := strconv.Atoi(e.Name())
		if err != nil || pid <= 0 {
			continue
		}
		b, err := os.ReadFile(filepath.Join(procRoot, e.Name(), "stat")) //nolint:gosec // G304: a file of /proc named by a pid
		if err != nil {
			continue // ended since the listing
		}
		// "pid (comm) state ppid ...": comm may hold spaces and parentheses.
		i := bytes.LastIndexByte(b, ')')
		if i < 0 {
			continue
		}
		f := strings.Fields(string(b[i+1:]))
		if len(f) < 2 {
			continue
		}
		ppid, err := strconv.Atoi(f[1])
		if err != nil {
			continue
		}
		out = append(out, procInfo{pid: pid, ppid: ppid, zombie: f[0] == "Z" || f[0] == "X"})
	}
	return out, nil
}

// sweepStrays kills (SIGKILL) every process but this one, pid 1 (the
// container's init, or this server without one) and the processes entered
// from outside the container (parent pid 0: docker exec, the healthcheck),
// then waits up to sweepWait for them to end. It returns how many it killed
// and the pids still running at the end. A zombie whose parent is this
// process (no init: orphans come back to pid 1) is reaped by its pid only,
// so the wait of an exec.Cmd is never taken from it; sweeps run when no job
// does anyway.
func sweepStrays() (killed int, left []int, err error) {
	self := os.Getpid()
	seen := map[int]bool{}
	deadline := time.Now().Add(sweepWait)
	for {
		procs, err := listProcs()
		if err != nil {
			return len(seen), nil, err
		}
		left = left[:0]
		for _, p := range procs {
			if p.pid == self || p.pid == 1 || p.ppid == 0 || !sweepOnly(p.pid) {
				continue
			}
			if p.zombie {
				if p.ppid == self {
					var ws unix.WaitStatus
					_, _ = unix.Wait4(p.pid, &ws, unix.WNOHANG, nil)
				}
				continue
			}
			seen[p.pid] = true
			left = append(left, p.pid)
			_ = killPID(p.pid)
		}
		if len(left) == 0 || time.Now().After(deadline) {
			return len(seen), left, nil
		}
		time.Sleep(20 * time.Millisecond)
	}
}
