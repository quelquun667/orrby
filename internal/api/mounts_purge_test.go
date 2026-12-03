package api

import (
	"context"
	"io/fs"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/google/uuid"

	"github.com/quelquun667/orrby/internal/space"
)

// guardSpace is the fake mounted space with PurgeLater and FinishPurge
// (P3bis-espace adds them to space.MountedSpace) and hooks.
type guardSpace struct {
	*fakeSpace
	m       *mountEnv
	onTrash func()
	mu      sync.Mutex
	aside   map[string]string // token -> trash_rel_path set aside
	seen    []int             // nodes left at that trash path when FinishPurge ran
}

func (g *guardSpace) Trash(ctx context.Context, r space.Ref, batch string) (space.Ref, error) {
	ref, err := g.fakeSpace.Trash(ctx, r, batch)
	if g.onTrash != nil {
		g.onTrash()
	}
	return ref, err
}

func (g *guardSpace) PurgeLater(_ context.Context, rel string) (string, error) {
	token := uuid.NewString()
	if err := g.root.Rename(rel, space.TrashDir+"/.purge-"+token); err != nil {
		return "", fsErr(err)
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.aside == nil {
		g.aside = map[string]string{}
	}
	g.aside[token] = rel
	return token, nil
}

func (g *guardSpace) FinishPurge(ctx context.Context, token string) error {
	g.mu.Lock()
	rel := g.aside[token]
	g.mu.Unlock()
	// Another connection sees the nodes until the transaction commits.
	var n int
	if err := g.m.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM nodes WHERE trash_rel_path = ?`, rel).Scan(&n); err != nil {
		return err
	}
	g.mu.Lock()
	g.seen = append(g.seen, n)
	g.mu.Unlock()
	return g.root.RemoveAll(space.TrashDir + "/.purge-" + token)
}

// guarded serves the space id through a guardSpace.
func (m *mountEnv) guarded(id int64) *guardSpace {
	m.fm.mu.Lock()
	g := &guardSpace{fakeSpace: m.fm.spaces[id], m: m}
	m.fm.mu.Unlock()
	m.srv.openMount = func(sid int64) (space.Space, error) {
		if _, err := m.fm.open(sid); err != nil || sid != id {
			return m.fm.open(sid)
		}
		return g, nil
	}
	return g
}

func trashEntries(m *mountEnv, name string) []string {
	var out []string
	_ = filepath.WalkDir(filepath.Join(m.mounts, name, ".trash"), func(p string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			out = append(out, p)
		}
		return nil
	})
	return out
}

func TestMountedDeleteForeverAfterTheCommit(t *testing.T) {
	m := newMountEnv(t)
	id := m.mount("music")
	g := m.guarded(id)
	c := withCookie(m.adminC)
	m.write("music/a.txt", "a")
	m.write("music/b.txt", "b")
	a := m.index(id, "", "a.txt", false)
	b := m.index(id, "", "b.txt", false)
	for _, n := range []string{a, b} {
		wantStatus(t, m.do(http.MethodDelete, "/api/v1/nodes/"+n, nil, c), http.StatusNoContent)
	}
	wantStatus(t, m.do(http.MethodDelete, "/api/v1/trash/"+a, nil, c), http.StatusNoContent)
	wantStatus(t, m.do(http.MethodDelete, "/api/v1/trash", nil, c), http.StatusNoContent)
	g.mu.Lock()
	defer g.mu.Unlock()
	if len(g.aside) != 2 || !slices.Equal(g.seen, []int{0, 0}) {
		t.Errorf("set aside %d, nodes seen at FinishPurge %v; want 2 set aside, each finished after its commit", len(g.aside), g.seen)
	}
	if left := trashEntries(m, "music"); len(left) != 0 {
		t.Errorf("left in .trash: %v", left)
	}
}

func TestMountedTrashSurvivesACancelledRequest(t *testing.T) {
	m := newMountEnv(t)
	id := m.mount("music")
	g := m.guarded(id)
	m.write("music/a.txt", "a")
	a := m.index(id, "", "a.txt", false)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	g.onTrash = cancel // the client leaves once the file has moved
	m.do(http.MethodDelete, "/api/v1/nodes/"+a, nil, withCookie(m.adminC),
		func(r *http.Request) { *r = *r.WithContext(ctx) })
	if got := m.relPath(a); !strings.HasPrefix(got, "trash:.trash/") || m.onDisk("music/a.txt") {
		t.Errorf("after a cancelled trash: index %q, still at its place %v; want the index to follow the disk", got, m.onDisk("music/a.txt"))
	}
}

func TestMountedEmptyTrashKeepsUnwritableSpaces(t *testing.T) {
	for _, c := range []string{"offline", "read_only"} {
		t.Run(c, func(t *testing.T) {
			m := newMountEnv(t)
			id := m.mount("music")
			m.write("music/a.txt", "a")
			a := m.index(id, "", "a.txt", false)
			wantStatus(t, m.do(http.MethodDelete, "/api/v1/nodes/"+a, nil, withCookie(m.adminC)), http.StatusNoContent)
			if c == "offline" {
				m.fm.mu.Lock()
				m.fm.offline[id] = true
				m.fm.mu.Unlock()
			} else {
				m.exec(`UPDATE spaces SET read_only = 1 WHERE id = ?`, id)
			}
			wantStatus(t, m.do(http.MethodDelete, "/api/v1/trash", nil, withCookie(m.adminC)), http.StatusNoContent)
			if got := m.relPath(a); !strings.HasPrefix(got, "trash:") || len(trashEntries(m, "music")) != 1 {
				t.Errorf("emptying the trash of a %s space: index %q, %d files in .trash; want both kept",
					c, got, len(trashEntries(m, "music")))
			}
		})
	}
}
