package api

import (
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/quelquun667/orrby/internal/access"
	"github.com/quelquun667/orrby/internal/db/store"
	"github.com/quelquun667/orrby/internal/storage"
)

// filesTest is a filesEnv with both people logged in.
type filesTest struct {
	*filesEnv
	adminC, alexC *http.Cookie
}

func newFilesTest(t *testing.T, opts ...func(*Options)) *filesTest {
	t.Helper()
	f := newFilesEnv(t, opts...)
	ft := &filesTest{filesEnv: f}
	ft.adminC = sessionCookieOf(t, f.login("admin", adminPassword, false))
	ft.alexC = sessionCookieOf(t, f.login("alex", userPassword, false))
	return ft
}

// addFile stores content as a blob and inserts a file node for it; it
// returns the blob key.
func (f *filesEnv) addFile(id string, space int64, parent, name, content string) string {
	f.t.Helper()
	key := uuid.NewString()
	if _, err := f.srv.storage.Put(f.t.Context(), key, strings.NewReader(content)); err != nil {
		f.t.Fatal(err)
	}
	var p any
	if parent != "" {
		p = parent
	}
	f.exec(`INSERT INTO nodes (id, space_id, parent_id, name, is_dir, size, object_key) VALUES (?, ?, ?, ?, 0, ?, ?)`,
		id, space, p, name, len(content), key)
	return key
}

func (f *filesEnv) blobGone(key string) bool {
	f.t.Helper()
	_, err := f.srv.storage.Stat(f.t.Context(), key)
	if err != nil && !errors.Is(err, storage.ErrNotFound) {
		f.t.Fatal(err)
	}
	return errors.Is(err, storage.ErrNotFound)
}

// snapshot describes every node, to check that a refused call changed
// nothing.
func (f *filesEnv) snapshot() string {
	f.t.Helper()
	var s sql.NullString
	err := f.db.QueryRowContext(f.t.Context(), `SELECT group_concat(v, '|') FROM (SELECT id || ',' || name || ',' ||
		coalesce(parent_id, '') || ',' || coalesce(deleted_at, '') AS v FROM nodes ORDER BY id)`).Scan(&s)
	if err != nil {
		f.t.Fatal(err)
	}
	return s.String + "|events=" + strconv.Itoa(f.count(`SELECT count(*) FROM node_events`))
}

func (f *filesEnv) deletedAt(id string) sql.NullInt64 {
	f.t.Helper()
	var d sql.NullInt64
	if err := f.db.QueryRowContext(f.t.Context(), `SELECT deleted_at FROM nodes WHERE id = ?`, id).Scan(&d); err != nil {
		f.t.Fatalf("deleted_at of %s: %v", id, err)
	}
	return d
}

func decodeAs[T any](t *testing.T, rec *httptest.ResponseRecorder) T {
	t.Helper()
	var v T
	if err := json.NewDecoder(rec.Body).Decode(&v); err != nil {
		t.Fatalf("decode %T: %v; body %s", v, err, rec.Body.String())
	}
	return v
}

func names(nodes []nodeJSON) string {
	out := make([]string, len(nodes))
	for i, n := range nodes {
		out[i] = n.Name
	}
	return strings.Join(out, ",")
}

func spacePath(id int64) string { return "/api/v1/spaces/" + strconv.FormatInt(id, 10) + "/children" }

func TestListSpaces(t *testing.T) {
	f := newFilesTest(t)
	f.exec(`UPDATE users SET quota_bytes = 1000 WHERE id = ?`, f.alex.ID)
	f.addFile("a", f.alexSpace, "", "a.txt", "hello")
	f.addFile("b", f.alexSpace, "", "b.txt", "trashed")
	f.exec(`UPDATE nodes SET deleted_at = 1 WHERE id = 'b'`)

	rec := f.do(http.MethodGet, "/api/v1/spaces", nil, withCookie(f.alexC))
	wantStatus(t, rec, http.StatusOK)
	got := decodeAs[SpacesBody](t, rec).Spaces
	if len(got) != 1 || got[0].ID != f.alexSpace || got[0].Kind != "personal" || got[0].Access != "full" ||
		got[0].UsedBytes == nil || *got[0].UsedBytes != 12 || got[0].QuotaBytes == nil || *got[0].QuotaBytes != 1000 {
		t.Fatalf("alex's spaces = %+v; want only their personal space, 12 bytes used of 1000", got)
	}

	// The admin sees their own space first, then the mounted one (read at
	// most, it is read-only), never alex's.
	rec = f.do(http.MethodGet, "/api/v1/spaces", nil, withCookie(f.adminC))
	got = decodeAs[SpacesBody](t, rec).Spaces
	if len(got) != 2 || got[0].ID != f.adminSpace || got[1].ID != f.mountedSpace ||
		got[1].Access != "read" || !got[1].ReadOnly || got[1].Kind != "mounted" || got[1].QuotaBytes != nil {
		t.Fatalf("admin's spaces = %+v", got)
	}
}

type SpacesBody struct {
	Spaces []spaceJSON `json:"spaces"`
}

type trashBody struct {
	Items []trashItemJSON `json:"items"`
}

