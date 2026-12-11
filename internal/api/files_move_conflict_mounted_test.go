package api

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"

	"github.com/quelquun667/orrby/internal/space"
)

// "replace" in a mounted space (#96): the replaced item goes to the space's
// .trash on the disk inside the move's transaction, so whatever refuses the
// move must refuse before it, and a move the disk refuses afterwards puts
// it back. After each failure the index and the disk say the same thing.

// moveFaultSpace is the fake mounted space whose Move, and Restore, can
// fail. It counts the items sent to the .trash: a refusal must not touch
// the disk, even when what it moved goes back.
type moveFaultSpace struct {
	*fakeSpace
	failMove, failRestore bool
	trashes               atomic.Int32
}

func (s *moveFaultSpace) Trash(ctx context.Context, r space.Ref, batch string) (space.Ref, error) {
	s.trashes.Add(1)
	return s.fakeSpace.Trash(ctx, r, batch)
}

func (s *moveFaultSpace) Move(ctx context.Context, r space.Ref, dir space.Ref, name string) (space.Ref, error) {
	if s.failMove {
		return space.Ref{}, errors.New("the disk refused the move")
	}
	return s.fakeSpace.Move(ctx, r, dir, name)
}

func (s *moveFaultSpace) Restore(ctx context.Context, trashed, dir space.Ref, name string) (space.Ref, error) {
	if s.failRestore {
		return space.Ref{}, errors.New("the disk refused the restore")
	}
	return s.fakeSpace.Restore(ctx, trashed, dir, name)
}

// mountedMove is a mounted space "ent" with Dest/x.txt (there) and x.txt
// (mine) at its root, served through a moveFaultSpace.
type mountedMove struct {
	*mountEnv
	sp                *moveFaultSpace
	id                int64
	dest, there, mine string
}

func newMountedMove(t *testing.T) *mountedMove {
	t.Helper()
	m := newMountEnv(t)
	m.write("ent/Dest/x.txt", "old")
	m.write("ent/x.txt", "new")
	id := m.mount("ent")
	mm := &mountedMove{mountEnv: m, id: id}
	mm.dest = m.index(id, "", "Dest", true)
	mm.there = m.index(id, mm.dest, "x.txt", false)
	mm.mine = m.index(id, "", "x.txt", false)
	m.fm.mu.Lock()
	mm.sp = &moveFaultSpace{fakeSpace: m.fm.spaces[id]}
	m.fm.mu.Unlock()
	m.srv.openMount = func(sid int64) (space.Space, error) {
		if _, err := m.fm.open(sid); err != nil || sid != id {
			return m.fm.open(sid)
		}
		return mm.sp, nil
	}
	return mm
}

func (mm *mountedMove) patch(id string, body map[string]any) (int, string) {
	mm.t.Helper()
	rec := mm.do(http.MethodPatch, "/api/v1/nodes/"+id, body, withCookie(mm.adminC))
	return rec.Code, rec.Body.String()
}

// state is a node's place in the index: trashed or not, and its path.
func (mm *mountedMove) state(id string) (trashed bool, rel string) {
	mm.t.Helper()
	var del sql.NullInt64
	var live, trash sql.NullString
	err := mm.db.QueryRowContext(mm.t.Context(), `SELECT deleted_at, rel_path, trash_rel_path FROM nodes WHERE id = ?`, id).
		Scan(&del, &live, &trash)
	if err != nil {
		mm.t.Fatal(err)
	}
	if del.Valid {
		return true, trash.String
	}
	return false, live.String
}

// wantInPlace checks that the index and the disk both keep the node id live
// at rel.
func (mm *mountedMove) wantInPlace(id, rel string) {
	mm.t.Helper()
	trashed, got := mm.state(id)
	if trashed || got != rel || !mm.onDisk("ent/"+rel) {
		mm.t.Errorf("%s: trashed %v at %q in the index, %q on the disk %v; want live at %q on both",
			id, trashed, got, rel, mm.onDisk("ent/"+rel), rel)
	}
}

func TestMoveConflictMountedChecksBeforeTheTrash(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name, code string
		status     int
	}{
		{"x.exe", "file_type_blocked", http.StatusUnsupportedMediaType}, // checkFileType
		{".x.txt", "validation", http.StatusUnprocessableEntity},        // hiddenName
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			mm := newMountedMove(t)
			mm.write("ent/Dest/"+c.name, "old")
			there := mm.index(mm.id, mm.dest, c.name, false)
			denyExe(mm.exec)
			rec := mm.do(http.MethodPatch, "/api/v1/nodes/"+mm.mine,
				map[string]any{"parentId": mm.dest, "name": c.name, "onConflict": "replace"}, withCookie(mm.adminC))
			wantError(t, rec, c.status, c.code)
			mm.wantInPlace(there, "Dest/"+c.name)
			mm.wantInPlace(mm.mine, "x.txt")
			// No trace: the replaced item was never sent to the trash and back, and
			// the index has no entry for it in the trash nor in its history.
			if n := mm.sp.trashes.Load(); n != 0 {
				t.Errorf("%d items sent to the .trash on the disk, want 0", n)
			}
			if n := mm.count(`SELECT count(*) FROM node_events WHERE type IN ('delete', 'move') AND node_id IN (?, ?)`, there, mm.mine); n != 0 {
				t.Errorf("%d delete or move events, want 0", n)
			}
			rec = mm.do(http.MethodGet, "/api/v1/trash", nil, withCookie(mm.adminC))
			wantStatus(t, rec, http.StatusOK)
			if items := decodeAs[trashBody](t, rec).Items; len(items) != 0 {
				t.Errorf("trash list: %d items, want 0", len(items))
			}
			if left := trashEntries(mm.mountEnv, "ent"); len(left) != 0 {
				t.Errorf("left in .trash: %v", left)
			}
		})
	}
}

