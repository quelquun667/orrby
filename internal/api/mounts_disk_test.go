package api

import (
	"context"
	"io"
	"net/http"
	"testing"

	"github.com/quelquun667/orrby/internal/space"
)

// The fake's root, for the free room of the mount's disk.
const fakeMountRoot = "mount-root"

func (g *guardSpace) RootPath() string { return fakeMountRoot }

func TestUploadsOweTheirRoomOnTheDisks(t *testing.T) {
	for _, c := range []struct{ name, full string }{{"data disk", "data"}, {"mount disk", fakeMountRoot}} {
		t.Run(c.name, func(t *testing.T) {
			m := newMountEnv(t)
			id := m.mount("music")
			m.guarded(id)
			m.srv.uploads.freeSpace = func(dir string) (uint64, error) {
				if (c.full == fakeMountRoot) == (dir == fakeMountRoot) {
					return uploadDiskMargin + 100, nil
				}
				return 1 << 50, nil
			}
			// Nothing sent yet: the first upload still owes its 60 bytes.
			wantStatus(t, m.tusCreate(m.adminC, id, "", "a.bin", 60), http.StatusCreated)
			wantError(t, m.tusCreate(m.adminC, id, "", "b.bin", 60), http.StatusRequestEntityTooLarge, "quota_exceeded")
			wantStatus(t, m.tusCreate(m.adminC, id, "", "c.bin", 40), http.StatusCreated)
		})
	}
}

func TestMountedHiddenNamesRefused(t *testing.T) {
	m := newMountEnv(t)
	id := m.mount("music")
	c := withCookie(m.adminC)
	m.write("music/a.txt", "a")
	a := m.index(id, "", "a.txt", false)
	if got := wantError(t, m.do(http.MethodPost, "/api/v1/nodes", map[string]any{"spaceId": id, "name": ".git"}, c),
		http.StatusUnprocessableEntity, "validation"); got.Fields["name"] != fieldHidden {
		t.Errorf("a hidden folder: fields %v, want name hidden", got.Fields)
	}
	if got := wantError(t, m.do(http.MethodPatch, "/api/v1/nodes/"+a, map[string]any{"name": ".a.txt"}, c),
		http.StatusUnprocessableEntity, "validation"); got.Fields["name"] != fieldHidden {
		t.Errorf("a rename to a hidden name: fields %v, want name hidden", got.Fields)
	}
	if got := wantError(t, m.tusCreate(m.adminC, id, "", ".env", 3), http.StatusUnprocessableEntity, "validation"); got.Fields["name"] != fieldHidden {
		t.Errorf("a hidden upload: fields %v, want name hidden", got.Fields)
	}
	if m.onDisk("music/.git") || m.onDisk("music/.a.txt") {
		t.Error("a refused hidden name reached the disk")
	}
	m.exec(`UPDATE mounts SET show_hidden = 1 WHERE space_id = ?`, id)
	wantStatus(t, m.do(http.MethodPost, "/api/v1/nodes", map[string]any{"spaceId": id, "name": ".git"}, c), http.StatusCreated)
}

// restoreSpy records the restores that reach the disk.
type restoreSpy struct {
	*guardSpace
	restores int
}

func (r *restoreSpy) Restore(ctx context.Context, trashed, dir space.Ref, name string) (space.Ref, error) {
	r.restores++
	return r.guardSpace.Restore(ctx, trashed, dir, name)
}

func TestMountedRestoreNeedsATrashPath(t *testing.T) {
	m := newMountEnv(t)
	id := m.mount("music")
	spy := &restoreSpy{guardSpace: m.guarded(id)}
	m.srv.openMount = func(int64) (space.Space, error) { return spy, nil }
	m.write("music/a.txt", "a")
	a := m.index(id, "", "a.txt", false)
	wantStatus(t, m.do(http.MethodDelete, "/api/v1/nodes/"+a, nil, withCookie(m.adminC)), http.StatusNoContent)
	m.exec(`UPDATE nodes SET trash_rel_path = NULL WHERE id = ?`, a)
	wantError(t, m.do(http.MethodPost, "/api/v1/nodes/"+a+"/restore", nil, withCookie(m.adminC)), http.StatusNotFound, "not_found")
	if spy.restores != 0 {
		t.Errorf("a trashed node with no trash path reached the disk %d times", spy.restores)
	}
}

// shortSpace writes fewer bytes than it is given.
type shortSpace struct{ *guardSpace }

func (s shortSpace) Write(ctx context.Context, dir space.Ref, name string, r io.Reader, o space.WriteOptions) (space.Ref, space.Entry, error) {
	return s.guardSpace.Write(ctx, dir, name, io.LimitReader(r, 2), o)
}

func TestMountedUploadOfTheWrongSizeIsUndone(t *testing.T) {
	m := newMountEnv(t)
	id := m.mount("music")
	short := shortSpace{m.guarded(id)}
	m.srv.openMount = func(int64) (space.Space, error) { return short, nil }
	m.srv.uploads.freeSpace = func(string) (uint64, error) { return 1 << 50, nil }
	m.tusSend(m.adminC, id, "", "x.txt", "hello")
	var n int
	if err := m.db.QueryRowContext(t.Context(), `SELECT COUNT(*) FROM nodes WHERE rel_path = 'x.txt'`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if m.onDisk("music/x.txt") || n != 0 {
		t.Errorf("a file written short: on disk %v, %d nodes; want neither", m.onDisk("music/x.txt"), n)
	}
}
