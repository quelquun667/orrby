package api

import (
	"context"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/quelquun667/orrby/internal/space"
)

// realEnv is a set-up instance whose mounted spaces run on the real
// manager (space.Manager) over a temporary mounts folder.
func realEnv(t *testing.T, opts ...func(*Options)) (*mountEnv, *space.Manager) {
	t.Helper()
	var mgr *space.Manager
	data := filepath.Join(t.TempDir(), "data")
	if err := os.Mkdir(data, 0o750); err != nil {
		t.Fatal(err)
	}
	e := newEnv(t, append([]func(*Options){func(o *Options) {
		o.DataDir = data
		mgr = space.NewManager(space.ManagerConfig{DB: o.DB, MountsDir: o.MountsDir, DataDir: data})
		o.Mounts = mgr
	}}, opts...)...)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = mgr.Start(ctx)
	}()
	t.Cleanup(func() { cancel(); <-done }) // before the database closes
	m := &mountEnv{testEnv: e, data: data}
	m.adminC = e.setupAdmin()
	return m, mgr
}

type listed struct {
	Children []struct {
		ID   string `json:"id"`
		Name string `json:"name"`
	} `json:"children"`
}

func (m *mountEnv) listNames(target string) map[string]string {
	m.t.Helper()
	m.clock = m.clock.Add(rescanGap + time.Second) // past the gap of listScans
	rec := m.do(http.MethodGet, target, nil, withCookie(m.adminC))
	wantStatus(m.t, rec, http.StatusOK)
	out := map[string]string{}
	for _, c := range decodeAs[listed](m.t, rec).Children {
		out[c.Name] = c.ID
	}
	return out
}