// TestMoveConflictMountedDiskRefusesTheMove: the disk refuses the move once
// the replaced item is in .trash. It goes back to its place and nothing
// changes; when even that fails, it stays in the trash, on the disk and in
// the index, and the moved item stays where it was.
func TestMoveConflictMountedDiskRefusesTheMove(t *testing.T) {
	t.Parallel()
	for _, restoreFails := range []bool{false, true} {
		t.Run(map[bool]string{false: "put back", true: "kept in the trash"}[restoreFails], func(t *testing.T) {
			t.Parallel()
			mm := newMountedMove(t)
			mm.sp.failMove, mm.sp.failRestore = true, restoreFails
			code, body := mm.patch(mm.mine, map[string]any{"parentId": mm.dest, "onConflict": "replace"})
			if code != http.StatusInternalServerError {
				t.Fatalf("replace: %d %s; want 500", code, body)
			}
			mm.wantInPlace(mm.mine, "x.txt")
			left := trashEntries(mm.mountEnv, "ent")
			if !restoreFails {
				mm.wantInPlace(mm.there, "Dest/x.txt")
				if len(left) != 0 {
					t.Errorf("left in .trash: %v", left)
				}
				return
			}
			trashed, rel := mm.state(mm.there)
			if !trashed || len(left) != 1 || left[0] != filepath.Join(mm.mounts, "ent", rel) || mm.onDisk("ent/Dest/x.txt") {
				t.Errorf("there: trashed %v at %q in the index, %v in .trash on the disk; want both in the trash", trashed, rel, left)
			}
		})
	}
}

// TestMoveConflictMountedSourceGone, on the real manager: the file to move
// was removed outside Orrby, so the disk refuses the move (404) after the
// item there went to .trash; it comes back to its place.
func TestMoveConflictMountedSourceGone(t *testing.T) {
	t.Parallel()
	m, mgr := realEnv(t)
	m.write("ent/Dest/x.txt", "old content")
	m.write("ent/x.txt", "new content")
	ent := filepath.Join(m.mounts, "ent")
	rec := m.do(http.MethodPost, mountsPath, map[string]any{"path": ent}, withCookie(m.adminC))
	wantStatus(t, rec, http.StatusCreated)
	id := decodeAs[mountResponse](t, rec).Mount.ID
	waitState(t, mgr, id, space.StateReady)
	root := m.listNames(spacePath(id))
	dest, mine := root["Dest"], root["x.txt"]
	_ = m.listNames(spacePath(id) + "?parentId=" + dest) // indexes Dest
	var there string
	_ = m.db.QueryRowContext(t.Context(), `SELECT id FROM nodes WHERE parent_id = ? AND name = 'x.txt'`, dest).Scan(&there)
	if dest == "" || mine == "" || there == "" {
		t.Fatalf("index: dest %q mine %q there %q", dest, mine, there)
	}
	if err := os.Remove(filepath.Join(ent, "x.txt")); err != nil {
		t.Fatal(err)
	}
	rec = m.do(http.MethodPatch, "/api/v1/nodes/"+mine, map[string]any{"parentId": dest, "onConflict": "replace"}, withCookie(m.adminC))
	wantError(t, rec, http.StatusNotFound, "not_found")
	var del sql.NullInt64
	var rel sql.NullString
	err := m.db.QueryRowContext(t.Context(), `SELECT deleted_at, rel_path FROM nodes WHERE id = ?`, there).Scan(&del, &rel)
	if err != nil {
		t.Fatal(err)
	}
	if del.Valid || rel.String != "Dest/x.txt" || !m.onDisk("ent/Dest/x.txt") {
		t.Errorf("there: trashed %v at %q in the index, on the disk %v; want live at Dest/x.txt on both",
			del.Valid, rel.String, m.onDisk("ent/Dest/x.txt"))
	}
	for _, p := range trashEntries(m, "ent") {
		if filepath.Base(p) != ".orrby-trash-mark" { // the real space's own mark
			t.Errorf("left in .trash: %s", p)
		}
	}
}
