package api

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"testing"

	"github.com/quelquun667/orrby/internal/space"
)

// #112: a restore from the trash of a mounted space moves the item on the
// disk first, then records it in the index. When a step after the disk move,
// or the commit, fails, the item goes back to the .trash it came from, so the
// index and the disk still say the same thing.

// trashFailSpace is a fake mounted space whose Trash can fail after the
// first call: the restore's own trash works, the undo's does not.
type trashFailSpace struct {
	*fakeSpace
	failAfter int // the number of Trash calls that succeed before the refusals
	trashes   int
}

func (s *trashFailSpace) Trash(ctx context.Context, r space.Ref, batch string) (space.Ref, error) {
	s.trashes++
	if s.trashes > s.failAfter {
		return space.Ref{}, errors.New("the disk refused the trash")
	}
	return s.fakeSpace.Trash(ctx, r, batch)
}

// trashedFile mounts "ent", indexes x.txt, deletes it (so it is in the
// space's .trash) and returns its id and its trash path.
func trashedFile(t *testing.T, m *mountEnv, id int64) (string, string) {
	t.Helper()
	m.write("music/x.txt", "abc")
	file := m.index(id, "", "x.txt", false)
	if rec := m.do(http.MethodDelete, "/api/v1/nodes/"+file, nil, withCookie(m.alexC)); rec.Code != http.StatusNoContent {
		t.Fatalf("trash x.txt: %d", rec.Code)
	}
	trashed := m.relPath(file)
	if !strings.HasPrefix(trashed, "trash:") {
		t.Fatalf("x.txt is not in the trash: %q", trashed)
	}
	return file, strings.TrimPrefix(trashed, "trash:")
}

func TestMountedRestorePutsTheItemBackWhenTheIndexFails(t *testing.T) {
	m := newMountEnv(t)
	id := m.mount("music", map[string]any{"userId": m.alexID, "level": "write"})
	file, inTrash := trashedFile(t, m, id)
	// The disk move works, then the history of the restore cannot be written.
	m.exec(`CREATE TRIGGER no_restore_event BEFORE INSERT ON node_events
		BEGIN SELECT RAISE(ABORT, 'no history'); END`)

	wantError(t, m.do(http.MethodPost, "/api/v1/nodes/"+file+"/restore", nil, withCookie(m.alexC)),
		http.StatusInternalServerError, "internal")

	if m.onDisk("music/x.txt") {
		t.Error("the disk kept the item restored, but the transaction did not commit")
	}
	if !m.onDisk("music/" + inTrash) {
		t.Errorf("the item did not go back to .trash at %q", inTrash)
	}
	if got := m.relPath(file); got != "trash:"+inTrash {
		t.Errorf("the index moved the item although the transaction failed: %q", got)
	}
}

func TestMountedRestoreSaysSoWhenTheItemCannotGoBack(t *testing.T) {
	m := newMountEnv(t)
	id := m.mount("music", map[string]any{"userId": m.alexID, "level": "write"})
	file, inTrash := trashedFile(t, m, id)
	var buf bytes.Buffer
	m.srv.logger = slog.New(slog.NewTextHandler(&buf, nil))
	m.fm.mu.Lock()
	sp := &trashFailSpace{fakeSpace: m.fm.spaces[id], failAfter: 0} // the undo's Trash fails
	m.fm.spaces[id] = sp.fakeSpace
	m.fm.mu.Unlock()
	m.srv.openMount = func(sid int64) (space.Space, error) {
		if _, err := m.fm.open(sid); err != nil || sid != id {
			return m.fm.open(sid)
		}
		return sp, nil
	}
	m.exec(`CREATE TRIGGER no_restore_event2 BEFORE INSERT ON node_events
		BEGIN SELECT RAISE(ABORT, 'no history'); END`)

	wantError(t, m.do(http.MethodPost, "/api/v1/nodes/"+file+"/restore", nil, withCookie(m.alexC)),
		http.StatusInternalServerError, "internal")

	if !m.onDisk("music/x.txt") {
		t.Error("the item was lost although the disk refused to put it back")
	}
	logged := buf.String()
	if !strings.Contains(logged, "x.txt") || !strings.Contains(logged, inTrash) {
		t.Errorf("the log does not name both paths (%q and %q):\n%s", "music/x.txt", inTrash, logged)
	}
}
