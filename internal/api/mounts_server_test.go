package api

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/quelquun667/orrby/internal/access"
	"github.com/quelquun667/orrby/internal/db/store"
	"github.com/quelquun667/orrby/internal/space"
	"github.com/quelquun667/orrby/internal/storage"
)

// ---- A fake mounts manager and a fake mounted space, until builder A ----

// fakeSpace is a mounted space over an os.Root: the same refusals of ".."
// and of links that leave the root as the real one, checked at each call.
type fakeSpace struct {
	root    *os.Root
	rofs    bool   // the file system refuses writes
	onWrite func() // runs between the hidden copy and its rename
}

var _ space.Space = (*fakeSpace)(nil)

func fsErr(err error) error {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, fs.ErrExist):
		return space.ErrExists
	case errors.Is(err, space.ErrOutside), errors.Is(err, space.ErrReserved),
		errors.Is(err, space.ErrBadName), errors.Is(err, space.ErrBadPath):
		return err
	}
	// Not found, and the os.Root refusals ("path escapes from parent").
	return fmt.Errorf("%w: %w", space.ErrNotFound, err)
}

func (f *fakeSpace) entry(rel string) (space.Entry, error) {
	fi, err := space.StatIn(f.root, rel)
	if err != nil {
		return space.Entry{}, fsErr(err)
	}
	id, _ := space.FileIDOf(fi)
	return space.Entry{Name: fi.Name(), Dir: fi.IsDir(), Size: fi.Size(), ModTime: fi.ModTime(),
		ID: id, ChangeTime: fi.ModTime()}, nil
}

func (f *fakeSpace) exists(rel string) bool {
	_, err := space.LstatIn(f.root, rel)
	return err == nil
}

func (f *fakeSpace) Kind() space.Kind               { return space.KindMounted }
func (f *fakeSpace) ReadOnly() bool                 { return false }
func (f *fakeSpace) Supports(ft space.Feature) bool { return ft == space.ReadOnlyOption }
func (f *fakeSpace) Stat(_ context.Context, r space.Ref) (space.Entry, error) {
	return f.entry(r.Path)
}

func (f *fakeSpace) List(context.Context, space.Ref) ([]space.Entry, error) {
	return nil, space.ErrUnsupported
}

type fakeObject struct{ *os.File }

func (o fakeObject) Info() storage.Info { return storage.Info{} }

func (f *fakeSpace) Open(_ context.Context, r space.Ref) (storage.Object, error) {
	file, err := space.OpenIn(f.root, r.Path)
	if err != nil {
		return nil, fsErr(err)
	}
	if fi, err := file.Stat(); err != nil || fi.IsDir() {
		_ = file.Close()
		return nil, space.ErrNotFound
	}
	return fakeObject{file}, nil
}

func (f *fakeSpace) Write(_ context.Context, dir space.Ref, name string, r io.Reader, _ space.WriteOptions) (space.Ref, space.Entry, error) {
	rel, err := space.Join(dir.Path, name)
	if err != nil {
		return space.Ref{}, space.Entry{}, err
	}
	if f.rofs {
		return space.Ref{}, space.Entry{}, space.ErrReadOnlyFS
	}
	if f.exists(rel) {
		return space.Ref{}, space.Entry{}, space.ErrExists
	}
	tmp := space.TempPrefix + "part-" + uuid.NewString()
	if dir.Path != "" {
		tmp = dir.Path + "/" + tmp
	}
	out, err := f.root.Create(tmp)
	if err != nil {
		return space.Ref{}, space.Entry{}, fsErr(err)
	}
	_, err = io.Copy(out, r)
	if cerr := out.Close(); err == nil {
		err = cerr
	}
	if f.onWrite != nil {
		f.onWrite()
	}
	if err == nil && f.exists(rel) {
		err = fs.ErrExist
	}
	if err == nil {
		err = f.root.Rename(tmp, rel)
	}
	if err != nil {
		_ = f.root.Remove(tmp)
		return space.Ref{}, space.Entry{}, fsErr(err)
	}
	e, err := f.entry(rel)
	return space.Ref{Path: rel}, e, err
}

func (f *fakeSpace) Mkdir(_ context.Context, dir space.Ref, name string) (space.Ref, error) {
	rel, err := space.Join(dir.Path, name)
	if err != nil {
		return space.Ref{}, err
	}
	if f.rofs {
		return space.Ref{}, space.ErrReadOnlyFS
	}
	return space.Ref{Path: rel, Dir: true}, fsErr(f.root.Mkdir(rel, 0o750))
}

func (f *fakeSpace) move(from, to string, dir bool) (space.Ref, error) {
	if f.rofs {
		return space.Ref{}, space.ErrReadOnlyFS
	}
	if f.exists(to) {
		return space.Ref{}, space.ErrExists
	}
	if _, err := space.LstatIn(f.root, from); err != nil {
		return space.Ref{}, fsErr(err)
	}
	return space.Ref{Path: to, Dir: dir}, fsErr(f.root.Rename(from, to))
}

func (f *fakeSpace) Rename(_ context.Context, r space.Ref, name string) (space.Ref, error) {
	dir := filepath.Dir(r.Path)
	if dir == "." {
		dir = ""
	}
	rel, err := space.Join(dir, name)
	if err != nil {
		return space.Ref{}, err
	}
	return f.move(r.Path, rel, r.Dir)
}

