//go:build !linux && !darwin

package checkup

import "errors"

// diskUsage is not measured on this platform: disk.free is unchecked.
func diskUsage(string) (DiskUsage, error) {
	return DiskUsage{}, errors.New("checkup: disk usage is not measured on this platform")
}
