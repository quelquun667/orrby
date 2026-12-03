package api

import (
	"fmt"
	"testing"

	"github.com/quelquun667/orrby/internal/db/store"
	"github.com/quelquun667/orrby/internal/preview"
)

// The owners take turns: the images of a team space queued after three of
// alex's are not made after all of alex's, but one in two. In the order of
// the queue alone, alex would be served three times first.
func TestPreviewQueueTakesTurns(t *testing.T) {
	p := newPreviewEnv(t)
	p.exec(`INSERT INTO spaces (id, name, type) VALUES (200, 'Team', 'managed')`)
	img := testPNG(t, 20, 20, 0xff)
	for i := range 3 {
		p.addImage(fmt.Sprintf("alex%d", i), p.alexSpace, fmt.Sprintf("a%d.png", i), img, preview.PNG)
	}
	for i := range 3 {
		p.addImage(fmt.Sprintf("team%d", i), 200, fmt.Sprintf("t%d.png", i), img, preview.PNG)
	}
	var order []string
	p.srv.previews.afterMake = func(job store.PreviewJob) { order = append(order, job.NodeID[:4]) }
	if n := p.runJobs(); n != 6 {
		t.Fatalf("ran %d jobs", n)
	}
	for i := 1; i < len(order); i++ {
		if order[i] == order[i-1] {
			t.Fatalf("order %v: the same owner served twice in a row while the other waited", order)
		}
	}
	for _, id := range []string{"alex0", "alex1", "alex2", "team0", "team1", "team2"} {
		if p.node(id).ThumbState != preview.StateReady {
			t.Errorf("%s not made", id)
		}
	}
}

// The turn wraps around: with one owner left, its jobs all run; with an
// owner whose name sorts first queued later, it is not skipped.
func TestPreviewQueueTurnWraps(t *testing.T) {
	p := newPreviewEnv(t)
	img := testPNG(t, 20, 20, 0xff)
	p.addImage("one", p.alexSpace, "1.png", img, preview.PNG)
	if n := p.runJobs(); n != 1 {
		t.Fatalf("ran %d", n)
	}
	// lastOwner is alex's now; a job of alex's only must still be taken.
	p.addImage("two", p.alexSpace, "2.png", img, preview.PNG)
	if n := p.runJobs(); n != 1 || p.node("two").ThumbState != preview.StateReady {
		t.Errorf("a lone owner's job was not taken after its own turn")
	}
}

// A stored file whose type is sure (read at the end of its upload, not an
// image) is not read again: no GET on S3 for a PDF. A file of unknown type
// is read, and found to be an image.
func TestPreviewSkipsSureTypes(t *testing.T) {
	p := newPreviewEnv(t)
	p.addImage("pdf", p.alexSpace, "a.pdf", []byte("%PDF-1.7\n"), preview.PDF)
	p.addImage("bin", p.alexSpace, "b", testPNG(t, 30, 30, 0xff), preview.Octet)
	// The managed trigger queues images only: queue these as the migration
	// of the files already there does.
	p.exec(`INSERT INTO preview_jobs (node_id) VALUES ('pdf')`)
	before := p.st.reads.Load()
	p.runJobs()
	if n := p.node("pdf"); n.Mime != preview.PDF || n.ThumbState != preview.StateNone {
		t.Errorf("pdf: %q %q", n.Mime, n.ThumbState)
	}
	if got := p.st.reads.Load() - before; got != 0 {
		t.Errorf("a PDF was read (%d bytes) for nothing", got)
	}
	p.exec(`INSERT INTO preview_jobs (node_id) VALUES ('bin')`)
	p.runJobs()
	if n := p.node("bin"); n.Mime != preview.PNG || n.ThumbState != preview.StateReady {
		t.Errorf("bin: %q %q, want read as a PNG", n.Mime, n.ThumbState)
	}
}

func TestTypeIsSure(t *testing.T) {
	for mime, want := range map[string]bool{
		"application/pdf": true, "text/plain": true, "video/mp4": true,
		"image/png": false, "image/heic": false, preview.Octet: false, "": false,
	} {
		if got := typeIsSure(mime); got != want {
			t.Errorf("typeIsSure(%q) = %v", mime, got)
		}
	}
}
