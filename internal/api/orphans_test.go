package api

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/quelquun667/orrby/internal/storage"
)

// listHook is a local storage whose listing tests can bend: change what is
// listed (a date in the future), run something after an object is listed,
// or after the whole listing (a commit, a delete by hand, an error).
type listHook struct {
	*storage.Local
	edit  func(*storage.Listed)
	after func(ctx context.Context, key string) error
	end   func() error
	seen  []string
}

func (h *listHook) List(ctx context.Context, fn func(storage.Listed) error) error {
	err := h.Local.List(ctx, func(o storage.Listed) error {
		if h.edit != nil {
			h.edit(&o)
		}
		h.seen = append(h.seen, o.Key)
		if err := fn(o); err != nil {
			return err
		}
		if h.after != nil {
			return h.after(ctx, o.Key)
		}
		return nil
	})
	if err == nil && h.end != nil {
		err = h.end()
	}
	return err
}

type sweepEnv struct {
	*testEnv
	root  string
	st    *listHook
	admin *http.Cookie
}

func newSweepEnv(t *testing.T, opts ...func(*Options)) *sweepEnv {
	t.Helper()
	root := t.TempDir()
	l, err := storage.NewLocal(root)
	if err != nil {
		t.Fatal(err)
	}
	h := &listHook{Local: l}
	opts = append([]func(*Options){func(o *Options) { o.Storage = h }}, opts...)
	e := newEnv(t, opts...)
	return &sweepEnv{testEnv: e, root: root, st: h, admin: e.setupAdmin()}
}

func orphanKey(n int) string { return fmt.Sprintf("%08x-0000-4000-8000-%012x", n, n) }

func (e *sweepEnv) path(key string) string {
	if id, ok := strings.CutPrefix(key, storage.ThumbPrefix); ok {
		return filepath.Join(e.root, "thumbs", id[:2], id)
	}
	return filepath.Join(e.root, "objects", key[:2], key)
}

// put stores an object dated age before the server's clock.
func (e *sweepEnv) put(key string, age time.Duration) {
	e.t.Helper()
	if _, err := e.st.Put(e.t.Context(), key, strings.NewReader("data")); err != nil {
		e.t.Fatal(err)
	}
	at := e.clock.Add(-age)
	if err := os.Chtimes(e.path(key), at, at); err != nil {
		e.t.Fatal(err)
	}
}

func (e *sweepEnv) exists(key string) bool {
	_, err := os.Stat(e.path(key))
	return err == nil
}

// node adds a file of the admin's space pointing to key.
func (e *sweepEnv) node(id, key string, trashed bool) {
	e.t.Helper()
	del := any(nil)
	if trashed {
		del = 1
	}
	e.exec(`INSERT INTO nodes (id, space_id, name, is_dir, size, object_key, deleted_at)
		SELECT ?, id, ?, 0, 4, ?, ? FROM spaces WHERE owner_id = (SELECT id FROM users WHERE username = 'admin')`,
		id, id+".txt", key, del)
}

func (e *sweepEnv) wantKept(keys ...string) {
	e.t.Helper()
	for _, k := range keys {
		if !e.exists(k) {
			e.t.Errorf("object %s was deleted, want kept", k)
		}
	}
}

func (e *sweepEnv) wantGone(keys ...string) {
	e.t.Helper()
	for _, k := range keys {
		if e.exists(k) {
			e.t.Errorf("object %s is still there, want deleted", k)
		}
	}
}

