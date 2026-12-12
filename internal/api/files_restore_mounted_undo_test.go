package api

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/quelquun667/orrby/internal/space"
)

// Restoring an item of a mounted space from the trash (#112) moves it out
// of .trash on the disk first, then records its paths, clears its trash
// mark, records its history and commits. When a step after the disk fails,
// the item goes back to its very place in .trash: the index and the disk
// say the same thing again, and the trash entry can still be restored.

// restoreFaults names the triggers failRestore may create.
var restoreFaults = []string{"refuse_restore_paths", "refuse_restore_mark", "refuse_restore_event", "refuse_restore_commit"}

// failRestore makes the step after the restore on the disk fail, for the
// node id: its paths (RestoreMountedPaths), its trash mark, its history,
// or the commit.
func failRestore(e *testEnv, step, id string) {
	switch step {
	case "paths":
		e.exec(`CREATE TRIGGER refuse_restore_paths BEFORE UPDATE OF trash_rel_path ON nodes
			WHEN OLD.id = '` + id + `' AND NEW.trash_rel_path IS NULL
			BEGIN SELECT RAISE(ABORT, 'refused'); END`)
	case "mark":
		e.exec(`CREATE TRIGGER refuse_restore_mark BEFORE UPDATE OF deleted_at ON nodes
			WHEN OLD.id = '` + id + `' AND NEW.deleted_at IS NULL
			BEGIN SELECT RAISE(ABORT, 'refused'); END`)
	case "history":
		e.exec(`CREATE TRIGGER refuse_restore_event BEFORE INSERT ON node_events
			WHEN NEW.node_id = '` + id + `' AND NEW.type = 'restore'
			BEGIN SELECT RAISE(ABORT, 'refused'); END`)
	case "commit":
		e.exec(`CREATE TABLE commit_guard (user_id INTEGER REFERENCES users(id) DEFERRABLE INITIALLY DEFERRED)`)
		e.exec(`CREATE TRIGGER refuse_restore_commit AFTER UPDATE OF deleted_at ON nodes
			WHEN OLD.id = '` + id + `' AND NEW.deleted_at IS NULL
			BEGIN INSERT INTO commit_guard VALUES (987654321); END`)
	default:
		e.t.Fatalf("no step %q", step)
	}
}

// trashIt sends id to the trash through the API and returns where the
// index has it in .trash.
func (mm *mountedMove) trashIt(id string) string {
	mm.t.Helper()
	wantStatus(mm.t, mm.do(http.MethodDelete, "/api/v1/nodes/"+id, nil, withCookie(mm.adminC)), http.StatusNoContent)
	trashed, rel := mm.state(id)
	if !trashed || !strings.HasPrefix(rel, space.TrashDir+"/") {
		mm.t.Fatalf("%s: trashed %v at %q after the delete", id, trashed, rel)
	}
	return rel
}

func (mm *mountedMove) restore(id string) (int, string) {
	mm.t.Helper()
	rec := mm.do(http.MethodPost, "/api/v1/nodes/"+id+"/restore", nil, withCookie(mm.adminC))
	return rec.Code, rec.Body.String()
}

// wantInTrash checks that the index and the disk both keep id in .trash
// at rel.
func (mm *mountedMove) wantInTrash(id, rel string) {
	mm.t.Helper()
	trashed, got := mm.state(id)
	if !trashed || got != rel || !mm.onDisk("ent/"+rel) {
		mm.t.Errorf("%s: trashed %v at %q in the index, %q on the disk %v; want in the trash at %q on both",
			id, trashed, got, rel, mm.onDisk("ent/"+rel), rel)
	}
}

func TestRestoreMountedIndexFailsSendsItBack(t *testing.T) {
	t.Parallel()
	for _, step := range []string{"paths", "mark", "history", "commit"} {
		for _, folder := range []bool{false, true} {
			t.Run(step+map[bool]string{false: "/file", true: "/folder"}[folder], func(t *testing.T) {
				t.Parallel()
				mm := newMountedMove(t)
				logs := mm.logTo()
				id, live := mm.mine, "x.txt"
				if folder {
					id, live = mm.dest, "Dest"
				}
				rel := mm.trashIt(id)
				_, inside := mm.state(mm.there)
				// In a folder, the paths or the mark refused for the file
				// inside (the history has one event, for the folder).
				target := id
				if folder && (step == "paths" || step == "mark") {
					target = mm.there
				}
				failRestore(mm.testEnv, step, target)
				if code, body := mm.restore(id); code != http.StatusInternalServerError {
					t.Fatalf("restore: %d %s; want 500", code, body)
				}
				mm.wantInTrash(id, rel)
				if folder {
					mm.wantInTrash(mm.there, inside)
				}
				mm.wantNothingAt(live)
				if strings.Contains(logs.String(), "stays on the disk") {
					t.Errorf("logged a failed put back: %s", logs.String())
				}
				// The trash entry is whole: restoring it again works.
				for _, f := range restoreFaults {
					mm.exec(`DROP TRIGGER IF EXISTS ` + f)
				}
				if code, body := mm.restore(id); code != http.StatusOK {
					t.Fatalf("restore again: %d %s; want 200", code, body)
				}
				mm.wantInPlace(id, live)
				if folder {
					mm.wantInPlace(mm.there, "Dest/x.txt")
				}
				if left := trashEntries(mm.mountEnv, "ent"); len(left) != 0 {
					t.Errorf("left in .trash: %v", left)
				}
			})
		}
	}
}

