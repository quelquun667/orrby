package api

import (
	"context"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/quelquun667/orrby/internal/addon"
)

// What the counter-check of #289 left open (#292).

// cutWith binds the request to ctx, as net/http does: a client that goes
// away cancels it.
func cutWith(ctx context.Context) reqOpt {
	return func(r *http.Request) { *r = *r.WithContext(ctx) }
}

// N1: a PUT the client cuts, with a length or in chunks, new or replacing a
// file, leaves no upload, no reservation and no spool file behind: its
// cleanup goes through the loopback, which lives until the drive's handler
// returned, not until the client went away.
func TestDAVCutPutLeavesNothing(t *testing.T) {
	d := newDAVEnv(t)
	rw := davAuth("alex", d.rw)
	sp := "/" + d.space
	wantStatus(t, d.dav(http.MethodPut, sp+"/precious.txt", "precious v1\n", rw), http.StatusCreated)
	for _, c := range []struct {
		name, file string
		opt        func(*zeros) reqOpt
	}{
		{"with a length", "new.dat", func(z *zeros) reqOpt { return withBody(z, 2_000_000) }},
		{"in chunks", "new.dat", func(z *zeros) reqOpt { return chunked(z) }},
		{"replacing, with a length", "precious.txt", func(z *zeros) reqOpt { return withBody(z, 2_000_000) }},
		{"replacing, in chunks", "precious.txt", func(z *zeros) reqOpt { return chunked(z) }},
	} {
		ctx, cancel := context.WithCancel(t.Context())
		z := &zeros{failAt: 300_000, at: 300_000, once: cancel}
		if w := d.dav(http.MethodPut, sp+"/"+c.file, "", rw, c.opt(z), cutWith(ctx)); w.Code < 400 {
			t.Errorf("%s: a cut PUT answered %d", c.name, w.Code)
		}
		cancel()
		if left := filesIn(t, d.srv.uploadDir); len(left) != 0 {
			t.Errorf("%s: an upload or a reservation left: %v", c.name, left)
		}
		// The spool file is unlinked at once: open, it would show here.
		if open := openUnder(t, d.srv.uploadDir); len(open) != 0 {
			t.Errorf("%s: spool or upload files still open: %v", c.name, open)
		}
	}
	if code, _ := d.davGet(sp + "/new.dat"); code != http.StatusNotFound {
		t.Errorf("new.dat = %d after cut PUTs, want 404", code)
	}
	if code, got := d.davGet(sp + "/precious.txt"); code != http.StatusOK || got != "precious v1\n" {
		t.Errorf("precious.txt = %d %q after cut PUTs", code, got)
	}
	if trash := d.do(http.MethodGet, "/api/v1/trash", nil, withCookie(d.alex)).Body.String(); strings.Contains(trash, "precious") {
		t.Errorf("precious.txt went to the trash: %s", trash)
	}
}

// A COPY of a file onto a file with Overwrite: T replaces the destination
// at the end of its upload (replaceId), never by trashing it first: in a
// space that records its history, the destination keeps its node (its id,
// and so its shares, links and favorites), the old content becoming an
// old version, and nothing goes to the trash.
func TestDAVCopyOntoAFileReplacesInPlace(t *testing.T) {
	d := newDAVEnv(t)
	rw := davAuth("alex", d.rw)
	sp := "/" + d.space
	d.exec(`INSERT INTO history_spaces (space_id, recording, floor_at) VALUES (?, 1, 0)`, d.spaceID)
	wantStatus(t, d.dav(http.MethodPut, sp+"/target.txt", "target v1\n", rw), http.StatusCreated)
	wantStatus(t, d.dav(http.MethodPut, sp+"/src.txt", "source\n", rw), http.StatusCreated)
	before := d.nodeID(d.spaceID, "", "target.txt")
	if w := d.dav("COPY", sp+"/src.txt", "", rw, withHeader("Overwrite", "T"),
		withHeader("Destination", davAddonPath+sp+"/target.txt")); w.Code != http.StatusNoContent {
		t.Fatalf("COPY onto a file = %d, want 204", w.Code)
	}
	if code, got := d.davGet(sp + "/target.txt"); code != http.StatusOK || got != "source\n" {
		t.Errorf("target.txt = %d %q after the COPY", code, got)
	}
	if after := d.nodeID(d.spaceID, "", "target.txt"); after != before {
		t.Errorf("target.txt is node %s after the COPY, was %s: trashed, not replaced", after, before)
	}
	if trash := d.do(http.MethodGet, "/api/v1/trash", nil, withCookie(d.alex)).Body.String(); strings.Contains(trash, "target") {
		t.Errorf("target.txt went to the trash: %s", trash)
	}
}

