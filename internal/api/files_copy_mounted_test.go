package api

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/quelquun667/orrby/internal/addon"
	"github.com/quelquun667/orrby/internal/space"
	"github.com/quelquun667/orrby/internal/storage"
	"github.com/quelquun667/orrby/internal/tasks"
)

// copyMountEnv is a set-up instance with a real mounted space (the real
// manager over a temporary folder, writable, scanned), the admin's personal
// space for the managed side, and a copyTest acting as the admin.
type copyMountEnv struct {
	*copyTest
	m     *mountEnv
	mount int64  // the mounted space
	dir   string // its folder on the disk
	home  int64  // the admin's personal space
}

// newCopyMountEnv writes files (path in the mounted folder: content) before
// the folder is mounted and scanned.
func newCopyMountEnv(t *testing.T, files map[string]string) *copyMountEnv {
	t.Helper()
	m, mgr := realEnv(t)
	dir := filepath.Join(m.mounts, "music")
	if err := os.MkdirAll(dir, 0o750); err != nil {
		t.Fatal(err)
	}
	for rel, content := range files {
		m.write(filepath.Join("music", rel), content)
	}
	rec := m.do(http.MethodPost, mountsPath, map[string]any{"path": dir, "access": []any{}}, withCookie(m.adminC))
	wantStatus(t, rec, http.StatusCreated)
	id := decodeAs[mountResponse](t, rec).Mount.ID
	waitState(t, mgr, id, space.StateReady)
	admin, err := m.srv.q.GetUserByUsername(t.Context(), "admin")
	if err != nil {
		t.Fatal(err)
	}
	home, err := m.srv.q.GetPersonalSpace(t.Context(), sql.NullInt64{Int64: admin.ID, Valid: true})
	if err != nil {
		t.Fatal(err)
	}
	fe := &filesEnv{testEnv: m.testEnv, admin: admin, adminSpace: home.ID}
	return &copyMountEnv{copyTest: &copyTest{&filesTest{filesEnv: fe, adminC: m.adminC}}, m: m, mount: id, dir: dir, home: home.ID}
}

// managedTree is a folder of 3 levels in the admin's space: Docs/a.txt,
// Docs/L2/b.txt, Docs/L2/L3/c.bin (every byte value).
func (c *copyMountEnv) managedTree() map[string]string {
	c.addNode("docs", c.home, "", "Docs", true)
	c.addNode("l2", c.home, "docs", "L2", true)
	c.addNode("l3", c.home, "l2", "L3", true)
	var all []byte
	for i := range 256 {
		all = append(all, byte(i))
	}
	want := map[string]string{"Docs/a.txt": "level one", "Docs/L2/b.txt": "level two", "Docs/L2/L3/c.bin": string(all)}
	c.addFile("fa", c.home, "docs", "a.txt", want["Docs/a.txt"])
	c.addFile("fb", c.home, "l2", "b.txt", want["Docs/L2/b.txt"])
	c.addFile("fc", c.home, "l3", "c.bin", want["Docs/L2/L3/c.bin"])
	return want
}

// sameOnDisk checks that each file of want (path in the mounted folder:
// content) is on the disk with those bytes, and that no stage is left.
func (c *copyMountEnv) sameOnDisk(want map[string]string) {
	c.t.Helper()
	for rel, content := range want {
		b, err := os.ReadFile(filepath.Join(c.dir, rel)) // #nosec G304 -- a test folder
		if err != nil || string(b) != content {
			c.t.Errorf("%s on the disk: %q, %v; want %q", rel, b, err, content)
		}
	}
	c.noStage()
}

func (c *copyMountEnv) noStage() {
	c.t.Helper()
	for _, f := range filesUnder(c.dir) {
		if strings.Contains(f, space.CopyStagePrefix) {
			c.t.Errorf("a stage is left on the disk: %s", f)
		}
	}
}

// top lists the names at the root of the mounted folder (its .trash aside).
func (c *copyMountEnv) top() []string {
	c.t.Helper()
	ents, err := os.ReadDir(c.dir)
	if err != nil {
		c.t.Fatal(err)
	}
	var out []string
	for _, e := range ents {
		if e.Name() != space.TrashDir {
			out = append(out, e.Name())
		}
	}
	slices.Sort(out)
	return out
}

