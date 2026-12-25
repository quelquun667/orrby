package serverbackup

import (
	"bytes"
	"context"
	"errors"
	"testing"
	"time"

	"github.com/quelquun667/orrby/internal/storage"
)

// resizedStorage is changingStorage whose second open of each key gives
// an object one byte longer: what was replaced is not the same file.
type resizedStorage struct{ changingStorage }

func (r *resizedStorage) Open(ctx context.Context, key string) (storage.Object, error) {
	obj, err := r.changingStorage.Open(ctx, key)
	if err != nil {
		return nil, err
	}
	if _, first := obj.(*changedObject); first {
		return obj, nil
	}
	return &grownObject{Object: obj}, nil
}

type grownObject struct{ storage.Object }

func (g *grownObject) Info() storage.Info {
	i := g.Object.Info()
	i.Size++
	return i
}

// TestBackupRefusesReopenOfOtherSize (#142 point 4): an object opened
// again after ErrObjectChanged must keep its size; another size fails the
// backup instead of going on at the same offset in another file.
func TestBackupRefusesReopenOfOtherSize(t *testing.T) {
	t.Parallel()
	s := newServer(t)
	rs := &resizedStorage{changingStorage{Storage: s.st, opens: map[string]int{}}}
	var out bytes.Buffer
	_, _, err := WriteOpen(t.Context(), &out, Source{
		DatabaseCopy: s.snapshot(), SecretKey: s.key, Storage: rs, OrrbyVersion: "1.12.1",
		Now: func() time.Time { return time.Date(2026, 12, 25, 3, 0, 0, 0, time.UTC) },
	}, nil)
	if !errors.Is(err, storage.ErrObjectChanged) {
		t.Fatalf("backup over an object reopened with another size = %v, want ErrObjectChanged", err)
	}
}
