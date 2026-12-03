package api

import (
	"net/http"
	"os"
	"path/filepath"
	"testing"

	"github.com/quelquun667/orrby/internal/space"
)

// The guards added after the security review of phase 3bis.

// addMountPath posts a new mounted space and returns the answer.
func (m *mountEnv) addMountPath(p string) (int, map[string]string, string) {
	m.t.Helper()
	rec := m.do(http.MethodPost, mountsPath, map[string]any{"path": p, "access": []any{}}, withCookie(m.adminC))
	if rec.Code == http.StatusCreated {
		return rec.Code, nil, decodeAs[mountResponse](m.t, rec).Mount.Path
	}
	return rec.Code, decodeAs[struct {
		Error errorDetail `json:"error"`
	}](m.t, rec).Error.Fields, ""
}

func TestMountNestedRootsRefused(t *testing.T) {
	m := newMountEnv(t)
	m.mount("music")
	m.write("music/sub/a.txt", "a")
	link := func(target, name string) string {
		p := filepath.Join(m.mounts, name)
		if err := os.Symlink(target, p); err != nil {
			t.Fatal(err)
		}
		return p
	}
	for _, c := range []struct {
		name, path, want string
	}{
		{"a folder of a mounted space, by its path", filepath.Join(m.mounts, "music", "sub"), string(space.RootNotUnderMounts)},
		{"a folder of a mounted space, through a link", link(filepath.Join(m.mounts, "music", "sub"), "subalias"), string(space.RootNotUnderMounts)},
		{"the same folder through a link", link(filepath.Join(m.mounts, "music"), "musicalias"), "taken"},
	} {
		code, fields, _ := m.addMountPath(c.path)
		if code != http.StatusUnprocessableEntity || fields["path"] != c.want {
			t.Errorf("%s: %d %v, want 422 path %s", c.name, code, fields, c.want)
		}
	}

	// A folder whose identity is indexed as a folder of another space (a
	// bind mount of one of its folders) is nested in it.
	fi, err := os.Stat(filepath.Join(m.mounts, "movies"))
	if err != nil {
		t.Fatal(err)
	}
	id, ok := space.FileIDOf(fi)
	if !ok {
		t.Skip("no file identities on this system")
	}
	var musicID int64
	if err := m.db.QueryRowContext(t.Context(), `SELECT id FROM spaces WHERE name = 'music'`).Scan(&musicID); err != nil {
		t.Fatal(err)
	}
	sub := m.index(musicID, "", "sub", true)
	m.exec(`UPDATE nodes SET fs_dev = ?, fs_ino = ? WHERE id = ?`, int64(id.Dev), int64(id.Ino), sub) //nolint:gosec // bits
	if code, fields, _ := m.addMountPath(filepath.Join(m.mounts, "movies")); code != http.StatusUnprocessableEntity || fields["path"] != fieldNested {
		t.Errorf("a bind mount of a mounted folder: %d %v, want 422 path nested", code, fields)
	}
	m.exec(`UPDATE nodes SET fs_ino = NULL WHERE id = ?`, sub)

	// Through a link, the resolved path is what is saved.
	code, _, saved := m.addMountPath(link(filepath.Join(m.mounts, "movies"), "moviesalias"))
	if code != http.StatusCreated || saved != filepath.Join(m.mounts, "movies") {
		t.Errorf("a link to a free folder: %d, saved %q, want 201 and the resolved path", code, saved)
	}
}

// Rows saved before the rules above: a space deeper down, and one whose
// path no longer resolves but whose root identity is known.
func TestMountOlderRowsStillGuard(t *testing.T) {
	m := newMountEnv(t)
	music := filepath.Join(m.mounts, "music")
	m.write("music/sub/a.txt", "a")
	m.exec(`INSERT INTO spaces (id, name, type, root_path, read_only) VALUES (90, 'old', 'mounted', ?, 0)`,
		filepath.Join(music, "sub"))
	m.exec(`INSERT INTO mounts (space_id) VALUES (90)`)
	if code, fields, _ := m.addMountPath(music); code != http.StatusUnprocessableEntity || fields["path"] != fieldNested {
		t.Errorf("around an older, deeper space: %d %v, want 422 path nested", code, fields)
	}
	m.exec(`DELETE FROM spaces WHERE id = 90`)

	fi, err := os.Stat(music)
	if err != nil {
		t.Fatal(err)
	}
	id, ok := space.FileIDOf(fi)
	if !ok {
		t.Skip("no file identities on this system")
	}
	m.exec(`INSERT INTO spaces (id, name, type, root_path, read_only) VALUES (91, 'gone', 'mounted', '/nonexistent/gone', 0)`)
	m.exec(`INSERT INTO mounts (space_id, root_dev, root_ino) VALUES (91, ?, ?)`, int64(id.Dev), int64(id.Ino)) //nolint:gosec // bits
	if code, fields, _ := m.addMountPath(music); code != http.StatusUnprocessableEntity || fields["path"] != "taken" {
		t.Errorf("the root of a space seen at its last scan: %d %v, want 422 path taken", code, fields)
	}
}

func TestMountUnreadableFolderDenied(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root reads every folder")
	}
	m := newMountEnv(t)
	dir := filepath.Join(m.mounts, "locked")
	if err := os.Mkdir(dir, 0o000); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(dir, 0o700) }) //nolint:gosec // lets TempDir remove it
	if code, fields, _ := m.addMountPath(dir); code != http.StatusUnprocessableEntity || fields["path"] != "denied" {
		t.Errorf("an unreadable folder: %d %v, want 422 path denied", code, fields)
	}
}
