package api

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/quelquun667/orrby/internal/space"
)

// A move in a mounted space (#105) renames on the disk first, then updates
// the index and commits. The disk does not roll back with the transaction:
// when a later step fails, the item goes back to its place on the disk, and
// the index and the disk say the same thing again.

// failAfterDisk makes the step after the move on the disk fail, for the node
// id: the index's paths (MoveMountedPaths), the node's own place
// (UpdateNodePlace), its history, or the commit.
func failAfterDisk(mm *mountedMove, step, id string) {
	switch step {
	case "paths":
		mm.exec(`CREATE TRIGGER refuse_paths BEFORE UPDATE OF rel_path ON nodes WHEN OLD.id = '` + id + `'
			BEGIN SELECT RAISE(ABORT, 'refused'); END`)
	case "place":
		mm.exec(`CREATE TRIGGER refuse_place BEFORE UPDATE OF parent_id ON nodes WHEN OLD.id = '` + id + `'
			BEGIN SELECT RAISE(ABORT, 'refused'); END`)
	case "history":
		mm.exec(`CREATE TRIGGER refuse_history BEFORE INSERT ON node_events
			WHEN NEW.node_id = '` + id + `' AND NEW.type IN ('move', 'rename')
			BEGIN SELECT RAISE(ABORT, 'refused'); END`)
	case "commit":
		// A deferred foreign key is checked at the commit only: every
		// statement passes, then the commit fails.
		mm.exec(`CREATE TABLE commit_guard (user_id INTEGER REFERENCES users(id) DEFERRABLE INITIALLY DEFERRED)`)
		mm.exec(`CREATE TRIGGER refuse_commit AFTER UPDATE OF parent_id ON nodes WHEN OLD.id = '` + id + `'
			BEGIN INSERT INTO commit_guard VALUES (987654321); END`)
	default:
		mm.t.Fatalf("no step %q", step)
	}
}

// wantNothingAt checks that nothing is on the disk at rel of the space.
func (mm *mountedMove) wantNothingAt(rel string) {
	mm.t.Helper()
	if mm.onDisk("ent/" + rel) {
		mm.t.Errorf("ent/%s is on the disk; want nothing there", rel)
	}
}

func TestMoveMountedIndexFailsPutsTheDiskBack(t *testing.T) {
	t.Parallel()
	for _, step := range []string{"paths", "place", "history", "commit"} {
		for _, c := range []struct {
			kind string
			body func(mm *mountedMove) map[string]any
			to   string
		}{
			{"rename", func(*mountedMove) map[string]any { return map[string]any{"name": "z.txt"} }, "z.txt"},
			{"move", func(mm *mountedMove) map[string]any { return map[string]any{"parentId": mm.dest, "name": "z.txt"} }, "Dest/z.txt"},
		} {
			t.Run(step+"/"+c.kind, func(t *testing.T) {
				t.Parallel()
				mm := newMountedMove(t)
				failAfterDisk(mm, step, mm.mine)
				code, body := mm.patch(mm.mine, c.body(mm))
				if code != http.StatusInternalServerError {
					t.Fatalf("%s: %d %s; want 500", c.kind, code, body)
				}
				mm.wantInPlace(mm.mine, "x.txt")
				mm.wantNothingAt(c.to)
				mm.wantInPlace(mm.there, "Dest/x.txt")
				if n := mm.count(`SELECT count(*) FROM node_events WHERE type IN ('move', 'rename') AND node_id = ?`, mm.mine); n != 0 {
					t.Errorf("%d move or rename events, want 0", n)
				}
			})
		}
	}
}

// TestMoveMountedReplaceThenIndexFails: "replace" sent the item there to
// .trash and the move on the disk took its name; then the index fails. The
// moved item goes back first, then the replaced one comes back to its place.
func TestMoveMountedReplaceThenIndexFails(t *testing.T) {
	t.Parallel()
	for _, step := range []string{"paths", "place", "commit"} {
		t.Run(step, func(t *testing.T) {
			t.Parallel()
			mm := newMountedMove(t)
			var logs bytes.Buffer
			mm.srv.logger = slog.New(slog.NewTextHandler(&logs, nil))
			failAfterDisk(mm, step, mm.mine)
			code, body := mm.patch(mm.mine, map[string]any{"parentId": mm.dest, "onConflict": "replace", "replaceId": mm.there})
			if code != http.StatusInternalServerError {
				t.Fatalf("replace: %d %s; want 500", code, body)
			}
			mm.wantInPlace(mm.mine, "x.txt")
			mm.wantInPlace(mm.there, "Dest/x.txt")
			if got, err := os.ReadFile(filepath.Join(mm.mounts, "ent", "Dest", "x.txt")); err != nil || string(got) != "old" {
				t.Errorf("ent/Dest/x.txt holds %q (%v), want the replaced file (%q)", got, err, "old")
			}
			if left := trashEntries(mm.mountEnv, "ent"); len(left) != 0 {
				t.Errorf("left in .trash: %v", left)
			}
			// Each item is put back once: a second try would fail and say so.
			for _, said := range []string{"stays on the disk", "stays in the trash"} {
				if strings.Contains(logs.String(), said) {
					t.Errorf("logged %q: %s", said, logs.String())
				}
			}
		})
	}
}

// backFaultSpace refuses every move on the disk after the first: the move
// itself succeeds, moving it back does not.
type backFaultSpace struct {
	*fakeSpace
	moves atomic.Int32
}

func (s *backFaultSpace) Move(ctx context.Context, r space.Ref, dir space.Ref, name string) (space.Ref, error) {
	if s.moves.Add(1) > 1 {
		return space.Ref{}, errors.New("the disk refused to move it back")
	}
	return s.fakeSpace.Move(ctx, r, dir, name)
}

// TestMoveMountedPutBackFails: when the item cannot go back either, the log
// says where it is on the disk and where the index has it.
func TestMoveMountedPutBackFails(t *testing.T) {
	t.Parallel()
	for _, step := range []string{"paths", "commit"} {
		t.Run(step, func(t *testing.T) {
			t.Parallel()
			mm := newMountedMove(t)
			var logs bytes.Buffer
			mm.srv.logger = slog.New(slog.NewTextHandler(&logs, nil))
			sp := &backFaultSpace{fakeSpace: mm.sp.fakeSpace}
			mm.srv.openMount = func(sid int64) (space.Space, error) {
				if sid != mm.id {
					return mm.fm.open(sid)
				}
				return sp, nil
			}
			failAfterDisk(mm, step, mm.mine)
			code, body := mm.patch(mm.mine, map[string]any{"parentId": mm.dest, "name": "z.txt"})
			if code != http.StatusInternalServerError {
				t.Fatalf("move: %d %s; want 500", code, body)
			}
			if n := sp.moves.Load(); n != 2 {
				t.Errorf("%d moves on the disk, want 2 (the move, then the try to move it back)", n)
			}
			if !mm.onDisk("ent/Dest/z.txt") {
				t.Error("ent/Dest/z.txt is not on the disk; the refused move back should leave it there")
			}
			line := ""
			for l := range strings.SplitSeq(logs.String(), "\n") {
				if strings.Contains(l, "a move the index did not record stays on the disk") {
					line = l
				}
			}
			for _, want := range []string{"level=ERROR", "node=" + mm.mine, "on_disk=Dest/z.txt", "in_index=x.txt", "the disk refused to move it back"} {
				if !strings.Contains(line, want) {
					t.Errorf("log line %q lacks %q", line, want)
				}
			}
		})
	}
}