func (f *fakeSpace) Move(_ context.Context, r space.Ref, dir space.Ref, name string) (space.Ref, error) {
	rel, err := space.Join(dir.Path, name)
	if err != nil {
		return space.Ref{}, err
	}
	return f.move(r.Path, rel, r.Dir)
}

func (f *fakeSpace) Trash(_ context.Context, r space.Ref, batch string) (space.Ref, error) {
	to, err := space.TrashRel(batch, filepath.Base(r.Path))
	if err != nil {
		return space.Ref{}, err
	}
	if err := f.root.MkdirAll(space.TrashDir+"/"+batch, 0o750); err != nil {
		return space.Ref{}, fsErr(err)
	}
	return f.move(r.Path, to, r.Dir)
}

// Restore removes the batch folder once empty, as the disk does.
func (f *fakeSpace) Restore(_ context.Context, trashed, dir space.Ref, name string) (space.Ref, error) {
	rel, err := space.Join(dir.Path, name)
	if err != nil {
		return space.Ref{}, err
	}
	ref, err := f.move(trashed.Path, rel, trashed.Dir)
	if parts := strings.Split(trashed.Path, "/"); err == nil && len(parts) >= 3 {
		_ = f.root.Remove(parts[0] + "/" + parts[1]) // fails while not empty: fine
	}
	return ref, err
}

// Retrash makes the batch folder again, as the disk does, but none below
// it: they must still be there.
func (f *fakeSpace) Retrash(_ context.Context, r, trashed space.Ref) error {
	parts := strings.Split(trashed.Path, "/")
	if len(parts) < 3 || parts[0] != space.TrashDir {
		return space.ErrBadPath
	}
	if err := f.root.MkdirAll(parts[0]+"/"+parts[1], 0o750); err != nil {
		return fsErr(err)
	}
	_, err := f.move(r.Path, trashed.Path, r.Dir)
	return err
}

func (f *fakeSpace) Delete(_ context.Context, r space.Ref) error {
	if f.rofs {
		return space.ErrReadOnlyFS
	}
	return fsErr(f.root.RemoveAll(r.Path))
}

var _ space.WrittenRemover = (*fakeSpace)(nil)

// DeleteWritten removes the file Write wrote at r, as the real space does:
// only while the name is still that file, never a folder.
func (f *fakeSpace) DeleteWritten(_ context.Context, r space.Ref, written space.Entry) error {
	if f.rofs {
		return space.ErrReadOnlyFS
	}
	fi, err := f.root.Lstat(r.Path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fsErr(err)
	}
	if id, _ := space.FileIDOf(fi); !fi.Mode().IsRegular() || (written.ID != space.FileID{} && id != written.ID) {
		return space.ErrExists
	}
	return fsErr(f.root.Remove(r.Path))
}

// fakeMounts records what the API asks of the manager.
type fakeMounts struct {
	mu       sync.Mutex
	spaces   map[int64]*fakeSpace
	offline  map[int64]bool
	state    map[int64]space.State
	calls    []string
	onRemove func(id int64)
}

var _ space.Mounts = (*fakeMounts)(nil)

func (m *fakeMounts) record(s string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.calls = append(m.calls, s)
}

func (m *fakeMounts) called(s string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return slices.Contains(m.calls, s)
}

func (m *fakeMounts) open(id int64) (space.Space, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.offline[id] {
		return nil, space.ErrOffline
	}
	if sp, ok := m.spaces[id]; ok {
		return sp, nil
	}
	return nil, space.ErrNoSuchMount
}

func (m *fakeMounts) Space(int64) (*space.MountedSpace, error) { return nil, space.ErrNotImplemented }

func (m *fakeMounts) Status(id int64) (space.Status, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.offline[id] {
		return space.Status{}, space.ErrOffline
	}
	st := m.state[id]
	if st == "" {
		st = space.StateReady
	}
	return space.Status{SpaceID: id, Progress: space.Progress{State: st, Files: 3}, Watch: space.WatchOn}, nil
}

func (m *fakeMounts) Add(_ context.Context, id int64) error {
	m.record("add:" + strconv.FormatInt(id, 10))
	return nil
}

func (m *fakeMounts) Remove(id int64) error {
	if m.onRemove != nil {
		m.onRemove(id)
	}
	m.record("remove:" + strconv.FormatInt(id, 10))
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.spaces, id)
	return nil
}

func (m *fakeMounts) Rescan(id int64, confirmEmpty bool) error {
	m.record(fmt.Sprintf("rescan:%d:%v", id, confirmEmpty))
	return nil
}

func (m *fakeMounts) RescanDir(_ context.Context, id int64, rel string) error {
	m.record(fmt.Sprintf("dir:%d:%s", id, rel))
	return nil
}

func (m *fakeMounts) Update(id int64, readOnly, showHidden bool) error {
	m.record(fmt.Sprintf("update:%d:%v:%v", id, readOnly, showHidden))
	return nil
}

// mountEnv is a set-up instance with the fake manager, the admin, alex, and
// a data folder inside the mounts folder (the #33 trap).
type mountEnv struct {
	*testEnv
	fm            *fakeMounts
	data          string
	adminC, alexC *http.Cookie
	alexID        int64
}

