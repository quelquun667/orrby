package api

import (
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// #297: in a mounted space, when the indexing of the new file fails after a
// "Replace", the old file comes back to its place (it no longer stays in the
// trash, its place empty). When even that fails, it stays in the trash, as
// before, and a log line says why.
func TestMountedReplaceFailedIndexPutsTheOldBack(t *testing.T) {
	m := newMountEnv(t)
	logs := &syncBuffer{}
	m.srv.logger = slog.New(slog.NewJSONHandler(logs, nil))
	id := m.mount("music", map[string]any{"userId": m.alexID, "level": "write"})
	send := func(name, data string, kv ...string) int {
		t.Helper()
		kv = append([]string{"spaceId", strconv.FormatInt(id, 10), "filename", name}, kv...)
		rec := m.do(http.MethodPost, uploadBasePath, nil, tusOpts(m.alexC, withHeader("Upload-Length", strconv.Itoa(len(data))),
			withHeader("Upload-Metadata", tusMeta(kv...)))...)
		wantStatus(t, rec, http.StatusCreated)
		return m.do(http.MethodPatch, rec.Header().Get("Location"), data, tusOpts(m.alexC,
			withHeader("Content-Type", "application/offset+octet-stream"), withHeader("Upload-Offset", "0"))...).Code
	}
	read := func(rel string) string {
		b, _ := os.ReadFile(filepath.Join(m.mounts, rel)) //nolint:gosec // a test folder
		return string(b)
	}
	trashedNodes := func() int {
		return m.count(`SELECT count(*) FROM nodes WHERE space_id = ? AND deleted_at IS NOT NULL`, id)
	}

	if code := send("doc.txt", "v1"); code != http.StatusNoContent {
		t.Fatalf("first upload: %d", code)
	}
	var oldID string
	if err := m.db.QueryRowContext(t.Context(), `SELECT id FROM nodes WHERE space_id = ? AND name = 'doc.txt'`, id).Scan(&oldID); err != nil {
		t.Fatal(err)
	}

	// The indexing of the new file fails: its node is refused.
	m.exec(`CREATE TRIGGER refuse_index BEFORE INSERT ON nodes WHEN NEW.name = 'doc.txt'
		BEGIN SELECT RAISE(ABORT, 'refused'); END`)
	if code := send("doc.txt", "version 2", "replaceId", oldID); code < 400 {
		t.Fatalf("a replace whose indexing failed answered %d", code)
	}
	if got := read("music/doc.txt"); got != "v1" {
		t.Errorf("doc.txt on the disk = %q, want the old content back", got)
	}
	if rel := m.relPath(oldID); rel != "doc.txt" {
		t.Errorf("the old node is at %q, want doc.txt", rel)
	}
	if n := m.count(`SELECT count(*) FROM nodes WHERE id = ? AND deleted_at IS NULL AND name = 'doc.txt'`, oldID); n != 1 {
		t.Error("the old node is not live under its name")
	}
	if n := trashedNodes(); n != 0 {
		t.Errorf("trashed nodes = %d, want 0", n)
	}
	if m.onDisk("music/doc (2).txt") {
		t.Error(`the new file was left as "doc (2).txt"`)
	}

	// The put-back fails too (the node cannot leave the trash): the old
	// file stays in the trash, restorable, and a line says why.
	m.exec(`CREATE TRIGGER refuse_back BEFORE UPDATE OF deleted_at ON nodes
		WHEN OLD.deleted_at IS NOT NULL AND NEW.deleted_at IS NULL BEGIN SELECT RAISE(ABORT, 'refused'); END`)
	if code := send("doc.txt", "version 3", "replaceId", oldID); code < 400 {
		t.Fatalf("a replace whose indexing failed answered %d", code)
	}
	trashed := m.relPath(oldID)
	if !strings.HasPrefix(trashed, "trash:") || read("music/"+strings.TrimPrefix(trashed, "trash:")) != "v1" {
		t.Errorf("the old file: %q, want in the trash with its content", trashed)
	}
	if m.onDisk("music/doc.txt") || m.onDisk("music/doc (2).txt") {
		t.Error("a file is left under the name")
	}
	if !strings.Contains(logs.String(), "the replaced file stays in the trash") {
		t.Errorf("no log line: %s", logs)
	}
}
