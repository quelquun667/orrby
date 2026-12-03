package api

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

// #359: the restore from the trash checks the file type rules, as the
// restore from the history does. A file whose type the space refuses now
// stays in the trash (415 file_type_blocked); in a folder, those files stay
// in the trash and the rest comes out, the answer counting them.
func TestTrashRestoreLeavesABlockedTypeInTheTrash(t *testing.T) {
	f := newFilesTest(t)
	f.addNode("dir", f.alexSpace, "", "Dir", true)
	f.addFile("a", f.alexSpace, "dir", "a.txt", "a")
	f.addFile("e", f.alexSpace, "dir", "tool.exe", "e")
	f.addFile("lone", f.alexSpace, "", "lone.exe", "l")
	do := func(method, path string) *httptest.ResponseRecorder {
		t.Helper()
		return f.do(method, path, nil, withCookie(f.alexC))
	}
	wantStatus(t, do(http.MethodDelete, "/api/v1/nodes/dir"), http.StatusNoContent)
	wantStatus(t, do(http.MethodDelete, "/api/v1/nodes/lone"), http.StatusNoContent)
	denyExe(f.exec)

	wantError(t, do(http.MethodPost, "/api/v1/nodes/lone/restore"), http.StatusUnsupportedMediaType, "file_type_blocked")
	if !f.deletedAt("lone").Valid {
		t.Error("lone.exe came out of the trash")
	}

	rec := do(http.MethodPost, "/api/v1/nodes/dir/restore")
	wantStatus(t, rec, http.StatusOK)
	if got := decodeAs[restoreBody](t, rec).KeptInTrash; got != 1 {
		t.Errorf("keptInTrash = %d, want 1", got)
	}
	if f.deletedAt("dir").Valid || f.deletedAt("a").Valid || !f.deletedAt("e").Valid {
		t.Errorf("trashed after the restore: dir %v, a.txt %v, tool.exe %v; want false, false, true",
			f.deletedAt("dir").Valid, f.deletedAt("a").Valid, f.deletedAt("e").Valid)
	}
	// What stayed is in the trash list, on its own, and comes out once the
	// rule is gone.
	rec = do(http.MethodGet, "/api/v1/trash")
	if got := names(itemNodes(decodeAs[trashBody](t, rec).Items)); got != "lone.exe,tool.exe" {
		t.Errorf("trash = %s, want lone.exe and tool.exe", got)
	}
	f.exec(`DELETE FROM file_type_rules`)
	rec = do(http.MethodPost, "/api/v1/nodes/e/restore")
	wantStatus(t, rec, http.StatusOK)
	if n := decodeAs[restoreBody](t, rec); n.Node.ParentID == nil || *n.Node.ParentID != "dir" || n.KeptInTrash != 0 {
		t.Errorf("tool.exe restored under %v (kept %d), want dir", n.Node.ParentID, n.KeptInTrash)
	}
}

// #359: a mounted space's folder comes back on the disk as one: with a file
// of a refused type in it, it stays in the trash whole.
func TestMountedTrashRestoreKeepsAFolderWithABlockedType(t *testing.T) {
	m := newMountEnv(t)
	id := m.mount("music", map[string]any{"userId": m.alexID, "level": "write"})
	m.write("music/dir/a.txt", "a")
	m.write("music/dir/tool.exe", "e")
	dir := m.index(id, "", "dir", true)
	m.index(id, dir, "a.txt", false)
	m.index(id, dir, "tool.exe", false)
	wantStatus(t, m.do(http.MethodDelete, "/api/v1/nodes/"+dir, nil, withCookie(m.alexC)), http.StatusNoContent)
	denyExe(m.exec)
	wantError(t, m.do(http.MethodPost, "/api/v1/nodes/"+dir+"/restore", nil, withCookie(m.alexC)),
		http.StatusUnsupportedMediaType, "file_type_blocked")
	if m.onDisk("music/dir/a.txt") {
		t.Error("the folder came back on the disk")
	}
	if n := m.count(`SELECT count(*) FROM nodes WHERE space_id = ? AND deleted_at IS NULL AND name = 'dir'`, id); n != 0 {
		t.Errorf("the folder is live again (%d)", n)
	}
}
