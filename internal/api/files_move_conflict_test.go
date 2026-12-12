package api

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// moveConflictTest is Alex's space with a folder Dest that already holds
// a.txt (5 bytes) and Docs (a folder with inner.txt), and, at the root, an
// a.txt and a Docs to move there. A "new" item has a creation event of now;
// an "old" one comes from long ago, with no history at all.
type moveConflictTest struct {
	*filesTest
	age string
}

func (m *moveConflictTest) add(id string, space int64, parent, name string, isDir bool, content string) {
	m.t.Helper()
	if isDir {
		m.addNode(id, space, parent, name, true)
	} else {
		m.addFile(id, space, parent, name, content)
	}
	if m.age == "old" {
		m.exec(`UPDATE nodes SET created_at = 1, updated_at = 1 WHERE id = ?`, id)
		return
	}
	m.exec(`UPDATE nodes SET created_at = unixepoch(), updated_at = unixepoch() WHERE id = ?`, id)
	m.exec(`INSERT INTO node_events (node_id, space_id, type, at, user_id) VALUES (?, ?, 'create', unixepoch(), ?)`,
		id, space, m.alex.ID)
}

// eachAge runs fn on a new item and on an item there since long ago.
func eachAge(t *testing.T, fn func(t *testing.T, m *moveConflictTest)) {
	t.Helper()
	for _, age := range []string{"new", "old"} {
		t.Run(age, func(t *testing.T) {
			t.Parallel()
			m := &moveConflictTest{filesTest: newFilesTest(t), age: age}
			m.add("dest", m.alexSpace, "", "Dest", true, "")
			m.add("there", m.alexSpace, "dest", "a.txt", false, "there")
			m.add("there-docs", m.alexSpace, "dest", "Docs", true, "")
			m.add("there-inner", m.alexSpace, "there-docs", "inner.txt", false, "inner")
			m.add("mine", m.alexSpace, "", "a.txt", false, "mine!!")
			m.add("mine-docs", m.alexSpace, "", "Docs", true, "")
			fn(t, m)
		})
	}
}

func (m *moveConflictTest) move(id string, body map[string]any) *httptest.ResponseRecorder {
	m.t.Helper()
	return m.do(http.MethodPatch, "/api/v1/nodes/"+id, body, withCookie(m.alexC))
}

func (m *moveConflictTest) placeOf(id string) (name, parent string) {
	m.t.Helper()
	var p *string
	if err := m.db.QueryRowContext(m.t.Context(), `SELECT name, parent_id FROM nodes WHERE id = ?`, id).Scan(&name, &p); err != nil {
		m.t.Fatal(err)
	}
	if p != nil {
		parent = *p
	}
	return name, parent
}

// TestMoveConflictRefusesWithoutAChoice: without onConflict (or with
// "error"), a move onto a taken name is refused as before, and the refusal
// names the item there, file or folder.
func TestMoveConflictRefusesWithoutAChoice(t *testing.T) {
	t.Parallel()
	eachAge(t, func(t *testing.T, m *moveConflictTest) {
		before := m.snapshot()
		for _, body := range []map[string]any{{"parentId": "dest"}, {"parentId": "dest", "onConflict": "error"}} {
			d := wantError(t, m.move("mine", body), http.StatusUnprocessableEntity, "validation")
			if d.Fields["name"] != "taken" || d.Conflict == nil ||
				*d.Conflict != (conflictJSON{ID: "there", Name: "a.txt", IsDir: false, Size: 5}) {
				t.Errorf("%v: fields %v, conflict %+v; want name: taken and the 5-byte a.txt there", body, d.Fields, d.Conflict)
			}
		}
		d := wantError(t, m.move("mine-docs", map[string]any{"parentId": "dest"}), http.StatusUnprocessableEntity, "validation")
		if d.Conflict == nil || *d.Conflict != (conflictJSON{ID: "there-docs", Name: "Docs", IsDir: true}) {
			t.Errorf("folder conflict = %+v; want the folder Docs there", d.Conflict)
		}
		if got := m.snapshot(); got != before {
			t.Errorf("a refused move changed something:\n%s\n%s", before, got)
		}
		d = wantError(t, m.move("mine", map[string]any{"parentId": "dest", "onConflict": "rename"}),
			http.StatusUnprocessableEntity, "validation")
		if d.Fields["onConflict"] != "invalid" {
			t.Errorf("onConflict rename: fields %v, want onConflict: invalid", d.Fields)
		}
	})
}

