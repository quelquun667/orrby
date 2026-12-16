package api

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/quelquun667/orrby/internal/preview"
	"github.com/quelquun667/orrby/internal/sharing"
	"github.com/quelquun667/orrby/internal/space"
)

// In a mounted space, the files next to a model are read from the disk; a
// name the space does not show (a dot name) is not there.
func TestNodeRelatedMounted(t *testing.T) {
	m, mgr := realEnv(t)
	c := withCookie(m.adminC)
	m.write("models/scene.gltf", `{"asset":{"version":"2.0"}}`)
	m.write("models/textures/wood.png", "WOOD")
	m.write("models/textures/.secret.png", "SECRET")
	dir := filepath.Join(m.mounts, "models")
	rec := m.do(http.MethodPost, mountsPath, map[string]any{"path": dir, "access": []any{}}, c)
	wantStatus(t, rec, http.StatusCreated)
	id := decodeAs[mountResponse](t, rec).Mount.ID
	waitState(t, mgr, id, space.StateReady)
	model := m.listNames(spacePath(id))["scene.gltf"]
	if model == "" {
		t.Fatal("scene.gltf not listed")
	}
	rec = m.do(http.MethodGet, relatedPathOf(model, "textures/wood.png"), nil, c)
	wantStatus(t, rec, http.StatusOK)
	if rec.Body.String() != "WOOD" {
		t.Errorf("wood.png = %q", rec.Body.String())
	}
	wantError(t, m.do(http.MethodGet, relatedPathOf(model, "textures/.secret.png"), nil, c), http.StatusNotFound, "not_found")
	// Changed on the disk since the scan: what the disk holds now, or
	// nothing, never another file.
	m.write("models/textures/wood.png", "OAK!")
	rec = m.do(http.MethodGet, relatedPathOf(model, "textures/wood.png"), nil, c)
	if rec.Code == http.StatusOK && rec.Body.String() != "OAK!" {
		t.Errorf("a changed file answered %q", rec.Body.String())
	}
}

// A dot name the index still holds after the space stopped showing hidden
// names (until its next scan) is not there for the related route either,
// as in its listing: nameShownAlong, not only the scan, keeps it out.
func TestNodeRelatedMountedHiddenAfterward(t *testing.T) {
	m, mgr := realEnv(t)
	c := withCookie(m.adminC)
	m.write("models/scene.gltf", `{"asset":{"version":"2.0"}}`)
	m.write("models/textures/.secret.png", "SECRET")
	m.write("models/.private/wood.png", "WOOD")
	dir := filepath.Join(m.mounts, "models")
	rec := m.do(http.MethodPost, mountsPath, map[string]any{"path": dir, "access": []any{}, "showHidden": true}, c)
	wantStatus(t, rec, http.StatusCreated)
	id := decodeAs[mountResponse](t, rec).Mount.ID
	waitState(t, mgr, id, space.StateReady)
	model := m.listNames(spacePath(id))["scene.gltf"]
	if model == "" {
		t.Fatal("scene.gltf not listed")
	}
	for _, p := range []string{"textures/.secret.png", ".private/wood.png"} {
		wantStatus(t, m.do(http.MethodGet, relatedPathOf(model, p), nil, c), http.StatusOK)
	}
	m.exec(`UPDATE mounts SET show_hidden = 0 WHERE space_id = ?`, id)
	for _, p := range []string{"textures/.secret.png", ".private/wood.png"} {
		wantError(t, m.do(http.MethodGet, relatedPathOf(model, p), nil, c), http.StatusNotFound, "not_found")
	}
}

func relatedPathOf(id, path string) string {
	return "/api/v1/nodes/" + id + "/related?path=" + url.QueryEscape(path)
}

// addModel puts in the folder m of alex's space a glTF model g and the
// files it names: model.bin next to it, textures/wood.png below.
func addModel(f *filesTest) {
	f.t.Helper()
	f.addNode("m", f.alexSpace, "", "M", true)
	f.addFile("g", f.alexSpace, "m", "model.gltf", `{"asset":{"version":"2.0"}}`)
	f.exec(`UPDATE nodes SET mime = ? WHERE id = 'g'`, preview.GLTF)
	f.addFile("bin", f.alexSpace, "m", "model.bin", "BIN")
	f.addNode("tex", f.alexSpace, "m", "textures", true)
	f.addFile("wood", f.alexSpace, "tex", "wood.png", "WOOD")
	f.exec(`UPDATE nodes SET mime = ? WHERE id = 'wood'`, preview.PNG)
}

