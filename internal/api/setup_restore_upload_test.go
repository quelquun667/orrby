package api

import (
	"context"
	"encoding/base64"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"unicode/utf8"

	"github.com/quelquun667/orrby/internal/serverbackup"
)

func TestRestoreUploadName(t *testing.T) {
	long := strings.Repeat("é", 200) // 400 bytes
	for _, c := range []struct{ in, want string }{
		{"orrby-backup.orrby", "orrby-backup.orrby"},
		{"", ""},
		{"a\x00b\x07c\nd\u0085e.orrby", "abcde.orrby"},
		{"bad\xff\xfeutf8.orrby", "badutf8.orrby"},
		{long, strings.Repeat("é", 127)}, // 254 bytes: the 128th would cut a character
		{strings.Repeat("a", 300), strings.Repeat("a", 255)},
	} {
		got := restoreUploadName(c.in)
		if got != c.want {
			t.Errorf("restoreUploadName(%q) = %q, want %q", c.in, got, c.want)
		}
		if !utf8.ValidString(got) || len(got) > maxRestoreUploadName {
			t.Errorf("restoreUploadName(%q) = %q: not a clean name", c.in, got)
		}
	}
}

func filenameMeta(name string) string {
	return "filename " + base64.StdEncoding.EncodeToString([]byte(name)) +
		",other " + base64.StdEncoding.EncodeToString([]byte("dropped"))
}

// GET /setup/restore names the upload by the "filename" its creation sent,
// cleaned; the other metadata is dropped; no name is "".
func TestRestoreUploadListsItsName(t *testing.T) {
	re := newRestoreEnv(t)
	rec := re.tus(http.MethodPost, "/api/v1/setup/restore/upload/", "", "Upload-Length", "4",
		"Upload-Metadata", filenameMeta("server\x1b[31m 2026.orrby"))
	wantStatus(t, rec, http.StatusCreated)
	up := re.status().Upload
	if up == nil || up.Name != "server[31m 2026.orrby" || up.Size != 4 {
		t.Fatalf("upload = %+v", up)
	}
	info, err := os.ReadFile(filepath.Join(re.srv.restoreUploadDir(), up.ID+".info")) //nolint:gosec // G304: the test's folder
	if err != nil || strings.Contains(string(info), "dropped") || strings.Contains(string(info), `\u001b`) {
		t.Errorf("the .info keeps other metadata: %s, %v", info, err)
	}
	// The raw JSON carries "name", even empty.
	re.createUpload(4)
	raw := re.do(http.MethodGet, "/api/v1/setup/restore", nil).Body.String()
	if !strings.Contains(raw, `"name":""`) {
		t.Errorf("no empty name in %s", raw)
	}
}

func (re *restoreEnv) deleteUpload(id string, headers ...string) *httptest.ResponseRecorder {
	re.t.Helper()
	return re.tus(http.MethodDelete, restoreUploadBase+id, "", headers...)
}