func newMountEnv(t *testing.T, opts ...func(*Options)) *mountEnv {
	t.Helper()
	fm := &fakeMounts{spaces: map[int64]*fakeSpace{}, offline: map[int64]bool{}, state: map[int64]space.State{}}
	var data string
	e := newEnv(t, append([]func(*Options){func(o *Options) {
		o.Mounts = fm
		data = filepath.Join(o.MountsDir, "data")
		o.DataDir = data
		if err := os.Mkdir(data, 0o750); err != nil {
			t.Fatal(err)
		}
	}}, opts...)...)
	e.srv.openMount = fm.open
	m := &mountEnv{testEnv: e, fm: fm, data: data}
	m.adminC = e.setupAdmin()
	m.alexID = e.createUser(m.adminC, "alex", false)
	m.alexC = sessionCookieOf(t, e.login("alex", userPassword, false))
	return m
}

const mountsPath = "/api/v1/admin/storage/mounts"

func mountPath(id int64) string { return mountsPath + "/" + strconv.FormatInt(id, 10) }

// mount adds the folder name as a mounted space through the admin route and
// opens it in the fake manager.
func (m *mountEnv) mount(name string, accessList ...map[string]any) int64 {
	m.t.Helper()
	if accessList == nil {
		accessList = []map[string]any{}
	}
	dir := filepath.Join(m.mounts, name)
	rec := m.do(http.MethodPost, mountsPath, map[string]any{"path": dir, "access": accessList}, withCookie(m.adminC))
	wantStatus(m.t, rec, http.StatusCreated)
	id := decodeAs[mountResponse](m.t, rec).Mount.ID
	root, err := os.OpenRoot(dir)
	if err != nil {
		m.t.Fatal(err)
	}
	m.t.Cleanup(func() { _ = root.Close() })
	m.fm.mu.Lock()
	m.fm.spaces[id] = &fakeSpace{root: root}
	m.fm.mu.Unlock()
	return id
}

// index adds a node as the scanner would; it returns the node id.
func (m *mountEnv) index(spaceID int64, parent, name string, isDir bool) string {
	m.t.Helper()
	rel := name
	var p any
	if parent != "" {
		var prel string
		if err := m.db.QueryRowContext(m.t.Context(), `SELECT rel_path FROM nodes WHERE id = ?`, parent).Scan(&prel); err != nil {
			m.t.Fatal(err)
		}
		rel, p = prel+"/"+name, parent
	}
	id := uuid.NewString()
	m.exec(`INSERT INTO nodes (id, space_id, parent_id, name, is_dir, size, rel_path) VALUES (?, ?, ?, ?, ?, 0, ?)`,
		id, spaceID, p, name, isDir, rel)
	return id
}

// write writes a file under the mounts folder.
func (m *mountEnv) write(rel, content string) {
	m.t.Helper()
	p := filepath.Join(m.mounts, rel)
	if err := os.MkdirAll(filepath.Dir(p), 0o750); err != nil {
		m.t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
		m.t.Fatal(err)
	}
}

func (m *mountEnv) onDisk(rel string) bool {
	_, err := os.Lstat(filepath.Join(m.mounts, rel))
	return err == nil
}

func (m *mountEnv) relPath(id string) string {
	m.t.Helper()
	var rel, trash *string
	if err := m.db.QueryRowContext(m.t.Context(), `SELECT rel_path, trash_rel_path FROM nodes WHERE id = ?`, id).Scan(&rel, &trash); err != nil {
		m.t.Fatal(err)
	}
	if trash != nil {
		return "trash:" + *trash
	}
	if rel == nil {
		return ""
	}
	return *rel
}

func (m *mountEnv) tusCreate(c *http.Cookie, spaceID int64, parent, name string, size int) *httptest.ResponseRecorder {
	kv := []string{"spaceId", strconv.FormatInt(spaceID, 10), "filename", name}
	if parent != "" {
		kv = append(kv, "parentId", parent)
	}
	return m.do(http.MethodPost, uploadBasePath, nil, tusOpts(c, withHeader("Upload-Length", strconv.Itoa(size)),
		withHeader("Upload-Metadata", tusMeta(kv...)))...)
}

func (m *mountEnv) tusSend(c *http.Cookie, spaceID int64, parent, name, data string) *httptest.ResponseRecorder {
	m.t.Helper()
	rec := m.tusCreate(c, spaceID, parent, name, len(data))
	wantStatus(m.t, rec, http.StatusCreated)
	return m.do(http.MethodPatch, rec.Header().Get("Location"), data, tusOpts(c,
		withHeader("Content-Type", "application/offset+octet-stream"), withHeader("Upload-Offset", "0"))...)
}

func listedSpaces(t *testing.T, rec *httptest.ResponseRecorder) []spaceJSON {
	t.Helper()
	wantStatus(t, rec, http.StatusOK)
	return decodeAs[map[string][]spaceJSON](t, rec)["spaces"]
}

func hasSpace(list []spaceJSON, id int64) bool {
	return slices.ContainsFunc(list, func(s spaceJSON) bool { return s.ID == id })
}

// ---- Administration > Storage ----

