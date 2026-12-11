//go:build linux

package space

import (
	"os"
	"time"

	"golang.org/x/sys/unix"
)

// setTimesAt sets the access and modification times of name in dir to t,
// without following a link at name.
func setTimesAt(dir *os.File, name string, t time.Time) error {
	ts := unix.NsecToTimespec(t.UnixNano())
	return unix.UtimesNanoAt(int(dir.Fd()), name, []unix.Timespec{ts, ts}, unix.AT_SYMLINK_NOFOLLOW)
}