// A folder of 3 levels copied into a mounted space: the same bytes on the
// disk, in the index, and no .orrby-copy-* left.
func TestCopyIntoARealMountedSpace(t *testing.T) {
	c := newCopyMountEnv(t, nil)
	want := c.managedTree()
	rec := c.post(c.adminC, map[string]any{"ids": []string{"docs"}, "spaceId": c.mount})
	wantStatus(t, rec, http.StatusCreated)
	c.sameOnDisk(want)
	if got := c.m.listNames(spacePath(c.mount)); got["Docs"] == "" || len(got) != 1 {
		t.Errorf("the root of the space lists %v; want Docs", got)
	}
}

// The same from a mounted space into a managed one: the bytes read from the
// disk, the folders and files under their names.
func TestCopyFromARealMountedSpace(t *testing.T) {
	src := map[string]string{"Src/x.txt": "from the disk", "Src/M2/y.txt": "two", "Src/M2/M3/z.bin": "\x00\x01\xfe\xff three"}
	c := newCopyMountEnv(t, src)
	id := c.m.listNames(spacePath(c.mount))["Src"]
	if id == "" {
		t.Fatal("Src is not in the index")
	}
	wantStatus(t, c.post(c.adminC, map[string]any{"ids": []string{id}, "spaceId": c.home}), http.StatusCreated)
	top := c.liveNamed(c.home, "", "Src")
	if len(top) != 1 {
		t.Fatalf("copies of Src: %v", top)
	}
	m2 := c.liveNamed(c.home, top[0], "M2")
	if len(m2) != 1 {
		t.Fatalf("copies of M2: %v", m2)
	}
	m3 := c.liveNamed(c.home, m2[0], "M3")
	if len(m3) != 1 {
		t.Fatalf("copies of M3: %v", m3)
	}
	for _, f := range []struct{ parent, name, want string }{
		{top[0], "x.txt", src["Src/x.txt"]}, {m2[0], "y.txt", src["Src/M2/y.txt"]}, {m3[0], "z.bin", src["Src/M2/M3/z.bin"]},
	} {
		if got := c.content(c.home, f.parent, f.name); got != f.want {
			t.Errorf("%s: %q, want %q", f.name, got, f.want)
		}
	}
	c.sameOnDisk(src) // the source is untouched
}

// "Replace" into a mounted space: the folder there stays in place while
// the copy is written, and goes to the trash only when the copy takes its
// name.
func TestCopyReplaceInARealMountedSpace(t *testing.T) {
	c := newCopyMountEnv(t, map[string]string{"Docs/old.txt": "the old one"})
	want := c.managedTree()
	oldID := c.m.listNames(spacePath(c.mount))["Docs"]
	staged := false
	copyBeforeCommit = func(context.Context, int) {
		staged = true
		if b, err := os.ReadFile(filepath.Join(c.dir, "Docs", "old.txt")); err != nil || string(b) != "the old one" {
			t.Errorf("before the end, the old folder on the disk: %q, %v", b, err)
		}
		if c.n(`SELECT count(*) FROM nodes WHERE id = ? AND deleted_at IS NULL`, oldID) != 1 {
			t.Error("before the end, the old folder is in the trash")
		}
		if !slices.ContainsFunc(c.top(), func(n string) bool { return strings.HasPrefix(n, space.CopyStagePrefix) }) {
			t.Errorf("before the end, no stage beside it: %v", c.top())
		}
	}
	t.Cleanup(func() { copyBeforeCommit = nil })
	rec := c.post(c.adminC, map[string]any{"ids": []string{"docs"}, "spaceId": c.mount, "onConflict": map[string]string{"docs": "replace"}})
	wantStatus(t, rec, http.StatusCreated)
	if !staged {
		t.Fatal("the hook never ran")
	}
	c.sameOnDisk(want)
	if _, err := os.Stat(filepath.Join(c.dir, "Docs", "old.txt")); !os.IsNotExist(err) {
		t.Errorf("the old file is still under Docs: %v", err)
	}
	if !slices.ContainsFunc(filesUnder(filepath.Join(c.dir, space.TrashDir)), func(f string) bool { return strings.HasSuffix(f, "/old.txt") }) {
		t.Errorf("the old folder is not in .trash: %v", filesUnder(filepath.Join(c.dir, space.TrashDir)))
	}
	if c.n(`SELECT count(*) FROM nodes WHERE id = ? AND deleted_at IS NOT NULL`, oldID) != 1 {
		t.Error("the old folder is not in the trash of the index")
	}
	if got := c.top(); fmt.Sprint(got) != "[Docs]" {
		t.Errorf("the root holds %v", got)
	}
}

