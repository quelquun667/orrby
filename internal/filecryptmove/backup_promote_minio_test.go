package filecryptmove

import (
	"bytes"
	"context"
	"io"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/quelquun667/orrby/internal/filecrypt"
	"github.com/quelquun667/orrby/internal/serverbackup"
	"github.com/quelquun667/orrby/internal/storage"
)

// copyGate is the S3 storage with its promotion of one key held: the pass
// is inside PromoteTemp, its CopyObject not yet sent, until the test lets
// it go. Only the raw view changes (storage.RawProvider); every other
// method is the real *storage.S3.
type copyGate struct {
	*storage.S3
	key     string
	entered chan struct{} // closed when the pass enters the promotion of key
	release chan struct{} // closed by the test: the copy may go on
	copied  chan struct{} // closed when the promotion of key returned
	inCopy  atomic.Bool   // the pass is inside the promotion of key
	once    sync.Once
}

func (g *copyGate) RawObjects() storage.RawObjects {
	return gateRaw{RawObjects: g.S3.RawObjects(), g: g}
}

type gateRaw struct {
	storage.RawObjects
	g *copyGate
}

func (r gateRaw) PromoteTemp(ctx context.Context, key, ifMatch string) (int64, error) {
	if key != r.g.key {
		return r.RawObjects.PromoteTemp(ctx, key, ifMatch)
	}
	r.g.inCopy.Store(true)
	r.g.once.Do(func() { close(r.g.entered) })
	select {
	case <-r.g.release:
	case <-time.After(limit()):
	}
	n, err := r.RawObjects.PromoteTemp(ctx, key, ifMatch)
	r.g.inCopy.Store(false)
	close(r.g.copied)
	return n, err
}

// crossingStorage is what the backup reads: after the first read of the
// first open of key, the held promotion is let go, and the read goes on
// only once the copy is done. It counts the opens of each key.
type crossingStorage struct {
	storage.Storage
	g *copyGate

	mu       sync.Mutex
	opens    map[string]int
	inWindow bool // the first read of key happened while the pass was in its promotion
	crossed  bool // the promotion returned between two reads of that open
}

func (c *crossingStorage) Open(ctx context.Context, key string) (storage.Object, error) {
	obj, err := c.Storage.Open(ctx, key)
	c.mu.Lock()
	c.opens[key]++
	first := c.opens[key] == 1
	c.mu.Unlock()
	if err != nil || key != c.g.key || !first {
		return obj, err
	}
	return &crossingObject{Object: obj, c: c}, nil
}

type crossingObject struct {
	storage.Object
	c     *crossingStorage
	reads int
}

func (o *crossingObject) Read(p []byte) (int, error) {
	o.reads++
	if o.reads == 2 {
		g := o.c.g
		o.c.mu.Lock()
		o.c.inWindow = g.inCopy.Load()
		o.c.mu.Unlock()
		close(g.release)
		select {
		case <-g.copied:
			o.c.mu.Lock()
			o.c.crossed = true
			o.c.mu.Unlock()
		case <-time.After(limit()):
		}
	}
	return o.Object.Read(p)
}

