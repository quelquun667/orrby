package notes

import (
	"archive/zip"
	"bytes"
	"errors"
	"net/http"
	"strings"
	"testing"
)

// An error in the middle of an export cuts the answer (net/http's
// ErrAbortHandler) instead of ending it: the browser sees the download
// fail, and what was sent is not a whole zip.
func TestExportCutOnErrorMidway(t *testing.T) {
	e := newEnv(t)
	e.fill()
	reads := 0
	fail := func(q string) error {
		if strings.HasPrefix(q, "SELECT body FROM a_notes_notes") {
			if reads++; reads == 2 {
				return errors.New("disk read error")
			}
		}
		return nil
	}
	failQuery.Store(&fail)
	t.Cleanup(func() { failQuery.Store(nil) })
	var body []byte
	panicked := func() (p any) {
		defer func() { p = recover() }()
		rec := e.do(alex, http.MethodGet, "/export", "")
		body = rec.Body.Bytes()
		return nil
	}()
	if panicked != http.ErrAbortHandler { //nolint:errorlint // the very value net/http checks
		t.Fatalf("the export ended with %v, want a panic of http.ErrAbortHandler", panicked)
	}
	if reads != 2 {
		t.Fatalf("%d texts read, want the export to stop at the second", reads)
	}
	if _, err := zip.NewReader(bytes.NewReader(body), int64(len(body))); err == nil {
		t.Error("the cut export reads as a whole zip")
	}
	// Without the error, the same export is whole.
	failQuery.Store(nil)
	if b, files := e.export(alex); len(files) == 0 {
		t.Errorf("the export after the error holds %d bytes and no file", len(b))
	}
}
