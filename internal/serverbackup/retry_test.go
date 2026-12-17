package serverbackup

import (
	"bytes"
	"context"
	"sync"
	"testing"
	"time"

	"github.com/quelquun667/orrby/internal/storage"
)

// changingStorage plays the encryption pass replacing objects under the
// backup's reads: the first object opened for each key answers
// storage.ErrObjectChanged at its first read.
type changingStorage struct {
	storage.Storage
	mu    sync.Mutex
	opens map[string]int
}

func (c *changingStorage) Open(ctx context.Context, key string) (storage.Object, error) {
	obj, err := c.Storage.Open(ctx, key)
	c.mu.Lock()
	c.opens[key]++
	first := c.opens[key] == 1
	c.mu.Unlock()
	if err != nil || !first {
		return obj, err
	}
	return &changedObject{Object: obj}, nil
}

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

// TestBackupRetriesChangedObject (B-B8): an object replaced under the
// backup's read is opened again once; the backup is whole and restores.
func TestBackupRetriesChangedObject(t *testing.T) {
	t.Parallel()
	s := newServer(t)
	ch := &changingStorage{Storage: s.st, opens: map[string]int{}}
	var out bytes.Buffer
	m, end, err := Write(t.Context(), &out, testPassphrase, Source{
		DatabaseCopy: s.snapshot(), SecretKey: s.key, Storage: ch, OrrbyVersion: "1.12.0",
		Now: func() time.Time { return time.Date(2026, 12, 17, 3, 0, 0, 0, time.UTC) },
	}, nil)
	if err != nil {
		t.Fatalf("backup: %v", err)
	}
	if end.Objects != m.Objects || len(end.Missing) != 0 || end.Objects != int64(len(s.objects)) {
		t.Fatalf("objects %d of %d (%d kept), missing %v", end.Objects, m.Objects, len(s.objects), end.Missing)
	}
	for key := range s.objects {
		if n := ch.opens[key]; n != 2 {
			t.Errorf("%s opened %d times, want 2", key, n)
		}
	}
	target, dir := localTarget(t, s.schema)
	if _, _, err := Restore(t.Context(), bytes.NewReader(out.Bytes()), testPassphrase, target, nil); err != nil {
		t.Fatalf("restore: %v", err)
	}
	restored, err := storage.NewLocal(dir + "/files")
	if err != nil {
		t.Fatal(err)
	}
	for key, want := range s.objects {
		obj, err := restored.Open(t.Context(), key)
		if err != nil {
			t.Fatalf("%s: %v", key, err)
		}
		var b bytes.Buffer
		_, _ = b.ReadFrom(obj)
		_ = obj.Close()
		if sum(b.Bytes()) != want {
			t.Errorf("%s restored with other bytes", key)
		}
	}
}