// TestMoveConflictKeepBoth: "keep_both" takes "a (2).txt", then "a (3).txt".
func TestMoveConflictKeepBoth(t *testing.T) {
	t.Parallel()
	eachAge(t, func(t *testing.T, m *moveConflictTest) {
		wantStatus(t, m.move("mine", map[string]any{"parentId": "dest", "onConflict": "keep_both"}), http.StatusOK)
		if name, parent := m.placeOf("mine"); name != "a (2).txt" || parent != "dest" {
			t.Errorf("first: %q in %q, want a (2).txt in dest", name, parent)
		}
		m.add("mine2", m.alexSpace, "", "a.txt", false, "again")
		rec := m.move("mine2", map[string]any{"parentId": "dest", "onConflict": "keep_both"})
		wantStatus(t, rec, http.StatusOK)
		if got := decodeAs[nodeBody](t, rec).Node.Name; got != "a (3).txt" {
			t.Errorf("second: %q, want a (3).txt", got)
		}
		if m.deletedAt("there").Valid {
			t.Error("keep_both trashed the item there")
		}
		if n := m.count(`SELECT count(*) FROM node_events WHERE node_id = 'mine' AND type IN ('rename', 'move')`); n != 2 {
			t.Errorf("mine has %d rename and move events, want 2", n)
		}
	})
}

// TestMoveConflictReplace: "replace" trashes the file or the folder there,
// with everything under it as one batch, then moves; the history says so.
func TestMoveConflictReplace(t *testing.T) {
	t.Parallel()
	eachAge(t, func(t *testing.T, m *moveConflictTest) {
		wantStatus(t, m.move("mine", map[string]any{"parentId": "dest", "onConflict": "replace"}), http.StatusOK)
		if name, parent := m.placeOf("mine"); name != "a.txt" || parent != "dest" || m.deletedAt("mine").Valid {
			t.Errorf("moved file: %q in %q", name, parent)
		}
		if !m.deletedAt("there").Valid {
			t.Error("the file there is not in the trash")
		}
		wantStatus(t, m.move("mine-docs", map[string]any{"parentId": "dest", "onConflict": "replace"}), http.StatusOK)
		if !m.deletedAt("there-docs").Valid || !m.deletedAt("there-inner").Valid {
			t.Error("the folder there and its content are not in the trash")
		}
		if n := m.count(`SELECT count(DISTINCT trash_batch) FROM nodes WHERE id IN ('there-docs', 'there-inner')`); n != 1 {
			t.Errorf("the replaced folder went to the trash in %d batches, want 1", n)
		}
		if n := m.count(`SELECT count(*) FROM node_events WHERE node_id IN ('there', 'there-docs') AND type = 'delete' AND user_id = ?`, m.alex.ID); n != 2 {
			t.Errorf("%d delete events for the replaced items, want 2", n)
		}
		rec := m.do(http.MethodGet, "/api/v1/trash", nil, withCookie(m.alexC))
		if got := names(itemsOf(decodeAs[trashBody](t, rec))); got != "a.txt,Docs" && got != "Docs,a.txt" {
			t.Errorf("trash = %s, want a.txt and Docs", got)
		}
	})
}

func itemsOf(b trashBody) []nodeJSON {
	out := make([]nodeJSON, len(b.Items))
	for i, it := range b.Items {
		out[i] = it.nodeJSON
	}
	return out
}