func TestRelatedPath(t *testing.T) {
	for _, p := range []string{"a", "a/b/c/d", "textures/wood.png", "...", "a..b", strings.Repeat("x", 1024)} {
		if _, ok := relatedPath(p); !ok {
			t.Errorf("relatedPath(%q) refused", p)
		}
	}
	for _, p := range []string{"", "/a", "../a", "a/../b", "./a", "a/.", "a//b", "a/", "a\\b", "c:a", "a\x00",
		"a/b/c/d/e", strings.Repeat("x", 1025)} {
		if _, ok := relatedPath(p); ok {
			t.Errorf("relatedPath(%q) accepted", p)
		}
	}
}

func TestRelatedAllowed(t *testing.T) {
	share := sharing.Link{Kind: sharing.Share}
	if !relatedAllowed(share, true) || relatedAllowed(share, false) || relatedAllowed(sharing.Link{Kind: sharing.Drop}, true) {
		t.Error("only a share link's visitor who holds the model's ticket reads the files next to it")
	}
}

func TestNodeRelated(t *testing.T) {
	f := newFilesTest(t)
	addModel(f)
	f.addNode("deep", f.alexSpace, "tex", "a", true)
	f.addNode("deep2", f.alexSpace, "deep", "b", true)
	f.addFile("four", f.alexSpace, "deep2", "c.png", "FOUR")
	f.addNode("deep3", f.alexSpace, "deep2", "c", true)
	f.addFile("five", f.alexSpace, "deep3", "d.png", "FIVE")
	f.addFile("old", f.alexSpace, "tex", "old.png", "OLD")
	f.exec(`UPDATE nodes SET deleted_at = 1 WHERE id = 'old'`)
	f.addNode("gone", f.alexSpace, "m", "gone", true)
	f.addFile("ingone", f.alexSpace, "gone", "x.png", "X")
	f.exec(`UPDATE nodes SET deleted_at = 1 WHERE id IN ('gone', 'ingone')`)
	// Two names that differ by case: the name as sent, as everywhere.
	f.addFile("upper", f.alexSpace, "tex", "Wood.png", "UPPER")
	f.addFile("s", f.alexSpace, "m", "cube.stl", "solid")
	f.exec(`UPDATE nodes SET mime = ? WHERE id = 's'`, preview.STL)
	c := withCookie(f.alexC)

	for path, body := range map[string]string{
		"model.bin": "BIN", "textures/wood.png": "WOOD", "textures/Wood.png": "UPPER", "textures/a/b/c.png": "FOUR",
	} {
		rec := f.do(http.MethodGet, relatedPathOf("g", path), nil, c)
		wantStatus(t, rec, http.StatusOK)
		h := rec.Header()
		if rec.Body.String() != body || h.Get("Content-Security-Policy") != contentCSP || h.Get("X-Content-Type-Options") != "nosniff" {
			t.Errorf("%s: %q, headers %v", path, rec.Body.String(), h)
		}
	}
	// As /content: the type of the file found, and Range.
	rec := f.do(http.MethodGet, relatedPathOf("g", "textures/wood.png"), nil, c, withHeader("Range", "bytes=1-2"))
	if rec.Code != http.StatusPartialContent || rec.Body.String() != "OO" || rec.Header().Get("Content-Type") != "image/png" {
		t.Errorf("a range: %d %q %v", rec.Code, rec.Body.String(), rec.Header())
	}

	missing := f.do(http.MethodGet, relatedPathOf("g", "nope.png"), nil, c)
	missingBody := missing.Body.String() // read before wantError drains it
	wantError(t, missing, http.StatusNotFound, "not_found")
	for _, path := range []string{
		"", "/m/model.bin", "../M/model.bin", "./model.bin", "textures//wood.png", "textures\\wood.png", "c:model.bin",
		"model.bin\x00", "textures/a/b/c/d.png", strings.Repeat("a/", 600) + "x",
		"textures", "model.bin/x", "textures/old.png", "gone/x.png", "textures/WOOD.png", "model.gltf/../model.bin",
	} {
		rec := f.do(http.MethodGet, relatedPathOf("g", path), nil, c)
		if rec.Code != missing.Code || rec.Body.String() != missingBody {
			t.Errorf("path %q: %d %s", path, rec.Code, rec.Body.String())
		}
	}
	// Only a glTF has files next to it; a folder, a file that is not one,
	// a missing node: not found.
	for _, id := range []string{"s", "bin", "m", "nope"} {
		wantError(t, f.do(http.MethodGet, relatedPathOf(id, "model.bin"), nil, c), http.StatusNotFound, "not_found")
	}
	// A model in the trash.
	f.exec(`UPDATE nodes SET deleted_at = 1 WHERE id = 'g'`)
	wantError(t, f.do(http.MethodGet, relatedPathOf("g", "model.bin"), nil, c), http.StatusNotFound, "not_found")
	f.exec(`UPDATE nodes SET deleted_at = NULL WHERE id = 'g'`)
	// Someone else's model: not found, as /content.
	wantError(t, f.do(http.MethodGet, relatedPathOf("g", "model.bin"), nil, withCookie(f.adminC)), http.StatusNotFound, "not_found")
	// Without a session.
	wantStatus(t, f.do(http.MethodGet, relatedPathOf("g", "model.bin"), nil), http.StatusUnauthorized)
}

