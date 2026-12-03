// Package tools is the server of the Tools container: it runs ffprobe and
// ffmpeg on media that Orrby serves over its internal listener, and answers
// with a JSON subset of the probe or with a JPEG poster.
//
// The container has no /data and no database, and ffmpeg reads files that may
// be crafted, so everything here assumes the input is hostile: the server
// only fetches URLs on an allow list, runs one child process per job in its
// own process group with a deadline, caps what the child may write, and
// admits a few jobs at a time.
package tools

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"syscall"
	"time"
)

// Errors a run reports; the server maps them to HTTP statuses.
var (
	// errTimeout: the job outlived its deadline and its process group was killed.
	errTimeout = errors.New("tools: deadline exceeded")
	// errOutputTooLarge: the child wrote more than the cap and was killed.
	errOutputTooLarge = errors.New("tools: output too large")
)

// stderrKeep is how much of the end of a child's stderr is kept for the log.
const stderrKeep = 2048

// runResult is what a finished child left.
type runResult struct {
	Stdout []byte
	Stderr string // the last stderrKeep bytes, for the log only
	// SourceFailed is true when the job's proxy saw Orrby refuse the
	// job's file or cut it short (runJob): the program's failure, if any,
	// says nothing about the file.
	SourceFailed bool
}

// runTo executes bin with args and copies its stdout to out as it comes (a
// conversion streams its file), at most maxOut bytes; its stderr goes to errTo
// when not nil (errTo gets the tail buffer, to forward the lines it does not
// use). A failed write to out (the caller left) kills the child, as an output
// over maxOut does.
//
// started, when not nil, is called with the child's pid as soon as it runs
// (to apply the resource limits, then open the job's proxy); an error from it
// kills the child.
//
// The child gets no stdin, its own process group, and env as its whole
// environment (nothing of this process's: only the job's proxy, whose
// credential must not be an argument), so a deadline or an oversized output
// kills it and anything it started. A child that exits with an error returns
// it wrapped, with the stderr tail in the result.
func runTo(ctx context.Context, bin string, args, env []string, out io.Writer, errTo func(tail io.Writer) io.Writer,
	maxOut int64, started func(pid int) error,
) (runResult, error) {
	cmd := exec.CommandContext(ctx, bin, args...) //nolint:gosec // bin is configuration; args are built by this package
	cmd.Env = append([]string{}, env...)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	// The deadline kills the whole group, not only the child.
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
	cmd.WaitDelay = 2 * time.Second
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return runResult{}, fmt.Errorf("tools: stdout pipe: %w", err)
	}
	stderr := &tailBuffer{keep: stderrKeep}
	cmd.Stderr = stderr
	if errTo != nil {
		cmd.Stderr = errTo(stderr)
	}
	if err := cmd.Start(); err != nil {
		return runResult{}, fmt.Errorf("tools: start %s: %w", bin, err)
	}
	pgid := cmd.Process.Pid
	if started != nil {
		if err := started(pgid); err != nil {
			_ = syscall.Kill(-pgid, syscall.SIGKILL)
			_ = cmd.Wait()
			return runResult{}, fmt.Errorf("tools: limit %s: %w", bin, err)
		}
	}

	n, copyErr := io.Copy(out, io.LimitReader(stdout, maxOut+1))
	tooLarge := n > maxOut
	if tooLarge || copyErr != nil {
		_ = syscall.Kill(-pgid, syscall.SIGKILL)
	}
	// Drain what is left so that a child cannot block on a full pipe; the
	// kill above, or the deadline, ends it.
	_, _ = io.Copy(io.Discard, stdout)
	waitErr := cmd.Wait()
	// A child that started other processes may have left some behind.
	_ = syscall.Kill(-pgid, syscall.SIGKILL)

	res := runResult{Stderr: stderr.String()}
	switch {
	case ctx.Err() != nil:
		return res, errTimeout
	case tooLarge:
		return res, errOutputTooLarge
	case copyErr != nil:
		return res, fmt.Errorf("tools: read %s output: %w", bin, copyErr)
	case waitErr != nil:
		return res, fmt.Errorf("tools: %s: %w", bin, waitErr)
	}
	return res, nil
}

// tailBuffer keeps only the last keep bytes written to it.
type tailBuffer struct {
	keep int
	buf  []byte
}

func (t *tailBuffer) Write(p []byte) (int, error) {
	t.buf = append(t.buf, p...)
	if len(t.buf) > t.keep {
		t.buf = append(t.buf[:0], t.buf[len(t.buf)-t.keep:]...)
	}
	return len(p), nil
}

func (t *tailBuffer) String() string { return string(bytes.ToValidUTF8(t.buf, nil)) }