func TestListChildren(t *testing.T) {
	f := newFilesTest(t)
	f.addNode("docs", f.alexSpace, "", "Docs", true)
	f.addNode("work", f.alexSpace, "docs", "Work", true)
	f.addFile("cv", f.alexSpace, "work", "cv.pdf", "pdf")
	f.addFile("zeta", f.alexSpace, "docs", "a-note.txt", "note")
	f.addNode("gone", f.alexSpace, "docs", "Gone", true)
	f.exec(`UPDATE nodes SET deleted_at = 1 WHERE id = 'gone'`)
	f.addNode("apps", f.alexSpace, "", "Apps", true)
	f.addFile("top", f.alexSpace, "", "0.txt", "x")

	rec := f.do(http.MethodGet, spacePath(f.alexSpace), nil, withCookie(f.alexC))
	wantStatus(t, rec, http.StatusOK)
	root := decodeAs[childrenResponse](t, rec)
	if names(root.Children) != "Apps,Docs,0.txt" || root.Folder != nil || len(root.Path) != 0 || root.Access != "full" {
		t.Fatalf("root = %+v; want folders first, then by name", root)
	}
	if c := root.Children[1].ChildCount; c == nil || *c != 2 {
		t.Errorf("Docs childCount = %v, want 2 (the trashed folder does not count)", c)
	}

	rec = f.do(http.MethodGet, "/api/v1/nodes/docs/children", nil, withCookie(f.alexC))
	wantStatus(t, rec, http.StatusOK)
	docs := decodeAs[childrenResponse](t, rec)
	if names(docs.Children) != "Work,a-note.txt" || docs.Folder == nil || docs.Folder.ID != "docs" ||
		len(docs.Path) != 1 || docs.Path[0].Name != "Docs" || docs.Space.ID != f.alexSpace {
		t.Fatalf("Docs = %+v", docs)
	}

	// A file, a trashed folder and an unknown id are not folders to list.
	for _, id := range []string{"cv", "gone", "nope"} {
		wantError(t, f.do(http.MethodGet, "/api/v1/nodes/"+id+"/children", nil, withCookie(f.alexC)), http.StatusNotFound, "not_found")
	}
	wantError(t, f.do(http.MethodGet, "/api/v1/spaces/abc/children", nil, withCookie(f.alexC)), http.StatusNotFound, "not_found")

	// GET /nodes/{id}: the node and the folders it is in.
	rec = f.do(http.MethodGet, "/api/v1/nodes/cv", nil, withCookie(f.alexC))
	wantStatus(t, rec, http.StatusOK)
	nr := decodeAs[nodeResponse](t, rec)
	if nr.Node.Name != "cv.pdf" || nr.Node.Size != 3 || nr.Node.ChildCount != nil || len(nr.Path) != 2 || nr.Path[1].ID != "work" {
		t.Fatalf("GET cv = %+v", nr)
	}
	wantError(t, f.do(http.MethodGet, "/api/v1/nodes/gone", nil, withCookie(f.alexC)), http.StatusNotFound, "not_found")
}

// In a shared space: nodes hidden from the caller are left out, and a
// drop-only caller cannot list.
func TestListChildrenAccess(t *testing.T) {
	f := newFilesTest(t)
	f.exec(`INSERT INTO spaces (id, name, type) VALUES (200, 'Team', 'managed')`)
	f.exec(`INSERT INTO acl_entries (space_id, node_id, principal_type, principal_id, level) VALUES (200, NULL, 'user', ?, 'read')`, f.alex.ID)
	f.addNode("pub", 200, "", "Public", true)
	f.addNode("hr", 200, "", "HR", true)
	f.addFile("pay", 200, "", "pay.csv", "1")
	f.exec(`UPDATE nodes SET hidden_without_access = 1, inherit_acl = 0 WHERE id IN ('hr', 'pay')`)

	rec := f.do(http.MethodGet, spacePath(200), nil, withCookie(f.alexC))
	wantStatus(t, rec, http.StatusOK)
	got := decodeAs[childrenResponse](t, rec)
	if names(got.Children) != "Public" || got.Access != "read" || got.Space.Kind != "shared" {
		t.Fatalf("Team for alex = %+v; want only Public", got)
	}
	for _, id := range []string{"hr", "pay"} {
		wantError(t, f.do(http.MethodGet, "/api/v1/nodes/"+id, nil, withCookie(f.alexC)), http.StatusNotFound, "not_found")
	}
	wantError(t, f.do(http.MethodGet, "/api/v1/nodes/pay/download", nil, withCookie(f.alexC)), http.StatusNotFound, "not_found")
	// Reading is not changing.
	wantError(t, f.do(http.MethodPost, "/api/v1/nodes", map[string]any{"spaceId": 200, "parentId": nil, "name": "New"},
		withCookie(f.alexC)), http.StatusForbidden, "forbidden")
	wantError(t, f.do(http.MethodDelete, "/api/v1/nodes/pub", nil, withCookie(f.alexC)), http.StatusForbidden, "forbidden")

	// A reader does not see the space's trash.
	f.addNode("bin", 200, "", "Bin", true)
	f.exec(`UPDATE nodes SET deleted_at = 1 WHERE id = 'bin'`)
	rec = f.do(http.MethodGet, "/api/v1/trash", nil, withCookie(f.alexC))
	if items := decodeAs[trashBody](t, rec).Items; len(items) != 0 {
		t.Errorf("alex's trash = %+v, want empty", items)
	}
	wantError(t, f.do(http.MethodPost, "/api/v1/nodes/bin/restore", nil, withCookie(f.alexC)), http.StatusNotFound, "not_found")
	wantError(t, f.do(http.MethodDelete, "/api/v1/trash/bin", nil, withCookie(f.alexC)), http.StatusNotFound, "not_found")
	wantStatus(t, f.do(http.MethodDelete, "/api/v1/trash", nil, withCookie(f.alexC)), http.StatusNoContent)
	if f.count(`SELECT count(*) FROM nodes WHERE id = 'bin'`) != 1 {
		t.Error("a reader emptied the space's trash")
	}

	f.exec(`UPDATE acl_entries SET level = 'drop' WHERE space_id = 200`)
	// The space stays visible; its nodes, below read, are unknown by id to
	// every route.
	wantError(t, f.do(http.MethodGet, spacePath(200), nil, withCookie(f.alexC)), http.StatusForbidden, "forbidden")
	f.addFile("note", 200, "", "note.txt", "n")
	for _, c := range []struct {
		method, path string
		body         any
	}{
		{http.MethodGet, "/api/v1/nodes/pub/children", nil},
		{http.MethodGet, "/api/v1/nodes/pub", nil},
		{http.MethodPatch, "/api/v1/nodes/pub", map[string]any{"name": "X"}},
		{http.MethodDelete, "/api/v1/nodes/pub", nil},
		{http.MethodGet, "/api/v1/nodes/note/download", nil},
	} {
		wantError(t, f.do(c.method, c.path, c.body, withCookie(f.alexC)), http.StatusNotFound, "not_found")
	}
}