// A folder hidden from the caller on the way answers exactly as a folder
// that does not exist; the model's own folder is not enough to see it.
func TestNodeRelatedHiddenFolder(t *testing.T) {
	f := newFilesTest(t)
	f.newTeamSpace()
	f.addFile("g", 200, "", "model.gltf", "{}")
	f.exec(`UPDATE nodes SET mime = ? WHERE id = 'g'`, preview.GLTF)
	f.addNode("hid", 200, "", "textures", true)
	f.exec(`UPDATE nodes SET hidden_without_access = 1 WHERE id = 'hid'`)
	f.cutInheritance("hid")
	f.addFile("x", 200, "hid", "x.png", "X")
	f.addNode("open", 200, "", "open", true)
	f.addFile("y", 200, "open", "y.png", "Y")
	c := withCookie(f.alexC)
	wantStatus(t, f.do(http.MethodGet, relatedPathOf("g", "open/y.png"), nil, c), http.StatusOK)
	// The file is not alex's to see by any route.
	wantError(t, f.do(http.MethodGet, "/api/v1/nodes/x/content", nil, c), http.StatusNotFound, "not_found")
	hidden := f.do(http.MethodGet, relatedPathOf("g", "textures/x.png"), nil, c)
	missing := f.do(http.MethodGet, relatedPathOf("g", "nope/x.png"), nil, c)
	if hidden.Code != missing.Code || hidden.Body.String() != missing.Body.String() {
		t.Errorf("hidden %d %q, missing %d %q", hidden.Code, hidden.Body.String(), missing.Code, missing.Body.String())
	}
	wantError(t, hidden, http.StatusNotFound, "not_found")
	// With an entry on the folder, alex sees it.
	f.grant("hid", "read")
	wantStatus(t, f.do(http.MethodGet, relatedPathOf("g", "textures/x.png"), nil, c), http.StatusOK)
}

