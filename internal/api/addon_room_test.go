package api

import (
	"errors"
	"testing"
)

// DiskRoom is the one check of the disk margin an addon's growing write goes
// through: the margin of the uploads (uploadDiskMargin), on the disk of the
// upload folder, to the byte.
func TestDiskRoomKeepsTheUploadMargin(t *testing.T) {
	e := newEnv(t)
	free := uint64(uploadDiskMargin + 100)
	var asked string
	e.srv.uploads.freeSpace = func(dir string) (uint64, error) { asked = dir; return free, nil }
	if err := e.srv.DiskRoom(100); err != nil {
		t.Errorf("a write that leaves the margin free: %v", err)
	}
	if asked != e.srv.uploadDir {
		t.Errorf("free room read on %q, want the upload folder %q", asked, e.srv.uploadDir)
	}
	if err := e.srv.DiskRoom(101); !errors.Is(err, ErrNoRoom) {
		t.Errorf("a write that eats the margin: %v, want ErrNoRoom", err)
	}
	free = uploadDiskMargin - 1
	if err := e.srv.DiskRoom(0); !errors.Is(err, ErrNoRoom) {
		t.Errorf("under the margin already: %v, want ErrNoRoom", err)
	}
	if err := e.srv.DiskRoom(-1); !errors.Is(err, ErrNoRoom) {
		t.Errorf("a negative size is no write: %v, want ErrNoRoom", err)
	}
	broken := errors.New("statfs failed")
	e.srv.uploads.freeSpace = func(string) (uint64, error) { return 0, broken }
	if err := e.srv.DiskRoom(1); !errors.Is(err, broken) || errors.Is(err, ErrNoRoom) {
		t.Errorf("a failed statfs is returned as it is: %v", err)
	}
}