// TestMoveConflictReplaceRefusals: no right to trash the item there, the
// node itself, a folder the node is in, a read-only mounted space. Nothing
// changes.
func TestMoveConflictReplaceRefusals(t *testing.T) {
	t.Parallel()
	eachAge(t, func(t *testing.T, m *moveConflictTest) {
		replace := map[string]any{"parentId": "dest", "onConflict": "replace"}
		before := m.snapshot()
		// Itself: a request that does not move cannot replace.
		d := wantError(t, m.move("mine", map[string]any{"parentId": nil, "onConflict": "replace"}),
			http.StatusUnprocessableEntity, "validation")
		if d.Fields["onConflict"] != "invalid" {
			t.Errorf("itself: fields %v", d.Fields)
		}
		wantError(t, m.move("mine", map[string]any{"name": "Docs", "onConflict": "keep_both"}),
			http.StatusUnprocessableEntity, "validation")
		// A folder it is in: Dest/Docs/Docs moved to Dest would trash itself.
		m.add("deep", m.alexSpace, "there-docs", "Docs", true, "")
		d = wantError(t, m.move("deep", replace), http.StatusUnprocessableEntity, "validation")
		if d.Fields["onConflict"] != "invalid" {
			t.Errorf("own folder: fields %v", d.Fields)
		}
		m.exec(`DELETE FROM nodes WHERE id = 'deep'`)
		m.exec(`DELETE FROM node_events WHERE node_id = 'deep'`)
		if got := m.snapshot(); got != before {
			t.Errorf("a refused replace changed something:\n%s\n%s", before, got)
		}

		// No right to trash the item there: a team space where Alex writes,
		// but only reads a closed folder of Dest.
		m.exec(`INSERT INTO spaces (id, name, type, read_only) VALUES (200, 'Team', 'managed', 0)`)
		m.exec(`INSERT INTO acl_entries (space_id, node_id, principal_type, principal_id, level) VALUES (200, NULL, 'user', ?, 'write')`, m.alex.ID)
		m.add("t-dest", 200, "", "Dest", true, "")
		m.add("t-there", 200, "t-dest", "Plans", true, "")
		m.add("t-mine", 200, "", "Plans", true, "")
		m.exec(`UPDATE nodes SET inherit_acl = 0 WHERE id = 't-there'`)
		m.exec(`INSERT INTO acl_entries (space_id, node_id, principal_type, principal_id, level) VALUES (200, 't-there', 'user', ?, 'read')`, m.alex.ID)
		before = m.snapshot()
		wantError(t, m.move("t-mine", map[string]any{"parentId": "t-dest", "onConflict": "replace"}), http.StatusForbidden, "forbidden")
		if got := m.snapshot(); got != before {
			t.Errorf("a replace without the right changed something:\n%s\n%s", before, got)
		}
		// Witness: with write on it, the same replace goes through.
		m.exec(`UPDATE acl_entries SET level = 'write' WHERE node_id = 't-there'`)
		wantStatus(t, m.move("t-mine", map[string]any{"parentId": "t-dest", "onConflict": "replace"}), http.StatusOK)

		// A read-only mounted space (the admin reads it).
		m.add("m-dest", m.mountedSpace, "", "Dest", true, "")
		m.add("m-there", m.mountedSpace, "m-dest", "x.txt", false, "x")
		m.add("m-mine", m.mountedSpace, "", "x.txt", false, "y")
		before = m.snapshot()
		rec := m.do(http.MethodPatch, "/api/v1/nodes/m-mine", map[string]any{"parentId": "m-dest", "onConflict": "replace"},
			withCookie(m.adminC))
		wantError(t, rec, http.StatusForbidden, "forbidden")
		if got := m.snapshot(); got != before {
			t.Errorf("a replace in a read-only space changed something:\n%s\n%s", before, got)
		}
	})
}

// TestMoveConflictNamesWhatTheListingShows: the refusal names the item there
// exactly when the folder's listing shows it. A hidden item (s.txt) is not
// named; an item listed without any right on it (r.txt, its inheritance
// cut) is, and "replace" still refuses to trash it. Nothing changes.
func TestMoveConflictNamesWhatTheListingShows(t *testing.T) {
	t.Parallel()
	f := newFilesTest(t)
	f.newTeamSpace()
	f.addNode("d", 200, "", "Dest", true)
	f.addFile("hid", 200, "d", "s.txt", "secret")
	f.cutInheritance("hid")
	f.exec(`UPDATE nodes SET hidden_without_access = 1 WHERE id = 'hid'`)
	f.addFile("ref", 200, "d", "r.txt", "refused")
	f.cutInheritance("ref")
	f.addFile("mine", 200, "", "s.txt", "x")
	f.addFile("mine-r", 200, "", "r.txt", "x")
	rec := f.do(http.MethodGet, "/api/v1/nodes/d/children", nil, withCookie(f.alexC))
	wantStatus(t, rec, http.StatusOK)
	if got := names(decodeAs[childrenResponse](t, rec).Children); got != "r.txt" {
		t.Fatalf("Dest lists %q, want r.txt only", got)
	}
	for _, c := range []struct {
		id   string
		want *conflictJSON
	}{
		{"mine", nil},
		{"mine-r", &conflictJSON{ID: "ref", Name: "r.txt", Size: 7}},
	} {
		move := func(body map[string]any) *httptest.ResponseRecorder {
			return f.do(http.MethodPatch, "/api/v1/nodes/"+c.id, body, withCookie(f.alexC))
		}
		d := wantError(t, move(map[string]any{"parentId": "d"}), http.StatusUnprocessableEntity, "validation")
		if (d.Conflict == nil) != (c.want == nil) || (c.want != nil && *d.Conflict != *c.want) {
			t.Errorf("%s: conflict %+v, want %+v", c.id, d.Conflict, c.want)
		}
		before := f.snapshot()
		rec := move(map[string]any{"parentId": "d", "onConflict": "replace"})
		wantError(t, rec, http.StatusForbidden, "forbidden")
		if strings.Contains(rec.Body.String(), "secret") || strings.Contains(rec.Body.String(), `"conflict"`) {
			t.Errorf("%s: replace body %s", c.id, rec.Body)
		}
		if got := f.snapshot(); got != before {
			t.Errorf("%s: a refused replace changed something", c.id)
		}
	}
}

