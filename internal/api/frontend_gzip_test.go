package api

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"
)

// A file with a gzip copy in the build goes out as that copy to a browser
// that accepts gzip, with its own type; to others, as it is. Vary says the
// answer depends on Accept-Encoding. A file without a copy (an image, a
// file gzip did not shrink) is never marked as compressed.
func TestFrontendServesGzipCopies(t *testing.T) {
	files := fstest.MapFS{
		"200.html":                       {Data: []byte("<!doctype html><title>shell</title>")},
		"200.html.gz":                    {Data: []byte("GZ-SHELL")},
		"_app/immutable/entry/app.js":    {Data: []byte("console.log(1)")},
		"_app/immutable/entry/app.js.gz": {Data: []byte("GZ-APP")},
		"_app/immutable/w.mjs":           {Data: []byte("worker")},
		"_app/immutable/w.mjs.gz":        {Data: []byte("GZ-WORKER")},
		"favicon.png":                    {Data: []byte("\x89PNG")},
	}
	h := frontendHandler(files)
	get := func(path, accept string) *httptest.ResponseRecorder {
		req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, path, nil)
		if accept != "" {
			req.Header.Set("Accept-Encoding", accept)
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec
	}
	for _, c := range []struct {
		path, accept, body, encoding, ctype string
		vary                                bool
	}{
		{"/_app/immutable/entry/app.js", "gzip, deflate, br", "GZ-APP", "gzip", "text/javascript; charset=utf-8", true},
		{"/_app/immutable/entry/app.js", "", "console.log(1)", "", "text/javascript; charset=utf-8", true},
		{"/_app/immutable/entry/app.js", "br", "console.log(1)", "", "text/javascript; charset=utf-8", true},
		{"/_app/immutable/entry/app.js", "gzip;q=0, br", "console.log(1)", "", "text/javascript; charset=utf-8", true},
		{"/_app/immutable/entry/app.js", "*", "console.log(1)", "", "text/javascript; charset=utf-8", true},
		{"/_app/immutable/entry/app.js", "GZIP;Q=0.5", "GZ-APP", "gzip", "text/javascript; charset=utf-8", true},
		{"/_app/immutable/w.mjs", "gzip", "GZ-WORKER", "gzip", "text/javascript; charset=utf-8", true},
		{"/favicon.png", "gzip", "\x89PNG", "", "image/png", false},
		{"/some/route", "gzip", "GZ-SHELL", "gzip", "text/html; charset=utf-8", true},
		{"/some/route", "identity", "<!doctype html><title>shell</title>", "", "text/html; charset=utf-8", true},
	} {
		rec := get(c.path, c.accept)
		hd := rec.Header()
		if rec.Code != http.StatusOK || rec.Body.String() != c.body || hd.Get("Content-Encoding") != c.encoding ||
			hd.Get("Content-Type") != c.ctype || strings.Contains(hd.Get("Vary"), "Accept-Encoding") != c.vary {
			t.Errorf("%s (%q): %d %q, headers %v", c.path, c.accept, rec.Code, rec.Body.String(), hd)
		}
	}
	// Immutable files keep their cache, gzip or not.
	if cc := get("/_app/immutable/w.mjs", "gzip").Header().Get("Cache-Control"); !strings.Contains(cc, "immutable") {
		t.Errorf("Cache-Control = %q", cc)
	}
	// A range asked of a gzip copy gets the whole copy, not a slice of it.
	req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/_app/immutable/w.mjs", nil)
	req.Header.Set("Accept-Encoding", "gzip")
	req.Header.Set("Range", "bytes=0-1")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || rec.Body.String() != "GZ-WORKER" {
		t.Errorf("range on a gzip copy: %d %q", rec.Code, rec.Body.String())
	}
}

// The file routes of the API never answer gzip: a browser that accepts it
// gets the file as it is.
func TestFileRoutesAreNotCompressed(t *testing.T) {
	p := newPreviewEnv(t)
	p.addImage("txt", p.alexSpace, "a.txt", []byte(strings.Repeat("hello ", 1000)), "text/plain")
	for _, path := range []string{"/api/v1/nodes/txt/content", "/api/v1/nodes/txt/download"} {
		rec := p.do(http.MethodGet, path, nil, withCookie(p.alexC), withHeader("Accept-Encoding", "gzip"))
		if rec.Header().Get("Content-Encoding") != "" || rec.Body.Len() != 6000 {
			t.Errorf("%s: %q, %d bytes", path, rec.Header().Get("Content-Encoding"), rec.Body.Len())
		}
	}
}
