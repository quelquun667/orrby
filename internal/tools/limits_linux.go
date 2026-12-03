package tools

import (
	"fmt"

	"golang.org/x/sys/unix"
)

// applyLimits sets l on the running process pid, and always forbids it to
// write a file (RLIMIT_FSIZE 0: its only output is a pipe, which the limit
// does not cover, and no job writes a file) or a core dump (RLIMIT_CORE 0),
// with zero Limits too: in the Tools container a crafted file could
// otherwise fill its /tmp. It is a variable for the tests.
var applyLimits = func(pid int, l Limits) error {
	set := func(what int, v uint64) error {
		return unix.Prlimit(pid, what, &unix.Rlimit{Cur: v, Max: v}, nil)
	}
	if l.Memory > 0 {
		if err := set(unix.RLIMIT_DATA, l.Memory); err != nil {
			return fmt.Errorf("memory limit: %w", err)
		}
	}
	if l.CPUSeconds > 0 {
		if err := set(unix.RLIMIT_CPU, l.CPUSeconds); err != nil {
			return fmt.Errorf("cpu limit: %w", err)
		}
	}
	if err := set(unix.RLIMIT_FSIZE, 0); err != nil {
		return fmt.Errorf("file size limit: %w", err)
	}
	if err := set(unix.RLIMIT_CORE, 0); err != nil {
		return fmt.Errorf("core limit: %w", err)
	}
	if l.Nice > 0 {
		if err := unix.Setpriority(unix.PRIO_PROCESS, pid, l.Nice); err != nil {
			return fmt.Errorf("priority: %w", err)
		}
	}
	return nil
}