// Every route, called by someone else on alex's ids, answers 404 and changes
// nothing; the admin is no exception for a personal space.
func TestFilesOtherUsersNotFound(t *testing.T) {
	f := newFilesTest(t)
	f.addNode("docs", f.alexSpace, "", "Docs", true)
	key := f.addFile("cv", f.alexSpace, "docs", "cv.pdf", "pdf")
	f.addNode("old", f.alexSpace, "", "Old", true)
	f.exec(`UPDATE nodes SET deleted_at = 1 WHERE id = 'old'`)
	f.addNode("mine", f.adminSpace, "", "Mine", true)
	before := f.snapshot()

	for _, c := range []struct {
		method, path string
		body         any
	}{
		{http.MethodGet, spacePath(f.alexSpace), nil},
		{http.MethodGet, "/api/v1/nodes/docs", nil},
		{http.MethodGet, "/api/v1/nodes/cv", nil},
		{http.MethodGet, "/api/v1/nodes/docs/children", nil},
		{http.MethodPost, "/api/v1/nodes", map[string]any{"spaceId": f.alexSpace, "parentId": nil, "name": "X"}},
		{http.MethodPost, "/api/v1/nodes", map[string]any{"spaceId": f.alexSpace, "parentId": "docs", "name": "X"}},
		{http.MethodPatch, "/api/v1/nodes/docs", map[string]any{"name": "X"}},
		{http.MethodPatch, "/api/v1/nodes/cv", map[string]any{"parentId": nil}},
		{http.MethodDelete, "/api/v1/nodes/docs", nil},
		{http.MethodDelete, "/api/v1/nodes/cv", nil},
		{http.MethodPost, "/api/v1/nodes/old/restore", nil},
		{http.MethodDelete, "/api/v1/trash/old", nil},
		{http.MethodGet, "/api/v1/nodes/cv/download", nil},
	} {
		t.Run(c.method+" "+c.path, func(t *testing.T) {
			wantError(t, f.do(c.method, c.path, c.body, withCookie(f.adminC)), http.StatusNotFound, "not_found")
		})
	}
	// Moving one's own folder into someone else's: the target is invalid.
	rec := f.do(http.MethodPatch, "/api/v1/nodes/mine", map[string]any{"parentId": "docs"}, withCookie(f.adminC))
	if d := wantError(t, rec, http.StatusUnprocessableEntity, "validation"); d.Fields["parentId"] != "invalid" {
		t.Errorf("fields = %v, want parentId: invalid", d.Fields)
	}
	// The admin's trash shows and empties nothing of alex's.
	rec = f.do(http.MethodGet, "/api/v1/trash", nil, withCookie(f.adminC))
	if items := decodeAs[trashBody](t, rec).Items; len(items) != 0 {
		t.Errorf("admin's trash = %+v, want empty", items)
	}
	wantStatus(t, f.do(http.MethodDelete, "/api/v1/trash", nil, withCookie(f.adminC)), http.StatusNoContent)

	if after := f.snapshot(); after != before {
		t.Errorf("nodes changed:\nbefore %s\nafter  %s", before, after)
	}
	if f.blobGone(key) {
		t.Error("alex's blob was deleted")
	}
	// And alex cannot reach the admin's folder either.
	wantError(t, f.do(http.MethodGet, "/api/v1/nodes/mine", nil, withCookie(f.alexC)), http.StatusNotFound, "not_found")
}