// A LOCK of an unmapped address by a second person, whose token may write
// but who may only read the folder, is refused and makes no file: the
// empty file is made by the LOCK itself, whose refusal answers it (F2);
// the webdav package ignores the error of the Close that would make it
// later.
func TestDAVLockByAReader(t *testing.T) {
	d := newDAVEnv(t)
	bobID := d.createUser(d.admin, "bob", false)
	rec := d.login("bob", userPassword, false)
	wantStatus(t, rec, http.StatusOK)
	bobRW := d.newToken(sessionCookieOf(t, rec), "read_write").Secret
	wantStatus(t, d.do(http.MethodPost, "/api/v1/admin/spaces", map[string]any{
		"name": "Shared",
		"access": []any{
			map[string]any{"principal": map[string]any{"kind": "user", "id": d.alexID}, "level": "write"},
			map[string]any{"principal": map[string]any{"kind": "user", "id": bobID}, "level": "read"},
		},
		"quota": map[string]any{"bytes": 1 << 30, "unlimited": false, "alertPercent": nil, "fullMode": "block"},
	}, withCookie(d.admin)), http.StatusCreated)
	d.host.Accounts[addon.UserID(bobID)] = addon.Account{ID: addon.UserID(bobID), Username: "bob"}
	d.host.CallerID = addon.UserID(bobID)
	lock := `<?xml version="1.0"?><D:lockinfo xmlns:D="DAV:"><D:lockscope><D:exclusive/></D:lockscope><D:locktype><D:write/></D:locktype><D:owner>bob</D:owner></D:lockinfo>`
	w := d.dav("LOCK", "/Shared/new.txt", lock, davAuth("bob", bobRW))
	if w.Code != http.StatusForbidden {
		t.Errorf("LOCK by a reader = %d, want 403", w.Code)
	}
	if code := d.dav("PROPFIND", "/Shared/new.txt", "", davAuth("bob", bobRW), withHeader("Depth", "0")).Code; code != http.StatusNotFound {
		t.Errorf("new.txt for bob = %d after a refused LOCK, want 404", code)
	}
	d.host.CallerID = addon.UserID(d.alexID)
	if code, _ := d.davGet("/Shared/new.txt"); code != http.StatusNotFound {
		t.Errorf("new.txt = %d after a refused LOCK, want 404", code)
	}
}

// N2: "Replace" in a mounted space (replaceId, which the drive sends when
// it saves a file again): the new content takes the file's name, the old
// one goes to the space's trash; no "doc (2).txt".
func TestMountedUploadReplaces(t *testing.T) {
	m := newMountEnv(t)
	id := m.mount("music", map[string]any{"userId": m.alexID, "level": "write"})
	send := func(name, data string, kv ...string) {
		t.Helper()
		kv = append([]string{"spaceId", strconv.FormatInt(id, 10), "filename", name}, kv...)
		rec := m.do(http.MethodPost, uploadBasePath, nil, tusOpts(m.alexC, withHeader("Upload-Length", strconv.Itoa(len(data))),
			withHeader("Upload-Metadata", tusMeta(kv...)))...)
		wantStatus(t, rec, http.StatusCreated)
		wantStatus(t, m.do(http.MethodPatch, rec.Header().Get("Location"), data, tusOpts(m.alexC,
			withHeader("Content-Type", "application/offset+octet-stream"), withHeader("Upload-Offset", "0"))...), http.StatusNoContent)
	}
	live := func(name string) string {
		t.Helper()
		var nid string
		if err := m.db.QueryRowContext(t.Context(), `SELECT id FROM nodes WHERE space_id = ? AND name = ? AND deleted_at IS NULL`,
			id, name).Scan(&nid); err != nil {
			t.Fatalf("no live %q: %v", name, err)
		}
		return nid
	}
	read := func(rel string) string {
		b, _ := os.ReadFile(filepath.Join(m.mounts, rel)) //nolint:gosec // a test folder
		return string(b)
	}

	send("doc.txt", "v1")
	oldID := live("doc.txt")
	send("doc.txt", "version 2", "replaceId", oldID)
	if got := read("music/doc.txt"); got != "version 2" {
		t.Errorf("doc.txt on the disk = %q, want the new content", got)
	}
	if m.onDisk("music/doc (2).txt") {
		t.Error(`a replace made "doc (2).txt"`)
	}
	newID := live("doc.txt")
	if newID == oldID || m.relPath(newID) != "doc.txt" {
		t.Errorf("the new file: id %s (old %s), path %q", newID, oldID, m.relPath(newID))
	}
	trashed := m.relPath(oldID)
	if !strings.HasPrefix(trashed, "trash:") || read("music/"+strings.TrimPrefix(trashed, "trash:")) != "v1" {
		t.Errorf("the old file: %q, want in the trash with its content", trashed)
	}
	if n := m.count(`SELECT count(*) FROM nodes WHERE space_id = ? AND name = 'doc.txt' AND deleted_at IS NULL`, id); n != 1 {
		t.Errorf("live doc.txt = %d, want 1", n)
	}

	// A replaceId that no longer names the file of that name (trashed
	// meanwhile) replaces nothing: the new file is numbered, as before.
	send("doc.txt", "third", "replaceId", oldID)
	if read("music/doc.txt") != "version 2" || read("music/doc (2).txt") != "third" {
		t.Errorf("a stale replaceId: doc.txt %q, doc (2).txt %q", read("music/doc.txt"), read("music/doc (2).txt"))
	}
}