// cutStager hands out the real stages, and runs cut once the stage whose
// id ends with after is renamed into place.
type cutStager struct {
	copyStager
	after string
	cut   func()
}

type cutStage struct {
	space.Stage
	cut func()
}

func (s cutStager) CopyStage(ctx context.Context, dir, id string) (copyStage, error) {
	st, err := s.copyStager.CopyStage(ctx, dir, id)
	if err != nil || !strings.HasSuffix(id, s.after) {
		return st, err
	}
	return cutStage{Stage: st, cut: s.cut}, nil
}

func (s cutStage) Commit(name string) error {
	err := s.Stage.Commit(name)
	if err == nil {
		s.cut()
	}
	return err
}

// A stop of Orrby between two renames, then the run after it (Cleanup,
// then Run): the folder already in place stays, the other is copied, one
// set of files on the disk and in the index.
func TestCopyStopBetweenTwoRenamesInARealMountedSpace(t *testing.T) {
	c := newCopyMountEnv(t, nil)
	want := c.managedTree()
	c.addNode("pics", c.home, "", "Pics", true)
	c.addFile("fp", c.home, "pics", "p.txt", "a picture")
	want["Pics/p.txt"] = "a picture"
	params, err := encodeCopyParams(copyParamsOf(copyRequest{IDs: []string{"docs", "pics"}, SpaceID: c.mount}))
	if err != nil {
		t.Fatal(err)
	}
	row, err := c.srv.tasks.Enqueue(t.Context(), tasks.Request{Owner: c.admin.ID, Kind: copyKindName, InputNodeID: "docs", Params: params})
	if err != nil {
		t.Fatal(err)
	}
	task := addon.Task{ID: row.ID, Owner: addon.UserID(c.admin.ID), Kind: copyKindName, Params: params, Attempt: 1}

	old := copyStagerFor
	t.Cleanup(func() { copyStagerFor = old })
	ctx, stop := context.WithCancel(t.Context())
	defer stop()
	copyStagerFor = func(s *Server, id int64) (copyStager, error) {
		st, err := old(s, id)
		if err != nil {
			return nil, err
		}
		return cutStager{copyStager: st, after: "-0", cut: stop}, nil
	}
	if _, err := (copyKind{s: c.srv}).Run(ctx, task, func(float64) {}); err == nil {
		t.Fatal("the run cut after the first rename succeeded")
	}
	if got := c.top(); fmt.Sprint(got) != "[Docs]" {
		t.Fatalf("after the stop the root holds %v; want Docs alone", got)
	}
	// The result of the cut run names its space (notePlaced): "Show" of
	// the run after leads there (CV98, 2).
	if rep, err := c.srv.copyResult(t.Context(), task.ID); err != nil || rep.SpaceID != c.mount || len(rep.Placed) != 1 {
		t.Errorf("result after the cut %+v (%v); want space %d, one item placed", rep, err, c.mount)
	}
	copyStagerFor = old

	task.Attempt = 2
	if err := (copyKind{s: c.srv}).Cleanup(t.Context(), task); err != nil {
		t.Fatal(err)
	}
	// Cleanup names the item placed before the cut (CV98, 1).
	if rep, err := c.srv.copyResult(t.Context(), task.ID); err != nil || fmt.Sprint(rep.Kept) != "[Docs]" || rep.SpaceID != c.mount {
		t.Errorf("result after the cleanup %+v (%v); want Docs kept, space %d", rep, err, c.mount)
	}
	c.noStage()
	if _, err := (copyKind{s: c.srv}).Run(t.Context(), task, func(float64) {}); err != nil {
		t.Fatal(err)
	}
	if got := c.top(); fmt.Sprint(got) != "[Docs Pics]" {
		t.Errorf("after the run again the root holds %v; want Docs and Pics", got)
	}
	c.sameOnDisk(want)
	names := c.m.listNames(spacePath(c.mount))
	if len(names) != 2 || names["Docs"] == "" || names["Pics"] == "" {
		t.Errorf("the index lists %v; want Docs and Pics", names)
	}
	got, err := c.srv.q.GetTask(t.Context(), task.ID)
	if err != nil {
		t.Fatal(err)
	}
	var rep copyReport
	if err := json.Unmarshal([]byte(got.Result.String), &rep); err != nil {
		t.Fatal(err)
	}
	if !rep.Done || rep.Copied != 4 || len(rep.Items) != 2 {
		t.Errorf("report %+v; want done, 4 files, 2 items", rep)
	}
}