func TestCreateFolder(t *testing.T) {
	f := newFilesTest(t)
	f.addNode("docs", f.alexSpace, "", "Docs", true)
	create := func(body map[string]any) *httptest.ResponseRecorder {
		return f.do(http.MethodPost, "/api/v1/nodes", body, withCookie(f.alexC))
	}

	rec := create(map[string]any{"spaceId": f.alexSpace, "parentId": "docs", "name": "Photos"})
	wantStatus(t, rec, http.StatusCreated)
	n := decodeAs[nodeBody](t, rec).Node
	if n.Name != "Photos" || !n.IsDir || n.ParentID == nil || *n.ParentID != "docs" || n.ChildCount == nil || *n.ChildCount != 0 {
		t.Fatalf("created %+v", n)
	}
	for _, c := range []struct {
		body  map[string]any
		field string
		code  string
	}{
		{map[string]any{"spaceId": f.alexSpace, "parentId": "docs", "name": "Photos"}, "name", "taken"},
		{map[string]any{"spaceId": f.alexSpace, "parentId": "docs", "name": "Photos", "onConflict": "error"}, "name", "taken"},
		{map[string]any{"spaceId": f.alexSpace, "parentId": nil, "name": "a/b"}, "name", "invalid"},
		{map[string]any{"spaceId": f.alexSpace, "parentId": nil, "name": ""}, "name", "required"},
		{map[string]any{"spaceId": f.alexSpace, "parentId": nil, "name": "Ok", "onConflict": "merge"}, "onConflict", "invalid"},
	} {
		d := wantError(t, create(c.body), http.StatusUnprocessableEntity, "validation")
		if d.Fields[c.field] != c.code {
			t.Errorf("%v: fields = %v, want %s: %s", c.body, d.Fields, c.field, c.code)
		}
	}
	rec = create(map[string]any{"spaceId": f.alexSpace, "parentId": "docs", "name": "Photos", "onConflict": "rename"})
	wantStatus(t, rec, http.StatusCreated)
	if n := decodeAs[nodeBody](t, rec).Node; n.Name != "Photos (2)" {
		t.Errorf("renamed to %q, want Photos (2)", n.Name)
	}
	rec = create(map[string]any{"spaceId": f.alexSpace, "parentId": nil, "name": "Root"})
	wantStatus(t, rec, http.StatusCreated)
	if n := decodeAs[nodeBody](t, rec).Node; n.ParentID != nil {
		t.Errorf("parentId = %v, want null", *n.ParentID)
	}
	// Unknown folders and spaces are 404.
	wantError(t, create(map[string]any{"spaceId": f.alexSpace, "parentId": "nope", "name": "X"}), http.StatusNotFound, "not_found")
	wantError(t, create(map[string]any{"spaceId": 999, "parentId": nil, "name": "X"}), http.StatusNotFound, "not_found")
}

func TestUpdateNode(t *testing.T) {
	f := newFilesTest(t)
	f.addNode("docs", f.alexSpace, "", "Docs", true)
	f.addNode("work", f.alexSpace, "docs", "Work", true)
	f.addNode("deep", f.alexSpace, "work", "Deep", true)
	f.addFile("cv", f.alexSpace, "docs", "cv.pdf", "pdf")
	f.addFile("cv2", f.alexSpace, "work", "cv.pdf", "pdf")
	f.addFile("note", f.alexSpace, "", "note.txt", "n")
	f.addNode("other", f.adminSpace, "", "Other", true)
	f.addNode("trashed", f.alexSpace, "", "Trashed", true)
	f.exec(`UPDATE nodes SET deleted_at = 1 WHERE id = 'trashed'`)
	patch := func(id string, body any) *httptest.ResponseRecorder {
		return f.do(http.MethodPatch, "/api/v1/nodes/"+id, body, withCookie(f.alexC))
	}
	wantField := func(rec *httptest.ResponseRecorder, field, code string) {
		t.Helper()
		if d := wantError(t, rec, http.StatusUnprocessableEntity, "validation"); d.Fields[field] != code {
			t.Errorf("fields = %v, want %s: %s", d.Fields, field, code)
		}
	}

	before := f.snapshot()
	wantField(patch("docs", map[string]any{"parentId": "docs"}), "parentId", "invalid")
	wantField(patch("docs", map[string]any{"parentId": "work"}), "parentId", "invalid")
	wantField(patch("docs", map[string]any{"parentId": "deep"}), "parentId", "invalid")
	wantField(patch("work", map[string]any{"parentId": "cv"}), "parentId", "invalid")
	wantField(patch("work", map[string]any{"parentId": "trashed"}), "parentId", "invalid")
	wantField(patch("work", map[string]any{"parentId": "other"}), "parentId", "invalid")
	wantField(patch("work", map[string]any{"parentId": "nope"}), "parentId", "invalid")
	wantField(patch("cv", map[string]any{"name": "cv.pdf", "parentId": "work"}), "name", "taken") // move onto a used name
	wantField(patch("cv", map[string]any{"name": "Work"}), "name", "taken")                       // rename onto a used name
	wantField(patch("cv", map[string]any{"name": "a/b"}), "name", "invalid")
	if after := f.snapshot(); after != before {
		t.Fatalf("refused updates changed nodes:\nbefore %s\nafter  %s", before, after)
	}

	// Rename and move at once, then to the root.
	rec := patch("cv", map[string]any{"name": "resume.pdf", "parentId": "deep"})
	wantStatus(t, rec, http.StatusOK)
	n := decodeAs[nodeBody](t, rec).Node
	if n.Name != "resume.pdf" || n.ParentID == nil || *n.ParentID != "deep" {
		t.Fatalf("updated = %+v", n)
	}
	if c := f.count(`SELECT count(*) FROM node_events WHERE node_id = 'cv' AND ((type = 'rename' AND old_name = 'cv.pdf') OR (type = 'move' AND old_parent_id = 'docs'))`); c != 2 {
		t.Errorf("%d rename and move events, want 2", c)
	}
	rec = patch("work", map[string]any{"parentId": nil})
	wantStatus(t, rec, http.StatusOK)
	if n := decodeAs[nodeBody](t, rec).Node; n.ParentID != nil || n.ChildCount == nil || *n.ChildCount != 2 {
		t.Fatalf("moved to the root = %+v", n)
	}
	// A note at the root moves under Docs; leaving the name out keeps it.
	rec = patch("note", map[string]any{"parentId": "docs"})
	wantStatus(t, rec, http.StatusOK)
	if n := decodeAs[nodeBody](t, rec).Node; n.Name != "note.txt" || *n.ParentID != "docs" {
		t.Fatalf("moved note = %+v", n)
	}
	// Renaming to the same name changes nothing.
	wantStatus(t, patch("note", map[string]any{"name": "note.txt"}), http.StatusOK)
}

