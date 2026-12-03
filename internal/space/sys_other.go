//go:build !linux

package space

import (
	"io/fs"
	"os"
	"time"
)

// Mounted spaces are only scanned and written on Linux (the server's
// platform): the no-replace rename and the directory-relative calls they
// need are Linux system calls. Elsewhere every call answers ErrUnsupported.

func changeTime(fi os.FileInfo) time.Time { return fi.ModTime() }

func lstatAt(*os.File, string) (Entry, fs.FileMode, error) { return Entry{}, 0, ErrUnsupported }
func lstatAtN(*os.File, string) (Entry, fs.FileMode, uint64, error) {
	return Entry{}, 0, 0, ErrUnsupported
}
func linkCount(os.FileInfo) uint64                             { return 1 }
func createAt(*os.File, string) (*os.File, error)              { return nil, ErrUnsupported }
func createAtMode(*os.File, string, uint32) (*os.File, error)  { return nil, ErrUnsupported }
func openAt(*os.File, string, bool) (*os.File, error)          { return nil, ErrUnsupported }
func linkRefused(error) bool                                   { return false }
func removeAllAt(*os.File, string) error                       { return ErrUnsupported }
func openDirAt(*os.File, string) (*os.File, error)             { return nil, ErrUnsupported }
func mkdirAt(*os.File, string, uint32) error                   { return ErrUnsupported }
func unlinkAt(*os.File, string, bool) error                    { return ErrUnsupported }
func renameAt(*os.File, string, string) error                  { return ErrUnsupported }
func renameNoReplace(*os.File, string, *os.File, string) error { return ErrUnsupported }
func fsInfo(string) (string, bool, bool, error)                { return "", false, false, nil }
func errnoName(error) string                                   { return "other" }
func writeRefused(error) bool                                  { return false }
