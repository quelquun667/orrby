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
