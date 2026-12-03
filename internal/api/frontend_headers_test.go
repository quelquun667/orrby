package api

import (
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"
	"testing/fstest"
)

// Accept-Encoding: what takes gzip. "*" and a weight of 0 do not, x-gzip
// does, and a weight that cannot be read refuses it.
func TestAcceptsGzip(t *testing.T) {
	for header, want := range map[string]bool{
		"gzip": true, "x-gzip": true, "GZIP": true, "br, gzip;q=0.5": true, " gzip ; q=1 ": true,
		"": false, "*": false, "identity": false, "br": false, "gzip;q=0": false, "gzip;q=0.0": false,
		"gzip;q=abc": false, "x-gzip;q=0": false, "gzip;q=0, x-gzip": false,
	} {
		if got := acceptsGzip(header); got != want {
			t.Errorf("acceptsGzip(%q) = %v, want %v", header, got, want)
		}
	}
}

// The page of the app says how long it is, compressed or not.
func TestFrontendShellContentLength(t *testing.T) {
	h := frontendHandler(fstest.MapFS{
		"200.html":    {Data: []byte("<!doctype html><title>shell</title>")},
		"200.html.gz": {Data: []byte("GZ-SHELL")},
	})
	for accept, want := range map[string]int{"gzip": len("GZ-SHELL"), "": len("<!doctype html><title>shell</title>")} {
		req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/some/route", nil)
		if accept != "" {
			req.Header.Set("Accept-Encoding", accept)
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if got := rec.Header().Get("Content-Length"); got != strconv.Itoa(want) {
			t.Errorf("%q: Content-Length = %q, want %d", accept, got, want)
		}
	}
}
