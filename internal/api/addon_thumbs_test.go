package api

import (
	"context"
	"errors"
	"image"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"

	"github.com/google/uuid"

	"github.com/quelquun667/orrby/internal/preview"
	"github.com/quelquun667/orrby/internal/space"
	"github.com/quelquun667/orrby/internal/storage"
)

// hookStorage records the thumbnails written, and runs onPut before each.
type hookStorage struct {
	storage.Storage
	mu    sync.Mutex
	put   []string
	onPut func()
}

func (h *hookStorage) Put(ctx context.Context, key string, r io.Reader) (int64, error) {
	if strings.HasPrefix(key, storage.ThumbPrefix) {
		h.mu.Lock()
		h.put = append(h.put, key)
		f := h.onPut
		h.mu.Unlock()
		if f != nil {
			f()
		}
	}
	return h.Storage.Put(ctx, key, r)
}

func (h *hookStorage) written() []string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return append([]string(nil), h.put...)
}

// poster is a video poster an addon hands, in the sizes asked.
func poster(t *testing.T, sizes ...int) []AddonThumbnail {
	t.Helper()
	out := make([]AddonThumbnail, len(sizes))
	for i, s := range sizes {
		out[i] = AddonThumbnail{Size: s, ContentType: "image/jpeg", Data: testJPEG(t, s, s*9/16)}
	}
	return out
}

func (p *previewEnv) addonThumbs(id string) int {
	p.t.Helper()
	return p.count(`SELECT count(*) FROM thumbnails WHERE node_id = ? AND made_by = 'videopreviews'`, id)
}

// thumbWidth fetches the thumbnail of id at size through the route, as the
// grid does, and returns its width (0 when it is not served).
func (p *previewEnv) thumbWidth(id, size string) int {
	p.t.Helper()
	rec := p.do(http.MethodGet, thumbURL(id, size), nil, withCookie(p.alexC))
	if rec.Code != http.StatusOK {
		return 0
	}
	cfg, _, err := image.DecodeConfig(rec.Body)
	if err != nil {
		p.t.Fatalf("thumbnail %s of %s: %v", size, id, err)
	}
	return cfg.Width
}

// An addon's poster is served as any thumbnail; a new one replaces it and
// the old objects go; a change of the file's content drops it.
func TestPutAddonThumbnails(t *testing.T) {
	p := newPreviewEnv(t)
	p.addImage("vid", p.alexSpace, "trip.mp4", []byte("a video, as far as the test goes"), "video/mp4")
	if n := p.node("vid"); n.ThumbState != preview.StateNone {
		t.Fatalf("a new video: thumbnail state %q, want none", n.ThumbState)
	}
	if err := p.srv.PutAddonThumbnails(t.Context(), "videopreviews", "vid", poster(t, 256, 1024)); err != nil {
		t.Fatalf("PutAddonThumbnails() = %v", err)
	}
	if n := p.node("vid"); n.ThumbState != preview.StateReady {
		t.Errorf("thumbnail state = %q, want ready", n.ThumbState)
	}
	if c := p.addonThumbs("vid"); c != 2 {
		t.Errorf("thumbnails made by the addon = %d, want 2", c)
	}
	if w := p.thumbWidth("vid", "256"); w != 256 {
		t.Errorf("256 thumbnail served %d wide", w)
	}
	if w := p.thumbWidth("vid", "1024"); w != 1024 {
		t.Errorf("1024 thumbnail served %d wide", w)
	}
	if c := p.count(`SELECT count(*) FROM pending_blob_deletes`); c != 0 {
		t.Errorf("pending deletes after a stored poster = %d, want 0", c)
	}

	// Made again (a small video: only the 256 one): the old ones go.
	old := p.thumbKeys("vid")
	if err := p.srv.PutAddonThumbnails(t.Context(), "videopreviews", "vid", poster(t, 256)); err != nil {
		t.Fatal(err)
	}
	p.srv.drainBlobDeletes(t.Context())
	for _, k := range old {
		if p.objectExists(k) {
			t.Errorf("replaced poster %s still stored", k)
		}
	}
	current := p.thumbKeys("vid")
	if len(current) != 1 || !p.objectExists(current[0]) {
		t.Fatalf("thumbnails after the second poster = %v", current)
	}

	// The content changes (another upload over it): the poster goes with
	// the old content, and the file shows none until the addon makes one.
	p.exec(`UPDATE nodes SET size = size + 1 WHERE id = 'vid'`)
	if c := p.count(`SELECT count(*) FROM thumbnails WHERE node_id = 'vid'`); c != 0 {
		t.Errorf("thumbnails after a content change = %d, want 0", c)
	}
	if n := p.node("vid"); n.ThumbState != preview.StateNone {
		t.Errorf("thumbnail state after a content change = %q, want none", n.ThumbState)
	}
	p.srv.drainBlobDeletes(t.Context())
	if p.objectExists(current[0]) {
		t.Errorf("poster %s of the old content still stored", current[0])
	}
}