// TestSweepDeletesOnlyOrphans: every reference keeps its object, young
// objects stay, files that are not objects are never touched, and only the
// old objects nothing names go.
func TestSweepDeletesOnlyOrphans(t *testing.T) {
	t.Parallel()
	e := newSweepEnv(t)
	const old = 48 * time.Hour
	live, trashed, thumb, event, intent, pending, young, orphan, orphanThumb :=
		orphanKey(1), orphanKey(2), storage.ThumbPrefix+orphanKey(3), orphanKey(4), orphanKey(5),
		orphanKey(6), orphanKey(7), orphanKey(8), storage.ThumbPrefix+orphanKey(9)
	for _, k := range []string{live, trashed, thumb, event, intent, pending, orphan, orphanThumb} {
		e.put(k, old)
	}
	e.put(young, orphanGrace-time.Minute)
	e.node("n1", live, false)
	e.node("n2", trashed, true)
	e.exec(`INSERT INTO thumbnails (node_id, size, object_key, content_type) VALUES ('n1', 256, ?, 'image/webp')`, thumb)
	e.node("n3", "", false)
	e.exec(`UPDATE nodes SET object_key = NULL WHERE id = 'n3'`)
	e.exec(`INSERT INTO node_events (node_id, space_id, type, object_key, size)
		SELECT 'n3', space_id, 'update', ?, 4 FROM nodes WHERE id = 'n3'`, event)
	e.exec(`INSERT INTO upload_intents (object_key, upload_id, since) VALUES (?, 'u', 1)`, intent)
	e.exec(`INSERT INTO pending_blob_deletes (object_key, since) VALUES (?, 1)`, pending)
	foreign := []string{"secret.key", "orrby.db", "backups/orrby.db", "tmp/put-123",
		"objects/zz/" + orphanKey(10), "objects/" + orphanKey(11)[:2] + "/" + orphanKey(11) + ".bak"}
	for _, p := range foreign {
		full := filepath.Join(e.root, filepath.FromSlash(p))
		if err := os.MkdirAll(filepath.Dir(full), 0o750); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
		at := e.clock.Add(-old)
		_ = os.Chtimes(full, at, at)
	}
	st := e.srv.sweepOrphans(t.Context())
	e.wantKept(live, trashed, thumb, event, intent, pending, young)
	e.wantGone(orphan, orphanThumb)
	for _, p := range foreign {
		if _, err := os.Stat(filepath.Join(e.root, filepath.FromSlash(p))); err != nil {
			t.Errorf("foreign file %s: %v", p, err)
		}
	}
	want := orphanStats{At: e.clock, Seen: 9, Recent: 1, InUse: 4, Queued: 2, Deleted: 2}
	if st != want {
		t.Fatalf("sweep = %+v, want %+v", st, want)
	}
	// The administration page shows it.
	rec := e.do(http.MethodGet, "/api/v1/admin/storage", nil, withCookie(e.admin))
	wantStatus(t, rec, http.StatusOK)
	if !strings.Contains(rec.Body.String(), `"orphanSweep":{"at":`) || !strings.Contains(rec.Body.String(), `"deleted":2,"kept":7}`) {
		t.Fatalf("admin storage = %s, want the last sweep", rec.Body.String())
	}
}

// TestSweepLongUpload: an upload resumed after a long break is finished 30
// hours after its last byte; the storage adopts its data file, which keeps
// that old date. While its finish runs (in memory, then its intent) and
// once its node is committed, the object is kept: the date lies, the
// database decides.
func TestSweepLongUpload(t *testing.T) {
	t.Parallel()
	e := newSweepEnv(t)
	key := orphanKey(1)
	e.put(key, 30*time.Hour)
	e.srv.uploads.mu.Lock()
	e.srv.uploads.storing = map[string]bool{key: true}
	e.srv.uploads.mu.Unlock()
	if st := e.srv.sweepOrphans(t.Context()); st.Queued != 1 || st.Deleted != 0 {
		t.Fatalf("sweep during the transfer = %+v", st)
	}
	e.exec(`INSERT INTO upload_intents (object_key, upload_id, since) VALUES (?, 'u', 1)`, key)
	e.srv.endStoring(key)
	if st := e.srv.sweepOrphans(t.Context()); st.Queued != 1 || st.Deleted != 0 {
		t.Fatalf("sweep before the commit = %+v", st)
	}
	e.exec(`DELETE FROM upload_intents`)
	e.node("n1", key, false)
	if st := e.srv.sweepOrphans(t.Context()); st.InUse != 1 || st.Deleted != 0 {
		t.Fatalf("sweep after the commit = %+v", st)
	}
	e.wantKept(key)
}