// The copy of a managed file goes through the storage holder, which hands
// it to the storage's own copy.
func TestCopyGoesThroughTheHolder(t *testing.T) {
	c := newCopyTest(t)
	c.addFile("b", c.alexSpace, "", "b.txt", "bbb")
	cs := &copierStore{Storage: c.srv.currentStorage()}
	c.srv.storage = storage.NewHolder(cs, storage.Status{Kind: storage.KindLocal, State: storage.StateReady})
	wantStatus(t, c.post(c.alexC, map[string]any{"ids": []string{"b"}, "spaceId": c.alexSpace}), http.StatusCreated)
	if cs.copies.Load() != 1 || c.content(c.alexSpace, "", "b (2).txt") != "bbb" {
		t.Errorf("%d storage copies through the holder", cs.copies.Load())
	}
}

// An item whose name starts with the reserved prefix (".orrby-", possible
// in a managed space) copied into a mounted space is left out and counted,
// as "reserved", the rest copied (REV98-A, 5 of PR #109): it does not fail
// the whole copy.
func TestCopyLeavesOutReservedNamesInAMountedSpace(t *testing.T) {
	c := newCopyMountEnv(t, nil)
	c.addNode("docs", c.home, "", "Docs", true)
	c.addFile("fa", c.home, "docs", "a.txt", "kept")
	c.addFile("fr", c.home, "docs", ".orrby-x.txt", "reserved")
	c.addNode("dr", c.home, "docs", ".orrby-dir", true)
	c.addFile("fr2", c.home, "dr", "b.txt", "under")
	c.addFile("top", c.home, "", ".orrby-top.txt", "top")
	plan, err := c.srv.planCopy(t.Context(), c.admin, copyRequest{IDs: []string{"docs", "top"}, SpaceID: c.mount}, false)
	if err != nil {
		t.Fatal(err)
	}
	run := c.srv.newCopyRun(c.admin, plan, "reserved", 0, nil)
	if err := run.do(t.Context()); err != nil {
		t.Fatalf("the copy failed: %v", err)
	}
	c.sameOnDisk(map[string]string{"Docs/a.txt": "kept"})
	if got := fmt.Sprint(c.top()); got != "[Docs]" {
		t.Errorf("the root holds %s", got)
	}
	if got := filesUnder(filepath.Join(c.dir, "Docs")); len(got) != 1 {
		t.Errorf("Docs holds %v", got)
	}
	want := "[{.orrby-dir reserved} {.orrby-x.txt reserved} {.orrby-top.txt reserved}]"
	if got := fmt.Sprint(run.rep.Skipped); got != want || run.rep.Copied != 1 {
		t.Errorf("skipped %s, %d copied; want %s, 1", got, run.rep.Copied, want)
	}
}

// Two copies into the same mounted space that each fit on its disk alone,
// but not together: the second, asked while the first is being written, is
// refused before it writes anything, and the first is whole.
func TestCopyTwoShareTheDiskOfAMountedSpace(t *testing.T) {
	c := newCopyMountEnv(t, nil)
	want := c.managedTree() // 274 bytes
	c.m.srv.uploads.freeSpace = func(string) (uint64, error) { return uploadDiskMargin + 300, nil }
	var second *httptest.ResponseRecorder
	var asked atomic.Bool // a second copy let through calls the hook again
	withCopyHook(t, func(context.Context, int) {
		if asked.CompareAndSwap(false, true) {
			second = c.post(c.adminC, map[string]any{"ids": []string{"docs"}, "spaceId": c.mount})
		}
	})
	wantStatus(t, c.post(c.adminC, map[string]any{"ids": []string{"docs"}, "spaceId": c.mount}), http.StatusCreated)
	if second == nil {
		t.Fatal("the hook never ran")
	}
	if d := wantError(t, second, http.StatusRequestEntityTooLarge, errDiskFull.code); d.Message != errDiskFull.message {
		t.Errorf("the second copy is told %q; want %q", d.Message, errDiskFull.message)
	}
	c.sameOnDisk(want)
	if got := c.top(); fmt.Sprint(got) != "[Docs]" {
		t.Errorf("the root holds %v; want the first copy only", got)
	}
}
