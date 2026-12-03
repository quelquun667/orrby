package addonhost

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"testing"
	"time"

	"github.com/quelquun667/orrby/internal/addon"
	"github.com/quelquun667/orrby/internal/addons/videopreviews"
	"github.com/quelquun667/orrby/internal/api"
	"github.com/quelquun667/orrby/internal/tools"
)

// seedPosters puts four files in the database: a video with posters of the
// Video previews addon, a video with a poster of another addon, an image
// with Orrby's own thumbnails, and a video whose content will change.
func seedPosters(t *testing.T, reg *Registry) {
	t.Helper()
	for _, q := range []string{
		`INSERT INTO spaces (id, name, type) VALUES (300, 'Team', 'managed')`,
		`INSERT INTO nodes (id, space_id, parent_id, name, is_dir, mime, size, object_key, thumb_state)
		 VALUES ('clip', 300, NULL, 'clip.mp4', 0, 'video/mp4', 10, 'blobs/clip', 'ready'),
		        ('other', 300, NULL, 'other.mkv', 0, 'video/x-matroska', 10, 'blobs/other', 'ready'),
		        ('photo', 300, NULL, 'photo.jpg', 0, 'image/jpeg', 10, 'blobs/photo', 'ready'),
		        ('edit', 300, NULL, 'edit.mov', 0, 'video/quicktime', 10, 'blobs/edit', 'ready')`,
		`INSERT INTO thumbnails (node_id, size, object_key, content_type, made_by) VALUES
		 ('clip', 256, 'thumbs/clip-256', 'image/jpeg', 'videopreviews'),
		 ('clip', 1024, 'thumbs/clip-1024', 'image/jpeg', 'videopreviews'),
		 ('other', 256, 'thumbs/other-256', 'image/jpeg', 'otheraddon'),
		 ('photo', 256, 'thumbs/photo-256', 'image/jpeg', NULL),
		 ('edit', 256, 'thumbs/edit-256', 'image/jpeg', 'videopreviews')`,
	} {
		if _, err := reg.db.ExecContext(t.Context(), q); err != nil {
			t.Fatal(err)
		}
	}
}

// Erasing Video previews removes its tables and the posters it made, and
// only those: another addon's poster and Orrby's own thumbnails stay. Its
// objects are queued for delete, and its files show no thumbnail.
func TestEraseVideoPreviewsRemovesOnlyItsPosters(t *testing.T) {
	database := testDB(t)
	reg := applyRegistry(t, database, t.TempDir(), time.Second, videopreviews.New())
	mustApply(t, reg, Change{ID: videopreviews.ID})
	seedPosters(t, reg)
	if !tableExists(t, database, "a_videopreviews_jobs") {
		t.Fatal("adding the addon created no table")
	}

	// Removed with its data kept: the posters stay.
	mustApply(t, reg, Change{ID: videopreviews.ID, Remove: true})
	if n := count(t, database, `SELECT count(*) FROM thumbnails WHERE made_by = 'videopreviews'`); n != 3 {
		t.Fatalf("after a removal: %d posters, want 3", n)
	}

	mustApply(t, reg, Change{ID: videopreviews.ID, Remove: true, Erase: true})
	if tableExists(t, database, "a_videopreviews_jobs") || tableExists(t, database, "a_videopreviews_media") {
		t.Error("its tables are left after the erase")
	}
	if n := count(t, database, `SELECT count(*) FROM thumbnails WHERE made_by = 'videopreviews'`); n != 0 {
		t.Errorf("%d of its posters are left", n)
	}
	if n := count(t, database, `SELECT count(*) FROM thumbnails WHERE node_id IN ('other', 'photo')`); n != 2 {
		t.Errorf("%d thumbnails of others are left, want 2", n)
	}
	if n := count(t, database, `SELECT count(*) FROM pending_blob_deletes
		WHERE object_key IN ('thumbs/clip-256', 'thumbs/clip-1024', 'thumbs/edit-256')`); n != 3 {
		t.Errorf("%d of its objects are queued for delete, want 3", n)
	}
	if n := count(t, database, `SELECT count(*) FROM pending_blob_deletes
		WHERE object_key IN ('thumbs/other-256', 'thumbs/photo-256')`); n != 0 {
		t.Errorf("%d objects of others are queued for delete", n)
	}
	// (The image is pending: the preview worker of the core queued it.)
	if n := count(t, database, `SELECT count(*) FROM nodes WHERE id IN ('clip', 'edit') AND thumb_state = 'none'`); n != 2 {
		t.Errorf("%d of its videos show no thumbnail, want 2", n)
	}
	if n := count(t, database, `SELECT count(*) FROM nodes WHERE id = 'other' AND thumb_state = 'ready'`); n != 1 {
		t.Error("the video with another addon's poster lost its thumbnail state")
	}
}