// TestMoveConflictReplaceFolderWithClosedSub: replacing a folder trashes it
// whole, so a folder holding a subfolder hidden from the caller, or one they
// only read, is refused as DELETE refuses it. Nothing changes.
func TestMoveConflictReplaceFolderWithClosedSub(t *testing.T) {
	t.Parallel()
	for _, level := range []string{"hidden", "read"} {
		t.Run(level, func(t *testing.T) {
			t.Parallel()
			f := newFilesTest(t)
			f.newTeamSpace()
			f.addNode("d", 200, "", "Dest", true)
			f.addNode("box", 200, "d", "Box", true)
			f.addNode("sub", 200, "box", "Sub", true)
			f.cutInheritance("sub")
			if level == "hidden" {
				f.exec(`UPDATE nodes SET hidden_without_access = 1 WHERE id = 'sub'`)
			} else {
				f.grant("sub", "read")
			}
			f.addNode("mybox", 200, "", "Box", true)
			before := f.snapshot()
			wantError(t, f.do(http.MethodPatch, "/api/v1/nodes/mybox", map[string]any{"parentId": "d", "onConflict": "replace"},
				withCookie(f.alexC)), http.StatusForbidden, "forbidden")
			if got := f.snapshot(); got != before {
				t.Error("a refused replace changed something")
			}
			wantError(t, f.do(http.MethodDelete, "/api/v1/nodes/box", nil, withCookie(f.alexC)), http.StatusForbidden, "forbidden")
		})
	}
}

// TestMoveConflictReplaceID: "replace" with replaceId trashes that item;
// when another item holds the name now, 409 conflict_changed names it and
// nothing changes. replaceId without "replace" is refused.
func TestMoveConflictReplaceID(t *testing.T) {
	t.Parallel()
	eachAge(t, func(t *testing.T, m *moveConflictTest) {
		d := wantError(t, m.move("mine", map[string]any{"parentId": "dest", "onConflict": "keep_both", "replaceId": "there"}),
			http.StatusUnprocessableEntity, "validation")
		if d.Fields["replaceId"] != "invalid" {
			t.Errorf("replaceId with keep_both: fields %v", d.Fields)
		}
		// The item the question showed is renamed, another takes its name.
		m.exec(`UPDATE nodes SET name = 'b.txt' WHERE id = 'there'`)
		m.add("other", m.alexSpace, "dest", "a.txt", false, "other!!!")
		before := m.snapshot()
		d = wantError(t, m.move("mine", map[string]any{"parentId": "dest", "onConflict": "replace", "replaceId": "there"}),
			http.StatusConflict, "conflict_changed")
		if d.Conflict == nil || *d.Conflict != (conflictJSON{ID: "other", Name: "a.txt", Size: 8}) {
			t.Errorf("conflict %+v, want the 8-byte a.txt other", d.Conflict)
		}
		if got := m.snapshot(); got != before {
			t.Errorf("a changed conflict changed something:\n%s\n%s", before, got)
		}
		// Asked again with the item now there: it goes, b.txt stays.
		wantStatus(t, m.move("mine", map[string]any{"parentId": "dest", "onConflict": "replace", "replaceId": "other"}),
			http.StatusOK)
		if !m.deletedAt("other").Valid || m.deletedAt("there").Valid {
			t.Errorf("trashed: other %v, there %v; want other only", m.deletedAt("other").Valid, m.deletedAt("there").Valid)
		}
		if name, parent := m.placeOf("mine"); name != "a.txt" || parent != "dest" {
			t.Errorf("mine is %q in %q", name, parent)
		}
	})
}
