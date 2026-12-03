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
)

// A job cut short by its own context is not "the Tools service is down",
// even when the HTTP client wraps the cancellation in a url.Error.
func TestToolsErrorKeepsAWrappedCancellation(t *testing.T) {
	for _, cause := range []error{context.Canceled, context.DeadlineExceeded} {
		in := fmt.Errorf("tools: call /v1/probe: %w", &url.Error{Op: "Post", URL: "http://tools", Err: cause})
		if got := toolsError("n", in); errors.Is(got, addon.ErrToolsUnavailable) || !errors.Is(got, cause) {
			t.Errorf("toolsError(%v) = %v, want the cancellation as it is", in, got)
		}
	}
}

// A change of mtime or fs_mtime_ns alone drops the posters an addon made
// (the same condition as the "content" change of the feed), and only its
// own: the thumbnails Orrby made of the same file stay.
func TestATimeChangeDropsOnlyAddonPosters(t *testing.T) {
	for _, set := range []string{"mtime = 99", "fs_mtime_ns = 99"} {
		database := testDB(t)
		reg := applyRegistry(t, database, t.TempDir(), time.Second, videopreviews.New())
		seedPosters(t, reg)
		for _, q := range []string{
			`INSERT INTO thumbnails (node_id, size, object_key, content_type) VALUES ('clip', 512, 'thumbs/clip-core', 'image/jpeg')`,
			`UPDATE nodes SET ` + set + ` WHERE id = 'clip'`,
		} {
			if _, err := reg.db.ExecContext(t.Context(), q); err != nil {
				t.Fatal(err)
			}
		}
		if n := count(t, database, `SELECT count(*) FROM thumbnails WHERE node_id = 'clip' AND made_by IS NOT NULL`); n != 0 {
			t.Errorf("%s: %d posters left", set, n)
		}
		if n := count(t, database, `SELECT count(*) FROM thumbnails WHERE node_id = 'clip' AND made_by IS NULL`); n != 1 {
			t.Errorf("%s: Orrby's own thumbnail of the file was dropped", set)
		}
		if n := count(t, database, `SELECT count(*) FROM node_changes WHERE node_id = 'clip' AND kind = 'content'`); n != 1 {
			t.Errorf("%s: %d content changes in the feed, want 1", set, n)
		}
	}
}

// Erasing the addon resets the thumbnail state of a file only when no
// thumbnail is left, whoever made the one that stays.
func TestEraseKeepsTheStateOfAFileWithAnotherThumbnail(t *testing.T) {
	database := testDB(t)
	reg := applyRegistry(t, database, t.TempDir(), time.Second, videopreviews.New())
	mustApply(t, reg, Change{ID: videopreviews.ID})
	seedPosters(t, reg)
	if _, err := reg.db.ExecContext(t.Context(), `INSERT INTO thumbnails (node_id, size, object_key, content_type)
		VALUES ('clip', 512, 'thumbs/clip-core', 'image/jpeg')`); err != nil {
		t.Fatal(err)
	}
	mustApply(t, reg, Change{ID: videopreviews.ID, Remove: true, Erase: true})
	if n := count(t, database, `SELECT count(*) FROM nodes WHERE id = 'clip' AND thumb_state = 'ready'`); n != 1 {
		t.Error("a file that kept a thumbnail of Orrby's lost its thumbnail state")
	}
	if n := count(t, database, `SELECT count(*) FROM nodes WHERE id = 'edit' AND thumb_state = 'none'`); n != 1 {
		t.Error("a file left with no thumbnail kept its state")
	}
}
