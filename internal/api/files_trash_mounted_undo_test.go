package api

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/quelquun667/orrby/internal/space"
)

// Trashing an item of a mounted space (#111) moves it to the space's .trash
// on the disk first, then records it in the index and commits. When a step
// after the disk fails, the item comes back from .trash, and the index and
// the disk say the same thing again: for a delete, and for the item a
// "Replace" sends to the trash in a move or an upload.

// failTrash makes the step after the trash on the disk fail, for the node
// id: its trash paths (TrashMountedPaths), its history, or the commit.
func failTrash(e *testEnv, step, id string) {
	switch step {
	case "paths":
		e.exec(`CREATE TRIGGER refuse_trash_paths BEFORE UPDATE OF trash_rel_path ON nodes
			WHEN OLD.id = '` + id + `' AND NEW.trash_rel_path IS NOT NULL
			BEGIN SELECT RAISE(ABORT, 'refused'); END`)
	case "history":
		e.exec(`CREATE TRIGGER refuse_delete_event BEFORE INSERT ON node_events
			WHEN NEW.node_id = '` + id + `' AND NEW.type = 'delete'
			BEGIN SELECT RAISE(ABORT, 'refused'); END`)
	case "commit":
		e.exec(`CREATE TABLE commit_guard (user_id INTEGER REFERENCES users(id) DEFERRABLE INITIALLY DEFERRED)`)
		e.exec(`CREATE TRIGGER refuse_trash_commit AFTER UPDATE OF deleted_at ON nodes
			WHEN OLD.id = '` + id + `' AND NEW.deleted_at IS NOT NULL
			BEGIN INSERT INTO commit_guard VALUES (987654321); END`)
	default:
		e.t.Fatalf("no step %q", step)
	}
}

// logTo sends the server's log to a buffer.
func (mm *mountedMove) logTo() *bytes.Buffer {
	var logs bytes.Buffer
	mm.srv.logger = slog.New(slog.NewTextHandler(&logs, nil))
	return &logs
}

// wantNoTrace checks that nothing is left in .trash on the disk nor in the
// trash of the index, and that the log says nothing stayed behind.
func (mm *mountedMove) wantNoTrace(logs *bytes.Buffer) {
	mm.t.Helper()
	if left := trashEntries(mm.mountEnv, "ent"); len(left) != 0 {
		mm.t.Errorf("left in .trash: %v", left)
	}
	if n := mm.count(`SELECT count(*) FROM nodes WHERE space_id = ? AND deleted_at IS NOT NULL`, mm.id); n != 0 {
		mm.t.Errorf("%d nodes in the trash of the index, want 0", n)
	}
	for _, said := range []string{"stays on the disk", "stays in the trash"} {
		if strings.Contains(logs.String(), said) {
			mm.t.Errorf("logged %q: %s", said, logs.String())
		}
	}
}

func TestTrashMountedIndexFailsBringsItBack(t *testing.T) {
	t.Parallel()
	for _, step := range []string{"paths", "history", "commit"} {
		for _, folder := range []bool{false, true} {
			t.Run(step+map[bool]string{false: "/file", true: "/folder"}[folder], func(t *testing.T) {
				t.Parallel()
				mm := newMountedMove(t)
				logs := mm.logTo()
				id := map[bool]string{false: mm.mine, true: mm.dest}[folder]
				failTrash(mm.testEnv, step, id)
				rec := mm.do(http.MethodDelete, "/api/v1/nodes/"+id, nil, withCookie(mm.adminC))
				wantStatus(t, rec, http.StatusInternalServerError)
				mm.wantInPlace(mm.mine, "x.txt")
				mm.wantInPlace(mm.dest, "Dest")
				mm.wantInPlace(mm.there, "Dest/x.txt")
				mm.wantNoTrace(logs)
			})
		}
	}
}

// TestMoveMountedReplaceTrashFails: the item there went to .trash for a
// "replace", then recording it in the index fails, before the move.
func TestMoveMountedReplaceTrashFails(t *testing.T) {
	t.Parallel()
	for _, step := range []string{"paths", "history"} {
		t.Run(step, func(t *testing.T) {
			t.Parallel()
			mm := newMountedMove(t)
			logs := mm.logTo()
			failTrash(mm.testEnv, step, mm.there)
			code, body := mm.patch(mm.mine, map[string]any{"parentId": mm.dest, "onConflict": "replace", "replaceId": mm.there})
			if code != http.StatusInternalServerError {
				t.Fatalf("replace: %d %s; want 500", code, body)
			}
			mm.wantInPlace(mm.mine, "x.txt")
			mm.wantInPlace(mm.there, "Dest/x.txt")
			mm.wantNoTrace(logs)
		})
	}
}

