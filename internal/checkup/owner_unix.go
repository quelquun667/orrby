//go:build linux || darwin

package checkup

import (
	"errors"
	"os"
	"syscall"
)

func fileOwner(path string) (FileOwner, error) {
	info, err := os.Stat(path)
	if err != nil {
		return FileOwner{}, err
	}
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return FileOwner{}, errors.New("checkup: no owner on this file system")
	}
	return FileOwner{UID: int(st.Uid), GID: int(st.Gid), Mode: info.Mode()}, nil
}

func processIDs() ProcessIDs { return ProcessIDs{UID: os.Getuid(), GID: os.Getgid()} }
