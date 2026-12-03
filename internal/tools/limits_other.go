//go:build !linux

package tools

import "errors"

// applyLimits needs Linux (prlimit): elsewhere a program with limits is not
// run at all, and one without runs without the file and core limits.
var applyLimits = func(_ int, l Limits) error {
	if l != (Limits{}) {
		return errors.New("tools: resource limits need Linux")
	}
	return nil
}