// TestMoveMountedFolderIndexFails: a folder and what it holds, moved and
// renamed; the index refuses the path of a file deep inside, or the commit
// fails. Everything goes back.
func TestMoveMountedFolderIndexFails(t *testing.T) {
	t.Parallel()
	for _, step := range []string{"paths", "commit"} {
		t.Run(step, func(t *testing.T) {
			t.Parallel()
			mm := newMountedMove(t)
			mm.write("ent/F/sub/c.txt", "deep")
			f := mm.index(mm.id, "", "F", true)
			sub := mm.index(mm.id, f, "sub", true)
			c := mm.index(mm.id, sub, "c.txt", false)
			if step == "paths" {
				failAfterDisk(mm, "paths", c)
			} else {
				failAfterDisk(mm, "commit", f)
			}
			code, body := mm.patch(f, map[string]any{"parentId": mm.dest, "name": "G"})
			if code != http.StatusInternalServerError {
				t.Fatalf("move: %d %s; want 500", code, body)
			}
			mm.wantInPlace(f, "F")
			mm.wantInPlace(sub, "F/sub")
			mm.wantInPlace(c, "F/sub/c.txt")
			mm.wantNothingAt("Dest/G")
		})
	}
}

// TestMoveMountedReplaceBothPutBacksFail: the commit fails, and neither
// item can go back (the disk refuses to move the moved one, so its name
// stays taken for the replaced one). The log says where each one is.
func TestMoveMountedReplaceBothPutBacksFail(t *testing.T) {
	t.Parallel()
	mm := newMountedMove(t)
	logs := mm.logTo()
	sp := &backFaultSpace{fakeSpace: mm.sp.fakeSpace}
	mm.srv.openMount = func(sid int64) (space.Space, error) {
		if sid != mm.id {
			return mm.fm.open(sid)
		}
		return sp, nil
	}
	failAfterDisk(mm, "commit", mm.mine)
	code, body := mm.patch(mm.mine, map[string]any{"parentId": mm.dest, "onConflict": "replace", "replaceId": mm.there})
	if code != http.StatusInternalServerError {
		t.Fatalf("replace: %d %s; want 500", code, body)
	}
	left := trashEntries(mm.mountEnv, "ent")
	if len(left) != 1 {
		t.Fatalf("in .trash: %v; want the replaced file", left)
	}
	inTrash, err := filepath.Rel(filepath.Join(mm.mounts, "ent"), left[0])
	if err != nil {
		t.Fatal(err)
	}
	lines := map[string][]string{
		"a move the index did not record stays on the disk":  {"node=" + mm.mine, "on_disk=Dest/x.txt", "in_index=x.txt"},
		"a trash the index did not record stays on the disk": {"node=" + mm.there, "on_disk=" + inTrash, "in_index=Dest/x.txt"},
	}
	for msg, want := range lines {
		line := ""
		for l := range strings.SplitSeq(logs.String(), "\n") {
			if strings.Contains(l, msg) {
				line = l
			}
		}
		for _, w := range append(want, "level=ERROR") {
			if !strings.Contains(line, w) {
				t.Errorf("log line %q (%s) lacks %q", line, msg, w)
			}
		}
	}
}

// TestUploadMountedReplaceTrashFails: an upload with "Replace" sends the old
// file to the trash, then recording it fails: the old file stays in its
// place, and the new one is not kept.
func TestUploadMountedReplaceTrashFails(t *testing.T) {
	t.Parallel()
	for _, step := range []string{"paths", "history", "commit"} {
		t.Run(step, func(t *testing.T) {
			t.Parallel()
			mm := newMountedMove(t)
			logs := mm.logTo()
			failTrash(mm.testEnv, step, mm.mine)
			data := "the new content"
			meta := tusMeta("spaceId", strconv.FormatInt(mm.id, 10), "filename", "x.txt", "replaceId", mm.mine)
			rec := mm.do(http.MethodPost, uploadBasePath, nil, tusOpts(mm.adminC, withHeader("Upload-Length", strconv.Itoa(len(data))),
				withHeader("Upload-Metadata", meta))...)
			wantStatus(t, rec, http.StatusCreated)
			rec = mm.do(http.MethodPatch, rec.Header().Get("Location"), data, tusOpts(mm.adminC,
				withHeader("Content-Type", "application/offset+octet-stream"), withHeader("Upload-Offset", "0"))...)
			if rec.Code < http.StatusBadRequest {
				t.Fatalf("upload: %d %s; want a failure", rec.Code, rec.Body)
			}
			mm.wantInPlace(mm.mine, "x.txt")
			if b, err := os.ReadFile(filepath.Join(mm.mounts, "ent", "x.txt")); err != nil || string(b) != "new" { // #nosec G304 -- a test folder
				t.Errorf("x.txt on the disk: %q, %v; want the old content", b, err)
			}
			if mm.onDisk("ent/x (2).txt") {
				t.Error(`the new file was left as "x (2).txt"`)
			}
			mm.wantNoTrace(logs)
		})
	}
}

