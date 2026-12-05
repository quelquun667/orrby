package api

import (
	"context"
	"encoding/binary"
	"io"
	"testing"

	"github.com/quelquun667/orrby/internal/model3d"
	"github.com/quelquun667/orrby/internal/preview"
	"github.com/quelquun667/orrby/internal/sysmem"
)

// The whole policy of the app's pages: connect-src opens blob: and nothing
// else, data: and other origins stay refused.
func TestContentSecurityPolicyWhole(t *testing.T) {
	got := contentSecurityPolicy([]string{"sha256-abc"})
	want := "default-src 'self'; script-src 'self' 'sha256-abc'; style-src 'self'; style-src-attr 'unsafe-inline'; " +
		"img-src 'self' data: blob:; font-src 'self'; connect-src 'self' blob:; manifest-src 'self'; object-src 'none'; " +
		"base-uri 'none'; form-action 'self'; frame-ancestors 'none'"
	if got != want {
		t.Errorf("CSP\n got %s\nwant %s", got, want)
	}
}

func TestStoredTypeIsSure(t *testing.T) {
	for _, c := range []struct {
		name, mime string
		want       bool
	}{
		{"a.pdf", "application/pdf", true},
		{"notes.txt", "text/plain", true},
		{"film.mp4", "video/mp4", true},
		// A 3D name is read, whatever its stored type.
		{"cube.stl", "text/plain", false},
		{"CUBE.GLB", preview.Octet, false},
		{"a.obj", "model/obj", false},
		{"a.gltf", "application/json", false},
		{"a.3mf", "application/zip", false},
		// A 3D type is read, whatever the name.
		{"scan", preview.GLB, false},
		{"a.png", "image/png", false},
		{"b", preview.Octet, false},
	} {
		if got := storedTypeIsSure(c.name, c.mime); got != c.want {
			t.Errorf("storedTypeIsSure(%q, %q) = %v", c.name, c.mime, got)
		}
	}
}

func TestPreviewLimitsTriangles(t *testing.T) {
	for _, total := range []int64{0, 1 << 30, 8 << 30} {
		if got := newPreviewState("", total).limits.MaxTriangles; got != sysmem.MaxTriangles(total) {
			t.Errorf("MaxTriangles for %d = %d", total, got)
		}
	}
}

// fakeModelThumbs stands in for the drawing of 3D models (internal/model3d
// is filled by its own builder): ok draws, else err.
func fakeModelThumbs(t *testing.T, err error, seen *[]string) {
	t.Helper()
	old := makeThumbs
	makeThumbs = func(ctx context.Context, src io.ReadSeeker, typ string, lim preview.Limits, b *preview.Budget) ([]preview.Thumb, error) {
		if _, ok := model3d.FormatOf(typ); !ok {
			return old(ctx, src, typ, lim, b)
		}
		*seen = append(*seen, typ)
		if lim.MaxTriangles <= 0 {
			t.Errorf("drawn without a limit of triangles")
		}
		if err != nil {
			return nil, err
		}
		return []preview.Thumb{{Size: 256, Width: 256, Height: 256, ContentType: preview.JPEG, Data: []byte("jpeg")}}, nil
	}
	t.Cleanup(func() { makeThumbs = old })
}

// The 3D files stored before 1.5.0 (text/plain, bytes), queued by the
// migration, are read again: their type becomes the 3D one and they get
// their thumbnail.
func TestPreviewReadsOld3DFiles(t *testing.T) {
	var seen []string
	fakeModelThumbs(t, nil, &seen)
	p := newPreviewEnv(t)
	glb := make([]byte, 64)
	copy(glb, "glTF")
	binary.LittleEndian.PutUint32(glb[4:], 2)
	p.addImage("stl", p.alexSpace, "cube.stl", []byte("solid cube\nendsolid cube\n"), "text/plain")
	p.addImage("glb", p.alexSpace, "cube.glb", glb, preview.Octet)
	p.addImage("pdf", p.alexSpace, "a.pdf", []byte("%PDF-1.7\n"), preview.PDF)
	p.exec(`INSERT INTO preview_jobs (node_id) VALUES ('stl'), ('glb'), ('pdf')`)
	p.runJobs()
	for id, want := range map[string]string{"stl": preview.STL, "glb": preview.GLB} {
		if n := p.node(id); n.Mime != want || n.ThumbState != preview.StateReady {
			t.Errorf("%s: %q %q, want %q ready", id, n.Mime, n.ThumbState, want)
		}
	}
	if n := p.node("pdf"); n.Mime != preview.PDF || n.ThumbState != preview.StateNone {
		t.Errorf("pdf: %q %q", n.Mime, n.ThumbState)
	}
	if len(seen) != 2 {
		t.Errorf("drawn %v", seen)
	}
}

// A new 3D file is queued by its trigger and drawn; one that cannot be
// drawn is failed, its type kept.
func TestPreviewNew3DFiles(t *testing.T) {
	var seen []string
	fakeModelThumbs(t, preview.ErrCorrupt, &seen)
	p := newPreviewEnv(t)
	p.addImage("obj", p.alexSpace, "a.obj", []byte("v 0 0 0\n"), preview.OBJ)
	if n := p.node("obj"); n.ThumbState != preview.StatePending {
		t.Errorf("a new OBJ is %q", n.ThumbState)
	}
	if n := p.runJobs(); n != 1 {
		t.Fatalf("ran %d jobs", n)
	}
	if n := p.node("obj"); n.Mime != preview.OBJ || n.ThumbState != preview.StateFailed {
		t.Errorf("obj: %q %q", n.Mime, n.ThumbState)
	}
	if len(seen) != 1 || seen[0] != preview.OBJ {
		t.Errorf("drawn %v", seen)
	}
}
