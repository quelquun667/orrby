package api

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Keys lists an object once its Put has ended, never while it is written:
// an addon that deletes the keys it no longer knows never deletes it.
func TestAddonBlobKeysSkipAnObjectBeingWritten(t *testing.T) {
	d := newBlobEnv(t)
	ctx := t.Context()
	started, open := make(chan struct{}), make(chan struct{})
	done := make(chan error, 1)
	go func() {
		done <- d.srv.AddonBlobPut(ctx, "devices", "w", d.alex.ID,
			&gatedReader{r: strings.NewReader("abc"), started: started, open: open}, 3)
	}()
	// A Put that ends before reading (a full disk) must fail the test, not hang it.
	select {
	case <-started:
	case err := <-done:
		t.Fatalf("the Put ended before reading its body: %v", err)
	}
	if keys, err := d.srv.AddonBlobKeys(ctx, "devices"); err != nil || len(keys) != 0 {
		t.Errorf("keys while the object is written: %v, %v; want none", keys, err)
	}
	close(open)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if keys, err := d.srv.AddonBlobKeys(ctx, "devices"); err != nil || len(keys) != 1 || keys[0] != "w" {
		t.Errorf("keys after the Put: %v, %v; want [w]", keys, err)
	}
	if keys, err := d.srv.AddonBlobKeys(ctx, "other"); err != nil || len(keys) != 0 {
		t.Errorf("keys of another addon: %v, %v", keys, err)
	}
}

// SaveAs into a mounted space copies the object into the folder on the
// disk and deletes it; saved again (a save interrupted before the addon
// wrote it down), it returns the same file and makes no second one.
func TestAddonBlobSaveAsMounted(t *testing.T) {
	m := newMountEnv(t)
	ctx := t.Context()
	id := m.mount("music", map[string]any{"userId": m.alexID, "level": "write"})
	m.write("music/in/keep.txt", "keep")
	dir := m.index(id, "", "in", true)
	content := []byte("a song from the phone")
	if err := m.srv.AddonBlobPut(ctx, "devices", "s", m.alexID, bytes.NewReader(content), int64(len(content))); err != nil {
		t.Fatal(err)
	}
	n, err := m.srv.AddonBlobSaveAs(ctx, "devices", "s", m.alexID, dir, "song.txt")
	if err != nil {
		t.Fatal(err)
	}
	if n.SpaceID != id || n.ParentID.String != dir || n.Name != "song.txt" {
		t.Errorf("saved as %+v, want song.txt in the mounted folder", n)
	}
	got, err := os.ReadFile(filepath.Join(m.mounts, "music", "in", "song.txt"))
	if err != nil || !bytes.Equal(got, content) {
		t.Errorf("on the disk: %q, %v", got, err)
	}
	var rows, saves int
	if err := m.db.QueryRowContext(ctx, `SELECT (SELECT count(*) FROM addon_blobs), (SELECT count(*) FROM addon_blob_saves)`).Scan(&rows, &saves); err != nil {
		t.Fatal(err)
	}
	if rows != 0 || saves != 1 {
		t.Errorf("%d objects and %d saves after the save, want 0 and 1", rows, saves)
	}
	if again, err := m.srv.AddonBlobSaveAs(ctx, "devices", "s", m.alexID, dir, "song.txt"); err != nil || again.ID != n.ID {
		t.Errorf("saved again: %v, %v; want the file %s", again.ID, err, n.ID)
	}
	if m.onDisk("music/in/song (2).txt") {
		t.Error("saved again made a second file")
	}
}
