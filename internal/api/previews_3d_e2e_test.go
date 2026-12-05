package api

import (
	"bytes"
	"image/jpeg"
	"net/http"
	"strconv"
	"testing"

	"github.com/quelquun667/orrby/internal/model3d/samples"
	"github.com/quelquun667/orrby/internal/preview"
)

// A binary STL sent through the upload API gets its thumbnail from the
// real readers and drawing (no stand-in): the queue marks it ready, and the
// thumbnail route serves JPEG images of the sizes asked for, the model in
// the accent colour on the light background.
func TestPreview3DEndToEnd(t *testing.T) {
	u := newUploadEnv(t)
	content := samples.STLBinary(samples.Sphere(64, 32))
	loc := u.mustCreate(u.alexC, len(content), u.alexMeta("sphere-bin.stl"))
	rec := u.patch(u.alexC, loc, 0, string(content))
	wantStatus(t, rec, http.StatusNoContent)
	id := rec.Header().Get(headerNodeID)

	n, err := u.srv.q.GetNode(t.Context(), id)
	if err != nil {
		t.Fatal(err)
	}
	if n.Mime != preview.STL || n.ThumbState != preview.StatePending {
		t.Fatalf("after the upload: %q %q, want %q pending", n.Mime, n.ThumbState, preview.STL)
	}
	for ran := 0; ; ran++ {
		worked, err := u.srv.runPreviewJob(t.Context())
		if err != nil {
			t.Fatalf("runPreviewJob() error = %v", err)
		}
		if !worked {
			break
		}
		if ran > 10 {
			t.Fatal("the queue never empties")
		}
	}
	if n, err = u.srv.q.GetNode(t.Context(), id); err != nil {
		t.Fatal(err)
	}
	if n.ThumbState != preview.StateReady {
		t.Fatalf("thumbnail state = %q, want ready", n.ThumbState)
	}

	for _, size := range []int{256, 1024} {
		rec := u.do(http.MethodGet, thumbURL(id, strconv.Itoa(size)), nil, withCookie(u.alexC))
		wantStatus(t, rec, http.StatusOK)
		if ct := rec.Header().Get("Content-Type"); ct != "image/jpeg" {
			t.Errorf("size %d: Content-Type = %q", size, ct)
		}
		img, err := jpeg.Decode(bytes.NewReader(rec.Body.Bytes()))
		if err != nil {
			t.Fatalf("size %d: not a JPEG: %v", size, err)
		}
		if b := img.Bounds(); b.Dx() != size || b.Dy() != size {
			t.Errorf("size %d: image %v", size, b)
		}
		// The corner is the background (#eef1f5), the centre the sphere in
		// shades of the accent (#0e7490): blue above red.
		cr, cg, cb, _ := img.At(1, 1).RGBA()
		if cr>>8 < 0xd8 || cg>>8 < 0xd8 || cb>>8 < 0xd8 {
			t.Errorf("size %d: corner = %d %d %d, want the light background", size, cr>>8, cg>>8, cb>>8)
		}
		mr, _, mb, _ := img.At(size/2, size/2).RGBA()
		if mb>>8 < mr>>8+0x30 {
			t.Errorf("size %d: centre = r %d b %d, want the accent colour", size, mr>>8, mb>>8)
		}
	}
}
