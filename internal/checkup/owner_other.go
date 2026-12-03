//go:build !linux && !darwin

package checkup

import (
	"errors"
	"os"
)

func fileOwner(string) (FileOwner, error) {
	return FileOwner{}, errors.New("checkup: owners are not read on this platform")
}

func processIDs() ProcessIDs { return ProcessIDs{UID: os.Getuid(), GID: os.Getgid()} }
