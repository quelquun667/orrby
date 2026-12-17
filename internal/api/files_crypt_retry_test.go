package api

import (
	"context"
	"sync"
	"testing"

	"github.com/quelquun667/orrby/internal/preview"
	"github.com/quelquun667/orrby/internal/storage"
)

// changingStorage plays the encryption pass replacing objects under long
// reads (V3): the first object opened for each key answers
// storage.ErrObjectChanged at its first read, and the first Copy from each
// source answers it too; the next ones read and copy as usual.
type changingStorage struct {
	storage.Storage
	mu     sync.Mutex
	opens  map[string]int
	copies map[string]int
}

func newChanging(st storage.Storage) *changingStorage {
	return &changingStorage{Storage: st, opens: map[string]int{}, copies: map[string]int{}}
}

func (c *changingStorage) count(m map[string]int, key string) int {
	c.mu.Lock()
	defer c.mu.Unlock()
	m[key]++
	return m[key]
}

func (c *changingStorage) Open(ctx context.Context, key string) (storage.Object, error) {
	obj, err := c.Storage.Open(ctx, key)
	if err != nil || c.count(c.opens, key) > 1 {
		return obj, err
	}
	return &changedObject{Object: obj}, nil
}

func (c *changingStorage) Copy(ctx context.Context, src, dst string) (int64, error) {
	if c.count(c.copies, src) == 1 {
		return 0, storage.ErrObjectChanged
	}
	cp, ok := c.Storage.(storage.Copier)
	if !ok {
		rc, err := c.Storage.Open(ctx, src)
		if err != nil {
			return 0, err
		}
		defer func() { _ = rc.Close() }()
		return c.Put(ctx, dst, rc)
	}
	return cp.Copy(ctx, src, dst)
}

// changedObject fails its first read with ErrObjectChanged.
type changedObject struct {
	storage.Object
	failed bool
}

func (o *changedObject) Read(p []byte) (int, error) {
	if !o.failed {
		o.failed = true
		return 0, storage.ErrObjectChanged
	}
	return o.Object.Read(p)
}

// TestPreviewRetriesChangedObject (V3): the source of a preview replaced
// under its read is opened again once, and the thumbnail is made in the
// same job.
func TestPreviewRetriesChangedObject(t *testing.T) {
	t.Parallel()
	p := newPreviewEnv(t)
	key := p.addImage("pic", p.alexSpace, "pic.png", testPNG(t, 400, 300, 0xff), preview.PNG)
	ch := newChanging(p.srv.storage)
	p.srv.storage = ch
	if n := p.runJobs(); n != 1 {
		t.Errorf("%d jobs ran, want 1 (the read is taken again in the job)", n)
	}
	if n := p.node("pic"); n.ThumbState != preview.StateReady {
		t.Errorf("thumbnail state %q, want %q", n.ThumbState, preview.StateReady)
	}
	if got := ch.count(ch.opens, key) - 1; got != 2 {
		t.Errorf("the source was opened %d times, want 2", got)
	}
}

// TestArchiveRetriesChangedObject (V3): an archive replaced under its
// listing is opened again once, and the listing is whole.
func TestArchiveRetriesChangedObject(t *testing.T) {
	t.Parallel()
	f := newFilesTest(t)
	f.addArchive("z", "a.zip", testZip(t, "a", "b/c.txt"), "application/zip")
	key := objectKeyOf(t, f, "z")
	ch := newChanging(f.srv.storage)
	f.srv.storage = ch
	l := f.listing(f.alexC, "z")
	if len(l.Entries) != 2 {
		t.Fatalf("listing %+v, want 2 entries", l)
	}
	if got := ch.count(ch.opens, key) - 1; got != 2 {
		t.Errorf("the archive was opened %d times, want 2", got)
	}
}

// objectKeyOf is the object key of the node id.
func objectKeyOf(t *testing.T, f *filesTest, id string) string {
	t.Helper()
	var key string
	if err := f.db.QueryRowContext(t.Context(), `SELECT object_key FROM nodes WHERE id = ?`, id).Scan(&key); err != nil {
		t.Fatal(err)
	}
	return key
}

// TestCopyRetriesChangedObject (V3): a source replaced under its copy
// (S3.Copy answers ErrObjectChanged) is copied again once, and the copy is
// whole.
func TestCopyRetriesChangedObject(t *testing.T) {
	t.Parallel()
	c := newCopyTest(t)
	c.addFile("f", c.alexSpace, "", "f.txt", "the content of f")
	c.addNode("dest", c.alexSpace, "", "Dest", true)
	key := objectKeyOf(t, c.filesTest, "f")
	ch := newChanging(c.srv.currentStorage())
	c.srv.storage = ch
	rec := c.post(c.alexC, map[string]any{"ids": []string{"f"}, "spaceId": c.alexSpace, "parentId": "dest"})
	if rec.Code >= 300 {
		t.Fatalf("copy: %d %s", rec.Code, rec.Body)
	}
	c.srv.storage = ch.Storage // the download is not retried (V3): read as is
	if got := c.content(c.alexSpace, "dest", "f.txt"); got != "the content of f" {
		t.Errorf("copied content %q", got)
	}
	if got := ch.count(ch.copies, key) - 1; got != 2 {
		t.Errorf("%d copies of the source, want 2", got)
	}
}
