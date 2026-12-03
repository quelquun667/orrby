//go:build linux || darwin

package checkup

import (
	"fmt"
	"syscall"
)

// diskUsage measures the partition that holds path with statfs.
func diskUsage(path string) (DiskUsage, error) {
	var st syscall.Statfs_t
	if err := syscall.Statfs(path, &st); err != nil {
		return DiskUsage{}, fmt.Errorf("checkup: statfs %s: %w", path, err)
	}
	bs := int64(st.Bsize) //nolint:gosec,unconvert // block sizes are small; the type differs by platform
	return DiskUsage{
		Total: int64(st.Blocks) * bs, //nolint:gosec // a block count fits in int64
		Free:  int64(st.Bavail) * bs, //nolint:gosec // same
	}, nil
}