// DELETE removes an upload (tus termination): 204 and its files go; 404 for
// an upload that does not exist; the setup code is required; OPTIONS
// announces "termination".
func TestRestoreUploadDeleted(t *testing.T) {
	re := newRestoreEnv(t)
	id := re.createUpload(4)
	wantStatus(t, re.patch(id, 0, "go"), http.StatusNoContent)
	wantError(t, re.deleteUpload(id, setupCodeHeader, ""), http.StatusForbidden, "setup_code_invalid")
	if up := re.status().Upload; up == nil || up.ID != id {
		t.Fatalf("a DELETE without the code removed the upload: %+v", up)
	}
	wantError(t, re.deleteUpload(strings.Repeat("0", 32)), http.StatusNotFound, "not_found")
	wantError(t, re.deleteUpload("not-an-id"), http.StatusNotFound, "not_found")

	rec := re.deleteUpload(id)
	wantStatus(t, rec, http.StatusNoContent)
	if up := re.status().Upload; up != nil {
		t.Errorf("upload after DELETE = %+v", up)
	}
	for _, name := range []string{id, id + ".info"} {
		if _, err := os.Lstat(filepath.Join(re.srv.restoreUploadDir(), name)); !os.IsNotExist(err) {
			t.Errorf("%s stays: %v", name, err)
		}
	}
	wantStatus(t, re.tus(http.MethodHead, restoreUploadBase+id, ""), http.StatusNotFound)
	wantError(t, re.deleteUpload(id), http.StatusNotFound, "not_found")

	opts := re.tus(http.MethodOptions, restoreUploadBase, "")
	if ext := opts.Header().Get("Tus-Extension"); !strings.Contains(ext, "termination") {
		t.Errorf("OPTIONS: status %d, Tus-Extension = %q", opts.Code, ext)
	}
	wantError(t, re.tus(http.MethodOptions, restoreUploadBase, "", setupCodeHeader, ""), http.StatusForbidden, "setup_code_invalid")
}

// A DELETE is refused while a PATCH of the upload writes (409 upload_busy),
// as a creation is: the files stay until it ends.
func TestRestoreUploadNotDeletedWhileItIsWritten(t *testing.T) {
	re := newRestoreEnv(t)
	id := re.createUpload(4)
	pr, pw := io.Pipe()
	r := httptest.NewRequestWithContext(t.Context(), http.MethodPatch, restoreUploadBase+id, pr)
	r.Header.Set("Origin", testOrigin)
	r.Header.Set(setupCodeHeader, re.srv.SetupCode())
	r.Header.Set("Tus-Resumable", "1.0.0")
	r.Header.Set("Upload-Offset", "0")
	r.Header.Set("Content-Type", "application/offset+octet-stream")
	rec := httptest.NewRecorder()
	served := make(chan struct{})
	go func() {
		defer close(served)
		re.h.ServeHTTP(rec, r)
	}()
	if _, err := pw.Write([]byte("go")); err != nil {
		t.Fatal(err)
	}
	wantError(t, re.deleteUpload(id), http.StatusConflict, "upload_busy")
	if _, err := pw.Write([]byte("od")); err != nil {
		t.Fatal(err)
	}
	_ = pw.Close()
	<-served
	wantStatus(t, rec, http.StatusNoContent)
	if up := re.status().Upload; up == nil || up.ID != id || up.Received != 4 {
		t.Fatalf("upload = %+v", up)
	}
	wantStatus(t, re.deleteUpload(id), http.StatusNoContent)
}

// A DELETE is refused while a restore runs (409 restore_running): the
// restore may read that upload.
func TestRestoreUploadNotDeletedDuringARestore(t *testing.T) {
	re := newRestoreEnv(t)
	id := re.createUpload(4)
	wantStatus(t, re.patch(id, 0, "good"), http.StatusNoContent)
	started, release := make(chan struct{}), make(chan struct{})
	var once sync.Once
	letGo := func() { once.Do(func() { close(release) }) }
	// A failed check still lets the restore end, before the server stops.
	t.Cleanup(letGo)
	re.restore = func(context.Context, io.Reader, string, serverbackup.Target, func(serverbackup.Progress)) (serverbackup.Manifest, serverbackup.End, error) {
		close(started)
		<-release
		return serverbackup.Manifest{}, serverbackup.End{}, nil
	}
	wantStatus(t, re.do(http.MethodPost, "/api/v1/setup/restore", uploadSource(id)), http.StatusAccepted)
	<-started
	wantError(t, re.deleteUpload(id), http.StatusConflict, "restore_running")
	if ids := re.srv.restoreUploadIDs(); len(ids) != 1 || ids[0] != id {
		t.Errorf("uploads during the restore = %v", ids)
	}
	letGo()
	if j := re.waitJob(); j.State != restoreDone {
		t.Fatalf("job = %+v", j)
	}
}
