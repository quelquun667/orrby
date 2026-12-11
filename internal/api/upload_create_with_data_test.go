package api

import (
	"context"
	"io"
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

// leavingBody gives the first bytes of a request body, then leaves: it cancels
// the request, as a browser does when the person cancels the upload, and fails.
type leavingBody struct {
	first  string
	cancel context.CancelFunc
	read   bool
}

func (b *leavingBody) Read(p []byte) (int, error) {
	if !b.read {
		b.read = true
		return copy(p, b.first), nil
	}
	b.cancel()
	return 0, io.ErrUnexpectedEOF
}

// A client that leaves while the file is on its way in the creation request
// leaves nothing in the upload folder or in the index of uploads.
func TestCreateWithDataLeftHalfwayLeavesNothing(t *testing.T) {
	t.Parallel()
	u := newUploadEnv(t)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	leave := func(r *http.Request) {
		r.Body = &leavingBody{first: "he", cancel: cancel}
		*r = *r.WithContext(ctx)
	}
	u.do(http.MethodPost, uploadBasePath, nil, tusOpts(u.alexC,
		withHeader("Upload-Length", "5000"),
		withHeader("Upload-Metadata", u.alexMeta("half.txt")),
		withHeader("Content-Type", "application/offset+octet-stream"),
		leave,
	)...)
	if left := filesIn(t, u.srv.uploadDir); len(left) != 0 {
		t.Errorf("upload files left after the client left: %v", left)
	}
	u.srv.uploads.mu.Lock()
	n := len(u.srv.uploads.pending)
	u.srv.uploads.mu.Unlock()
	if n != 0 {
		t.Errorf("%d uploads still in the index, want 0", n)
	}
}

func (b *leavingBody) Close() error { return nil }