func TestTrashAndRestore(t *testing.T) {
	f := newFilesTest(t)
	f.addNode("a", f.alexSpace, "", "A", true)
	f.addNode("b", f.alexSpace, "a", "B", true)
	f.addFile("b1", f.alexSpace, "b", "b1.txt", "1")
	f.addFile("a1", f.alexSpace, "a", "a1.txt", "2")
	trash := func(id string) {
		t.Helper()
		wantStatus(t, f.do(http.MethodDelete, "/api/v1/nodes/"+id, nil, withCookie(f.alexC)), http.StatusNoContent)
	}
	listTrash := func() []trashItemJSON {
		t.Helper()
		rec := f.do(http.MethodGet, "/api/v1/trash", nil, withCookie(f.alexC))
		wantStatus(t, rec, http.StatusOK)
		return decodeAs[trashBody](t, rec).Items
	}
	restore := func(id string) *httptest.ResponseRecorder {
		return f.do(http.MethodPost, "/api/v1/nodes/"+id+"/restore", nil, withCookie(f.alexC))
	}

	// B goes to the trash on its own, then A a minute later.
	trash("b")
	tb := f.clock.Unix()
	f.clock = f.clock.Add(time.Minute)
	trash("a")
	ta := f.clock.Unix()
	if f.deletedAt("b1").Int64 != tb || f.deletedAt("a1").Int64 != ta || f.deletedAt("a").Int64 != ta {
		t.Fatal("B's content should keep B's stamp, A's content A's")
	}
	if items := listTrash(); len(items) != 1 || items[0].ID != "a" || items[0].ChildCount == nil || *items[0].ChildCount != 1 {
		t.Fatalf("trash = %+v, want only A, with one item trashed with it", items)
	}
	// B is inside a trashed folder: not an item of its own.
	wantError(t, restore("b"), http.StatusNotFound, "not_found")
	wantError(t, f.do(http.MethodDelete, "/api/v1/trash/b", nil, withCookie(f.alexC)), http.StatusNotFound, "not_found")
	// A live node is not in the trash.
	f.addNode("live", f.alexSpace, "", "Live", true)
	wantError(t, restore("live"), http.StatusNotFound, "not_found")
	// A new folder takes A's name meanwhile.
	f.addNode("a-new", f.alexSpace, "", "A", true)

	rec := restore("a")
	wantStatus(t, rec, http.StatusOK)
	n := decodeAs[nodeBody](t, rec).Node
	if n.Name != "A (2)" || n.ParentID != nil || n.ChildCount == nil || *n.ChildCount != 1 {
		t.Fatalf("restored = %+v; want A (2) with a1.txt", n)
	}
	if f.deletedAt("a1").Valid || !f.deletedAt("b").Valid || !f.deletedAt("b1").Valid {
		t.Error("restoring A should bring back a1.txt only")
	}
	items := listTrash()
	if len(items) != 1 || items[0].ID != "b" || len(items[0].Path) != 1 || items[0].Path[0].Name != "A (2)" ||
		items[0].SpaceName != "alex" || items[0].SpaceKind != "personal" || items[0].DeletedAt != isoTime(tb) {
		t.Fatalf("trash after restore = %+v; want B, in A (2)", items)
	}
	if c := f.count(`SELECT count(*) FROM node_events WHERE node_id = 'a' AND type = 'restore' AND old_name = 'A'`); c != 1 {
		t.Errorf("%d restore events, want 1", c)
	}
	// B then comes back into A (2).
	wantStatus(t, restore("b"), http.StatusOK)
	if f.deletedAt("b1").Valid {
		t.Error("b1.txt should be back with B")
	}

	// A child trashed with its folder, then the folder deleted for good:
	// the child is gone with it.
	trash("b")
	f.clock = f.clock.Add(time.Minute)
	trash("a")
	wantStatus(t, f.do(http.MethodDelete, "/api/v1/trash/a", nil, withCookie(f.alexC)), http.StatusNoContent)
	wantError(t, restore("b"), http.StatusNotFound, "not_found")
	if c := f.count(`SELECT count(*) FROM nodes WHERE id IN ('a', 'b', 'a1', 'b1')`); c != 0 {
		t.Errorf("%d rows left after deleting A for good, want 0", c)
	}
	if len(listTrash()) != 0 {
		t.Error("trash not empty")
	}
}

