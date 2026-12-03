//go:build linux

package api

import (
	"context"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"testing"

	"github.com/quelquun667/orrby/internal/space"
)

// swapAfterWrite is the real mounted space, except that Write keeps two
// bytes of what it is given (the upload then has the wrong size and is
// undone) and then puts a folder holding a file at the written name, as
// someone on the share could before the clean-up.
type swapAfterWrite struct {
	*space.MountedSpace
	t    *testing.T
	root string
}

func (s swapAfterWrite) Write(ctx context.Context, dir space.Ref, name string, r io.Reader, o space.WriteOptions) (space.Ref, space.Entry, error) {
	ref, e, err := s.MountedSpace.Write(ctx, dir, name, io.LimitReader(r, 2), o)
	if err == nil {
		p := filepath.Join(s.root, filepath.FromSlash(ref.Path))
		for _, step := range []error{os.Remove(p), os.Mkdir(p, 0o750), os.WriteFile(filepath.Join(p, "precious.txt"), []byte("theirs"), 0o600)} {
			if step != nil {
				s.t.Error(step)
			}
		}
	}
	return ref, e, err
}

// The clean-up of an upload that cannot finish removes the file it wrote,
// and never a folder put at that name meanwhile (review of #358), on the
// real manager.
func TestMountedUploadUndoLeavesAFolderPutAtItsName(t *testing.T) {
	m, mgr := realEnv(t)
	m.write("ent/Commun/keep.txt", "k")
	ent := filepath.Join(m.mounts, "ent")
	rec := m.do(http.MethodPost, mountsPath, map[string]any{"path": ent}, withCookie(m.adminC))
	wantStatus(t, rec, http.StatusCreated)
	id := decodeAs[mountResponse](t, rec).Mount.ID
	waitState(t, mgr, id, space.StateReady)
	open := m.srv.openMount
	swapped := false
	m.srv.openMount = func(sid int64) (space.Space, error) {
		sp, err := open(sid)
		if ms, ok := sp.(*space.MountedSpace); ok && err == nil && sid == id {
			swapped = true
			return swapAfterWrite{MountedSpace: ms, t: t, root: ent}, nil
		}
		return sp, err
	}
	m.srv.uploads.freeSpace = func(string) (uint64, error) { return 1 << 50, nil }
	m.tusSend(m.adminC, id, "", "up.txt", "hello")
	if !swapped {
		t.Fatal("the upload never opened the mounted space")
	}
	if b, err := os.ReadFile(filepath.Join(ent, "up.txt", "precious.txt")); err != nil || string(b) != "theirs" { //nolint:gosec // a file of the test
		t.Errorf("the clean-up of a failed upload removed the folder put at its name: %q, %v", b, err)
	}
}