// TestSweepReadsTheDatabaseAfterTheListing: a finish commits while the
// sweep lists (its node appears after its object was listed as an orphan):
// the read right before the delete sees it and keeps the object.
func TestSweepReadsTheDatabaseAfterTheListing(t *testing.T) {
	t.Parallel()
	e := newSweepEnv(t)
	key := orphanKey(1)
	e.put(key, 48*time.Hour)
	e.st.end = func() error {
		e.node("n1", key, false)
		return nil
	}
	st := e.srv.sweepOrphans(t.Context())
	if st.Raced != 1 || st.Deleted != 0 {
		t.Fatalf("sweep = %+v, want the object kept as raced", st)
	}
	e.wantKept(key)
}

// TestSweepClock: the server's clock moved forward makes every object look
// old (only the orphan goes: references decide); moved back, or an object
// dated in the future by S3's clock, nothing looks old and nothing goes.
func TestSweepClock(t *testing.T) {
	t.Parallel()
	e := newSweepEnv(t)
	live, orphan := orphanKey(1), orphanKey(2)
	e.put(live, time.Minute)
	e.put(orphan, time.Minute)
	e.node("n1", live, false)
	base := e.clock
	e.clock = base.Add(-72 * time.Hour) // moved back: objects in the future
	if st := e.srv.sweepOrphans(t.Context()); st.Deleted != 0 || st.Recent != 2 {
		t.Fatalf("clock moved back: %+v", st)
	}
	e.clock = base
	e.st.edit = func(o *storage.Listed) { o.Info.ModTime = base.Add(240 * time.Hour) } // the service's clock ahead
	if st := e.srv.sweepOrphans(t.Context()); st.Deleted != 0 || st.Recent != 2 {
		t.Fatalf("objects dated in the future: %+v", st)
	}
	e.st.edit = nil
	e.clock = base.Add(10 * 24 * time.Hour) // moved forward
	if st := e.srv.sweepOrphans(t.Context()); st.Deleted != 1 || st.InUse != 1 {
		t.Fatalf("clock moved forward: %+v", st)
	}
	e.wantKept(live)
	e.wantGone(orphan)
}

// TestSweepDoubtDeletesNothing: a listing that fails halfway (S3 answering
// an error, or a page cut short), a shutdown during the listing, or a
// database that cannot be read: nothing at all is deleted that tour.
func TestSweepDoubtDeletesNothing(t *testing.T) {
	t.Parallel()
	cases := map[string]func(e *sweepEnv, cancel context.CancelFunc){
		"listing fails at the end": func(e *sweepEnv, _ context.CancelFunc) {
			e.st.end = func() error { return fmt.Errorf("list page 3: %w", storage.ErrUnavailable) }
		},
		"listing fails halfway": func(e *sweepEnv, _ context.CancelFunc) {
			n := 0
			e.st.after = func(context.Context, string) error {
				if n++; n == 2 {
					return storage.ErrUnavailable
				}
				return nil
			}
		},
		"shutdown during the listing": func(e *sweepEnv, cancel context.CancelFunc) {
			e.st.after = func(ctx context.Context, _ string) error { cancel(); return ctx.Err() }
		},
		"database unreadable": func(e *sweepEnv, _ context.CancelFunc) {
			e.exec(`DROP TABLE upload_intents`)
		},
	}
	for name, setup := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e := newSweepEnv(t)
			keys := []string{orphanKey(1), orphanKey(2), orphanKey(3)}
			for _, k := range keys {
				e.put(k, 48*time.Hour)
			}
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			setup(e, cancel)
			st := e.srv.sweepOrphans(ctx)
			if st.Held == "" || st.Deleted != 0 {
				t.Fatalf("sweep = %+v, want held with nothing deleted", st)
			}
			e.wantKept(keys...)
		})
	}
}