func TestDeleteForeverAndEmptyTrash(t *testing.T) {
	f := newFilesTest(t)
	f.addNode("dir", f.alexSpace, "", "Dir", true)
	k1 := f.addFile("f1", f.alexSpace, "dir", "1.txt", "one")
	k2 := f.addFile("f2", f.alexSpace, "", "2.txt", "two")
	k3 := f.addFile("f3", f.alexSpace, "", "3.txt", "three")
	kAdmin := f.addFile("fa", f.adminSpace, "", "admin.txt", "admin")
	for _, c := range []struct {
		id     string
		cookie *http.Cookie
	}{{"dir", f.alexC}, {"f2", f.alexC}, {"f3", f.alexC}, {"fa", f.adminC}} {
		wantStatus(t, f.do(http.MethodDelete, "/api/v1/nodes/"+c.id, nil, withCookie(c.cookie)), http.StatusNoContent)
	}

	wantStatus(t, f.do(http.MethodDelete, "/api/v1/trash/f3", nil, withCookie(f.alexC)), http.StatusNoContent)
	if !f.blobGone(k3) || f.count(`SELECT count(*) FROM nodes WHERE id = 'f3'`) != 0 {
		t.Fatal("3.txt should be gone with its blob")
	}
	if f.blobGone(k1) || f.blobGone(k2) {
		t.Fatal("other blobs deleted")
	}

	wantStatus(t, f.do(http.MethodDelete, "/api/v1/trash", nil, withCookie(f.alexC)), http.StatusNoContent)
	if c := f.count(`SELECT count(*) FROM nodes WHERE space_id = ?`, f.alexSpace); c != 0 {
		t.Errorf("%d nodes left in alex's space, want 0", c)
	}
	if c := f.count(`SELECT count(*) FROM node_events WHERE space_id = ?`, f.alexSpace); c != 0 {
		t.Errorf("%d events left in alex's space, want 0", c)
	}
	if !f.blobGone(k1) || !f.blobGone(k2) {
		t.Error("alex's blobs should be deleted")
	}
	if f.blobGone(kAdmin) || !f.deletedAt("fa").Valid {
		t.Error("the admin's trash should be left alone")
	}
	// The space's used bytes drop.
	rec := f.do(http.MethodGet, "/api/v1/spaces", nil, withCookie(f.alexC))
	if sp := decodeAs[SpacesBody](t, rec).Spaces; sp[0].UsedBytes == nil || *sp[0].UsedBytes != 0 {
		t.Errorf("usedBytes = %v, want 0", sp[0].UsedBytes)
	}
}

func TestDownload(t *testing.T) {
	f := newFilesTest(t)
	content := "0123456789"
	f.addFile("doc", f.alexSpace, "", "Résumé \"final\".txt", content)
	f.addNode("dir", f.alexSpace, "", "Dir", true)
	f.exec(`INSERT INTO nodes (id, space_id, name, is_dir) VALUES ('nokey', ?, 'mounted.txt', 0)`, f.alexSpace)

	rec := f.do(http.MethodGet, "/api/v1/nodes/doc/download", nil, withCookie(f.alexC))
	wantStatus(t, rec, http.StatusOK)
	if rec.Body.String() != content {
		t.Errorf("body = %q", rec.Body.String())
	}
	h := rec.Header()
	for k, want := range map[string]string{
		"Content-Type":            "application/octet-stream",
		"Content-Disposition":     `attachment; filename="R_sum_ _final_.txt"; filename*=UTF-8''R%C3%A9sum%C3%A9%20%22final%22.txt`,
		"X-Content-Type-Options":  "nosniff",
		"Content-Security-Policy": "sandbox",
		"Accept-Ranges":           "bytes",
		"Content-Length":          "10",
	} {
		if got := h.Get(k); got != want {
			t.Errorf("%s = %q, want %q", k, got, want)
		}
	}

	rec = f.do(http.MethodGet, "/api/v1/nodes/doc/download", nil, withCookie(f.alexC), withHeader("Range", "bytes=2-5"))
	wantStatus(t, rec, http.StatusPartialContent)
	if rec.Body.String() != "2345" || rec.Header().Get("Content-Range") != "bytes 2-5/10" {
		t.Errorf("range: body %q, Content-Range %q", rec.Body.String(), rec.Header().Get("Content-Range"))
	}
	// Several ranges would be multipart/byteranges, which the sandboxed
	// octet-stream answer does not want: the whole file comes instead.
	rec = f.do(http.MethodGet, "/api/v1/nodes/doc/download", nil, withCookie(f.alexC), withHeader("Range", "bytes=0-1,4-5"))
	wantStatus(t, rec, http.StatusOK)
	if rec.Body.String() != content || rec.Header().Get("Content-Type") != "application/octet-stream" {
		t.Errorf("several ranges: body %q, Content-Type %q", rec.Body.String(), rec.Header().Get("Content-Type"))
	}

	wantError(t, f.do(http.MethodGet, "/api/v1/nodes/dir/download", nil, withCookie(f.alexC)), http.StatusNotFound, "not_found")
	wantError(t, f.do(http.MethodGet, "/api/v1/nodes/nokey/download", nil, withCookie(f.alexC)), http.StatusNotImplemented, "not_implemented")
	f.exec(`UPDATE nodes SET deleted_at = 1 WHERE id = 'doc'`)
	wantError(t, f.do(http.MethodGet, "/api/v1/nodes/doc/download", nil, withCookie(f.alexC)), http.StatusNotFound, "not_found")
	// Without a session.
	wantError(t, f.do(http.MethodGet, "/api/v1/nodes/doc/download", nil), http.StatusUnauthorized, "unauthenticated")
}

