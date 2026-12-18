package api

import (
	"bytes"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/quelquun667/orrby/internal/filecrypt"
	"github.com/quelquun667/orrby/internal/storage"
)

// TestFileErrorsCodes: an encrypted object that cannot be read is never
// served; each error has its code (contract, "Codes d'erreur des
// fichiers"), with a Warn line that names the object's key only.
func TestFileErrorsCodes(t *testing.T) {
	e := newEnv(t)
	var logs bytes.Buffer
	e.srv.logger = slog.New(slog.NewTextHandler(&logs, nil))
	for _, c := range []struct {
		err         error
		status      int
		code, retry string
	}{
		{filecrypt.ErrKeyLocked, http.StatusServiceUnavailable, "files_key_locked", ""},
		{filecrypt.ErrUnknownKey, http.StatusInternalServerError, "files_key_unknown", ""},
		{filecrypt.ErrDamaged, http.StatusInternalServerError, "file_damaged", ""},
		{filecrypt.ErrNotOurs, http.StatusInternalServerError, "file_damaged", ""},
		{storage.ErrObjectChanged, http.StatusServiceUnavailable, "storage_unavailable", "1"},
		{storage.ErrUnavailable, http.StatusServiceUnavailable, "storage_unavailable", ""},
		{errors.New("other"), http.StatusInternalServerError, "internal", ""},
	} {
		logs.Reset()
		rec := httptest.NewRecorder()
		req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/api/v1/nodes/n1/content", nil)
		e.srv.internalError(rec, req, fmt.Errorf("open object 0f0e-key: %w", c.err))
		wantError(t, rec, c.status, c.code)
		if got := rec.Header().Get("Retry-After"); got != c.retry {
			t.Errorf("%v: Retry-After %q, want %q", c.err, got, c.retry)
		}
		if fileCryptError(c.err) != nil && (!strings.Contains(logs.String(), "level=WARN") || !strings.Contains(logs.String(), "0f0e-key")) {
			t.Errorf("%v: no Warn line with the key: %s", c.err, logs.String())
		}
	}
}

// TestFileCryptLineNamesTheObject (F2): the Warn line of an object that
// cannot be read carries the object's name at the provider as `object`,
// whatever the wrapping says, and never the name of the file.
func TestFileCryptLineNamesTheObject(t *testing.T) {
	e := newEnv(t)
	var logs bytes.Buffer
	e.srv.logger = slog.New(slog.NewTextHandler(&logs, nil))
	rec := httptest.NewRecorder()
	req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/api/v1/nodes/node-1/content", nil)
	damaged := &storage.ObjectError{Name: "pre/6c1a7d52-0b1e-4f3a-9c55-aa0d1c2e3f40", Err: filecrypt.ErrDamaged}
	e.srv.internalError(rec, req, fmt.Errorf("open blob of node-1: %w", damaged))
	wantError(t, rec, http.StatusInternalServerError, "file_damaged")
	got := logs.String()
	if !strings.Contains(got, "object=pre/6c1a7d52-0b1e-4f3a-9c55-aa0d1c2e3f40") || strings.Contains(got, "holiday-photo.jpg") {
		t.Errorf("the line: %s", got)
	}
	// An error that names no object adds no attribute.
	logs.Reset()
	e.srv.internalError(httptest.NewRecorder(), req, fmt.Errorf("open blob of node-1: %w", filecrypt.ErrDamaged))
	if strings.Contains(logs.String(), "object=") {
		t.Errorf("an object attribute without an object: %s", logs.String())
	}
}
