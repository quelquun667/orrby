package api

import (
	"context"
	"io"
	"net/http"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/quelquun667/orrby/internal/access"
	"github.com/quelquun667/orrby/internal/addon"
	"github.com/quelquun667/orrby/internal/db/store"
	"github.com/quelquun667/orrby/internal/storage"
)

// slowCopier copies inside the storage and deletes slowly, as S3 far away,
// and remembers what it wrote.
type slowCopier struct {
	storage.Storage
	delay  time.Duration
	onCopy func(n int32)
	copies atomic.Int32
	mu     sync.Mutex
	keys   []string
}

func (s *slowCopier) Copy(ctx context.Context, src, dst string) (int64, error) {
	n := s.copies.Add(1)
	if s.onCopy != nil {
		s.onCopy(n)
	}
	s.mu.Lock()
	s.keys = append(s.keys, dst)
	s.mu.Unlock()
	rc, err := s.Open(context.WithoutCancel(ctx), src)
	if err != nil {
		return 0, err
	}
	defer func() { _ = rc.Close() }()
	return s.Put(context.WithoutCancel(ctx), dst, rc)
}

func (s *slowCopier) Delete(ctx context.Context, key string) error {
	time.Sleep(s.delay)
	return s.Storage.Delete(ctx, key)
}

// A cancel in the middle of a chunk acts before the next file, and the run
// does not wait for the deletes of the objects it drops (ESS98, medium 2:
// one transaction and one delete per object, 30 to 72 s for a chunk of
// 2,000 nodes): with a storage that deletes in 50 ms, the run and its
// Cleanup end within a second of the cancel, and soon no object, intent or
// node of the copy is left.
func TestCopyCancelActsBetweenTwoFiles(t *testing.T) {
	c := newCopyTest(t)
	c.bigFolder(60)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	var cancelled time.Time
	sc := &slowCopier{Storage: c.srv.currentStorage(), delay: 50 * time.Millisecond}
	sc.onCopy = func(n int32) {
		if n == 40 {
			cancelled = time.Now()
			cancel()
		}
	}
	c.srv.storage = sc
	task := c.queueCopy(copyRequest{IDs: []string{"docs"}, SpaceID: c.alexSpace, ParentID: ptr("dest"),
		OnConflict: map[string]string{"docs": "keep_both"}})
	if err := c.runCopy(ctx, task); err == nil {
		t.Fatal("a cancelled run succeeded")
	}
	limit := time.Second
	if raceEnabled {
		limit = 5 * time.Second
	}
	if err := (copyKind{s: c.srv}).Cleanup(t.Context(), task); err != nil {
		t.Fatal(err)
	}
	took := time.Since(cancelled)
	if took > limit || sc.copies.Load() > 40 {
		t.Errorf("the run and its cleanup ended %v after the cancel, %d copies made; want within %v, none after", took, sc.copies.Load(), limit)
	}
	deadline := time.Now().Add(20 * time.Second)
	for c.n(`SELECT count(*) FROM pending_blob_deletes`) != 0 && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	if n := c.n(`SELECT count(*) FROM upload_intents`) + c.n(`SELECT count(*) FROM pending_blob_deletes`); n != 0 {
		t.Errorf("%d intents or pending deletes left", n)
	}
	for _, k := range sc.keys {
		if !c.blobGone(k) {
			t.Errorf("object %s left", k)
		}
	}
	if n := c.n(`SELECT count(*) FROM nodes WHERE parent_id = 'dest'`); n != 1 {
		t.Errorf("%d nodes in Dest; want the old one alone", n)
	}
}

// downStore is a storage down (Put past the first, and Delete, fail) until
// it is back.
type downStore struct {
	storage.Storage
	down atomic.Bool
	puts atomic.Int32
}

func (d *downStore) Put(ctx context.Context, key string, r io.Reader) (int64, error) {
	if d.puts.Add(1) > 1 && d.down.Load() {
		return 0, storage.ErrUnavailable
	}
	return d.Storage.Put(ctx, key, r)
}

func (d *downStore) Delete(ctx context.Context, key string) error {
	if d.down.Load() {
		return storage.ErrUnavailable
	}
	return d.Storage.Delete(ctx, key)
}

