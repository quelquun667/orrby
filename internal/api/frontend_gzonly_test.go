package api

import (
	"bytes"
	"compress/gzip"
	"net/http"
	"net/http/httptest"
	"testing"
	"testing/fstest"
)

func gzipOf(t *testing.T, s string) []byte {
	t.Helper()
	var b bytes.Buffer
	zw := gzip.NewWriter(&b)
	if _, err := zw.Write([]byte(s)); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

// The release build keeps only the gzip copy of a file (precompress.mjs
// --drop): a browser that accepts gzip gets the copy as it is, any other gets
// the file decompressed, with its own type, and both learn that the answer
// varies with Accept-Encoding. A path with no file and no copy still gets the
// app shell.
func TestFrontendServesGzipOnlyFiles(t *testing.T) {
	const js = "console.log('only gz');"
	gz := gzipOf(t, js)
	h := frontendHandler(fstest.MapFS{
		"200.html":                       {Data: []byte("<!doctype html><title>shell</title>")},
		"_app/immutable/entry/app.js.gz": {Data: gz},
	})
	do := func(method, accept string) *httptest.ResponseRecorder {
		req := httptest.NewRequestWithContext(t.Context(), method, "/_app/immutable/entry/app.js", nil)
		if accept != "" {
			req.Header.Set("Accept-Encoding", accept)
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec
	}

	rec := do(http.MethodGet, "gzip")
	if rec.Code != http.StatusOK || !bytes.Equal(rec.Body.Bytes(), gz) || rec.Header().Get("Content-Encoding") != "gzip" {
		t.Errorf("gzip accepted: %d %q %q", rec.Code, rec.Header().Get("Content-Encoding"), rec.Body.String())
	}

	for _, accept := range []string{"", "gzip;q=0", "br"} {
		rec = do(http.MethodGet, accept)
		hd := rec.Header()
		if rec.Code != http.StatusOK || rec.Body.String() != js || hd.Get("Content-Encoding") != "" {
			t.Errorf("Accept-Encoding %q: %d %q %q", accept, rec.Code, hd.Get("Content-Encoding"), rec.Body.String())
		}
		if hd.Get("Content-Type") != "text/javascript; charset=utf-8" || hd.Get("Vary") != "Accept-Encoding" {
			t.Errorf("Accept-Encoding %q: type %q, vary %q", accept, hd.Get("Content-Type"), hd.Get("Vary"))
		}
		if hd.Get("Cache-Control") != "public, max-age=31536000, immutable" {
			t.Errorf("Accept-Encoding %q: cache %q", accept, hd.Get("Cache-Control"))
		}
	}

	if rec = do(http.MethodHead, ""); rec.Code != http.StatusOK || rec.Body.Len() != 0 {
		t.Errorf("HEAD: %d, %d bytes", rec.Code, rec.Body.Len())
	}

	req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/files/42", nil)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Body.String() != "<!doctype html><title>shell</title>" {
		t.Errorf("unknown path: %q", rec.Body.String())
	}
}

// A copy that is not gzip (a broken build) is an error, never sent as if it
// were the file.
func TestFrontendBrokenGzipCopy(t *testing.T) {
	h := frontendHandler(fstest.MapFS{"app.js.gz": {Data: []byte("not gzip")}})
	req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/app.js", nil)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusInternalServerError {
		t.Errorf("broken copy: %d %q", rec.Code, rec.Body.String())
	}
}
