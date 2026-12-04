package api

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/quelquun667/orrby/internal/agecrypt"
)

// While another key is derived on the server (one scrypt at a time, for
// exports and imports alike), an encrypted export answers 503 busy with
// Retry-After before a single byte of the archive, and is not a download;
// the person's export is not left running.
func TestAccountExportEncryptedBusy(t *testing.T) {
	addons := newExportAddons(t, http.StatusOK)
	f := newFilesTest(t, func(o *Options) { o.Addons = addons })
	f.addFile("top", f.alexSpace, "", "top.txt", "top")
	release := agecrypt.HoldKeyLockForTests()
	rec := postExport(f, exportPass, withCookie(f.alexC))
	release()
	wantError(t, rec, http.StatusServiceUnavailable, "busy")
	if h := rec.Header(); h.Get("Retry-After") != "2" || h.Get("Content-Disposition") != "" ||
		!strings.HasPrefix(h.Get("Content-Type"), "application/json") {
		t.Errorf("headers = %v", h)
	}
	if agecrypt.IsAge(rec.Body.Bytes()) {
		t.Error("the answer is an age file")
	}
	if n := f.count(`SELECT count(*) FROM audit_log WHERE action = 'account.export'`); n != 0 {
		t.Errorf("audit rows = %d", n)
	}
	wantStatus(t, postExport(f, exportPass, withCookie(f.alexC)), http.StatusOK)
}

// cancelAfter is a response writer whose request goes away (the client
// left) once more than n bytes were sent; writes still succeed, as they
// would into a socket's buffer.
type cancelAfter struct {
	*httptest.ResponseRecorder
	n      int
	cancel context.CancelFunc
}

func (c *cancelAfter) Write(b []byte) (int, error) {
	n, err := c.ResponseRecorder.Write(b)
	if c.Body.Len() > c.n {
		c.cancel()
	}
	return n, err
}

// An encrypted export cut on the way (here the client gone after the first
// chunks) never ends as a whole age file: what was sent fails to decrypt
// to the end, so a cut archive is never taken for a whole one.
func TestAccountExportEncryptedCut(t *testing.T) {
	f := newFilesTest(t)
	for _, id := range []string{"a", "b"} {
		big := make([]byte, 300<<10)
		_, _ = rand.Read(big)
		f.addFile(id, f.alexSpace, "", id+".bin", string(big))
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	form := url.Values{"passphrase": {exportPass}}.Encode()
	r := httptest.NewRequestWithContext(ctx, http.MethodPost, "/api/v1/account/export", strings.NewReader(form))
	r.Header.Set("Origin", testOrigin)
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	r.AddCookie(f.alexC)
	w := &cancelAfter{ResponseRecorder: httptest.NewRecorder(), n: 100 << 10, cancel: cancel}
	cut := func() (cut bool) {
		defer func() {
			if p := recover(); p != nil {
				if err, ok := p.(error); !ok || !errors.Is(err, http.ErrAbortHandler) {
					panic(p)
				}
				cut = true
			}
		}()
		f.h.ServeHTTP(w, r)
		return false
	}()
	if !cut {
		t.Fatalf("the export was not cut: %d bytes", w.Body.Len())
	}
	body := w.Body.Bytes()
	if !agecrypt.IsAge(body) || len(body) < 64<<10 {
		t.Fatalf("sent %d bytes, want an age file begun", len(body))
	}
	plain, err := agecrypt.Decrypt(bytes.NewReader(body), exportPass)
	if err != nil {
		t.Fatalf("header: %v", err)
	}
	got, err := io.ReadAll(plain)
	if err == nil {
		t.Fatalf("a cut archive decrypts to the end (%d bytes): its last chunk was written", len(got))
	}
}