// TestBackupDuringPromotionCopy (#142 point 4, MinIO, versioned): the pass
// is held inside the promotion of one object, after its check that no
// backup runs; a server backup starts then, reads the first bytes of that
// object in the clear, the copy lands, and the backup's next read meets
// the encrypted object. The backup opens it again and goes on where it
// was: the archive holds every file's exact bytes in the clear, and the
// pass ends with every object encrypted.
func TestBackupDuringPromotionCopy(t *testing.T) {
	v, admin, b := minioEnv(t)
	cur, st := v.h.holder.Current()
	s3, ok := cur.(*storage.S3)
	if !ok {
		t.Fatalf("storage %T, want *storage.S3", cur)
	}
	keys := make([]string, 3)
	for i := range keys {
		keys[i] = uuid.NewString()
		// Several windows: the backup's reads past the first one are
		// ranged GETs pinned on the ETag of the object it opened.
		plain := randBytes(300_000 + i)
		if _, err := v.h.holder.Put(v.ctx, keys[i], bytes.NewReader(plain)); err != nil {
			t.Fatal(err)
		}
		v.node(keys[i], plain, nil, true)
	}
	g := &copyGate{S3: s3, key: keys[1], entered: make(chan struct{}), release: make(chan struct{}), copied: make(chan struct{})}
	v.h.holder.Set(g, st)
	if _, ok := any(g).(storage.RawProvider); !ok {
		t.Fatal("the gate hides the raw view")
	}

	v.start(filecrypt.StateEncrypting)
	ctx, cancel := context.WithCancel(v.ctx)
	finished := make(chan struct{})
	go func() {
		defer close(finished)
		v.e.Run(ctx)
	}()
	defer func() {
		cancel()
		<-finished
		_ = v.e.waitObjects(v.ctx)
	}()
	select {
	case <-g.entered:
	case <-time.After(limit()):
		t.Fatal("the pass never reached the promotion of the held object")
	}

	// The backup starts while the copy is held: the server marks it
	// running, takes its copy of the database, then reads every object.
	v.h.backup.Store(true)
	snap, err := serverbackup.Snapshot(v.ctx, v.h.sqlDB, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	src := &crossingStorage{Storage: v.h.holder, g: g, opens: map[string]int{}}
	var out bytes.Buffer
	m, end, err := serverbackup.WriteOpen(v.ctx, &out, serverbackup.Source{
		DatabaseCopy: snap, SecretKey: randBytes(32), Storage: src, OrrbyVersion: "1.12.1",
		Now: func() time.Time { return time.Date(2026, 12, 25, 3, 0, 0, 0, time.UTC) },
	}, nil)
	v.h.backup.Store(false)
	if err != nil {
		t.Fatalf("backup: %v", err)
	}
	src.mu.Lock()
	inWindow, crossed, opens := src.inWindow, src.crossed, src.opens[g.key]
	src.mu.Unlock()
	if !inWindow || !crossed {
		t.Fatalf("the window was not reached: backup read in the promotion %v, promotion done between two reads %v", inWindow, crossed)
	}
	if opens != 2 {
		t.Fatalf("the object promoted under the read was opened %d times, want 2 (read again after the copy)", opens)
	}
	if end.Objects != int64(len(keys)) || end.Objects != m.Objects || len(end.Missing) != 0 {
		t.Fatalf("objects %d of %d, missing %v", end.Objects, m.Objects, end.Missing)
	}

	// The archive holds each file's bytes in the clear.
	dir := t.TempDir()
	target := serverbackup.Target{DataDir: dir, KnownSchema: m.Schema,
		Storage: func(context.Context, string, []byte) (storage.Storage, error) {
			return storage.NewLocal(filepath.Join(dir, "files"))
		}}
	if _, _, err := serverbackup.Restore(v.ctx, bytes.NewReader(out.Bytes()), "", target, nil); err != nil {
		t.Fatalf("restore: %v", err)
	}
	restored, err := storage.NewLocal(filepath.Join(dir, "files"))
	if err != nil {
		t.Fatal(err)
	}
	for _, key := range keys {
		obj, err := restored.Open(v.ctx, key)
		if err != nil {
			t.Fatalf("%s: %v", key, err)
		}
		got, err := io.ReadAll(obj)
		_ = obj.Close()
		if err != nil {
			t.Fatal(err)
		}
		if sum(got) != v.sums[key] {
			t.Errorf("%s: the archive holds other bytes than the file in the clear (%d bytes, want %d)", key, len(got), len(v.plain[key]))
		}
	}

	// The pass ends, every object encrypted, no version in the clear.
	deadline := time.Now().Add(limit())
	for r := v.row(); r.State != "on"; r = v.row() {
		if r.Paused != 0 || time.Now().After(deadline) {
			t.Fatalf("the pass did not end: %+v, problems %v", r, v.problems())
		}
		time.Sleep(2 * time.Millisecond)
	}
	if n, plain := versionsLeft(t, admin, b); n != len(keys) || plain {
		t.Fatalf("%d versions left (want %d), one in the clear: %v", n, len(keys), plain)
	}
}