// A read-only space lists, and refuses every change with 403.
func TestReadOnlySpace(t *testing.T) {
	f := newFilesTest(t)
	f.addNode("m1", f.mountedSpace, "", "Movies", true)
	f.addNode("m2", f.mountedSpace, "m1", "Old", true)
	before := f.snapshot()

	rec := f.do(http.MethodGet, spacePath(f.mountedSpace), nil, withCookie(f.adminC))
	wantStatus(t, rec, http.StatusOK)
	if got := decodeAs[childrenResponse](t, rec); names(got.Children) != "Movies" || got.Access != "read" {
		t.Fatalf("mounted root = %+v", got)
	}
	for _, c := range []struct {
		method, path string
		body         any
	}{
		{http.MethodPost, "/api/v1/nodes", map[string]any{"spaceId": f.mountedSpace, "parentId": nil, "name": "New"}},
		{http.MethodPost, "/api/v1/nodes", map[string]any{"spaceId": f.mountedSpace, "parentId": "m1", "name": "New"}},
		{http.MethodPatch, "/api/v1/nodes/m1", map[string]any{"name": "Films"}},
		{http.MethodPatch, "/api/v1/nodes/m2", map[string]any{"parentId": nil}},
		{http.MethodDelete, "/api/v1/nodes/m2", nil},
	} {
		wantError(t, f.do(c.method, c.path, c.body, withCookie(f.adminC)), http.StatusForbidden, "forbidden")
	}
	if after := f.snapshot(); after != before {
		t.Errorf("read-only space changed:\nbefore %s\nafter  %s", before, after)
	}
}

func TestPurgeTrash(t *testing.T) {
	f := newFilesTest(t)
	f.addNode("old", f.alexSpace, "", "Old", true)
	kOld := f.addFile("o1", f.alexSpace, "old", "o.txt", "old")
	kNew := f.addFile("n1", f.alexSpace, "", "n.txt", "new")
	kLive := f.addFile("l1", f.adminSpace, "", "l.txt", "live")
	// A folder trashed recently holds a file trashed long ago on its own.
	f.addNode("recent", f.adminSpace, "", "Recent", true)
	kInner := f.addFile("inner", f.adminSpace, "recent", "inner.txt", "inner")

	del := func(id string, c *http.Cookie) {
		wantStatus(t, f.do(http.MethodDelete, "/api/v1/nodes/"+id, nil, withCookie(c)), http.StatusNoContent)
	}
	del("old", f.alexC)
	del("inner", f.adminC)
	f.clock = f.clock.Add(29 * 24 * time.Hour)
	// The sessions expired meanwhile.
	f.alexC = sessionCookieOf(t, f.login("alex", userPassword, false))
	f.adminC = sessionCookieOf(t, f.login("admin", adminPassword, false))
	del("n1", f.alexC)
	del("recent", f.adminC)
	f.clock = f.clock.Add(2 * 24 * time.Hour)

	f.srv.PurgeTrash(t.Context(), 30*24*time.Hour)
	if c := f.count(`SELECT count(*) FROM nodes WHERE id IN ('old', 'o1', 'inner')`); c != 0 {
		t.Errorf("%d old trashed nodes left, want 0", c)
	}
	if !f.blobGone(kOld) || !f.blobGone(kInner) {
		t.Error("old blobs should be deleted")
	}
	if f.blobGone(kNew) || f.blobGone(kLive) || f.count(`SELECT count(*) FROM nodes WHERE id IN ('n1', 'l1', 'recent')`) != 3 {
		t.Error("recent trash and live files should stay")
	}
}

// ---- The pure decisions ----

func TestCheckMoveTarget(t *testing.T) {
	n := store.Node{ID: "n"}
	path := func(ids ...string) []store.Node {
		out := make([]store.Node, len(ids))
		for i, id := range ids {
			out[i] = store.Node{ID: id}
		}
		return out
	}
	for _, c := range []struct {
		path []store.Node
		ok   bool
	}{
		{nil, true},                  // the space root
		{path("a", "b"), true},       // elsewhere
		{path("n"), false},           // itself
		{path("a", "n", "c"), false}, // one of its subfolders
	} {
		if err := checkMoveTarget(n, c.path); (err == nil) != c.ok {
			t.Errorf("checkMoveTarget(%v) = %v, want ok %v", c.path, err, c.ok)
		}
	}
}

