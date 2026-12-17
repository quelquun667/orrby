package api

import (
	"bytes"
	"net/http"
	"testing"

	"github.com/quelquun667/orrby/internal/filecrypt"
)

// TestUploadKeyLockedKeepsTheUpload: in state on, the files key goes missing
// before the last byte is stored (the vault locked). The client gets 503
// files_key_locked with a Retry-After, not a 500, the upload stays whole on
// disk, and once the key is back the next request finishes it: the file is
// whole and encrypted.
func TestUploadKeyLockedKeepsTheUpload(t *testing.T) {
	opt, crypt := cryptS3Opt(t)
	f := newFilesEnv(t, opt)
	u := &uploadEnv{filesEnv: f, blobDir: t.TempDir()}
	u.alexC = sessionCookieOf(t, f.login("alex", userPassword, false))
	cryptOn(t, crypt, filecrypt.StateOn)
	ring := crypt.Ring()

	content := randomBytes(t, 3*65536+5)
	cut := len(content) / 3
	loc := u.mustCreate(u.alexC, len(content), u.alexMeta("later.bin"))
	wantStatus(t, u.patch(u.alexC, loc, 0, string(content[:cut])), http.StatusNoContent)

	crypt.SetRing(nil)
	rec := u.patch(u.alexC, loc, cut, string(content[cut:]))
	wantError(t, rec, http.StatusServiceUnavailable, "files_key_locked")
	if got := rec.Header().Get("Retry-After"); got != storageRetryAfter {
		t.Errorf("Retry-After = %q, want %s", got, storageRetryAfter)
	}
	if n := u.count(`SELECT count(*) FROM nodes WHERE NOT is_dir`); n != 0 {
		t.Fatalf("%d file nodes while the key is locked, want 0", n)
	}
	if len(filesIn(t, u.srv.uploadDir)) == 0 {
		t.Fatal("the upload was deleted while the key was locked")
	}
	// The HEAD that finishes the leftover answers the same way.
	rec = u.head(u.alexC, loc)
	wantError(t, rec, http.StatusServiceUnavailable, "files_key_locked")
	if got := rec.Header().Get("Retry-After"); got != storageRetryAfter {
		t.Errorf("HEAD Retry-After = %q, want %s", got, storageRetryAfter)
	}

	crypt.SetRing(ring)
	rec = u.head(u.alexC, loc)
	wantStatus(t, rec, http.StatusOK)
	id := rec.Header().Get(headerNodeID)
	if id == "" {
		t.Fatal("the HEAD after the key came back did not finish the upload")
	}
	dl := u.do(http.MethodGet, "/api/v1/nodes/"+id+"/download", nil, withCookie(u.alexC))
	wantStatus(t, dl, http.StatusOK)
	if !bytes.Equal(dl.Body.Bytes(), content) {
		t.Errorf("download: %d bytes, want the %d sent", dl.Body.Len(), len(content))
	}
	if got, want := u.nodeSum(id), sumOf(content); got != want {
		t.Errorf("hash = %q, want %q", got, want)
	}
	if left := filesIn(t, u.srv.uploadDir); len(left) != 0 {
		t.Errorf("upload folder still holds %v", left)
	}
}
