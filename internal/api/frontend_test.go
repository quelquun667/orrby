package api

import (
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"testing"
	"testing/fstest"
)

func TestFrontendServesShellForAppRoutes(t *testing.T) {
	h := newTestRouter()
	for _, target := range []string{"/", "/files/some/folder", "/_app", "/../go.mod", "/200.html/x"} {
		t.Run(target, func(t *testing.T) {
			rec := serve(t, h, http.MethodGet, target)

			if rec.Code != http.StatusOK {
				t.Fatalf("status = %d, want %d", rec.Code, http.StatusOK)
			}
			if got := rec.Body.String(); !strings.Contains(got, "<title>shell</title>") {
				t.Errorf("body = %q, want the app shell", got)
			}
			if got := rec.Header().Get("Content-Type"); got != "text/html; charset=utf-8" {
				t.Errorf("Content-Type = %q, want text/html", got)
			}
			if got := rec.Header().Get("Cache-Control"); got != "no-cache" {
				t.Errorf("Cache-Control = %q, want no-cache", got)
			}
		})
	}
}

// A tab older than the server asks for a chunk of the previous build: it must
// get a 404, not the app shell with a 200 (HTML sent for a script).
func TestFrontendMissingBuildFileIs404(t *testing.T) {
	h := newTestRouter()
	for _, target := range []string{
		"/_app/immutable/chunks/gone.js",
		"/_app/immutable/",
		"/_app/nope/deeper/x.css",
		"/_app/../_app/immutable/gone.js",
	} {
		t.Run(target, func(t *testing.T) {
			rec := serve(t, h, http.MethodGet, target)

			if rec.Code != http.StatusNotFound {
				t.Fatalf("status = %d, want %d", rec.Code, http.StatusNotFound)
			}
			if strings.Contains(rec.Body.String(), "<title>shell</title>") {
				t.Errorf("body = %q, want no app shell", rec.Body.String())
			}
			if got := rec.Header().Get("Cache-Control"); got != "no-store" {
				t.Errorf("Cache-Control = %q, want no-store (never cache a miss)", got)
			}
		})
	}
}

func TestFrontendServesFiles(t *testing.T) {
	h := newTestRouter()
	tests := []struct {
		target, body, cache string
	}{
		{"/_app/immutable/app.1a.js", "console.log(1)", "public, max-age=31536000, immutable"},
		{"/_app/version.json", `{"version":"1"}`, "no-cache"},
		{"/robots.txt", "User-agent: *\nDisallow: /\n", "no-cache"},
	}
	for _, tt := range tests {
		t.Run(tt.target, func(t *testing.T) {
			rec := serve(t, h, http.MethodGet, tt.target)

			if rec.Code != http.StatusOK {
				t.Fatalf("status = %d, want %d", rec.Code, http.StatusOK)
			}
			if got := rec.Body.String(); got != tt.body {
				t.Errorf("body = %q, want %q", got, tt.body)
			}
			if got := rec.Header().Get("Cache-Control"); got != tt.cache {
				t.Errorf("Cache-Control = %q, want %q", got, tt.cache)
			}
		})
	}
}

func TestFrontendHead(t *testing.T) {
	rec := serve(t, newTestRouter(), http.MethodHead, "/")
	if rec.Code != http.StatusOK {
		t.Errorf("HEAD / status = %d, want %d", rec.Code, http.StatusOK)
	}
}

func TestFrontendRejectsOtherMethods(t *testing.T) {
	rec := serve(t, newTestRouter(), http.MethodPost, "/files")
	if rec.Code != http.StatusMethodNotAllowed {
		t.Errorf("POST /files status = %d, want %d", rec.Code, http.StatusMethodNotAllowed)
	}
}

func TestFrontendNotBuilt(t *testing.T) {
	h := NewRouter(slog.New(slog.NewTextHandler(io.Discard, nil)), fstest.MapFS{})
	rec := serve(t, h, http.MethodGet, "/")
	if rec.Code != http.StatusServiceUnavailable {
		t.Errorf("status = %d, want %d", rec.Code, http.StatusServiceUnavailable)
	}
}

func TestUnknownAPIRouteIsJSON(t *testing.T) {
	for _, target := range []string{"/api", "/api/", "/api/v1/nope"} {
		t.Run(target, func(t *testing.T) {
			rec := serve(t, newTestRouter(), http.MethodGet, target)

			if rec.Code != http.StatusNotFound {
				t.Fatalf("status = %d, want %d", rec.Code, http.StatusNotFound)
			}
			if got := rec.Header().Get("Content-Type"); got != "application/json" {
				t.Errorf("Content-Type = %q, want application/json", got)
			}
			var body errorBody
			if err := json.NewDecoder(rec.Body).Decode(&body); err != nil {
				t.Fatalf("decode error body: %v", err)
			}
			if body.Error.Code != "not_found" {
				t.Errorf("error code = %q, want not_found", body.Error.Code)
			}
		})
	}
}