func TestMountAdminAdd(t *testing.T) {
	m := newMountEnv(t)
	if err := os.Symlink(m.data, filepath.Join(m.mounts, "alias")); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		path, want string
	}{
		{"", "required"},
		{m.data, "is_data"},
		{filepath.Join(m.mounts, "alias"), "is_data"}, // a link to the data folder
		{m.mounts, "contains_data"},                   // the data checks come first
		{filepath.Join(m.mounts, "missing"), "missing"},
		{"/etc", "not_under_mounts"},
		{filepath.Join(m.mounts, "music") + "/../data", "bad_path"},
	} {
		rec := m.do(http.MethodPost, mountsPath, map[string]any{"path": c.path}, withCookie(m.adminC))
		if got := wantError(t, rec, http.StatusUnprocessableEntity, "validation"); got.Fields["path"] != c.want {
			t.Errorf("path %q: fields = %v, want path %s", c.path, got.Fields, c.want)
		}
	}
	bad := m.do(http.MethodPost, mountsPath, map[string]any{"path": filepath.Join(m.mounts, "music"),
		"access": []map[string]any{{"userId": 999, "level": "read"}, {"userId": m.alexID, "level": "full"}}}, withCookie(m.adminC))
	if got := wantError(t, bad, http.StatusUnprocessableEntity, "validation"); got.Fields["access.0.userId"] != "invalid" ||
		got.Fields["access.1.level"] != "invalid" {
		t.Errorf("access fields = %v", got.Fields)
	}
	// Only admins.
	if rec := m.do(http.MethodPost, mountsPath, map[string]any{"path": filepath.Join(m.mounts, "music")}, withCookie(m.alexC)); rec.Code != http.StatusForbidden {
		t.Errorf("alex adds a mount: %d, want 403", rec.Code)
	}

	id := m.mount("music", map[string]any{"userId": m.alexID, "level": "read"})
	if !m.fm.called("add:" + strconv.FormatInt(id, 10)) {
		t.Errorf("the manager was not asked to start space %d: %v", id, m.fm.calls)
	}
	again := m.do(http.MethodPost, mountsPath, map[string]any{"path": filepath.Join(m.mounts, "music")}, withCookie(m.adminC))
	if got := wantError(t, again, http.StatusUnprocessableEntity, "validation"); got.Fields["path"] != "taken" {
		t.Errorf("same folder twice: %v", got.Fields)
	}
	sameName := m.do(http.MethodPost, mountsPath, map[string]any{"path": filepath.Join(m.mounts, "movies"), "name": "MUSIC"}, withCookie(m.adminC))
	if got := wantError(t, sameName, http.StatusUnprocessableEntity, "validation"); got.Fields["name"] != "taken" {
		t.Errorf("same name twice: %v", got.Fields)
	}

	rec := m.do(http.MethodGet, "/api/v1/admin/storage", nil, withCookie(m.adminC))
	wantStatus(t, rec, http.StatusOK)
	st := decodeAs[adminStorageResponse](t, rec)
	if len(st.Mounts) != 1 || st.Mounts[0].ID != id || st.Mounts[0].Name != "music" ||
		len(st.Mounts[0].Access) != 1 || st.Mounts[0].Access[0].UserID != m.alexID || st.Mounts[0].Scan.State != space.StateReady {
		t.Errorf("mounts = %+v", st.Mounts)
	}
	byName := map[string]availableMountJSON{}
	for _, a := range st.AvailableMounts {
		byName[a.Name] = a
	}
	if byName["data"].Problem != space.RootIsData || byName["music"].Mounted != id || byName["movies"].Problem != "" {
		t.Errorf("available mounts = %+v", st.AvailableMounts)
	}
}

func TestMountAdminUpdateRemoveRescan(t *testing.T) {
	m := newMountEnv(t)
	id := m.mount("music", map[string]any{"userId": m.alexID, "level": "write"})
	m.write("music/song.txt", "la")
	m.write("music/.trash/old/x.txt", "x")
	m.index(id, "", "song.txt", false)
	if !hasSpace(listedSpaces(t, m.do(http.MethodGet, "/api/v1/spaces", nil, withCookie(m.alexC))), id) {
		t.Fatal("alex does not see the space they were given")
	}

	rec := m.do(http.MethodPatch, mountPath(id), map[string]any{"readOnly": true, "showHidden": true, "access": []any{}}, withCookie(m.adminC))
	wantStatus(t, rec, http.StatusOK)
	if got := decodeAs[mountResponse](t, rec).Mount; !got.ReadOnly || !got.ShowHidden || len(got.Access) != 0 {
		t.Errorf("updated mount = %+v", got)
	}
	if !m.fm.called(fmt.Sprintf("update:%d:true:true", id)) {
		t.Errorf("flags not passed to the manager: %v", m.fm.calls)
	}
	if hasSpace(listedSpaces(t, m.do(http.MethodGet, "/api/v1/spaces", nil, withCookie(m.alexC))), id) {
		t.Error("alex still sees the space after their access was removed")
	}

	rec = m.do(http.MethodPost, mountPath(id)+"/rescan", map[string]any{"confirmEmpty": true}, withCookie(m.adminC))
	wantStatus(t, rec, http.StatusAccepted)
	if !m.fm.called(fmt.Sprintf("rescan:%d:true", id)) {
		t.Errorf("rescan not passed to the manager: %v", m.fm.calls)
	}

	wantError(t, m.do(http.MethodDelete, mountPath(id), map[string]any{"confirm": "Music"}, withCookie(m.adminC)), http.StatusConflict, "mount_confirm")
	wantError(t, m.do(http.MethodDelete, mountPath(id+1), map[string]any{"confirm": "music"}, withCookie(m.adminC)), http.StatusNotFound, "not_found")
	// Removed during a scan: the manager stops first, while the space and
	// its index still exist, so the scan writes nothing for a deleted space.
	m.fm.state[id] = space.StateScanning
	stillThere := -1
	m.fm.onRemove = func(int64) { stillThere = m.count(`SELECT count(*) FROM spaces WHERE id = ?`, id) }
	wantStatus(t, m.do(http.MethodDelete, mountPath(id), map[string]any{"confirm": "music"}, withCookie(m.adminC)), http.StatusNoContent)
	if stillThere != 1 {
		t.Errorf("the manager stopped after the space was deleted (rows then: %d)", stillThere)
	}
	if n := m.count(`SELECT count(*) FROM nodes WHERE space_id = ?`, id); n != 0 {
		t.Errorf("%d nodes left after removal", n)
	}
	if n := m.count(`SELECT count(*) FROM acl_entries WHERE space_id = ?`, id); n != 0 {
		t.Errorf("%d access entries left after removal", n)
	}
	if !m.onDisk("music/song.txt") || !m.onDisk("music/.trash/old/x.txt") {
		t.Error("removing the space touched the folder on the disk")
	}
}

