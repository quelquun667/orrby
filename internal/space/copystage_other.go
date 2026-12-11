//go:build !linux

package space

import (
	"os"
	"time"
)

func setTimesAt(*os.File, string, time.Time) error { return ErrUnsupported }
