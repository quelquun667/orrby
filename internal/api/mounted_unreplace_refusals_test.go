package api

import (
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/quelquun667/orrby/internal/space"
)

// #297: the put-back of unreplaceMounted refuses without moving anything
// when the folder it is given is not the one the node is recorded in (the
// check comes before the disk), and when the disk refuses (a file nobody
// indexed holds the name) the transaction is undone: the old file stays in
// the trash with its content, restorable, and the unknown file is untouched.
func TestMountedUnreplaceRefusals(t *testing.T) {
	m := newMountEnv(t)
	id := m.mount("music", map[string]any{"userId": m.alexID, "level": "write"})
	user, err := m.srv.q.GetUserByID(t.Context(), m.alexID)
	if err != nil {
		t.Fatal(err)
	}
	ms, err := m.srv.openMount(id)
	if err != nil {
		t.Fatal(err)
	}
	read := func(rel string) string {
		b, _ := os.ReadFile(filepath.Join(m.mounts, rel)) //nolint:gosec // a test folder
		return string(b)
	}
	// freshLogs gives the server a new log, so each case reads its own.
	freshLogs := func() *syncBuffer {
		logs := &syncBuffer{}
		m.srv.logger = slog.New(slog.NewJSONHandler(logs, nil))
		return logs
	}
	// trashed puts a file of the space in the trash, as a "Replace" does.
	trashed := func(name, data string) string {
		t.Helper()
		wantStatus(t, m.tusSend(m.alexC, id, "", name, data), http.StatusNoContent)
		var nid string
		if err := m.db.QueryRowContext(t.Context(), `SELECT id FROM nodes WHERE space_id = ? AND name = ?`, id, name).Scan(&nid); err != nil {
			t.Fatal(err)
		}
		wantStatus(t, m.do(http.MethodDelete, "/api/v1/nodes/"+nid, nil, withCookie(m.alexC)), http.StatusNoContent)
		if rel := m.relPath(nid); !strings.HasPrefix(rel, "trash:") {
			t.Fatalf("%s is at %q, want in the trash", name, rel)
		}
		return nid
	}
	// stays checks the old file is still in the trash, with its content.
	stays := func(why, nid, data string, logs *syncBuffer, reason string) {
		t.Helper()
		rel := m.relPath(nid)
		if !strings.HasPrefix(rel, "trash:") || read("music/"+strings.TrimPrefix(rel, "trash:")) != data {
			t.Errorf("%s: the old file is at %q, want in the trash with %q", why, rel, data)
		}
		if n := m.count(`SELECT count(*) FROM nodes WHERE id = ? AND deleted_at IS NOT NULL`, nid); n != 1 {
			t.Errorf("%s: the node left the trash", why)
		}
		if n := m.count(`SELECT count(*) FROM node_events WHERE node_id = ? AND type = 'restore'`, nid); n != 0 {
			t.Errorf("%s: a restore event was kept (%d)", why, n)
		}
		if !strings.Contains(logs.String(), "the replaced file stays in the trash") || !strings.Contains(logs.String(), reason) {
			t.Errorf("%s: the log does not say %q: %s", why, reason, logs)
		}
	}

	// A folder that is not the node's own: nothing moves, the disk is not
	// asked.
	// The folder exists on the disk, so a restore there would succeed: only
	// the check stops it.
	m.write("music/elsewhere/keep.txt", "k")
	a := trashed("a.txt", "A")
	logs := freshLogs()
	m.srv.unreplaceMounted(t.Context(), user, ms, space.Ref{Path: "elsewhere", Dir: true}, a)
	stays("another folder", a, "A", logs, "would come back at")
	if m.onDisk("music/elsewhere/a.txt") || m.onDisk("music/a.txt") {
		t.Error("another folder: something was moved on the disk")
	}

	// The disk refuses: a file nobody indexed holds the name.
	b := trashed("b.txt", "B")
	m.write("music/b.txt", "unknown")
	logs = freshLogs()
	m.srv.unreplaceMounted(t.Context(), user, ms, space.Ref{Dir: true}, b)
	stays("the disk refuses", b, "B", logs, "validation") // ErrExists, as diskError maps it
	if got := read("music/b.txt"); got != "unknown" {
		t.Errorf("the unknown file is %q, want it untouched", got)
	}

	// Control: with the name free, the same call brings it back.
	c := trashed("c.txt", "C")
	logs = freshLogs()
	m.srv.unreplaceMounted(t.Context(), user, ms, space.Ref{Dir: true}, c)
	if rel := m.relPath(c); rel != "c.txt" || read("music/c.txt") != "C" {
		t.Errorf("the control: %q %q, want it back at c.txt", rel, read("music/c.txt"))
	}
	if strings.Contains(logs.String(), "stays in the trash") {
		t.Errorf("the control logged a failure: %s", logs)
	}
}