// ---- Access (#34) ----

func TestMountedAccessOnlyAdminsUntilChosen(t *testing.T) {
	m := newMountEnv(t)
	id := m.mount("music")
	m.write("music/song.txt", "la la")
	m.write("music/dir/x.txt", "x")
	song := m.index(id, "", "song.txt", false)
	dir := m.index(id, "", "dir", true)

	if hasSpace(listedSpaces(t, m.do(http.MethodGet, "/api/v1/spaces", nil, withCookie(m.alexC))), id) {
		t.Error("a new mounted space is listed for a user nobody gave access")
	}
	if !hasSpace(listedSpaces(t, m.do(http.MethodGet, "/api/v1/spaces", nil, withCookie(m.adminC))), id) {
		t.Error("the admin does not see the new mounted space")
	}
	for _, c := range []struct {
		method, path string
		body         any
	}{
		{http.MethodGet, spacePath(id), nil},
		{http.MethodGet, "/api/v1/nodes/" + dir + "/children", nil},
		{http.MethodGet, "/api/v1/nodes/" + song, nil},
		{http.MethodGet, "/api/v1/nodes/" + song + "/download", nil},
		{http.MethodPost, "/api/v1/nodes", map[string]any{"spaceId": id, "parentId": nil, "name": "New"}},
		{http.MethodPatch, "/api/v1/nodes/" + song, map[string]any{"name": "b.txt"}},
		{http.MethodDelete, "/api/v1/nodes/" + song, nil},
	} {
		wantError(t, m.do(c.method, c.path, c.body, withCookie(m.alexC)), http.StatusNotFound, "not_found")
	}
	if rec := m.tusCreate(m.alexC, id, "", "a.txt", 3); rec.Code != http.StatusNotFound {
		t.Errorf("upload without access: %d, want 404", rec.Code)
	}
	if !m.onDisk("music/song.txt") || m.onDisk("music/New") {
		t.Error("a refused request changed the disk")
	}

	// Read: list and download, nothing else.
	wantStatus(t, m.do(http.MethodPatch, mountPath(id), map[string]any{"access": []map[string]any{{"userId": m.alexID, "level": "read"}}}, withCookie(m.adminC)), http.StatusOK)
	wantStatus(t, m.do(http.MethodGet, spacePath(id), nil, withCookie(m.alexC)), http.StatusOK)
	rec := m.do(http.MethodGet, "/api/v1/nodes/"+song+"/download", nil, withCookie(m.alexC))
	if wantStatus(t, rec, http.StatusOK); rec.Body.String() != "la la" {
		t.Errorf("download = %q", rec.Body.String())
	}
	wantError(t, m.do(http.MethodPost, "/api/v1/nodes", map[string]any{"spaceId": id, "parentId": nil, "name": "New"}, withCookie(m.alexC)), http.StatusForbidden, "forbidden")
	wantError(t, m.do(http.MethodDelete, "/api/v1/nodes/"+song, nil, withCookie(m.alexC)), http.StatusForbidden, "forbidden")
	if rec := m.tusCreate(m.alexC, id, "", "a.txt", 3); rec.Code != http.StatusForbidden {
		t.Errorf("upload with read access: %d, want 403", rec.Code)
	}
}