// A copy failed by the storage leaves its objects queued for delete, and the
// queue is tried again a few minutes later (blobRetryAfter), not at the next
// hourly cleanup (ESS98, medium 1: 12 objects stayed until a restart).
func TestCopyStorageDownRetriesTheDeletesSoon(t *testing.T) {
	c := newCopyTest(t)
	old := blobRetryAfter
	blobRetryAfter = 300 * time.Millisecond
	t.Cleanup(func() { blobRetryAfter = old })
	c.addNode("docs", c.alexSpace, "", "Docs", true)
	for i := range 3 {
		c.addFile(string(rune('a'+i)), c.alexSpace, "docs", string(rune('a'+i))+".txt", "content")
	}
	ds := &downStore{Storage: c.srv.currentStorage()}
	ds.down.Store(true)
	c.srv.storage = ds
	wantStatus(t, c.post(c.alexC, map[string]any{"ids": []string{"docs"}, "spaceId": c.alexSpace}), http.StatusServiceUnavailable)
	var key string
	if err := c.db.QueryRowContext(t.Context(), `SELECT object_key FROM pending_blob_deletes`).Scan(&key); err != nil {
		t.Fatalf("no object of the copy queued for delete: %v", err)
	}
	ds.down.Store(false)
	deadline := time.Now().Add(10 * time.Second)
	for c.n(`SELECT count(*) FROM pending_blob_deletes`) != 0 && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	if c.n(`SELECT count(*) FROM pending_blob_deletes`) != 0 || !c.blobGone(key) {
		t.Error("the queue was not tried again once the storage was back")
	}
}

// A queued copy says what it copies where from the queue on (ESS98, weak
// 1): the only item's name, the target folder's, how many items; a copy
// whose caller may not list the target names no item.
func TestCopyHeadNamesWhatAndWhere(t *testing.T) {
	docs := copyTop{src: nodeAccess{Node: store.Node{ID: "d", Name: "Docs"}}}
	pics := copyTop{src: nodeAccess{Node: store.Node{ID: "p", Name: "Pics"}}}
	target := folderAccess{Space: store.Space{ID: 7}, Folder: &store.Node{ID: "f", Name: "Projects"}, Level: access.Write}
	cases := []struct {
		plan                 copyPlan
		count                int
		target, source, desc string
	}{
		{copyPlan{target: target, tops: []copyTop{docs}}, 1, "Projects", "Docs", "one item"},
		{copyPlan{target: target, tops: []copyTop{docs, pics}}, 2, "Projects", "", "two items"},
		{copyPlan{target: folderAccess{Space: store.Space{ID: 7}, Level: access.Write}, tops: []copyTop{docs}}, 1, "", "Docs", "a space root"},
		{copyPlan{target: folderAccess{Space: store.Space{ID: 7}, Folder: &store.Node{Name: "Drop"}, Level: access.Drop}, tops: []copyTop{docs}}, 1, "Drop", "", "blind"},
	}
	for _, tc := range cases {
		h := copyHeadOf(tc.plan)
		if h.Count != tc.count || h.Target != tc.target || h.Source != tc.source || h.SpaceID != 7 {
			t.Errorf("%s: %+v", tc.desc, h)
		}
	}
	// From the queue on, and kept by a chunk's result.
	c := newCopyTest(t)
	c.bigFolder(copySyncFiles + 1)
	rec := c.post(c.alexC, map[string]any{"ids": []string{"docs"}, "spaceId": c.alexSpace, "parentId": "dest",
		"onConflict": map[string]string{"docs": "keep_both"}})
	wantStatus(t, rec, http.StatusAccepted)
	got := decodeAs[struct {
		Task struct {
			ID     int64      `json:"id"`
			Result copyReport `json:"result"`
		}
	}](t, rec)
	if r := got.Task.Result; r.Count != 1 || r.Target != "Dest" || r.Source != "Docs" {
		t.Errorf("queued: %+v", r)
	}
	row, err := c.srv.q.GetTask(t.Context(), got.Task.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := c.runCopy(t.Context(), addon.Task{ID: row.ID, Owner: addon.UserID(c.alex.ID), Kind: copyKindName, Params: []byte(row.Params), Attempt: 1}); err != nil {
		t.Fatal(err)
	}
	if r, err := c.srv.copyResult(t.Context(), row.ID); err != nil || r.Count != 1 || r.Source != "Docs" || len(r.Items) != 1 || r.Items[0].Name != "Docs (2)" {
		t.Errorf("done: %+v (%v)", r, err)
	}
}
