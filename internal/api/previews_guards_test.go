package api

import (
	"net/http"
	"strings"
	"testing"

	"github.com/quelquun667/orrby/internal/preview"
	"github.com/quelquun667/orrby/internal/space"
)

// A file's URL stays the same when it changes: the content and the
// download are never kept by a shared cache, and checked again before each
// reuse.
func TestFileRoutesCacheControl(t *testing.T) {
	p := newPreviewEnv(t)
	p.addImage("png", p.alexSpace, "a.png", testPNG(t, 10, 10, 0xff), preview.PNG)
	for _, path := range []string{"/api/v1/nodes/png/content", "/api/v1/nodes/png/download"} {
		rec := p.do(http.MethodGet, path, nil, withCookie(p.alexC))
		wantStatus(t, rec, http.StatusOK)
		if got := rec.Header().Get("Cache-Control"); got != "private, no-cache" {
			t.Errorf("%s: Cache-Control = %q", path, got)
		}
	}
}

// ?as=svg answers an SVG as image/svg+xml, sandboxed, only when its content
// is an SVG: not an HTML page the index calls SVG, not a PNG; and as= takes
// no other value.
func TestContentAsSVG(t *testing.T) {
	p := newPreviewEnv(t)
	svg := `<?xml version="1.0"?><svg xmlns="http://www.w3.org/2000/svg" onload="alert(1)"><rect/></svg>`
	p.addImage("svg", p.alexSpace, "logo.svg", []byte(svg), preview.SVG)
	p.addImage("liar", p.alexSpace, "page.svg", []byte("<!doctype html><script>alert(1)</script>"), preview.SVG)
	p.addImage("png", p.alexSpace, "a.svg", testPNG(t, 10, 10, 0xff), preview.SVG)

	rec := p.do(http.MethodGet, "/api/v1/nodes/svg/content?as=svg", nil, withCookie(p.alexC))
	wantStatus(t, rec, http.StatusOK)
	h := rec.Header()
	if h.Get("Content-Type") != "image/svg+xml" || h.Get("Content-Security-Policy") != "sandbox; default-src 'none'" ||
		h.Get("X-Content-Type-Options") != "nosniff" || !strings.HasPrefix(h.Get("Content-Disposition"), "inline; filename=") ||
		h.Get("Cache-Control") != "private, no-cache" {
		t.Errorf("headers = %v", h)
	}
	if rec.Body.String() != svg {
		t.Errorf("body = %q", rec.Body.String())
	}
	rec = p.do(http.MethodGet, "/api/v1/nodes/svg/content?as=svg", nil, withCookie(p.alexC), withHeader("Range", "bytes=0-4"))
	wantStatus(t, rec, http.StatusPartialContent)
	if rec.Body.String() != "<?xml" {
		t.Errorf("range = %q", rec.Body.String())
	}
	// Without as, the same file stays text.
	if ct := p.do(http.MethodGet, "/api/v1/nodes/svg/content", nil, withCookie(p.alexC)).Header().Get("Content-Type"); ct != "text/plain; charset=utf-8" {
		t.Errorf("without as: %q", ct)
	}
	for _, u := range []string{"liar/content?as=svg", "png/content?as=svg", "svg/content?as=html", "svg/content?as=SVG"} {
		rec := p.do(http.MethodGet, "/api/v1/nodes/"+u, nil, withCookie(p.alexC))
		body := rec.Body.String()
		wantError(t, rec, http.StatusUnprocessableEntity, "validation")
		if !strings.Contains(body, `"as"`) || strings.Contains(body, "script") {
			t.Errorf("%s: %s", u, body)
		}
	}
	// Rights first: no 422 that would tell a stranger the file exists.
	wantError(t, p.do(http.MethodGet, "/api/v1/nodes/svg/content?as=html", nil, withCookie(p.adminC)), http.StatusNotFound, "not_found")
}