func TestMountedWritesReachTheDisk(t *testing.T) {
	m := newMountEnv(t)
	id := m.mount("music", map[string]any{"userId": m.alexID, "level": "write"})
	m.write("music/a.txt", "abc")
	file := m.index(id, "", "a.txt", false)
	c := withCookie(m.alexC)

	rec := m.do(http.MethodPost, "/api/v1/nodes", map[string]any{"spaceId": id, "parentId": nil, "name": "New"}, c)
	wantStatus(t, rec, http.StatusCreated)
	folder := decodeAs[nodeBody](t, rec).Node.ID
	if !m.onDisk("music/New") || m.relPath(folder) != "New" {
		t.Fatalf("mkdir: on disk %v, rel %q", m.onDisk("music/New"), m.relPath(folder))
	}
	wantStatus(t, m.do(http.MethodPatch, "/api/v1/nodes/"+file, map[string]any{"name": "b.txt", "parentId": folder}, c), http.StatusOK)
	if !m.onDisk("music/New/b.txt") || m.onDisk("music/a.txt") || m.relPath(file) != "New/b.txt" {
		t.Fatalf("move: rel %q", m.relPath(file))
	}
	// Renaming the folder moves the paths of what is inside.
	wantStatus(t, m.do(http.MethodPatch, "/api/v1/nodes/"+folder, map[string]any{"name": "Old"}, c), http.StatusOK)
	if !m.onDisk("music/Old/b.txt") || m.relPath(file) != "Old/b.txt" {
		t.Fatalf("rename of the folder: rel %q", m.relPath(file))
	}
	wantStatus(t, m.do(http.MethodDelete, "/api/v1/nodes/"+folder, nil, c), http.StatusNoContent)
	trashed := m.relPath(file)
	if m.onDisk("music/Old") || !strings.HasPrefix(trashed, "trash:.trash/") || !strings.HasSuffix(trashed, "/Old/b.txt") ||
		!m.onDisk("music/"+strings.TrimPrefix(trashed, "trash:")) {
		t.Fatalf("trash: %q", trashed)
	}
	// Something took the name meanwhile: restored as "Old (2)".
	m.write("music/Old/other.txt", "o")
	m.index(id, "", "Old", true)
	wantStatus(t, m.do(http.MethodPost, "/api/v1/nodes/"+folder+"/restore", nil, c), http.StatusOK)
	if !m.onDisk("music/Old (2)/b.txt") || m.relPath(file) != "Old (2)/b.txt" {
		t.Fatalf("restore: rel %q", m.relPath(file))
	}
	wantStatus(t, m.do(http.MethodDelete, "/api/v1/nodes/"+file, nil, c), http.StatusNoContent)
	inTrash := strings.TrimPrefix(m.relPath(file), "trash:")
	wantStatus(t, m.do(http.MethodDelete, "/api/v1/trash/"+file, nil, c), http.StatusNoContent)
	if m.onDisk("music/"+inTrash) || m.count(`SELECT count(*) FROM nodes WHERE id = ?`, file) != 0 {
		t.Error("delete for good left the file")
	}
}

func TestMountedUploadNoQuotaAndConflicts(t *testing.T) {
	m := newMountEnv(t)
	id := m.mount("music", map[string]any{"userId": m.alexID, "level": "write"})
	m.exec(`UPDATE users SET quota_bytes = 1 WHERE id = ?`, m.alexID)
	m.write("music/dup.txt", "on the disk, not indexed yet")
	m.index(id, "", "song.txt", false)
	wantStatus(t, m.tusSend(m.alexC, id, "", "hello.txt", "hello"), http.StatusNoContent)
	if b, err := os.ReadFile(filepath.Join(m.mounts, "music/hello.txt")); err != nil || string(b) != "hello" {
		t.Fatalf("uploaded file = %q, %v", b, err)
	}
	wantStatus(t, m.tusSend(m.alexC, id, "", "dup.txt", "new"), http.StatusNoContent)
	if b, _ := os.ReadFile(filepath.Join(m.mounts, "music/dup (2).txt")); string(b) != "new" {
		t.Errorf("a name taken on the disk only: dup (2).txt = %q", b)
	}
	wantStatus(t, m.tusSend(m.alexC, id, "", "song.txt", "s"), http.StatusNoContent)
	if !m.onDisk("music/song (2).txt") {
		t.Error("a name taken in the index: want song (2).txt")
	}
	if n := m.count(`SELECT count(*) FROM nodes WHERE space_id = ? AND rel_path IN ('hello.txt', 'dup (2).txt')`, id); n != 2 {
		t.Errorf("indexed uploads = %d, want 2", n)
	}
	entries, _ := os.ReadDir(filepath.Join(m.mounts, "music"))
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), space.TempPrefix) {
			t.Errorf("temporary file left: %s", e.Name())
		}
	}
}

func TestMountedRemovedDuringUpload(t *testing.T) {
	m := newMountEnv(t)
	id := m.mount("music", map[string]any{"userId": m.alexID, "level": "write"})
	m.fm.spaces[id].onWrite = func() {
		// The admin removes the space while the file is being written.
		m.exec(`DELETE FROM spaces WHERE id = ?`, id)
	}
	if rec := m.tusSend(m.alexC, id, "", "late.txt", "late"); rec.Code != http.StatusNotFound {
		t.Errorf("finish into a removed space: %d %s, want 404", rec.Code, rec.Body)
	}
	entries, _ := os.ReadDir(filepath.Join(m.mounts, "music"))
	if len(entries) != 0 {
		t.Errorf("files left in the folder of the removed space: %v", entries)
	}
}

// ---- Read-only and offline ----

func TestMountedReadOnlyRefusesEveryWrite(t *testing.T) {
	m := newMountEnv(t)
	id := m.mount("music", map[string]any{"userId": m.alexID, "level": "write"})
	m.write("music/a.txt", "abc")
	file := m.index(id, "", "a.txt", false)
	wantStatus(t, m.do(http.MethodPatch, mountPath(id), map[string]any{"readOnly": true}, withCookie(m.adminC)), http.StatusOK)
	for _, c := range []*http.Cookie{m.adminC, m.alexC} {
		wantError(t, m.do(http.MethodPost, "/api/v1/nodes", map[string]any{"spaceId": id, "parentId": nil, "name": "New"}, withCookie(c)), http.StatusForbidden, "forbidden")
		wantError(t, m.do(http.MethodPatch, "/api/v1/nodes/"+file, map[string]any{"name": "b.txt"}, withCookie(c)), http.StatusForbidden, "forbidden")
		wantError(t, m.do(http.MethodDelete, "/api/v1/nodes/"+file, nil, withCookie(c)), http.StatusForbidden, "forbidden")
		if rec := m.tusCreate(c, id, "", "b.txt", 1); rec.Code != http.StatusForbidden {
			t.Errorf("upload into a read-only space: %d", rec.Code)
		}
		wantStatus(t, m.do(http.MethodGet, "/api/v1/nodes/"+file+"/download", nil, withCookie(c)), http.StatusOK)
	}
	if !m.onDisk("music/a.txt") || m.onDisk("music/New") || m.onDisk("music/b.txt") {
		t.Error("a read-only space changed on the disk")
	}
	// A writable space on a read-only file system: 409 mount_read_only_fs.
	wantStatus(t, m.do(http.MethodPatch, mountPath(id), map[string]any{"readOnly": false}, withCookie(m.adminC)), http.StatusOK)
	m.fm.spaces[id].rofs = true
	wantError(t, m.do(http.MethodPost, "/api/v1/nodes", map[string]any{"spaceId": id, "parentId": nil, "name": "New"}, withCookie(m.alexC)), http.StatusConflict, "mount_read_only_fs")
}