func TestPublicRelated(t *testing.T) {
	f := newFilesTest(t, withVault(t))
	addModel(f)
	f.addNode("sec", f.alexSpace, "m", "secret", true)
	f.exec(`UPDATE nodes SET hidden_without_access = 1 WHERE id = 'sec'`)
	f.addFile("s1", f.alexSpace, "sec", "s.png", "SECRET")
	f.addFile("png", f.alexSpace, "m", "a.png", "PNG")
	f.exec(`UPDATE nodes SET mime = ? WHERE id = 'png'`, preview.PNG)
	rel := func(token, node, path string, opts ...reqOpt) *httptest.ResponseRecorder {
		return f.pub(http.MethodGet, token, "/related?node="+url.QueryEscape(node)+"&path="+url.QueryEscape(path), nil, opts...)
	}

	// A link to the folder: the files next to the model, with its ticket.
	l := f.newLink(f.alexC, map[string]any{"kind": "share", "nodeId": "m"})
	wantError(t, rel(l.token, "g", "model.bin"), http.StatusNotFound, "link_unavailable")
	if n := f.downloadsOf(l.Link.ID); n != 0 {
		t.Errorf("a refused related counted %d", n)
	}
	rec := f.pub(http.MethodGet, l.token, "/content?node=g", nil)
	wantStatus(t, rec, http.StatusOK)
	ticket := withCookie(ticketOf(t, rec))
	for path, body := range map[string]string{"model.bin": "BIN", "textures/wood.png": "WOOD"} {
		rec := rel(l.token, "g", path, ticket)
		wantStatus(t, rec, http.StatusOK)
		if rec.Body.String() != body || rec.Header().Get("Content-Security-Policy") != contentCSP {
			t.Errorf("%s: %q %v", path, rec.Body.String(), rec.Header())
		}
		if strings.Contains(rec.Header().Get("Set-Cookie"), linkTicketPrefix) {
			t.Errorf("%s gave a ticket", path)
		}
	}
	if n := f.downloadsOf(l.Link.ID); n != 1 {
		t.Errorf("downloads = %d, want 1 (the model's /content only)", n)
	}
	// Refused as a file the link does not show: a hidden folder, a path
	// out, a node that is not a glTF, a missing one.
	for _, c := range []struct{ node, path string }{
		{"g", "secret/s.png"}, {"g", "../M/model.bin"}, {"g", "nope.png"}, {"png", "model.bin"}, {"bin", "model.bin"},
		{"nope", "model.bin"}, {"g", ""},
	} {
		wantError(t, rel(l.token, c.node, c.path, ticket), http.StatusNotFound, "link_unavailable")
	}
	// Another model's ticket is not this one's.
	f.addFile("g2", f.alexSpace, "m", "other.gltf", "{}")
	f.exec(`UPDATE nodes SET mime = ? WHERE id = 'g2'`, preview.GLTF)
	wantError(t, rel(l.token, "g2", "model.bin", ticket), http.StatusNotFound, "link_unavailable")

	// A link to the model alone covers no file next to it.
	one := f.newLink(f.alexC, map[string]any{"kind": "share", "nodeId": "g"})
	rec = f.pub(http.MethodGet, one.token, "/content", nil)
	wantStatus(t, rec, http.StatusOK)
	oneTicket := withCookie(ticketOf(t, rec))
	wantError(t, rel(one.token, "g", "model.bin", oneTicket), http.StatusNotFound, "link_unavailable")
	wantError(t, rel(one.token, "", "model.bin", oneTicket), http.StatusNotFound, "link_unavailable")

	// A link whose limit is reached: the visitor who holds the model's
	// ticket still gets its files, another visitor nothing.
	lim := f.newLink(f.alexC, map[string]any{"kind": "share", "nodeId": "m", "maxDownloads": 1})
	rec = f.pub(http.MethodGet, lim.token, "/content?node=g", nil)
	wantStatus(t, rec, http.StatusOK)
	limTicket := withCookie(ticketOf(t, rec))
	wantStatus(t, rel(lim.token, "g", "model.bin", limTicket), http.StatusOK)
	wantError(t, rel(lim.token, "g", "model.bin"), http.StatusNotFound, "link_unavailable")
	if n := f.downloadsOf(lim.Link.ID); n != 1 {
		t.Errorf("downloads of the limited link = %d", n)
	}

	// A password: without its cookie, as /content.
	pw := f.newLink(f.alexC, map[string]any{"kind": "share", "nodeId": "m", "password": "Right pass 1"})
	wantError(t, rel(pw.token, "g", "model.bin"), http.StatusUnauthorized, "link_password_required")

	// Expired: the ticket given before does not keep it open.
	exp := f.newLink(f.alexC, map[string]any{"kind": "share", "nodeId": "m", "expiresAt": f.clock.Add(time.Hour).Format(time.RFC3339)})
	rec = f.pub(http.MethodGet, exp.token, "/content?node=g", nil)
	wantStatus(t, rec, http.StatusOK)
	expTicket := withCookie(ticketOf(t, rec))
	wantStatus(t, rel(exp.token, "g", "model.bin", expTicket), http.StatusOK)
	f.clock = f.clock.Add(2 * time.Hour)
	wantError(t, rel(exp.token, "g", "model.bin", expTicket), http.StatusNotFound, "link_unavailable")
}

// A file next to a model that has no stored object yet (an upload in
// progress) is not there: checkPreview on the file found, as /content.
func TestNodeRelatedNoObject(t *testing.T) {
	f := newFilesTest(t)
	addModel(f)
	f.addNode("pending", f.alexSpace, "m", "pending.bin", false)
	c := withCookie(f.alexC)
	wantStatus(t, f.do(http.MethodGet, relatedPathOf("g", "model.bin"), nil, c), http.StatusOK)
	wantError(t, f.do(http.MethodGet, "/api/v1/nodes/pending/content", nil, c), http.StatusNotFound, "not_found")
	wantError(t, f.do(http.MethodGet, relatedPathOf("g", "pending.bin"), nil, c), http.StatusNotFound, "not_found")
}

