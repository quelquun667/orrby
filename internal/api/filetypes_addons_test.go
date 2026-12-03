package api

import (
	"bytes"
	"errors"
	"testing"
)

// A file an addon saves (a device's object, AddonBlobSaveAs) passes the
// file type rules of its place: refused, nothing is made and the object
// stays; the addon reads the refusal as ErrDerivedForbidden.
func TestAddonBlobSaveAsFileTypeBlocked(t *testing.T) {
	d := newBlobEnv(t)
	ctx := t.Context()
	d.exec(`INSERT INTO file_type_rules (scope, kind, pattern, effect, created_at) VALUES ('server', 'extension', 'exe', 'deny', 1)`)
	content := []byte("MZ")
	if err := d.srv.AddonBlobPut(ctx, "devices", "s", d.alex.ID, bytes.NewReader(content), int64(len(content))); err != nil {
		t.Fatal(err)
	}
	before := d.files()
	for _, name := range []string{"tool.exe", "tool.exe."} {
		_, err := d.srv.AddonBlobSaveAs(ctx, "devices", "s", d.alex.ID, "", name)
		if !errors.Is(err, ErrFileTypeBlocked) || !errors.Is(err, ErrDerivedForbidden) {
			t.Errorf("save as %q: %v, want ErrFileTypeBlocked", name, err)
		}
	}
	if d.files() != before {
		t.Error("a refused save made a file")
	}
	if n := d.count(`SELECT count(*) FROM addon_blobs WHERE key = 's' AND moved = 0`); n != 1 {
		t.Error("a refused save lost the object")
	}
	if _, err := d.srv.AddonBlobSaveAs(ctx, "devices", "s", d.alex.ID, "", "tool.txt"); err != nil {
		t.Errorf("save as tool.txt: %v", err)
	}
}

// A derived file (a conversion) passes the file type rules of its place
// before anything is written: refused, produce never runs.
func TestAddDerivedFileFileTypeBlocked(t *testing.T) {
	d := newDerivedEnv(t)
	ctx := t.Context()
	d.exec(`INSERT INTO file_type_rules (scope, kind, pattern, effect, created_at) VALUES ('server', 'mime', 'video/*', 'deny', 1)`)
	calls := 0
	before := d.files()
	_, err := d.srv.AddDerivedFile(ctx, DerivedFile{UserID: d.alex.ID, NextTo: d.photo, Name: "photo.mov", Key: "convert:task:1", Estimate: 4},
		writes([]byte("movie"), &calls))
	if !errors.Is(err, ErrFileTypeBlocked) || !errors.Is(err, ErrDerivedForbidden) {
		t.Errorf("derived photo.mov: %v, want ErrFileTypeBlocked", err)
	}
	if calls != 0 || d.files() != before {
		t.Errorf("a refused derived file ran produce %d times and left %d files (was %d)", calls, d.files(), before)
	}
	d.noParts()
	if _, err := d.srv.AddDerivedFile(ctx, DerivedFile{UserID: d.alex.ID, NextTo: d.photo, Name: "photo.webp", Key: "convert:task:2", Estimate: 4},
		writes([]byte("webp"), &calls)); err != nil {
		t.Errorf("derived photo.webp: %v", err)
	}
}