// TestSweepShutdownBetweenDeletes: stopped after a delete, the tour
// deletes no more; the next tour finishes the work.
func TestSweepShutdownBetweenDeletes(t *testing.T) {
	t.Parallel()
	e := newSweepEnv(t)
	for i := 1; i <= 3; i++ {
		e.put(orphanKey(i), 48*time.Hour)
	}
	ctx, cancel := context.WithCancel(t.Context())
	deletes := 0
	e.srv.storage = &deleteHook{Storage: e.st, lister: e.st, onDelete: func() {
		if deletes++; deletes == 1 {
			cancel()
		}
	}}
	if st := e.srv.sweepOrphans(ctx); st.Deleted != 1 || st.Held == "" {
		t.Fatalf("sweep stopped by the shutdown = %+v, want 1 delete then held", st)
	}
	if st := e.srv.sweepOrphans(t.Context()); st.Deleted != 2 {
		t.Fatalf("next sweep = %+v, want the 2 left deleted", st)
	}
}

type deleteHook struct {
	storage.Storage
	lister   storage.Lister
	onDelete func()
}

func (d *deleteHook) List(ctx context.Context, fn func(storage.Listed) error) error {
	return d.lister.List(ctx, fn)
}

func (d *deleteHook) Delete(ctx context.Context, key string) error {
	err := d.Storage.Delete(ctx, key)
	d.onDelete()
	return err
}

// TestSweepObjectDeletedByHand: an object removed by hand between the
// listing and the delete is counted gone; the tour goes on.
func TestSweepObjectDeletedByHand(t *testing.T) {
	t.Parallel()
	e := newSweepEnv(t)
	a, b := orphanKey(1), orphanKey(2)
	e.put(a, 48*time.Hour)
	e.put(b, 48*time.Hour)
	e.st.end = func() error { return os.Remove(e.path(a)) }
	st := e.srv.sweepOrphans(t.Context())
	if st.Gone != 1 || st.Deleted != 1 || st.Held != "" {
		t.Fatalf("sweep = %+v, want 1 gone and 1 deleted", st)
	}
	e.wantGone(b)
}

// TestSweepTwoInstances: another Orrby, with its own database, on the same
// storage: its files are orphans to this one. Past orphanBulkFew and a fifth
// of the objects, the tour deletes nothing; a handful would go (see the
// package comment: two instances on one storage are not supported).
func TestSweepTwoInstances(t *testing.T) {
	t.Parallel()
	e := newSweepEnv(t)
	var theirs []string
	for i := 1; i <= 20; i++ {
		k := orphanKey(i)
		e.put(k, 48*time.Hour)
		theirs = append(theirs, k)
	}
	for i := 21; i <= 30; i++ {
		k := orphanKey(i)
		e.put(k, 48*time.Hour)
		e.node(fmt.Sprintf("n%d", i), k, false)
	}
	st := e.srv.sweepOrphans(t.Context())
	if st.Held == "" || st.Deleted != 0 || !strings.Contains(st.Held, "another Orrby") {
		t.Fatalf("sweep = %+v, want held", st)
	}
	e.wantKept(theirs...)
	if orphanTooMany(orphanBulkFew, orphanBulkFew) || !orphanTooMany(orphanBulkFew+1, 5*(orphanBulkFew+1)-1) ||
		orphanTooMany(orphanBulkFew+1, 5*(orphanBulkFew+1)) || !orphanTooMany(orphanBulkMax+1, 1<<30) {
		t.Fatal("orphanTooMany bounds")
	}
}