// TestRestoreMountedUnderAnotherNameFails: the name was taken meanwhile, so
// the item came back as "x (2).txt"; it goes back to .trash under the name
// it had there.
func TestRestoreMountedUnderAnotherNameFails(t *testing.T) {
	t.Parallel()
	mm := newMountedMove(t)
	rel := mm.trashIt(mm.mine)
	mm.write("ent/x.txt", "newer")
	newer := mm.index(mm.id, "", "x.txt", false)
	failRestore(mm.testEnv, "commit", mm.mine)
	if code, body := mm.restore(mm.mine); code != http.StatusInternalServerError {
		t.Fatalf("restore: %d %s; want 500", code, body)
	}
	mm.wantInTrash(mm.mine, rel)
	mm.wantInPlace(newer, "x.txt")
	mm.wantNothingAt("x (2).txt")
}

// retrashFaultSpace refuses to send a restored item back to the trash.
type retrashFaultSpace struct {
	*fakeSpace
	tries atomic.Int32
}

func (s *retrashFaultSpace) Retrash(context.Context, space.Ref, space.Ref) error {
	s.tries.Add(1)
	return errors.New("the disk refused to send it back")
}

// TestRestoreMountedPutBackFails: when the item cannot go back to the trash
// either, the log says where it is on the disk and where the index has it.
func TestRestoreMountedPutBackFails(t *testing.T) {
	t.Parallel()
	for _, step := range []string{"paths", "commit"} {
		t.Run(step, func(t *testing.T) {
			t.Parallel()
			mm := newMountedMove(t)
			logs := mm.logTo()
			rel := mm.trashIt(mm.mine)
			sp := &retrashFaultSpace{fakeSpace: mm.sp.fakeSpace}
			mm.srv.openMount = func(sid int64) (space.Space, error) {
				if sid != mm.id {
					return mm.fm.open(sid)
				}
				return sp, nil
			}
			failRestore(mm.testEnv, step, mm.mine)
			if code, body := mm.restore(mm.mine); code != http.StatusInternalServerError {
				t.Fatalf("restore: %d %s; want 500", code, body)
			}
			if n := sp.tries.Load(); n != 1 {
				t.Errorf("%d tries to send it back, want 1", n)
			}
			if !mm.onDisk("ent/x.txt") {
				t.Error("ent/x.txt is not on the disk; the refused put back should leave it there")
			}
			line := ""
			for l := range strings.SplitSeq(logs.String(), "\n") {
				if strings.Contains(l, "a restore the index did not record stays on the disk") {
					line = l
				}
			}
			for _, want := range []string{"level=ERROR", "node=" + mm.mine, "on_disk=x.txt", "in_index=" + rel, "the disk refused to send it back"} {
				if !strings.Contains(line, want) {
					t.Errorf("log line %q lacks %q", line, want)
				}
			}
		})
	}
}

// TestRestoreMountedFailsAfterTheCommit: an error once the restore is
// committed (the links of the answer) leaves the item restored on both.
func TestRestoreMountedFailsAfterTheCommit(t *testing.T) {
	t.Parallel()
	mm := newMountedMove(t)
	mm.srv.linking = func() []LinkingAddon { return []LinkingAddon{{ID: "notes", Target: newFakeTarget()}} }
	mm.trashIt(mm.mine)
	mm.exec(`ALTER TABLE node_links RENAME TO node_links_gone`)
	if code, body := mm.restore(mm.mine); code != http.StatusInternalServerError {
		t.Fatalf("restore: %d %s; want 500 (the links could not be read)", code, body)
	}
	mm.wantInPlace(mm.mine, "x.txt")
	if left := trashEntries(mm.mountEnv, "ent"); len(left) != 0 {
		t.Errorf("left in .trash: %v", left)
	}
}

// TestUnreplaceMountedCommitFails: putting back the file a "Replace" sent to
// the trash moves the disk last, and the commit can still fail after it;
// the file then goes back to the trash the index keeps it in. When the disk
// refuses that too, the log says where it is, and not that it stays in the
// trash. When the disk refuses the restore itself, nothing moved.
func TestUnreplaceMountedCommitFails(t *testing.T) {
	t.Parallel()
	for _, c := range []string{"back", "refused", "disk"} {
		t.Run(c, func(t *testing.T) {
			t.Parallel()
			mm := newMountedMove(t)
			logs := mm.logTo()
			user, err := mm.srv.q.GetUserByID(t.Context(), mm.alexID)
			if err != nil {
				t.Fatal(err)
			}
			rel := mm.trashIt(mm.mine)
			var ms space.Space = mm.sp
			switch c {
			case "refused":
				ms = &retrashFaultSpace{fakeSpace: mm.sp.fakeSpace}
				failRestore(mm.testEnv, "commit", mm.mine)
			case "disk":
				mm.sp.failRestore = true
			default:
				failRestore(mm.testEnv, "commit", mm.mine)
			}
			mm.srv.unreplaceMounted(t.Context(), user, ms, space.Ref{Dir: true}, mm.mine)
			stays := strings.Contains(logs.String(), "the replaced file stays in the trash")
			onDisk := strings.Contains(logs.String(), "a restore the index did not record stays on the disk")
			if c == "refused" {
				if !mm.onDisk("ent/x.txt") || !onDisk || stays {
					t.Errorf("on the disk at x.txt %v, logged on the disk %v, logged in the trash %v; want true, true, false: %s",
						mm.onDisk("ent/x.txt"), onDisk, stays, logs.String())
				}
				return
			}
			mm.wantInTrash(mm.mine, rel)
			mm.wantNothingAt("x.txt")
			if !stays || onDisk {
				t.Errorf("logged in the trash %v, on the disk %v; want true, false: %s", stays, onDisk, logs.String())
			}
		})
	}
}