// TestCopyMountedReplaceTrashFails: a copy into a mounted space with
// "Replace" sends the item there to the trash in its own transaction, which
// fails: the item stays in its place, and nothing is copied over it.
func TestCopyMountedReplaceTrashFails(t *testing.T) {
	for _, step := range []string{"history", "commit"} {
		t.Run(step, func(t *testing.T) {
			c := newCopyMountEnv(t, map[string]string{"x.txt": "the old one"})
			c.addFile("fx", c.home, "", "x.txt", "the new one")
			oldID := c.m.listNames(spacePath(c.mount))["x.txt"]
			failTrash(c.m.testEnv, step, oldID)
			rec := c.post(c.adminC, map[string]any{"ids": []string{"fx"}, "spaceId": c.mount, "onConflict": map[string]string{"fx": "replace"}})
			if rec.Code < http.StatusInternalServerError {
				t.Fatalf("copy: %d %s; want a failure", rec.Code, rec.Body)
			}
			if c.n(`SELECT count(*) FROM nodes WHERE id = ? AND deleted_at IS NULL AND rel_path = 'x.txt'`, oldID) != 1 {
				t.Error("the item there is not live at x.txt in the index")
			}
			if b, err := os.ReadFile(filepath.Join(c.dir, "x.txt")); err != nil || string(b) != "the old one" { // #nosec G304 -- a test folder
				t.Errorf("x.txt on the disk: %q, %v; want the old one", b, err)
			}
			for _, f := range filesUnder(filepath.Join(c.dir, space.TrashDir)) {
				if filepath.Base(f) != ".orrby-trash-mark" {
					t.Errorf("left in .trash: %s", f)
				}
			}
		})
	}
}

// restoreOnceSpace refuses every move, and the first restore only.
type restoreOnceSpace struct {
	*fakeSpace
	restores atomic.Int32
}

func (s *restoreOnceSpace) Move(context.Context, space.Ref, space.Ref, string) (space.Ref, error) {
	return space.Ref{}, errors.New("the disk refused the move")
}

func (s *restoreOnceSpace) Restore(ctx context.Context, trashed, dir space.Ref, name string) (space.Ref, error) {
	if s.restores.Add(1) == 1 {
		return space.Ref{}, errors.New("the disk refused the restore")
	}
	return s.fakeSpace.Restore(ctx, trashed, dir, name)
}

// TestMoveMountedReplaceKeptInTrashThenCommitFails: the disk refuses the
// move, then the put-back of the replaced item, so the move records it in
// the trash; then that commit fails. The index says the item is live, so
// it is brought back from .trash once more.
func TestMoveMountedReplaceKeptInTrashThenCommitFails(t *testing.T) {
	t.Parallel()
	mm := newMountedMove(t)
	logs := mm.logTo()
	sp := &restoreOnceSpace{fakeSpace: mm.sp.fakeSpace}
	mm.srv.openMount = func(sid int64) (space.Space, error) {
		if sid != mm.id {
			return mm.fm.open(sid)
		}
		return sp, nil
	}
	failTrash(mm.testEnv, "commit", mm.there)
	code, body := mm.patch(mm.mine, map[string]any{"parentId": mm.dest, "onConflict": "replace", "replaceId": mm.there})
	if code != http.StatusInternalServerError {
		t.Fatalf("replace: %d %s; want 500", code, body)
	}
	if n := sp.restores.Load(); n != 2 {
		t.Errorf("%d restores on the disk, want 2", n)
	}
	mm.wantInPlace(mm.mine, "x.txt")
	mm.wantInPlace(mm.there, "Dest/x.txt")
	if left := trashEntries(mm.mountEnv, "ent"); len(left) != 0 {
		t.Errorf("left in .trash: %v", left)
	}
	if strings.Contains(logs.String(), "stays on the disk") {
		t.Errorf("logged: %s", logs.String())
	}
}