// TestSweepMountedSpaces: the files of a mounted space are the folder's
// own: never listed, whatever their names and dates. The thumbnails of
// mounted spaces (kept in the data folder) are swept with their own keys.
func TestSweepMountedSpaces(t *testing.T) {
	t.Parallel()
	dataDir := t.TempDir()
	e := newSweepEnv(t, func(o *Options) { o.DataDir = dataDir })
	old := e.clock.Add(-48 * time.Hour)
	inMount := filepath.Join(e.mounts, "music", "objects", "aa", orphanKey(0xaa))
	if err := os.MkdirAll(filepath.Dir(inMount), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(inMount, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	_ = os.Chtimes(inMount, old, old)
	ms, err := e.srv.previews.mountedStore()
	if err != nil {
		t.Fatal(err)
	}
	used, orphan := orphanKey(1), orphanKey(2)
	for _, id := range []string{used, orphan} {
		if _, err := ms.Put(t.Context(), storage.ThumbPrefix+id, strings.NewReader("x")); err != nil {
			t.Fatal(err)
		}
		p := filepath.Join(dataDir, "previews", "thumbs", id[:2], id)
		if err := os.Chtimes(p, old, old); err != nil {
			t.Fatal(err)
		}
	}
	e.node("n1", orphanKey(3), false)
	e.exec(`INSERT INTO thumbnails (node_id, size, object_key, content_type) VALUES ('n1', 256, ?, 'image/webp')`,
		mountedThumbPrefix+used)
	st := e.srv.sweepOrphans(t.Context())
	if st.Deleted != 1 || st.InUse != 1 {
		t.Fatalf("sweep = %+v, want the orphan thumbnail deleted", st)
	}
	if _, err := ms.Stat(t.Context(), storage.ThumbPrefix+used); err != nil {
		t.Fatalf("used thumbnail: %v", err)
	}
	if _, err := ms.Stat(t.Context(), storage.ThumbPrefix+orphan); !errors.Is(err, storage.ErrNotFound) {
		t.Fatalf("orphan thumbnail: %v, want deleted", err)
	}
	if _, err := os.Stat(inMount); err != nil {
		t.Fatalf("file of the mounted space: %v", err)
	}
}

// TestSweepManyObjects: 100 000 objects nothing names, none deleted (far
// too many to be a crash's), in bounded memory and time: the orphans kept
// in memory stop at orphanBulkMax+1.
func TestSweepManyObjects(t *testing.T) {
	if testing.Short() {
		t.Skip("100 000 database reads")
	}
	e := newSweepEnv(t)
	const n = 100_000
	old := e.clock.Add(-48 * time.Hour)
	many := &fakeLister{n: n, at: old}
	e.srv.storage = many
	var before, after runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&before)
	start := time.Now()
	st := e.srv.sweepOrphans(t.Context())
	took := time.Since(start)
	runtime.ReadMemStats(&after)
	if st.Seen != n || st.Deleted != 0 || st.Held == "" || many.deletes != 0 {
		t.Fatalf("sweep = %+v (deletes %d), want %d seen and held", st, many.deletes, n)
	}
	t.Logf("%d objects in %v, %d MiB allocated in all", n, took, (after.TotalAlloc-before.TotalAlloc)>>20)
	if took > 3*time.Minute {
		t.Fatalf("sweep of %d objects took %v", n, took)
	}
}

// fakeLister lists n objects dated at, and counts deletes.
type fakeLister struct {
	storage.Storage
	n       int
	at      time.Time
	mu      sync.Mutex
	deletes int
}

func (f *fakeLister) List(ctx context.Context, fn func(storage.Listed) error) error {
	for i := range f.n {
		if err := fn(storage.Listed{Key: orphanKey(i), Info: storage.Info{Size: 1, ModTime: f.at}}); err != nil {
			return err
		}
	}
	return ctx.Err()
}

func (f *fakeLister) Delete(context.Context, string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.deletes++
	return nil
}

// TestDeleteUserDeletesThumbnails: deleting a user deletes the thumbnails
// of their files with the files, right away, and leaves nothing queued.
func TestDeleteUserDeletesThumbnails(t *testing.T) {
	t.Parallel()
	e := newSweepEnv(t)
	admin := e.admin
	alexID := e.createUser(admin, "alex", false)
	file, thumb := orphanKey(1), storage.ThumbPrefix+orphanKey(2)
	e.put(file, time.Minute)
	e.put(thumb, time.Minute)
	e.exec(`INSERT INTO nodes (id, space_id, name, is_dir, size, object_key)
		SELECT 'a1', id, 'a.png', 0, 4, ? FROM spaces WHERE owner_id = ?`, file, alexID)
	e.exec(`INSERT INTO thumbnails (node_id, size, object_key, content_type) VALUES ('a1', 256, ?, 'image/webp')`, thumb)
	wantStatus(t, e.do(http.MethodDelete, userPath(alexID), nil, withCookie(admin)), http.StatusNoContent)
	e.wantGone(file, thumb)
	if n := e.count(`SELECT count(*) FROM pending_blob_deletes`); n != 0 {
		t.Fatalf("%d deletes still queued", n)
	}
}
