package api

import (
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/quelquun667/orrby/internal/space"
)

// Orrby's own thumbnails of a video go when its preview job runs (it makes
// none of a video). The content did not change, so the feed says nothing:
// an addon that makes posters, refused while they stood, is told by a
// "content" change that it can make its own. A video that already has a
// poster of an addon is left alone.
func TestLosingCoreThumbnailsOfAVideoWritesAContentChange(t *testing.T) {
	m := newMountEnv(t)
	mp4 := "\x00\x00\x00\x18ftypmp42\x00\x00\x00\x00mp42isom" + strings.Repeat("\x00", 64)
	m.write("videos/lost.mp4", mp4)
	m.write("videos/posted.mp4", mp4)
	sid := m.mount("videos")
	ms, err := m.srv.openMount(sid)
	if err != nil {
		t.Fatal(err)
	}
	index := func(name string) string {
		e, err := ms.Stat(t.Context(), space.Ref{Path: name})
		if err != nil {
			t.Fatal(err)
		}
		nid := uuid.NewString()
		m.exec(`INSERT INTO nodes (id, space_id, name, is_dir, size, mime, rel_path, fs_mtime_ns, fs_ctime_ns)
			VALUES (?, ?, ?, 0, ?, 'video/mp4', ?, ?, ?)`, nid, sid, name, e.Size, name, e.ModTime.UnixNano(), e.ChangeTime.UnixNano())
		return nid
	}
	lost, posted := index("lost.mp4"), index("posted.mp4")
	p := &previewEnv{filesTest: &filesTest{filesEnv: &filesEnv{testEnv: m.testEnv}}}
	for _, id := range []string{lost, posted} {
		m.exec(`INSERT INTO thumbnails (node_id, size, object_key, content_type) VALUES (?, 256, ?, 'image/jpeg')`, id, "thumb/"+uuid.NewString())
	}
	// A video with an addon's poster beside Orrby's thumbnails cannot occur
	// through PutThumbnails (refused); the row is written by hand to check
	// that the change is for a video left without any poster only.
	m.exec(`INSERT INTO thumbnails (node_id, size, object_key, content_type, made_by) VALUES (?, 1024, ?, 'image/jpeg', 'videopreviews')`,
		posted, "thumb/"+uuid.NewString())
	content := func(id string) int {
		return p.count(`SELECT count(*) FROM node_changes WHERE node_id = ? AND kind = 'content'`, id)
	}
	before := map[string]int{lost: content(lost), posted: content(posted)}

	p.runJobs()

	if got := content(lost) - before[lost]; got != 1 {
		t.Errorf("a video that lost Orrby's thumbnails: %d content changes written, want 1", got)
	}
	if got := content(posted) - before[posted]; got != 0 {
		t.Errorf("a video that keeps an addon's poster: %d content changes written, want 0", got)
	}
	if c := p.count(`SELECT count(*) FROM thumbnails WHERE node_id = ? AND made_by IS NULL`, lost); c != 0 {
		t.Errorf("Orrby's thumbnails of the video: %d left, want 0", c)
	}
}

// Only a video is told to its addon: a file that is not one (here a text
// that has Orrby's thumbnails from a time it was an image) loses them and
// no "content" change is written for it.
func TestLosingCoreThumbnailsOfANonVideoWritesNoContentChange(t *testing.T) {
	m := newMountEnv(t)
	m.write("docs/notes.txt", "plain words, no picture in here\n")
	sid := m.mount("docs")
	ms, err := m.srv.openMount(sid)
	if err != nil {
		t.Fatal(err)
	}
	e, err := ms.Stat(t.Context(), space.Ref{Path: "notes.txt"})
	if err != nil {
		t.Fatal(err)
	}
	id := uuid.NewString()
	m.exec(`INSERT INTO nodes (id, space_id, name, is_dir, size, mime, rel_path, fs_mtime_ns, fs_ctime_ns)
		VALUES (?, ?, ?, 0, ?, 'text/plain', 'notes.txt', ?, ?)`, id, sid, "notes.txt", e.Size, e.ModTime.UnixNano(), e.ChangeTime.UnixNano())
	m.exec(`INSERT INTO thumbnails (node_id, size, object_key, content_type) VALUES (?, 256, ?, 'image/jpeg')`, id, "thumb/"+uuid.NewString())
	p := &previewEnv{filesTest: &filesTest{filesEnv: &filesEnv{testEnv: m.testEnv}}}
	content := func() int {
		return p.count(`SELECT count(*) FROM node_changes WHERE node_id = ? AND kind = 'content'`, id)
	}
	before := content()

	p.runJobs()

	if c := p.count(`SELECT count(*) FROM thumbnails WHERE node_id = ?`, id); c != 0 {
		t.Fatalf("thumbnails of the text file: %d left, want 0 (the job did not run?)", c)
	}
	if got := content() - before; got != 0 {
		t.Errorf("a file that is not a video: %d content changes written, want 0", got)
	}
}
