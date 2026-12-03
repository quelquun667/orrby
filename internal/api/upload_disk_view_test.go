package api

import (
	"net/http"
	"strconv"
	"testing"
)

// A non-admin's upload is judged against the free room rounded down to a
// GiB, as the home page shows it: refusals do not tell the free space to the
// byte. An admin's is judged to the byte.
func TestUploadDiskRoundedForNonAdmins(t *testing.T) {
	u := newUploadEnv(t)
	u.srv.uploads.freeSpace = func(string) (uint64, error) { return uploadDiskMargin + gib + 5, nil }
	d := wantError(t, u.create(u.alexC, gib+1, u.alexMeta("over.bin")), http.StatusRequestEntityTooLarge, "quota_exceeded")
	if d.Message != errDiskFull.message {
		t.Errorf("no quota: message %q, want the disk's", d.Message)
	}
	u.mustCreate(u.alexC, gib, u.alexMeta("fits.bin"))
	// gib is now owed: 5 bytes are left, which only the admin may use.
	admin := func(name string) string {
		return tusMeta("spaceId", strconv.FormatInt(u.adminSpace, 10), "filename", name)
	}
	wantError(t, u.create(u.adminC, 6, admin("six.bin")), http.StatusRequestEntityTooLarge, "quota_exceeded")
	u.mustCreate(u.adminC, 5, admin("five.bin"))
}

// An account with a quota that does not see the disk on its home page is
// not told by a refusal that the disk is the limit (owner's decision, 16/11/2026),
// unless the admin setting shows it the disk.
func TestUploadDiskHiddenFromQuotaAccounts(t *testing.T) {
	u := newUploadEnv(t)
	u.exec(`UPDATE users SET quota_bytes = ? WHERE id = ?`, int64(1)<<40, u.alex.ID)
	u.srv.uploads.freeSpace = func(string) (uint64, error) { return uploadDiskMargin + 123456789, nil }
	d := wantError(t, u.create(u.alexC, 123456789, u.alexMeta("a.bin")), http.StatusRequestEntityTooLarge, "quota_exceeded")
	if d.Message != errQuotaExceeded.message {
		t.Errorf("setting off: message %q, want the quota's", d.Message)
	}
	u.exec(`INSERT INTO settings (key, value) VALUES (?, 'true')`, settingHomeDiskForQuotaUsers)
	d = wantError(t, u.create(u.alexC, 123456789, u.alexMeta("a.bin")), http.StatusRequestEntityTooLarge, "quota_exceeded")
	if d.Message != errDiskFull.message {
		t.Errorf("setting on: message %q, want the disk's", d.Message)
	}
}