func TestMountedOffline(t *testing.T) {
	m := newMountEnv(t)
	id := m.mount("music", map[string]any{"userId": m.alexID, "level": "write"})
	m.write("music/a.txt", "abc")
	file := m.index(id, "", "a.txt", false)
	m.fm.offline[id] = true
	c := withCookie(m.alexC)
	wantError(t, m.do(http.MethodGet, "/api/v1/nodes/"+file+"/download", nil, c), http.StatusServiceUnavailable, "space_offline")
	wantError(t, m.do(http.MethodPost, "/api/v1/nodes", map[string]any{"spaceId": id, "parentId": nil, "name": "New"}, c), http.StatusServiceUnavailable, "space_offline")
	wantError(t, m.do(http.MethodPatch, "/api/v1/nodes/"+file, map[string]any{"name": "b.txt"}, c), http.StatusServiceUnavailable, "space_offline")
	wantError(t, m.do(http.MethodDelete, "/api/v1/nodes/"+file, nil, c), http.StatusServiceUnavailable, "space_offline")
	if rec := m.tusCreate(m.alexC, id, "", "b.txt", 1); rec.Code != http.StatusServiceUnavailable {
		t.Errorf("upload into an offline space: %d", rec.Code)
	}
	// The listing answers from the index, with the state.
	rec := m.do(http.MethodGet, spacePath(id), nil, c)
	wantStatus(t, rec, http.StatusOK)
	if got := decodeAs[childrenResponse](t, rec); len(got.Children) != 1 || got.Space.Scan == nil || got.Space.Scan.State != space.StateOffline {
		t.Errorf("offline listing = %+v", got)
	}
	// Administration stays reachable.
	rec = m.do(http.MethodGet, "/api/v1/admin/storage", nil, withCookie(m.adminC))
	wantStatus(t, rec, http.StatusOK)
	if st := decodeAs[adminStorageResponse](t, rec); len(st.Mounts) != 1 || st.Mounts[0].Scan.State != space.StateOffline {
		t.Errorf("admin storage while offline = %+v", st.Mounts)
	}
	wantStatus(t, m.do(http.MethodPatch, mountPath(id), map[string]any{"showHidden": true}, withCookie(m.adminC)), http.StatusOK)
}

// ---- Paths (#33, #37) ----