// Below read (a drop box: send only), the content and the thumbnail of a
// file are as unknown as a file that does not exist.
func TestPreviewDropLevel(t *testing.T) {
	p := newPreviewEnv(t)
	p.exec(`INSERT INTO spaces (id, name, type) VALUES (200, 'Team', 'managed')`)
	p.grant("", "drop")
	p.addImage("img", 200, "photo.png", testPNG(t, 300, 200, 0xff), preview.PNG)
	p.runJobs()
	if p.node("img").ThumbState != preview.StateReady {
		t.Fatal("no thumbnail made")
	}
	urls := []string{"/api/v1/nodes/img/content", thumbURL("img", "")}
	for _, u := range urls {
		wantError(t, p.do(http.MethodGet, u, nil, withCookie(p.alexC)), http.StatusNotFound, "not_found")
	}
	p.exec(`UPDATE acl_entries SET level = 'read' WHERE space_id = 200`)
	for _, u := range urls {
		wantStatus(t, p.do(http.MethodGet, u, nil, withCookie(p.alexC)), http.StatusOK)
	}
}

// Thumbnails that exist are not served when the state is not ready: a file
// that changed (pending again) must not show the picture of its old content.
func TestThumbnailOnlyWhenReady(t *testing.T) {
	p := newPreviewEnv(t)
	p.addImage("img", p.alexSpace, "photo.png", testPNG(t, 300, 200, 0xff), preview.PNG)
	p.runJobs()
	if len(p.thumbKeys("img")) == 0 {
		t.Fatal("no thumbnail made")
	}
	for _, state := range []string{preview.StatePending, preview.StateFailed, preview.StateNone} {
		p.exec(`UPDATE nodes SET thumb_state = ? WHERE id = 'img'`, state)
		wantError(t, p.do(http.MethodGet, thumbURL("img", ""), nil, withCookie(p.alexC)), http.StatusNotFound, "thumbnail_unavailable")
	}
	p.exec(`UPDATE nodes SET thumb_state = 'ready' WHERE id = 'img'`)
	wantStatus(t, p.do(http.MethodGet, thumbURL("img", ""), nil, withCookie(p.alexC)), http.StatusOK)
}

// A folder of a mounted space has no content and no thumbnail, even with
// rights on it; a mounted file's thumbnail is still served while the folder
// is offline.
func TestPreviewMountedFolderAndOffline(t *testing.T) {
	m := newMountEnv(t)
	m.write("photos/sub/a.png", string(testPNG(t, 300, 200, 0xff)))
	id := m.mount("photos", map[string]any{"userId": m.alexID, "level": "read"})
	dir := m.index(id, "", "sub", true)
	for _, u := range []string{"/api/v1/nodes/" + dir + "/content", thumbURL(dir, "")} {
		wantError(t, m.do(http.MethodGet, u, nil, withCookie(m.alexC)), http.StatusNotFound, "not_found")
	}
	file := m.index(id, dir, "a.png", false)
	ms, err := m.srv.openMount(id)
	if err != nil {
		t.Fatal(err)
	}
	e, err := ms.Stat(t.Context(), space.Ref{Path: "sub/a.png"})
	if err != nil {
		t.Fatal(err)
	}
	m.exec(`UPDATE nodes SET mime = 'image/png', size = ?, fs_mtime_ns = ?, fs_ctime_ns = ? WHERE id = ?`,
		e.Size, e.ModTime.UnixNano(), e.ChangeTime.UnixNano(), file)
	p := &previewEnv{filesTest: &filesTest{filesEnv: &filesEnv{testEnv: m.testEnv}}}
	p.runJobs()
	if p.node(file).ThumbState != preview.StateReady {
		t.Fatalf("the mounted file was not thumbnailed (state %q): the offline case needs it", p.node(file).ThumbState)
	}
	m.fm.mu.Lock()
	delete(m.fm.spaces, id)
	m.fm.mu.Unlock()
	wantStatus(t, m.do(http.MethodGet, thumbURL(file, ""), nil, withCookie(m.alexC)), http.StatusOK)
	// Offline, the rights still hold: without them, nothing.
	m.exec(`DELETE FROM acl_entries WHERE space_id = ?`, id)
	wantError(t, m.do(http.MethodGet, thumbURL(file, ""), nil, withCookie(m.alexC)), http.StatusNotFound, "not_found")
}
