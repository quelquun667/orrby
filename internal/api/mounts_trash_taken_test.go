//go:build linux

package api

import (
	"database/sql"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/quelquun667/orrby/internal/space"
)

// A .trash Orrby did not make answers 409 mount_trash_taken, not a 500
// "an error occurred" (review of #357, point 1): trashing a file, and
// deleting for good an item trashed before. On the real manager, the mark
// of the trash is saved in the mounts row once the space is open, and the
// first trash makes .trash with it.
func TestMountedTrashTakenAnswers409(t *testing.T) {
	m, mgr := realEnv(t)
	m.write("ent/a.txt", "a")
	m.write("ent/b.txt", "b")
	ent := filepath.Join(m.mounts, "ent")
	rec := m.do(http.MethodPost, mountsPath, map[string]any{"path": ent}, withCookie(m.adminC))
	wantStatus(t, rec, http.StatusCreated)
	id := decodeAs[mountResponse](t, rec).Mount.ID
	waitState(t, mgr, id, space.StateReady)
	c := withCookie(m.adminC)
	names := m.listNames(spacePath(id)) // the nodes the scan made
	a, b := names["a.txt"], names["b.txt"]
	if a == "" || b == "" {
		t.Fatalf("after the scan, the root lists %v", names)
	}
	wantStatus(t, m.do(http.MethodDelete, "/api/v1/nodes/"+b, nil, c), http.StatusNoContent)
	var mark sql.NullString
	for deadline := time.Now().Add(5 * time.Second); len(mark.String) != 64 && time.Now().Before(deadline); {
		_ = m.db.QueryRowContext(t.Context(), `SELECT trash_mark FROM mounts WHERE space_id = ?`, id).Scan(&mark)
		if len(mark.String) != 64 {
			time.Sleep(20 * time.Millisecond)
		}
	}
	if b, _ := os.ReadFile(filepath.Join(ent, ".trash", ".orrby-trash-mark")); len(mark.String) != 64 || string(b) != mark.String { //nolint:gosec // a file of the test
		t.Fatalf("mounts.trash_mark after the first trash = %q, mark file %q; want the same 64 characters", mark.String, b)
	}

	trash := filepath.Join(ent, ".trash")
	if err := os.Rename(trash, trash+"-old"); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(".trash-old", trash); err != nil {
		t.Fatal(err)
	}
	wantError(t, m.do(http.MethodDelete, "/api/v1/nodes/"+a, nil, c), http.StatusConflict, "mount_trash_taken")
	wantError(t, m.do(http.MethodDelete, "/api/v1/trash/"+b, nil, c), http.StatusConflict, "mount_trash_taken")
	if _, err := os.Stat(filepath.Join(ent, "a.txt")); err != nil {
		t.Errorf("the file moved: %v", err)
	}
}