func TestCanChange(t *testing.T) {
	managed := store.Space{Type: "managed"}
	mounted := store.Space{Type: "mounted"}
	readOnly := store.Space{Type: "mounted", ReadOnly: true}
	for _, c := range []struct {
		sp    store.Space
		level access.Level
		want  error
	}{
		{managed, access.Write, nil},
		{managed, access.Full, nil},
		{managed, access.Read, errForbidden},
		{managed, access.Drop, errForbidden},
		{readOnly, access.Full, errForbidden},
		{mounted, access.Write, nil}, // phase 3bis: mounted spaces are writable (was the contract stub's 501)
		{mounted, access.Read, errForbidden},
	} {
		if got := canChange(c.sp, c.level); got != c.want { //nolint:errorlint // sentinel identity
			t.Errorf("canChange(%+v, %v) = %v, want %v", c.sp, c.level, got, c.want)
		}
	}
}

func TestTrashDecisions(t *testing.T) {
	live := store.Node{ID: "p"}
	trashed := store.Node{ID: "p", DeletedAt: sql.NullInt64{Int64: 5, Valid: true}}
	item := store.Node{DeletedAt: sql.NullInt64{Int64: 5, Valid: true}}
	if !isTopLevelTrash(item, nil) || !isTopLevelTrash(item, &live) || isTopLevelTrash(item, &trashed) || isTopLevelTrash(live, nil) {
		t.Error("isTopLevelTrash: want trashed nodes at the root or in a live folder only")
	}
	if restoreTarget(nil) != "" || restoreTarget(&live) != "p" || restoreTarget(&trashed) != "" {
		t.Error("restoreTarget: want the live parent, else the root")
	}
}

func TestCheckDownload(t *testing.T) {
	file := store.Node{ObjectKey: sql.NullString{String: "k", Valid: true}}
	for _, c := range []struct {
		na   nodeAccess
		want error
	}{
		{nodeAccess{Node: file, Level: access.Read}, nil},
		{nodeAccess{Node: file, Level: access.Drop}, errForbidden},
		{nodeAccess{Node: store.Node{IsDir: true}, Level: access.Full}, errNodeNotFound},
		{nodeAccess{Node: store.Node{}, Level: access.Read}, errNotImplemented},
	} {
		if got := checkDownload(c.na); got != c.want { //nolint:errorlint // sentinel identity
			t.Errorf("checkDownload(%+v) = %v, want %v", c.na, got, c.want)
		}
	}
}

func TestVisibleNode(t *testing.T) {
	shared := store.Space{Type: "managed"}
	p := access.Person{UserID: 7}
	hidden := access.Chain{{HiddenWithoutAccess: true}, {}}
	granted := access.Chain{{HiddenWithoutAccess: true, Entries: []access.Entry{{Type: access.User, ID: 7, Level: access.Read}}}, {}}
	if visibleNode(p, shared, hidden, access.Read) || !visibleNode(p, shared, granted, access.Read) {
		t.Error("a hidden node needs some access")
	}
	if visibleNode(p, shared, access.Chain{{}, {}}, access.None) {
		t.Error("no access at all is not visible")
	}
	if visibleNode(p, shared, access.Chain{{}, {}}, access.Drop) {
		t.Error("below read, a node is unknown by id")
	}
	if got := levelIn(access.Person{UserID: 1, IsAdmin: true}, store.Space{Type: "mounted", ReadOnly: true}, access.Chain{{}}); got != access.Read {
		t.Errorf("levelIn(admin, read-only) = %v, want read", got)
	}
}

func TestOrderSpaces(t *testing.T) {
	own := sql.NullInt64{Int64: 7, Valid: true}
	other := sql.NullInt64{Int64: 8, Valid: true}
	got := orderSpaces([]store.Space{
		{ID: 1, Type: "managed"}, {ID: 2, Type: "managed", OwnerID: other}, {ID: 3, Type: "managed", OwnerID: own}, {ID: 4, Type: "mounted"},
	}, 7)
	var ids []int64
	for _, sp := range got {
		ids = append(ids, sp.ID)
	}
	if want := []int64{3, 1, 2, 4}; !slicesEqual(ids, want) {
		t.Errorf("orderSpaces = %v, want %v", ids, want)
	}
}

func slicesEqual(a, b []int64) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func TestContentDisposition(t *testing.T) {
	for name, want := range map[string]string{
		"report.pdf":   `attachment; filename="report.pdf"; filename*=UTF-8''report.pdf`,
		"été 100%.txt": `attachment; filename="_t_ 100_.txt"; filename*=UTF-8''%C3%A9t%C3%A9%20100%25.txt`,
		`a\b;c.txt`:    `attachment; filename="a_b;c.txt"; filename*=UTF-8''a%5Cb%3Bc.txt`,
	} {
		if got := contentDisposition(name); got != want {
			t.Errorf("contentDisposition(%q) = %s, want %s", name, got, want)
		}
	}
}

func TestDownloadDeadline(t *testing.T) {
	now := time.Unix(1000, 0)
	if got := downloadDeadline(now, 0); !got.Equal(now.Add(time.Minute)) {
		t.Errorf("empty file: %v", got)
	}
	if got := downloadDeadline(now, 64<<20); !got.Equal(now.Add(time.Minute + 1024*time.Second)) {
		t.Errorf("64 MiB: %v", got)
	}
	if got := downloadDeadline(now, 1<<62); !got.Equal(now.Add(time.Minute + 7*24*time.Hour)) {
		t.Errorf("huge: %v", got)
	}
}
