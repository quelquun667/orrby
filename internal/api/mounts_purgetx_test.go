package api

import (
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/quelquun667/orrby/internal/db/store"
	"github.com/quelquun667/orrby/internal/space"
)

// A delete for good goes through space.Purger: a transaction that fails
// after the item was set aside puts it back; a committed one removes it.
func TestPurgeTxPutsBackOnFailure(t *testing.T) {
	m := newMountEnv(t)
	base := t.TempDir()
	mounts, data := filepath.Join(base, "mnt"), filepath.Join(base, "data")
	root := filepath.Join(mounts, "disk")
	for _, d := range []string{filepath.Join(root, space.TrashDir, "b1"), data} {
		if err := os.MkdirAll(d, 0o750); err != nil {
			t.Fatal(err)
		}
	}
	file := filepath.Join(root, space.TrashDir, "b1", "f.txt")
	if err := os.WriteFile(file, []byte("f"), 0o600); err != nil {
		t.Fatal(err)
	}
	// The manager gives a space its trash mark when it opens; a .trash of a
	// mount made before marks gets it in its mark file.
	mark := strings.Repeat("a", 64)
	if err := os.WriteFile(filepath.Join(root, space.TrashDir, ".orrby-trash-mark"), []byte(mark), 0o600); err != nil {
		t.Fatal(err)
	}
	sp, err := space.OpenMounted(space.MountConfig{SpaceID: 1, Root: root, MountsDir: mounts, DataDir: data, TrashMark: mark})
	if err != nil {
		t.Fatal(err)
	}
	n := store.Node{ID: "n1", TrashRelPath: sql.NullString{String: space.TrashDir + "/b1/f.txt", Valid: true}}
	ctx := t.Context()
	boom := errors.New("commit failed")
	err = m.srv.purgeTx(ctx, func(*store.Queries) (*purge, error) {
		p, err := setAside(ctx, sp, n)
		if err != nil {
			return nil, err
		}
		if p == nil || p.token == "" {
			t.Fatal("a mounted space was not set aside through space.Purger")
		}
		return p, boom
	})
	if !errors.Is(err, boom) {
		t.Fatalf("purgeTx = %v", err)
	}
	if _, err := os.Stat(file); err != nil {
		t.Errorf("the item set aside was not put back: %v", err)
	}
	if left, _ := filepath.Glob(filepath.Join(root, space.TrashDir, ".purge-*")); len(left) != 0 {
		t.Errorf("left aside: %v", left)
	}
	err = m.srv.purgeTx(ctx, func(*store.Queries) (*purge, error) { return setAside(ctx, sp, n) })
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(file); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("after the commit the item is still there: %v", err)
	}
	if left, _ := filepath.Glob(filepath.Join(root, space.TrashDir, ".purge-*")); len(left) != 0 {
		t.Errorf("left aside after the commit: %v", left)
	}
}
