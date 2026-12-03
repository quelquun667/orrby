//go:build !linux

package tools

import "errors"

// sweepStrays needs Linux (/proc): elsewhere a server with Config.Sweep runs
// no job.
func sweepStrays() (int, []int, error) {
	return 0, nil, errors.New("tools: the sweep of stray processes needs Linux")
}
