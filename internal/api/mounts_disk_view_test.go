package api

import (
	"net/http"
	"testing"
)

// An upload into a mounted space is judged against the mount's disk rounded
// down to a GiB for a non-admin (the exact free room would tell what others
// store there), and to the byte for an admin. The refusal names the disk
// whoever asks: no quota counts in a mounted space.
func TestMountedUploadDiskRoundedForNonAdmins(t *testing.T) {
	m := newMountEnv(t)
	id := m.mount("music", map[string]any{"userId": m.alexID, "level": "write"})
	m.guarded(id)
	const gibBytes = 1 << 30
	m.srv.uploads.freeSpace = func(dir string) (uint64, error) {
		if dir == fakeMountRoot {
			return uploadDiskMargin + gibBytes + 5, nil
		}
		return 1 << 50, nil
	}
	// Rounded, one GiB is left to alex: one byte more is refused, naming the disk.
	d := wantError(t, m.tusCreate(m.alexC, id, "", "over.bin", gibBytes+1), http.StatusRequestEntityTooLarge, "quota_exceeded")
	if d.Message != errDiskFull.message {
		t.Errorf("message %q, want the disk's", d.Message)
	}
	wantStatus(t, m.tusCreate(m.alexC, id, "", "fits.bin", gibBytes), http.StatusCreated)
	// The admin sees the exact room: 5 bytes are left once alex's GiB is owed.
	wantError(t, m.tusCreate(m.adminC, id, "", "six.bin", 6), http.StatusRequestEntityTooLarge, "quota_exceeded")
	wantStatus(t, m.tusCreate(m.adminC, id, "", "five.bin", 5), http.StatusCreated)
}