// What PutAddonThumbnails refuses keeps nothing: neither a row nor an
// object it wrote.
func TestPutAddonThumbnailsRefused(t *testing.T) {
	p := newPreviewEnv(t)
	hs := &hookStorage{Storage: p.srv.storage}
	p.srv.storage = hs
	p.addImage("vid", p.alexSpace, "trip.mp4", []byte("a video"), "video/mp4")
	p.addImage("img", p.alexSpace, "photo.png", testPNG(t, 300, 300, 0xff), preview.PNG)
	p.addImage("gone", p.alexSpace, "old.mp4", []byte("a video"), "video/mp4")
	p.runJobs()
	own := p.thumbKeys("img")
	if len(own) != 2 {
		t.Fatalf("the image's own thumbnails = %v", own)
	}
	wantStatus(t, p.do(http.MethodDelete, "/api/v1/nodes/gone", nil, withCookie(p.alexC)), http.StatusNoContent)
	before := len(hs.written())

	bad := map[string][]AddonThumbnail{
		"none":       nil,
		"three":      append(poster(t, 256, 1024), poster(t, 256)...),
		"512":        poster(t, 512),
		"twice 256":  append(poster(t, 256), poster(t, 256)...),
		"a GIF":      {{Size: 256, ContentType: "image/gif", Data: []byte("GIF89a")}},
		"empty":      {{Size: 256, ContentType: "image/jpeg"}},
		"over 4 MiB": {{Size: 256, ContentType: "image/jpeg", Data: make([]byte, maxAddonThumbBytes+1)}},
	}
	for name, thumbs := range bad {
		if err := p.srv.PutAddonThumbnails(t.Context(), "videopreviews", "vid", thumbs); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	if w := len(hs.written()); w != before {
		t.Errorf("refused thumbnails wrote %d objects", w-before)
	}
	for id, want := range map[string]error{"gone": ErrNoFile, "nope": ErrNoFile, "img": ErrHasOwnThumbnails} {
		if err := p.srv.PutAddonThumbnails(t.Context(), "videopreviews", id, poster(t, 256)); !errors.Is(err, want) {
			t.Errorf("%s: PutAddonThumbnails() = %v, want %v", id, err, want)
		}
	}
	if keys := p.thumbKeys("img"); len(keys) != 2 || keys[0] != own[0] || keys[1] != own[1] {
		t.Errorf("the image's own thumbnails became %v (were %v)", keys, own)
	}

	// Made of another content than the file's (it changed, or moved in a
	// mounted space, after ffmpeg read it): refused before anything is
	// written; made of this one, kept.
	cur, err := p.srv.q.GetNode(t.Context(), "vid")
	if err != nil {
		t.Fatal(err)
	}
	read := poster(t, 256)
	read[0].Version = contentVersion(toolVersion(cur) + "older")
	before = len(hs.written())
	if err := p.srv.PutAddonThumbnails(t.Context(), "videopreviews", "vid", read); !errors.Is(err, ErrNoFile) {
		t.Errorf("made of another content: PutAddonThumbnails() = %v, want ErrNoFile", err)
	}
	if w := len(hs.written()); w != before || p.addonThumbs("vid") != 0 {
		t.Errorf("made of another content: %d objects written, %d thumbnails kept", w-before, p.addonThumbs("vid"))
	}
	read[0].Version = contentVersion(toolVersion(cur))
	if err := p.srv.PutAddonThumbnails(t.Context(), "videopreviews", "vid", read); err != nil || p.addonThumbs("vid") != 1 {
		t.Fatalf("made of the file's content: PutAddonThumbnails() = %v, %d thumbnails", err, p.addonThumbs("vid"))
	}
	p.exec(`DELETE FROM thumbnails WHERE node_id = 'vid'`)
	p.exec(`UPDATE nodes SET thumb_state = 'none' WHERE id = 'vid'`)

	// The content changes while the poster is written: it is not kept.
	hs.onPut = func() { p.exec(`UPDATE nodes SET size = size + 1 WHERE id = 'vid'`) }
	if err := p.srv.PutAddonThumbnails(t.Context(), "videopreviews", "vid", poster(t, 256, 1024)); !errors.Is(err, ErrNoFile) {
		t.Errorf("changed meanwhile: PutAddonThumbnails() = %v, want ErrNoFile", err)
	}
	hs.onPut = nil
	if c := p.count(`SELECT count(*) FROM thumbnails WHERE node_id = 'vid'`); c != 0 {
		t.Errorf("changed meanwhile: %d thumbnails kept", c)
	}
	if n := p.node("vid"); n.ThumbState == preview.StateReady {
		t.Error("changed meanwhile: the file says its thumbnail is ready")
	}

	p.srv.drainBlobDeletes(t.Context())
	if c := p.count(`SELECT count(*) FROM pending_blob_deletes`); c != 0 {
		t.Errorf("pending deletes left = %d", c)
	}
	for _, k := range hs.written()[before:] {
		if p.objectExists(k) {
			t.Errorf("object %s of a refused poster still stored", k)
		}
	}
}

// The preview worker of a file it makes no thumbnail of (a video in a
// mounted space, read after the addon made its poster) keeps the poster;
// one that makes thumbnails of its own (an image) replaces it.
func TestPreviewKeepsAddonPosters(t *testing.T) {
	m := newMountEnv(t)
	mp4 := "\x00\x00\x00\x18ftypmp42\x00\x00\x00\x00mp42isom" + strings.Repeat("\x00", 64)
	m.write("videos/trip.mp4", mp4)
	m.write("videos/photo.png", string(testPNG(t, 300, 300, 0xff)))
	sid := m.mount("videos")
	ms, err := m.srv.openMount(sid)
	if err != nil {
		t.Fatal(err)
	}
	index := func(name, mime string) string {
		e, err := ms.Stat(t.Context(), space.Ref{Path: name})
		if err != nil {
			t.Fatal(err)
		}
		nid := uuid.NewString()
		m.exec(`INSERT INTO nodes (id, space_id, name, is_dir, size, mime, rel_path, fs_mtime_ns, fs_ctime_ns)
			VALUES (?, ?, ?, 0, ?, ?, ?, ?, ?)`, nid, sid, name, e.Size, mime, name, e.ModTime.UnixNano(), e.ChangeTime.UnixNano())
		return nid
	}
	vid := index("trip.mp4", "video/mp4")
	img := index("photo.png", preview.PNG)
	p := &previewEnv{filesTest: &filesTest{filesEnv: &filesEnv{testEnv: m.testEnv}}}

	for _, id := range []string{vid, img} {
		if err := p.srv.PutAddonThumbnails(t.Context(), "videopreviews", id, poster(t, 256)); err != nil {
			t.Fatalf("PutAddonThumbnails(%s) = %v", id, err)
		}
	}
	posters := map[string][]string{vid: p.thumbKeys(vid), img: p.thumbKeys(img)}
	if !strings.HasPrefix(posters[vid][0], mountedThumbPrefix) {
		t.Errorf("poster of a mounted file stored at %s, want under the data folder", posters[vid][0])
	}
	p.runJobs()
	p.srv.drainBlobDeletes(t.Context())

	if n := p.node(vid); n.ThumbState != preview.StateReady {
		t.Errorf("video after the preview worker: state %q, want ready", n.ThumbState)
	}
	if keys := p.thumbKeys(vid); len(keys) != 1 || keys[0] != posters[vid][0] || !p.objectExists(keys[0]) {
		t.Errorf("video after the preview worker: thumbnails %v, want the poster %v", keys, posters[vid])
	}
	if c := p.addonThumbs(img); c != 0 {
		t.Errorf("image: %d posters left beside its own thumbnails", c)
	}
	if keys := p.thumbKeys(img); len(keys) != 2 {
		t.Errorf("image: thumbnails %v, want its own 256 and 1024", keys)
	}
	if p.objectExists(posters[img][0]) {
		t.Errorf("image: replaced poster %s still stored", posters[img][0])
	}
}
