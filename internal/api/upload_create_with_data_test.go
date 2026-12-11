package api

import (
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
)

// createWithData sends a whole small file in its creation request
// (tus creation-with-upload), as the web client does for small files.
func (u *uploadEnv) createWithData(c *http.Cookie, data, meta string) *httptest.ResponseRecorder {
	u.t.Helper()
	return u.do(http.MethodPost, uploadBasePath, data, tusOpts(c,
		withHeader("Upload-Length", strconv.Itoa(len(data))),
		withHeader("Upload-Metadata", meta),
		withHeader("Content-Type", "application/offset+octet-stream"),
	)...)
}

func TestCreateWithDataFinishesInOneRequest(t *testing.T) {
	t.Parallel()
	u := newUploadEnv(t)
	rec := u.createWithData(u.alexC, "hello", u.alexMeta("one-trip.txt"))
	wantStatus(t, rec, http.StatusCreated)
	if rec.Header().Get(headerNodeID) == "" {
		t.Fatalf("no %s on the creation that carried the whole file", headerNodeID)
	}
	if got := rec.Header().Get("Upload-Offset"); got != "5" {
		t.Errorf("Upload-Offset = %q, want 5", got)
	}
	if left := filesIn(t, u.srv.uploadDir); len(left) != 0 {
		t.Errorf("upload files left after the finish: %v", left)
	}
}

// A finish that fails without a refusal keeps the upload: the error then
// carries its Location, so the client finishes it with HEAD instead of
// sending the file again as a second upload.
func TestCreateWithDataKeptUploadGivesItsLocation(t *testing.T) {
	t.Parallel()
	u := newUploadEnv(t)
	working := u.srv.storage
	u.srv.storage = &downStorage{Storage: working}
	rec := u.createWithData(u.alexC, "abc", u.alexMeta("down.txt"))
	wantError(t, rec, http.StatusServiceUnavailable, "storage_unavailable")
	loc := rec.Header().Get("Location")
	if !strings.HasPrefix(loc, uploadBasePath) || len(loc) == len(uploadBasePath) {
		t.Fatalf("Location = %q, want the kept upload under %s", loc, uploadBasePath)
	}
	u.srv.storage = working
	head := u.head(u.alexC, loc)
	wantStatus(t, head, http.StatusOK)
	if head.Header().Get(headerNodeID) == "" {
		t.Errorf("the HEAD that finished the kept upload gave no %s", headerNodeID)
	}
}

// A refusal deletes the upload: no Location to come back to.
func TestCreateWithDataRefusedGivesNoLocation(t *testing.T) {
	t.Parallel()
	u := newUploadEnv(t)
	rec := u.createWithData(u.alexC, "abc", u.alexMeta("bad/name.txt"))
	if rec.Code < http.StatusBadRequest {
		t.Fatalf("status = %d, want a refusal", rec.Code)
	}
	if loc := rec.Header().Get("Location"); loc != "" {
		t.Errorf("Location = %q on a refusal, want none", loc)
	}
}