// A hidden folder next to a model: with the read it inherits, its listing,
// the parent's listing of it, its file's /content and related all answer;
// with the inheritance cut, none does. related never gives more than
// /content.
func TestNodeRelatedHiddenFolderInherited(t *testing.T) {
	f := newFilesTest(t)
	f.newTeamSpace()
	f.addNode("m", 200, "", "M", true)
	f.addFile("g", 200, "m", "model.gltf", "{}")
	f.exec(`UPDATE nodes SET mime = ? WHERE id = 'g'`, preview.GLTF)
	f.addNode("tex", 200, "m", "textures", true)
	f.exec(`UPDATE nodes SET hidden_without_access = 1 WHERE id = 'tex'`)
	f.addFile("x", 200, "tex", "x.png", "X")
	c := withCookie(f.alexC)
	check := func(want int) {
		t.Helper()
		parent := f.do(http.MethodGet, "/api/v1/nodes/m/entries", nil, c)
		wantStatus(t, parent, http.StatusOK)
		if listed := strings.Contains(parent.Body.String(), `"textures"`); listed != (want == http.StatusOK) {
			t.Errorf("the parent lists textures: %v, want %v", listed, want == http.StatusOK)
		}
		content := f.do(http.MethodGet, "/api/v1/nodes/x/content", nil, c)
		related := f.do(http.MethodGet, relatedPathOf("g", "textures/x.png"), nil, c)
		for name, rec := range map[string]*httptest.ResponseRecorder{
			"entries of textures": f.do(http.MethodGet, "/api/v1/nodes/tex/entries", nil, c),
			"content":             content, "related": related,
		} {
			if rec.Code != want {
				t.Errorf("%s: %d, want %d", name, rec.Code, want)
			}
		}
		if related.Code == http.StatusOK && (content.Code != http.StatusOK || related.Body.String() != content.Body.String()) {
			t.Errorf("related %d %q gives more than content %d %q", related.Code, related.Body.String(), content.Code, content.Body.String())
		}
	}
	check(http.StatusOK)
	f.cutInheritance("tex")
	check(http.StatusNotFound)
}

// An OBJ reads the .mtl file next to it through the same route as a glTF
// reads its buffers (#56): the same rights, the same answer for a refusal.
// A file that is not a glTF or an OBJ still has no files next to it.
func TestNodeRelatedObjMtl(t *testing.T) {
	f := newFilesTest(t)
	addModel(f)
	f.addFile("o", f.alexSpace, "m", "cube.obj", "v 0 0 0")
	f.exec(`UPDATE nodes SET mime = ? WHERE id = 'o'`, preview.OBJ)
	f.addFile("mtl", f.alexSpace, "m", "cube.mtl", "newmtl red\nKd 1 0 0\n")
	c := withCookie(f.alexC)

	rec := f.do(http.MethodGet, relatedPathOf("o", "cube.mtl"), nil, c)
	wantStatus(t, rec, http.StatusOK)
	if rec.Body.String() != "newmtl red\nKd 1 0 0\n" {
		t.Errorf("the .mtl: %q", rec.Body.String())
	}
	wantError(t, f.do(http.MethodGet, relatedPathOf("o", "nope.mtl"), nil, c), http.StatusNotFound, "not_found")
	wantError(t, f.do(http.MethodGet, relatedPathOf("o", "../cube.mtl"), nil, c), http.StatusNotFound, "not_found")
	// Someone else's OBJ: not found, as /content.
	wantError(t, f.do(http.MethodGet, relatedPathOf("o", "cube.mtl"), nil, withCookie(f.adminC)), http.StatusNotFound, "not_found")
	// In the trash.
	f.exec(`UPDATE nodes SET deleted_at = 1 WHERE id = 'mtl'`)
	wantError(t, f.do(http.MethodGet, relatedPathOf("o", "cube.mtl"), nil, c), http.StatusNotFound, "not_found")
}