func TestMountedPathRulesPerRoute(t *testing.T) {
	m := newMountEnv(t)
	id := m.mount("music", map[string]any{"userId": m.alexID, "level": "write"})
	m.write("music/a.txt", "abc")
	file := m.index(id, "", "a.txt", false)
	c := withCookie(m.alexC)
	for _, name := range []string{".trash", ".orrby-part-x", "../x", "a/b"} {
		rec := m.do(http.MethodPost, "/api/v1/nodes", map[string]any{"spaceId": id, "parentId": nil, "name": name}, c)
		wantError(t, rec, http.StatusUnprocessableEntity, "validation")
		rec = m.do(http.MethodPatch, "/api/v1/nodes/"+file, map[string]any{"name": name}, c)
		wantError(t, rec, http.StatusUnprocessableEntity, "validation")
		if rec := m.tusCreate(m.alexC, id, "", name, 1); rec.Code != http.StatusUnprocessableEntity {
			t.Errorf("upload named %q: %d, want 422", name, rec.Code)
		}
	}
	if !m.onDisk("music/a.txt") || m.onDisk("music/.trash") {
		t.Error("a refused name reached the disk")
	}

	// Links that leave the space are never followed, whatever the index says.
	if err := os.Symlink("/etc/passwd", filepath.Join(m.mounts, "music/passwd")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("../../../../../../etc/passwd", filepath.Join(m.mounts, "music/up")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(m.data, "orrby.db"), filepath.Join(m.mounts, "music/db")); err != nil {
		t.Fatal(err)
	}
	m.write("data/orrby.db", "secret")
	for _, name := range []string{"passwd", "up", "db"} {
		n := m.index(id, "", name, false)
		wantError(t, m.do(http.MethodGet, "/api/v1/nodes/"+n+"/download", nil, c), http.StatusNotFound, "not_found")
	}
	// A folder swapped for a link to /etc after it was indexed (#33 race).
	m.write("music/docs/passwd", "mine")
	docs := m.index(id, "", "docs", true)
	inside := m.index(id, docs, "passwd", false)
	if err := os.RemoveAll(filepath.Join(m.mounts, "music/docs")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("/etc", filepath.Join(m.mounts, "music/docs")); err != nil {
		t.Fatal(err)
	}
	wantError(t, m.do(http.MethodGet, "/api/v1/nodes/"+inside+"/download", nil, c), http.StatusNotFound, "not_found")
	wantError(t, m.do(http.MethodPatch, "/api/v1/nodes/"+inside, map[string]any{"name": "x"}, c), http.StatusNotFound, "not_found")
	wantError(t, m.do(http.MethodDelete, "/api/v1/nodes/"+inside, nil, c), http.StatusNotFound, "not_found")
	if _, err := os.Stat("/etc/x"); err == nil {
		t.Error("a rename reached /etc")
	}
}

// ---- The listing check (decision 3) ----

func TestMountedListingScansAChangedFolder(t *testing.T) {
	m := newMountEnv(t)
	id := m.mount("music")
	m.write("music/docs/a.txt", "a")
	docs := m.index(id, "", "docs", true)
	setTimes := func() {
		fi, err := os.Stat(filepath.Join(m.mounts, "music/docs"))
		if err != nil {
			t.Fatal(err)
		}
		ns := fi.ModTime().UnixNano()
		m.exec(`UPDATE nodes SET fs_mtime_ns = ?, fs_ctime_ns = ? WHERE id = ?`, ns, ns, docs)
	}
	setTimes()
	want := fmt.Sprintf("dir:%d:docs", id)
	list := func() bool {
		m.fm.mu.Lock()
		m.fm.calls = nil
		m.fm.mu.Unlock()
		wantStatus(t, m.do(http.MethodGet, "/api/v1/nodes/"+docs+"/children", nil, withCookie(m.adminC)), http.StatusOK)
		return m.fm.called(want)
	}
	if list() {
		t.Error("an unchanged folder was scanned")
	}
	// Where it lies: a file rewritten inside does not move the folder's
	// times; the watcher or the hourly rescan catch it, not the listing.
	m.write("music/docs/a.txt", "rewritten")
	if list() {
		t.Error("a rewrite inside moved the folder's times (the documented gap closed?)")
	}
	m.write("music/docs/b.txt", "b")
	later := time.Now().Add(time.Minute)
	if err := os.Chtimes(filepath.Join(m.mounts, "music/docs"), later, later); err != nil {
		t.Fatal(err)
	}
	if !list() {
		t.Error("a folder changed outside Orrby was not scanned before its listing")
	}
	// The root, whose times the index does not keep, is always checked.
	m.fm.calls = nil
	wantStatus(t, m.do(http.MethodGet, spacePath(id), nil, withCookie(m.adminC)), http.StatusOK)
	if !m.fm.called(fmt.Sprintf("dir:%d:", id)) {
		t.Error("the root listing was not checked")
	}
}

// ---- Pure decisions ----

func TestMountedDecision(t *testing.T) {
	for _, c := range []struct {
		level     access.Level
		action    access.Action
		readOnly  bool
		available bool
		want      error
	}{
		{access.None, access.View, false, true, errNodeNotFound},
		{access.None, access.Modify, false, false, errNodeNotFound}, // no hint that it exists
		{access.Read, access.View, false, true, nil},
		{access.Read, access.Modify, false, true, errForbidden},
		{access.Read, access.Upload, false, true, errForbidden},
		{access.Drop, access.Upload, false, true, nil},
		{access.Drop, access.View, false, true, errForbidden},
		{access.Write, access.Modify, false, true, nil},
		{access.Full, access.Modify, true, true, errForbidden}, // admins too in a read-only space
		{access.Full, access.Upload, true, true, errForbidden},
		{access.Full, access.View, true, true, nil},
		{access.Write, access.Modify, true, false, errForbidden}, // a stable refusal before an outage
		{access.Write, access.Modify, false, false, errSpaceOffline},
		{access.Read, access.View, false, false, errSpaceOffline},
	} {
		if got := mountedDecision(c.level, c.action, c.readOnly, c.available); got != c.want { //nolint:errorlint // sentinel identity
			t.Errorf("mountedDecision(%v, %v, ro=%v, up=%v) = %v, want %v", c.level, c.action, c.readOnly, c.available, got, c.want)
		}
	}
}

func TestFolderChanged(t *testing.T) {
	at := time.Unix(1000, 5)
	n := store.Node{}
	n.FsMtimeNs.Int64, n.FsMtimeNs.Valid = at.UnixNano(), true
	n.FsCtimeNs.Int64, n.FsCtimeNs.Valid = at.UnixNano(), true
	if folderChanged(n, space.Entry{ModTime: at, ChangeTime: at}) {
		t.Error("same times: changed")
	}
	// rsync -t, cp -p and touch -d set the mtime back; the ctime shows it.
	if !folderChanged(n, space.Entry{ModTime: at, ChangeTime: at.Add(time.Second)}) {
		t.Error("ctime moved: not changed")
	}
	if !folderChanged(n, space.Entry{ModTime: at.Add(-time.Hour), ChangeTime: at}) {
		t.Error("mtime set back: not changed")
	}
	if !folderChanged(store.Node{}, space.Entry{ModTime: at, ChangeTime: at}) {
		t.Error("a folder never scanned: not changed")
	}
}

func TestQuotaUserForMounted(t *testing.T) {
	if got := quotaUserFor(store.Space{Type: "mounted"}, 7); got != 0 {
		t.Errorf("mounted space counts in user %d's quota", got)
	}
	if got := quotaUserFor(store.Space{ID: 200, Type: "managed"}, 7); got != -200 {
		t.Errorf("team space: quota key %d, want the space's own (-200)", got)
	}
}
