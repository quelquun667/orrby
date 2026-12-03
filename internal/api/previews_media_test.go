package api

import (
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/quelquun667/orrby/internal/preview"
	"github.com/quelquun667/orrby/internal/storage"
)

// The player of the viewer seeks by asking for a range in the middle of the
// file: the answer must come at once, without reading what comes before, even
// from a file of 2 GiB on the local disk.
func TestContentRangeInTheMiddleOfAHugeVideo(t *testing.T) {
	p := newPreviewEnv(t)
	local, err := storage.NewLocal(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	p.srv.storage = local

	const size = int64(2) << 30
	key := uuid.NewString()
	path := filepath.Join(t.TempDir(), "big")
	f, err := os.Create(path) //nolint:gosec // G304: a path of the test's own folder
	if err != nil {
		t.Fatal(err)
	}
	// A sparse file: 2 GiB long, its bytes zero but for the ones of a marker.
	if err := f.Truncate(size); err != nil {
		t.Fatal(err)
	}
	marker := []byte("MIDDLE-OF-THE-FILE")
	if _, err := f.WriteAt(marker, size/2); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := local.Adopt(t.Context(), key, path); err != nil {
		t.Fatal(err)
	}
	p.exec(`INSERT INTO nodes (id, space_id, name, is_dir, size, mime, object_key) VALUES (?, ?, ?, 0, ?, ?, ?)`,
		"movie", p.alexSpace, "holiday.mp4", size, preview.MP4, key)

	from := size / 2
	rng := "bytes=" + itoa(from) + "-" + itoa(from+int64(len(marker))-1)
	start := time.Now()
	rec := p.do(http.MethodGet, "/api/v1/nodes/movie/content", nil, withCookie(p.alexC), withHeader("Range", rng))
	took := time.Since(start)

	wantStatus(t, rec, http.StatusPartialContent)
	if rec.Body.String() != string(marker) {
		t.Errorf("body = %q, want the marker", rec.Body.String())
	}
	if want := "bytes " + itoa(from) + "-" + itoa(from+int64(len(marker))-1) + "/" + itoa(size); rec.Header().Get("Content-Range") != want {
		t.Errorf("Content-Range = %q, want %q", rec.Header().Get("Content-Range"), want)
	}
	h := rec.Header()
	if h.Get("Content-Type") != preview.MP4 || !strings.HasPrefix(h.Get("Content-Disposition"), "inline;") ||
		h.Get("X-Content-Type-Options") != "nosniff" || h.Get("Content-Security-Policy") != "sandbox; default-src 'none'" ||
		h.Get("Accept-Ranges") != "bytes" {
		t.Errorf("headers = %v", h)
	}
	// The limit of the issue is 100 ms; the race detector slows a handler
	// down, so the check leaves it room and still fails for a handler that
	// reads the first gigabyte.
	if took > 250*time.Millisecond {
		t.Errorf("a range in the middle of 2 GiB took %v", took)
	}

	// A range at the very end, as a player asks for the index of an MP4.
	rec = p.do(http.MethodGet, "/api/v1/nodes/movie/content", nil, withCookie(p.alexC), withHeader("Range", "bytes=-4"))
	wantStatus(t, rec, http.StatusPartialContent)
	if rec.Body.Len() != 4 {
		t.Errorf("suffix range answered %d bytes", rec.Body.Len())
	}
}

func itoa(n int64) string { return strconv.FormatInt(n, 10) }

// Audio and video are shown as themselves, sandboxed, with Range; what a
// browser does not play is a download.
func TestContentRouteMedia(t *testing.T) {
	p := newPreviewEnv(t)
	files := []struct {
		id, name, mime, ctype, kind string
	}{
		{"mp4", "a.mp4", preview.MP4, preview.MP4, "inline"},
		{"webm", "a.webm", preview.WebM, preview.WebM, "inline"},
		{"mp3", "a.mp3", preview.MP3, preview.MP3, "inline"},
		{"m4a", "a.m4a", preview.M4A, preview.M4A, "inline"},
		{"ogg", "a.ogg", preview.OggAudio, preview.OggAudio, "inline"},
		{"flac", "a.flac", preview.FLAC, preview.FLAC, "inline"},
		{"wav", "a.wav", preview.WAV, preview.WAV, "inline"},
		{"wave", "old.wav", "audio/wave", preview.WAV, "inline"},
		{"mkv", "a.mkv", preview.Matroska, "application/octet-stream", "attachment"},
		{"mov", "a.mov", "video/quicktime", "application/octet-stream", "attachment"},
	}
	const content = "0123456789abcdef"
	for _, f := range files {
		p.addImage(f.id, p.alexSpace, f.name, []byte(content), f.mime)
	}
	for _, f := range files {
		rec := p.do(http.MethodGet, "/api/v1/nodes/"+f.id+"/content", nil, withCookie(p.alexC))
		wantStatus(t, rec, http.StatusOK)
		h := rec.Header()
		if h.Get("Content-Type") != f.ctype || !strings.HasPrefix(h.Get("Content-Disposition"), f.kind+"; filename=") ||
			h.Get("X-Content-Type-Options") != "nosniff" || h.Get("Content-Security-Policy") != "sandbox; default-src 'none'" {
			t.Errorf("%s: headers = %v", f.name, h)
		}
		rec = p.do(http.MethodGet, "/api/v1/nodes/"+f.id+"/content", nil, withCookie(p.alexC), withHeader("Range", "bytes=4-7"))
		wantStatus(t, rec, http.StatusPartialContent)
		if rec.Body.String() != "4567" {
			t.Errorf("%s: range body = %q", f.name, rec.Body.String())
		}
	}
	// Someone who cannot see the file gets nothing, media or not.
	wantError(t, p.do(http.MethodGet, "/api/v1/nodes/mp4/content", nil, withCookie(p.adminC)), http.StatusNotFound, "not_found")
	wantError(t, p.do(http.MethodGet, "/api/v1/nodes/mp4/content", nil), http.StatusUnauthorized, "unauthenticated")
}