// addObjFiles puts next to the OBJ "o" of the folder m what an OBJ may not
// read through the route: a file of another kind, a .mtl in a sub-folder, a
// .mtl of 1 MiB (allowed) and one a byte longer (refused), one in capitals, and
// a folder named like a .mtl.
func addObjFiles(f *filesTest) {
	f.t.Helper()
	addModel(f)
	f.addFile("o", f.alexSpace, "m", "cube.obj", "v 0 0 0")
	f.exec(`UPDATE nodes SET mime = ? WHERE id = 'o'`, preview.OBJ)
	f.addFile("mtl", f.alexSpace, "m", "cube.mtl", "newmtl red\nKd 1 0 0\n")
	f.addFile("caps", f.alexSpace, "m", "CAPS.MTL", "newmtl blue\nKd 0 0 1\n")
	f.addFile("txt", f.alexSpace, "m", "secret.txt", "SECRET")
	f.addFile("pdf", f.alexSpace, "m", "notes.pdf", "%PDF")
	f.addNode("sub", f.alexSpace, "m", "sub", true)
	f.addFile("submtl", f.alexSpace, "sub", "cube.mtl", "newmtl deep\nKd 0 1 0\n")
	// A folder whose name ends in .mtl is not a .mtl: nothing in it is read.
	f.addNode("dirmtl", f.alexSpace, "m", "dir.mtl", true)
	f.addFile("inner", f.alexSpace, "dirmtl", "inner.mtl", "newmtl inner\nKd 0 1 1\n")
	f.addFile("edge", f.alexSpace, "m", "edge.mtl", strings.Repeat("#", relatedMtlMaxBytes))
	f.addFile("big", f.alexSpace, "m", "big.mtl", strings.Repeat("#", relatedMtlMaxBytes+1))
}

// An OBJ reads one thing through the route: a .mtl of its own folder, 1 MiB at
// most. The other files of the folder and of the folders below answer as a
// file that does not exist (the glTF keeps the wider rule: TestNodeRelated).
func TestNodeRelatedObjOnlyMtl(t *testing.T) {
	f := newFilesTest(t)
	addObjFiles(f)
	c := withCookie(f.alexC)
	for _, p := range []string{"cube.mtl", "CAPS.MTL", "edge.mtl"} {
		wantStatus(t, f.do(http.MethodGet, relatedPathOf("o", p), nil, c), http.StatusOK)
	}
	missing := f.do(http.MethodGet, relatedPathOf("o", "nope.mtl"), nil, c)
	missingBody := missing.Body.String()
	wantError(t, missing, http.StatusNotFound, "not_found")
	for _, p := range []string{"secret.txt", "notes.pdf", "model.bin", "sub/cube.mtl", "dir.mtl/inner.mtl", "dir.mtl", "../x.mtl", "textures/wood.png", "big.mtl", "sub"} {
		rec := f.do(http.MethodGet, relatedPathOf("o", p), nil, c)
		if rec.Code != http.StatusNotFound || rec.Body.String() != missingBody {
			t.Errorf("path %q: %d %s, want the answer of a missing file", p, rec.Code, rec.Body.String())
		}
	}
	// A glTF in the same folder still reads the files next to it.
	wantStatus(t, f.do(http.MethodGet, relatedPathOf("g", "secret.txt"), nil, c), http.StatusOK)
	wantStatus(t, f.do(http.MethodGet, relatedPathOf("g", "sub/cube.mtl"), nil, c), http.StatusOK)
}

// The same rule for a visitor of a share link, who holds the OBJ's ticket.
func TestPublicRelatedObjOnlyMtl(t *testing.T) {
	f := newFilesTest(t, withVault(t))
	addObjFiles(f)
	rel := func(token, path string, opts ...reqOpt) *httptest.ResponseRecorder {
		return f.pub(http.MethodGet, token, "/related?node=o&path="+url.QueryEscape(path), nil, opts...)
	}
	l := f.newLink(f.alexC, map[string]any{"kind": "share", "nodeId": "m"})
	rec := f.pub(http.MethodGet, l.token, "/content?node=o", nil)
	wantStatus(t, rec, http.StatusOK)
	ticket := withCookie(ticketOf(t, rec))
	for _, p := range []string{"cube.mtl", "CAPS.MTL", "edge.mtl"} {
		wantStatus(t, rel(l.token, p, ticket), http.StatusOK)
	}
	for _, p := range []string{"secret.txt", "notes.pdf", "model.bin", "sub/cube.mtl", "dir.mtl/inner.mtl", "dir.mtl", "../x.mtl", "textures/wood.png", "big.mtl", "nope.mtl"} {
		wantError(t, rel(l.token, p, ticket), http.StatusNotFound, "link_unavailable")
	}
	if n := f.downloadsOf(l.Link.ID); n != 1 {
		t.Errorf("downloads = %d, want 1 (the OBJ's /content only)", n)
	}
}