// A change of content drops the posters an addon made, with the addon
// removed or not, on the very condition that writes a "content" change to
// the feed; Orrby's own thumbnails are left to the preview worker.
func TestAContentChangeDropsAddonPosters(t *testing.T) {
	database := testDB(t)
	reg := applyRegistry(t, database, t.TempDir(), time.Second, videopreviews.New())
	seedPosters(t, reg)
	ctx := t.Context()
	exec := func(q string) {
		t.Helper()
		if _, err := database.ExecContext(ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	exec(`UPDATE nodes SET name = 'renamed.mov', thumb_state = 'ready' WHERE id = 'edit'`)
	if n := count(t, database, `SELECT count(*) FROM thumbnails WHERE node_id = 'edit'`); n != 1 {
		t.Fatal("a rename dropped the poster")
	}
	exec(`UPDATE nodes SET size = 11, object_key = 'blobs/edit2' WHERE id IN ('edit', 'photo')`)
	if n := count(t, database, `SELECT count(*) FROM thumbnails WHERE node_id = 'edit'`); n != 0 {
		t.Error("the poster of a changed video is left")
	}
	if n := count(t, database, `SELECT count(*) FROM nodes WHERE id = 'edit' AND thumb_state = 'none'`); n != 1 {
		t.Error("a changed video still shows a thumbnail")
	}
	if n := count(t, database, `SELECT count(*) FROM thumbnails WHERE node_id = 'photo'`); n != 1 {
		t.Error("a change dropped Orrby's own thumbnail")
	}
	if n := count(t, database, `SELECT count(*) FROM pending_blob_deletes WHERE object_key = 'thumbs/edit-256'`); n != 1 {
		t.Error("the dropped poster's object is not queued for delete")
	}
	if n := count(t, database, `SELECT count(*) FROM node_changes WHERE node_id = 'edit' AND kind = 'content'`); n != 1 {
		t.Error("the feed has no content change for the dropped poster")
	}
}

// The same values written again are no change: the posters stay, and the
// feed gets no content change (the triggers compare, not only the columns
// an UPDATE names).
func TestRewritingTheSameValuesKeepsAddonPosters(t *testing.T) {
	database := testDB(t)
	reg := applyRegistry(t, database, t.TempDir(), time.Second)
	seedPosters(t, reg)
	if _, err := database.ExecContext(t.Context(), `UPDATE nodes SET is_dir = is_dir, object_key = object_key,
		size = size, mtime = mtime, fs_mtime_ns = fs_mtime_ns, mime = mime WHERE id = 'edit'`); err != nil {
		t.Fatal(err)
	}
	if n := count(t, database, `SELECT count(*) FROM thumbnails WHERE node_id = 'edit'`); n != 1 {
		t.Errorf("the same values written again dropped the poster (%d left)", n)
	}
	if n := count(t, database, `SELECT count(*) FROM nodes WHERE id = 'edit' AND thumb_state = 'ready'`); n != 1 {
		t.Error("the same values written again changed the thumbnail state")
	}
	if n := count(t, database, `SELECT count(*) FROM node_changes WHERE node_id = 'edit' AND kind = 'content'`); n != 0 {
		t.Errorf("the same values written again wrote %d content changes", n)
	}
}

// Nodes.Files pages with a strict cursor: a page starts after the id it is
// given, never at it; the limit is bounded (1 to 1000).
func TestHostFilesPagesAfterTheCursor(t *testing.T) {
	database := testDB(t)
	reg := applyRegistry(t, database, t.TempDir(), time.Second)
	seedPosters(t, reg)
	h := newHost(reg, "videopreviews", nil)
	ids := func(after string, limit int) []string {
		t.Helper()
		page, err := h.Nodes().Files(t.Context(), "video/", after, limit)
		if err != nil {
			t.Fatal(err)
		}
		out := make([]string, len(page))
		for i, n := range page {
			out[i] = n.ID
		}
		return out
	}
	if got := fmt.Sprint(ids("", 2)); got != "[clip edit]" {
		t.Errorf("first page = %s, want [clip edit]", got)
	}
	if got := fmt.Sprint(ids("edit", 2)); got != "[other]" {
		t.Errorf("second page = %s, want [other]", got)
	}
	if got := fmt.Sprint(ids("clip", 5)); got != "[edit other]" {
		t.Errorf("after clip = %s, want [edit other] (clip itself left out)", got)
	}
	if got := fmt.Sprint(ids("", 0)); got != "[clip]" {
		t.Errorf("a limit of 0 = %s, want one file", got)
	}
}

// Nodes.Files pages through the live files of a type, by id.
func TestHostFilesListsLiveVideos(t *testing.T) {
	database := testDB(t)
	reg := applyRegistry(t, database, t.TempDir(), time.Second)
	seedPosters(t, reg)
	if _, err := database.ExecContext(t.Context(), `UPDATE nodes SET deleted_at = 1 WHERE id = 'other'`); err != nil {
		t.Fatal(err)
	}
	h := newHost(reg, "videopreviews", nil)
	var got []string
	after := ""
	for {
		page, err := h.Nodes().Files(t.Context(), "video/", after, 1)
		if err != nil {
			t.Fatal(err)
		}
		if len(page) == 0 {
			break
		}
		got = append(got, page[0].ID)
		after = page[0].ID
	}
	if len(got) != 2 || got[0] != "clip" || got[1] != "edit" {
		t.Fatalf("Files(video/) = %v, want [clip edit]", got)
	}
	if _, err := h.Tools().Probe(t.Context(), "clip"); err == nil || !isUnavailable(err) {
		t.Errorf("Probe without Tools = %v, want ErrToolsUnavailable", err)
	}
}

func isUnavailable(err error) bool { return errors.Is(err, addon.ErrToolsUnavailable) }

// toolsError sorts the errors of a Tools job for the addon.
func TestToolsErrorSortsTheCauses(t *testing.T) {
	for _, c := range []struct {
		in   error
		want error
	}{
		{tools.ErrNotConfigured, addon.ErrToolsUnavailable},
		{fmt.Errorf("tools: call /v1/probe: %w", &url.Error{Op: "Post", URL: "http://tools", Err: errors.New("refused")}), addon.ErrToolsUnavailable},
		{&tools.Error{Status: 503, Code: "busy"}, addon.ErrToolsUnavailable},
		{&tools.Error{Status: 502, Code: "http_502"}, addon.ErrToolsUnavailable},
		{&tools.Error{Status: 422, Code: "unreadable"}, addon.ErrUnreadable},
		{&tools.Error{Status: 409, Code: "source_failed"}, addon.ErrNotFound},
		{&tools.Error{Status: 413, Code: "too_large"}, addon.ErrUnreadable},
		{api.ErrNoFile, addon.ErrNotFound},
	} {
		if got := toolsError("n", c.in); !errors.Is(got, c.want) {
			t.Errorf("toolsError(%v) = %v, want %v", c.in, got, c.want)
		}
	}
	if got := toolsError("n", &tools.Error{Status: 500, Code: "timeout"}); errors.Is(got, addon.ErrToolsUnavailable) || errors.Is(got, addon.ErrUnreadable) {
		t.Errorf("a timeout of ffmpeg = %v, want a plain error (counted)", got)
	}
	if got := toolsError("n", context.Canceled); !errors.Is(got, context.Canceled) || errors.Is(got, addon.ErrToolsUnavailable) {
		t.Errorf("a cancelled job = %v", got)
	}
}
