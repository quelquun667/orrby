package api

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"
)

// The manifest and the icons of the app are part of the build, served to
// anyone: a browser fetches them before any login (and the login page itself
// is where it offers to install). The manifest's type must be the manifest
// one whatever the machine's own table says (the image has no
// /etc/mime.types, and Go's table has no ".webmanifest").
func TestManifestAndIconsNeedNoSession(t *testing.T) {
	e := newEnv(t)
	admin := e.setupAdmin()

	for _, tc := range []struct{ target, ctype, body string }{
		{"/manifest.webmanifest", "application/manifest+json", `{"name":"Orrby"}`},
		{"/icons/icon-192.png", "image/png", "\x89PNG"},
	} {
		// Without a cookie, and with one: the same answer, nothing set.
		for _, c := range []*http.Cookie{nil, admin} {
			var opts []reqOpt
			if c != nil {
				opts = append(opts, withCookie(c))
			}
			rec := e.do(http.MethodGet, tc.target, nil, opts...)
			if rec.Code != http.StatusOK || rec.Body.String() != tc.body {
				t.Fatalf("GET %s (cookie %v): %d %q", tc.target, c != nil, rec.Code, rec.Body.String())
			}
			hd := rec.Header()
			if got := hd.Get("Content-Type"); got != tc.ctype {
				t.Errorf("GET %s: Content-Type = %q, want %q", tc.target, got, tc.ctype)
			}
			if got := hd.Get("Cache-Control"); got != "no-cache" {
				t.Errorf("GET %s: Cache-Control = %q, want no-cache", tc.target, got)
			}
			if got := hd.Get("Set-Cookie"); got != "" {
				t.Errorf("GET %s: sets a cookie: %q", tc.target, got)
			}
		}
	}
}

// The release build keeps only the gzip copy of most files: the manifest
// keeps its type whether the browser takes the copy or gets it decompressed.
func TestManifestTypeSurvivesGzipCopy(t *testing.T) {
	const manifest = `{"name":"Orrby"}`
	gz := gzipOf(t, manifest)
	h := frontendHandler(fstest.MapFS{
		"200.html":                {Data: []byte("<!doctype html><title>shell</title>")},
		"manifest.webmanifest.gz": {Data: gz},
	})
	for _, accept := range []string{"gzip", ""} {
		req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/manifest.webmanifest", nil)
		if accept != "" {
			req.Header.Set("Accept-Encoding", accept)
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)

		if got := rec.Header().Get("Content-Type"); got != "application/manifest+json" {
			t.Errorf("Accept-Encoding %q: Content-Type = %q", accept, got)
		}
		wantBody := []byte(manifest)
		if accept == "gzip" {
			wantBody = gz
		}
		if rec.Code != http.StatusOK || !bytes.Equal(rec.Body.Bytes(), wantBody) {
			t.Errorf("Accept-Encoding %q: %d %q", accept, rec.Code, rec.Body.String())
		}
	}
}

// The shell's policy names the manifest: it must come from the page's own
// origin and nowhere else.
func TestShellCSPNamesTheManifest(t *testing.T) {
	rec := serve(t, newTestRouter(), http.MethodGet, "/files")
	csp := rec.Header().Get("Content-Security-Policy")
	if !strings.Contains(csp, "manifest-src 'self';") {
		t.Errorf("shell CSP %q lacks manifest-src 'self'", csp)
	}
}

// The gzip copy and the decompressed bytes are different representations: a
// validator from one must not give a 304 for the other.
func TestManifestETagDiffersPerEncoding(t *testing.T) {
	h := frontendHandler(fstest.MapFS{
		"200.html":                {Data: []byte("<!doctype html><title>shell</title>")},
		"manifest.webmanifest.gz": {Data: gzipOf(t, `{"name":"Orrby"}`)},
	})
	tagFor := func(accept string) string {
		req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/manifest.webmanifest", nil)
		if accept != "" {
			req.Header.Set("Accept-Encoding", accept)
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec.Header().Get("ETag")
	}
	if gz, id := tagFor("gzip"), tagFor(""); gz == "" || gz == id {
		t.Errorf("ETag with gzip %q, without %q: want two different tags", gz, id)
	}
}

// The manifest and the icons carry a validator:the browser revalidates them
// with If-None-Match and gets a 304 instead of the whole file again.
func TestManifestAndIconsRevalidateWith304(t *testing.T) {
	gzManifest := gzipOf(t, `{"name":"Orrby"}`)
	h := frontendHandler(fstest.MapFS{
		"200.html":                {Data: []byte("<!doctype html><title>shell</title>")},
		"manifest.webmanifest.gz": {Data: gzManifest},
		"icon-192.png":            {Data: []byte("png-bytes")},
	})
	for _, tc := range []struct{ path, accept string }{
		{"/manifest.webmanifest", "gzip"},
		{"/manifest.webmanifest", ""},
		{"/icon-192.png", ""},
	} {
		get := func(inm string) *httptest.ResponseRecorder {
			req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, tc.path, nil)
			if tc.accept != "" {
				req.Header.Set("Accept-Encoding", tc.accept)
			}
			if inm != "" {
				req.Header.Set("If-None-Match", inm)
			}
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)
			return rec
		}
		first := get("")
		tag := first.Header().Get("ETag")
		if first.Code != http.StatusOK || tag == "" {
			t.Fatalf("%s (%q): first answer %d, ETag %q", tc.path, tc.accept, first.Code, tag)
		}
		second := get(tag)
		if second.Code != http.StatusNotModified || second.Body.Len() != 0 {
			t.Errorf("%s (%q): with the ETag: %d, %d body bytes", tc.path, tc.accept, second.Code, second.Body.Len())
		}
		if other := get(`"other"`); other.Code != http.StatusOK {
			t.Errorf("%s (%q): another tag got %d", tc.path, tc.accept, other.Code)
		}
	}
}