func waitState(t *testing.T, mgr *space.Manager, id int64, want space.State) {
	t.Helper()
	deadline := time.Now().Add(20 * time.Second)
	for {
		st, err := mgr.Status(id)
		if err == nil && st.Progress.State == want {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("space %d: status %+v, %v; want %s", id, st, err, want)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func filesUnder(dir string) []string {
	var out []string
	_ = filepath.WalkDir(dir, func(p string, d os.DirEntry, err error) error {
		if err == nil && p != dir {
			out = append(out, strings.TrimPrefix(p, dir+"/"))
		}
		return nil
	})
	return out
}

func TestRealMountedSpaceEndToEnd(t *testing.T) {
	m, mgr := realEnv(t)
	c := withCookie(m.adminC)
	m.write("music/a.txt", "hello")
	m.write("music/docs/b.txt", "b")
	music := filepath.Join(m.mounts, "music")

	rec := m.do(http.MethodPost, mountsPath, map[string]any{"path": music, "access": []any{}}, c)
	wantStatus(t, rec, http.StatusCreated)
	id := decodeAs[mountResponse](t, rec).Mount.ID
	waitState(t, mgr, id, space.StateReady)

	// The same folder again, by its path or through a link, is taken (M09, M10).
	if err := os.Symlink(music, filepath.Join(m.mounts, "alias")); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{music, filepath.Join(m.mounts, "alias")} {
		if got := wantError(t, m.do(http.MethodPost, mountsPath, map[string]any{"path": p, "access": []any{}}, c),
			http.StatusUnprocessableEntity, "validation"); got.Fields["path"] != "taken" {
			t.Errorf("adding %s again: fields %v, want path taken", p, got.Fields)
		}
	}

	root := spacePath(id)
	names := m.listNames(root)
	if names["a.txt"] == "" || names["docs"] == "" {
		t.Fatalf("after the scan, the root lists %v", names)
	}

	// An upload lands on the disk under its name, and in the index.
	wantStatus(t, m.tusSend(m.adminC, id, "", "up.txt", "uploaded"), http.StatusNoContent)
	if b, err := os.ReadFile(filepath.Join(music, "up.txt")); /* #nosec G304 -- a test folder */ err != nil || string(b) != "uploaded" {
		t.Errorf("the uploaded file on the disk: %q, %v", b, err)
	}

	// A rename made outside Orrby shows at the next listing, same node.
	aID := names["a.txt"]
	if err := os.Rename(filepath.Join(music, "a.txt"), filepath.Join(music, "renamed.txt")); err != nil {
		t.Fatal(err)
	}
	names = m.listNames(root)
	if names["renamed.txt"] != aID || names["a.txt"] != "" || names["up.txt"] == "" {
		t.Errorf("after a rename outside Orrby the root lists %v; want renamed.txt with id %s, no a.txt, up.txt", names, aID)
	}

	// The trash is the real .trash folder; restore brings it back.
	wantStatus(t, m.do(http.MethodDelete, "/api/v1/nodes/"+aID, nil, c), http.StatusNoContent)
	if m.onDisk("music/renamed.txt") || !strings.HasPrefix(m.relPath(aID), "trash:.trash/") ||
		!m.onDisk("music/"+strings.TrimPrefix(m.relPath(aID), "trash:")) {
		t.Fatalf("after the trash: at its place %v, index %q", m.onDisk("music/renamed.txt"), m.relPath(aID))
	}
	wantStatus(t, m.do(http.MethodPost, "/api/v1/nodes/"+aID+"/restore", nil, c), http.StatusOK)
	if b, err := os.ReadFile(filepath.Join(music, "renamed.txt")); /* #nosec G304 -- a test folder */ err != nil || string(b) != "hello" {
		t.Errorf("after the restore: %q, %v", b, err)
	}

	// Deleted for good: nothing left in .trash, no .purge-* either.
	wantStatus(t, m.do(http.MethodDelete, "/api/v1/nodes/"+aID, nil, c), http.StatusNoContent)
	wantStatus(t, m.do(http.MethodDelete, "/api/v1/trash/"+aID, nil, c), http.StatusNoContent)
	for _, f := range filesUnder(filepath.Join(music, space.TrashDir)) {
		fi, err := os.Lstat(filepath.Join(music, space.TrashDir, f))
		// The mark file of Orrby's .trash stays (adoptTrash).
		if strings.Contains(f, ".purge-") || (err == nil && !fi.IsDir() && f != ".orrby-trash-mark") {
			t.Errorf("left in .trash after a delete for good: %s", f)
		}
	}

	// .trash at the root cannot be made nor brought back there (M04, M05).
	m.exec(`UPDATE mounts SET show_hidden = 1 WHERE space_id = ?`, id)
	if got := wantError(t, m.do(http.MethodPost, "/api/v1/nodes", map[string]any{"spaceId": id, "name": ".trash"}, c),
		http.StatusUnprocessableEntity, "validation"); got.Fields["name"] != "invalid" {
		t.Errorf("a .trash folder at the root: fields %v, want name invalid", got.Fields)
	}
	docs := names["docs"]
	rec = m.do(http.MethodPost, "/api/v1/nodes", map[string]any{"spaceId": id, "parentId": docs, "name": ".trash"}, c)
	if rec.Code != http.StatusCreated {
		t.Logf("a .trash folder below the root is refused too (%d): M05 not reachable", rec.Code)
		return
	}
	inner := decodeAs[nodeBody](t, rec).Node.ID
	wantStatus(t, m.do(http.MethodDelete, "/api/v1/nodes/"+inner, nil, c), http.StatusNoContent)
	// As if it had been at the root (an index older than the rule): it
	// would come back there. (A trashed parent does not get there: the
	// item is then inside the parent's trash entry.)
	m.exec(`UPDATE nodes SET parent_id = NULL WHERE id = ?`, inner)
	wantError(t, m.do(http.MethodPost, "/api/v1/nodes/"+inner+"/restore", nil, c), http.StatusUnprocessableEntity, "validation")
	if !strings.HasPrefix(m.relPath(inner), "trash:") {
		t.Errorf("a refused restore moved the item: %q", m.relPath(inner))
	}
	if fi, err := os.Lstat(filepath.Join(music, space.TrashDir)); err != nil || !fi.IsDir() {
		t.Errorf("the root .trash folder: %v, %v", fi, err)
	}
}
