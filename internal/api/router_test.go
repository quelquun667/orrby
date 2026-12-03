package api

import (
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"
	"testing/fstest"
)

var testFrontend = fstest.MapFS{
	"200.html":                 {Data: []byte("<!doctype html><title>shell</title>")},
	"robots.txt":               {Data: []byte("User-agent: *\nDisallow: /\n")},
	"_app/immutable/app.1a.js": {Data: []byte("console.log(1)")},
	"_app/version.json":        {Data: []byte(`{"version":"1"}`)},
	"manifest.webmanifest":     {Data: []byte(`{"name":"Orrby"}`)},
	"icons/icon-192.png":       {Data: []byte("\x89PNG")},
}

func newTestRouter() http.Handler {
	return NewRouter(slog.New(slog.NewTextHandler(io.Discard, nil)), testFrontend)
}

func serve(t *testing.T, h http.Handler, method, target string) *httptest.ResponseRecorder {
	t.Helper()
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), method, target, nil))
	return rec
}

func TestHealthz(t *testing.T) {
	rec := serve(t, newTestRouter(), http.MethodGet, "/healthz")

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d", rec.Code, http.StatusOK)
	}
	if got := rec.Body.String(); got != "ok\n" {
		t.Errorf("body = %q, want %q", got, "ok\n")
	}
}

// A link in a shared Markdown file must not make the browser resolve its host
// name before any click.
func TestSecurityHeadersDNSPrefetchOff(t *testing.T) {
	rec := serve(t, newTestRouter(), http.MethodGet, "/healthz")

	if got := rec.Header().Get("X-DNS-Prefetch-Control"); got != "off" {
		t.Errorf("X-DNS-Prefetch-Control = %q, want %q", got, "off")
	}
}

func TestSecurityHeaders(t *testing.T) {
	rec := serve(t, newTestRouter(), http.MethodGet, "/healthz")

	want := map[string]string{
		"X-Content-Type-Options": "nosniff",
		"X-Frame-Options":        "DENY",
		"Referrer-Policy":        "same-origin",
	}
	for name, value := range want {
		if got := rec.Header().Get(name); got != value {
			t.Errorf("%s = %q, want %q", name, got, value)
		}
	}
}
