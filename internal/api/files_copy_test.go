package api

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/quelquun667/orrby/internal/storage"
)

type copyTest struct{ *filesTest }

func newCopyTest(t *testing.T, opts ...func(*Options)) *copyTest {
	return &copyTest{newFilesTest(t, opts...)}
}

func (c *copyTest) post(cookie *http.Cookie, body map[string]any) *httptest.ResponseRecorder {
	c.t.Helper()
	return c.do(http.MethodPost, "/api/v1/nodes/copy", body, withCookie(cookie))
}

func (c *copyTest) n(q string, args ...any) int {
	c.t.Helper()
	var n int
	if err := c.db.QueryRowContext(c.t.Context(), q, args...).Scan(&n); err != nil {
		c.t.Fatal(err)
	}
	return n
}

// liveNamed is the ids of the live nodes named name in parent ("" the root of space).
func (c *copyTest) liveNamed(space int64, parent, name string) []string {
	c.t.Helper()
	rows, err := c.db.QueryContext(c.t.Context(), `SELECT id FROM nodes WHERE space_id = ? AND coalesce(parent_id, '') = ?
		AND name = ? AND deleted_at IS NULL`, space, parent, name)
	if err != nil {
		c.t.Fatal(err)
	}
	defer func() { _ = rows.Close() }()
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			c.t.Fatal(err)
		}
		ids = append(ids, id)
	}
	return ids
}

// content reads the content of the live file named name in parent.
func (c *copyTest) content(space int64, parent, name string) string {
	c.t.Helper()
	ids := c.liveNamed(space, parent, name)
	if len(ids) != 1 {
		c.t.Fatalf("%d live %q in %q", len(ids), name, parent)
	}
	var key string
	if err := c.db.QueryRowContext(c.t.Context(), `SELECT object_key FROM nodes WHERE id = ?`, ids[0]).Scan(&key); err != nil {
		c.t.Fatal(err)
	}
	rc, err := c.srv.currentStorage().Open(c.t.Context(), key)
	if err != nil {
		c.t.Fatal(err)
	}
	defer func() { _ = rc.Close() }()
	b, err := io.ReadAll(rc)
	if err != nil {
		c.t.Fatal(err)
	}
	return string(b)
}

type copyErrBody struct {
	Error struct {
		Code      string            `json:"code"`
		Fields    map[string]string `json:"fields"`
		Conflicts []json.RawMessage `json:"conflicts"`
		Limit     int               `json:"limit"`
	} `json:"error"`
}

// withCopyHook sets copyBeforeCommit for the test.
func withCopyHook(t *testing.T, fn func(ctx context.Context, done int)) {
	t.Helper()
	copyBeforeCommit = fn
	t.Cleanup(func() { copyBeforeCommit = nil })
}

func ptr(s string) *string { return &s }

// Every refusal of the route, in its order: one case per line of R1, and
// the order where two refusals meet.
func TestCopyChecksInOrder(t *testing.T) {
	c := newCopyTest(t)
	a := c.alexSpace
	c.addNode("docs", a, "", "Docs", true)
	c.addNode("work", a, "docs", "Work", true)
	c.addNode("deep", a, "work", "Deep", true)
	c.addFile("da", a, "docs", "a.txt", "docs-a")
	c.addFile("ra", a, "", "a.txt", "root-a")
	c.addFile("b", a, "", "b.txt", "bbb")
	c.addNode("gone", a, "", "Gone", true)
	c.exec(`UPDATE nodes SET deleted_at = 1 WHERE id = 'gone'`)
	c.addNode("x", a, "", "X", true)
	c.addNode("x2", a, "x", "X", true)
	c.addNode("secret", c.adminSpace, "", "Secret", true)
	c.newTeamSpace()
	c.addNode("tl", 200, "", "Drop box", true)
	c.cutInheritance("tl")
	c.grant("tl", "drop")
	c.addNode("tro", 200, "", "ReadOnly", true)
	c.cutInheritance("tro")
	c.grant("tro", "read")
	c.addNode("tdest", 200, "", "Dest", true)
	c.addNode("hid", 200, "tdest", "a.txt", true)
	c.exec(`UPDATE nodes SET inherit_acl = 0, hidden_without_access = 1 WHERE id = 'hid'`)
	c.exec(`INSERT INTO spaces (id, name, type, root_path, read_only) VALUES (101, 'Disk', 'mounted', '/mnt/disk', 0)`)
	c.addNode("m1", 101, "", "m.txt", false)
	c.addFile("adm", c.adminSpace, "", "adm.txt", "admin")
	ids81 := make([]string, 81)
	for i := range ids81 {
		ids81[i] = fmt.Sprintf("id%d", i)
	}
	for _, tc := range []struct {
		name   string
		admin  bool
		body   map[string]any
		status int
		code   string
		field  string // fields key=value
	}{
		{"no ids", false, map[string]any{"ids": []string{}, "spaceId": a}, 400, "bad_request", ""},
		{"81 ids", false, map[string]any{"ids": ids81, "spaceId": a}, 400, "bad_request", ""},
		{"an id twice", false, map[string]any{"ids": []string{"b", "b"}, "spaceId": a}, 400, "bad_request", ""},
		{"an unknown field", false, map[string]any{"ids": []string{"b"}, "spaceId": a, "mode": 1}, 400, "bad_request", ""},
		{"a choice for no id", false, map[string]any{"ids": []string{"b"}, "spaceId": a, "onConflict": map[string]string{"zz": "replace"}}, 422, "validation", "onConflict=invalid"},
		{"an unknown choice", false, map[string]any{"ids": []string{"b"}, "spaceId": a, "onConflict": map[string]string{"b": "merge"}}, 422, "validation", "onConflict=invalid"},
		{"no such target", false, map[string]any{"ids": []string{"b"}, "spaceId": a, "parentId": "nope"}, 422, "validation", "parentId=invalid"},
		{"a file as target", false, map[string]any{"ids": []string{"docs"}, "spaceId": a, "parentId": "b"}, 422, "validation", "parentId=invalid"},
		{"a trashed target", false, map[string]any{"ids": []string{"b"}, "spaceId": a, "parentId": "gone"}, 422, "validation", "parentId=invalid"},
		{"an unknown space", false, map[string]any{"ids": []string{"b"}, "spaceId": 9999}, 422, "validation", "parentId=invalid"},
		{"another's space", false, map[string]any{"ids": []string{"b"}, "spaceId": c.adminSpace}, 422, "validation", "parentId=invalid"},
		{"target before sources", false, map[string]any{"ids": []string{"nope"}, "spaceId": a, "parentId": "nope"}, 422, "validation", "parentId=invalid"},
		{"no such source", false, map[string]any{"ids": []string{"b", "nope"}, "spaceId": a}, 404, "not_found", ""},
		{"a hidden source", false, map[string]any{"ids": []string{"secret"}, "spaceId": a}, 404, "not_found", ""},
		{"a trashed source", false, map[string]any{"ids": []string{"gone"}, "spaceId": a}, 404, "not_found", ""},
		{"a hidden source before inside", false, map[string]any{"ids": []string{"secret", "docs"}, "spaceId": a, "parentId": "deep"}, 404, "not_found", ""},
		{"a source seen, not readable", false, map[string]any{"ids": []string{"tl"}, "spaceId": a}, 403, "forbidden", ""},
		{"a hidden source before an unreadable one", false, map[string]any{"ids": []string{"tl", "secret"}, "spaceId": a}, 404, "not_found", ""},
		{"into a source's subfolder", false, map[string]any{"ids": []string{"b", "ra", "docs"}, "spaceId": a, "parentId": "deep"}, 422, "validation", "parentId=inside_source"},
		{"into the source", false, map[string]any{"ids": []string{"docs"}, "spaceId": a, "parentId": "docs"}, 422, "validation", "parentId=inside_source"},
		{"inside before the right", false, map[string]any{"ids": []string{"tro"}, "spaceId": 200, "parentId": "tro"}, 422, "validation", "parentId=inside_source"},
		{"no right to write", false, map[string]any{"ids": []string{"b"}, "spaceId": 200, "parentId": "tro"}, 403, "forbidden", ""},
		{"a read-only mounted target", true, map[string]any{"ids": []string{"adm"}, "spaceId": 100}, 403, "forbidden", ""},
		{"an offline mounted target", true, map[string]any{"ids": []string{"adm"}, "spaceId": 101}, 503, "space_offline", ""},
		{"an offline mounted source", true, map[string]any{"ids": []string{"m1"}, "spaceId": c.adminSpace}, 503, "space_offline", ""},
		{"a name taken", false, map[string]any{"ids": []string{"da"}, "spaceId": a}, 422, "validation", "name=taken"},
		{"replace a folder holding the source", false, map[string]any{"ids": []string{"x2"}, "spaceId": a, "onConflict": map[string]string{"x2": "replace"}}, 422, "validation", "onConflict=invalid"},
		{"replace a hidden item", false, map[string]any{"ids": []string{"da"}, "spaceId": 200, "parentId": "tdest", "onConflict": map[string]string{"da": "replace"}}, 403, "forbidden", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cookie := c.alexC
			if tc.admin {
				cookie = c.adminC
			}
			before := c.snapshot()
			rec := c.post(cookie, tc.body)
			if rec.Code != tc.status {
				t.Fatalf("status %d, want %d: %s", rec.Code, tc.status, rec.Body)
			}
			var e copyErrBody
			_ = json.Unmarshal(rec.Body.Bytes(), &e)
			if e.Error.Code != tc.code {
				t.Errorf("code %q, want %q", e.Error.Code, tc.code)
			}
			if tc.field != "" {
				k, v, _ := strings.Cut(tc.field, "=")
				if e.Error.Fields[k] != v {
					t.Errorf("fields %v, want %s", e.Error.Fields, tc.field)
				}
			}
			if c.snapshot() != before {
				t.Error("a refused copy changed the nodes")
			}
		})
	}
	// The conflicts: the item there named when the caller sees it, only its
	// name when it is hidden.
	rec := c.post(c.alexC, map[string]any{"ids": []string{"da"}, "spaceId": a})
	var e copyErrBody
	_ = json.Unmarshal(rec.Body.Bytes(), &e)
	if len(e.Error.Conflicts) != 1 || !strings.Contains(string(e.Error.Conflicts[0]), `"sourceId":"da","conflict":{"id":"ra","name":"a.txt","isDir":false,"size":6}`) {
		t.Errorf("conflicts %s", e.Error.Conflicts)
	}
	rec = c.post(c.alexC, map[string]any{"ids": []string{"da"}, "spaceId": 200, "parentId": "tdest"})
	e = copyErrBody{}
	_ = json.Unmarshal(rec.Body.Bytes(), &e)
	if len(e.Error.Conflicts) != 1 || string(e.Error.Conflicts[0]) != `{"sourceId":"da","conflict":{"name":"a.txt"}}` {
		t.Errorf("hidden conflict %s", e.Error.Conflicts)
	}
	// Past maxCopyNodes: Docs holds 4 nodes.
	maxCopyNodes = 3
	t.Cleanup(func() { maxCopyNodes = 20000 })
	rec = c.post(c.alexC, map[string]any{"ids": []string{"docs"}, "spaceId": a, "parentId": "x"})
	e = copyErrBody{}
	_ = json.Unmarshal(rec.Body.Bytes(), &e)
	if rec.Code != 422 || e.Error.Code != "copy_too_large" || e.Error.Limit != 3 {
		t.Errorf("too large: %d %s", rec.Code, rec.Body)
	}
}

// A folder copied whole, but for what the caller cannot see; its links,
// favorite and rights stay with the original.
func TestCopyFolderLeavesHiddenOut(t *testing.T) {
	c := newCopyTest(t, withVault(t))
	c.newTeamSpace()
	c.addNode("tf", 200, "", "Folder", true)
	c.addFile("tv", 200, "tf", "seen.txt", "seen")
	c.addNode("th", 200, "tf", "Hidden", true)
	c.exec(`UPDATE nodes SET inherit_acl = 0, hidden_without_access = 1 WHERE id = 'th'`)
	c.addFile("ts", 200, "th", "secret.txt", "secret")
	c.addNode("tdest", 200, "", "Dest", true)
	c.exec(`INSERT INTO favorites (user_id, node_id) VALUES (?, 'tf')`, c.alex.ID)
	c.exec(`INSERT INTO acl_entries (space_id, node_id, principal_type, principal_id, level) VALUES (200, 'tf', 'user', ?, 'full')`, c.admin.ID)
	folderLink := c.newLink(c.alexC, map[string]any{"kind": "share", "nodeId": "tf"})
	fileLink := c.newLink(c.alexC, map[string]any{"kind": "share", "nodeId": "tv"})
	rec := c.post(c.alexC, map[string]any{"ids": []string{"tf"}, "spaceId": 200, "parentId": "tdest"})
	wantStatus(t, rec, http.StatusCreated)
	got := decodeAs[struct{ Nodes []nodeJSON }](t, rec)
	if c.n(`SELECT count(*) FROM share_links`) != 2 ||
		c.n(`SELECT count(*) FROM share_links WHERE id = ? AND node_id = 'tf'`, folderLink.Link.ID) != 1 ||
		c.n(`SELECT count(*) FROM share_links WHERE id = ? AND node_id = 'tv'`, fileLink.Link.ID) != 1 {
		t.Error("the links are not the original's two, on the original")
	}
	if len(got.Nodes) != 1 || got.Nodes[0].Name != "Folder" || *got.Nodes[0].ChildCount != 1 {
		t.Fatalf("nodes %+v", got.Nodes)
	}
	cp := got.Nodes[0].ID
	if n := c.n(`SELECT count(*) FROM nodes WHERE parent_id = ?`, cp); n != 1 {
		t.Errorf("%d nodes in the copy, want seen.txt only", n)
	}
	if n := c.n(`SELECT count(*) FROM nodes WHERE name IN ('Hidden', 'secret.txt')`); n != 2 {
		t.Errorf("%d nodes named Hidden or secret.txt, want the 2 originals", n)
	}
	if c.content(200, cp, "seen.txt") != "seen" {
		t.Error("seen.txt is not copied")
	}
	for _, q := range []string{`SELECT count(*) FROM share_links WHERE node_id IN (SELECT id FROM nodes WHERE id = ? OR parent_id = ?1)`,
		`SELECT count(*) FROM favorites WHERE node_id = ?`, `SELECT count(*) FROM acl_entries WHERE node_id = ?`} {
		if n := c.n(q, cp); n != 0 {
			t.Errorf("%s: %d", q, n)
		}
	}
	if n := c.n(`SELECT count(*) FROM node_events WHERE type = 'create' AND node_id IN (SELECT id FROM nodes WHERE id = ? OR parent_id = ?)`, cp, cp); n != 2 {
		t.Errorf("%d create events, want 2", n)
	}
}

// Into its own folder: "name (2)", then "name (3)", without a question.
func TestCopyBesideItself(t *testing.T) {
	c := newCopyTest(t)
	c.addFile("b", c.alexSpace, "", "b.txt", "bbb")
	for _, want := range []string{"b (2).txt", "b (3).txt"} {
		rec := c.post(c.alexC, map[string]any{"ids": []string{"b"}, "spaceId": c.alexSpace})
		wantStatus(t, rec, http.StatusCreated)
		if c.content(c.alexSpace, "", want) != "bbb" {
			t.Errorf("%s is not a copy", want)
		}
	}
}

// The quota to the byte, before anything is written.
func TestCopyQuotaToTheByte(t *testing.T) {
	c := newCopyTest(t)
	c.addFile("b", c.alexSpace, "", "b.txt", "bbb")
	c.exec(`UPDATE users SET quota_bytes = 5 WHERE id = ?`, c.alex.ID)
	before := c.snapshot()
	rec := c.post(c.alexC, map[string]any{"ids": []string{"b"}, "spaceId": c.alexSpace})
	wantStatus(t, rec, http.StatusRequestEntityTooLarge)
	if c.snapshot() != before || c.n(`SELECT count(*) FROM upload_intents`) != 0 {
		t.Error("a refused copy wrote something")
	}
	c.exec(`UPDATE users SET quota_bytes = 6 WHERE id = ?`, c.alex.ID)
	wantStatus(t, c.post(c.alexC, map[string]any{"ids": []string{"b"}, "spaceId": c.alexSpace}), http.StatusCreated)
}

// Two copies that do not fit in the quota together: the reservation of the
// first refuses the second, asked while the first is being made.
func TestCopyTwoShareTheQuota(t *testing.T) {
	c := newCopyTest(t)
	c.addFile("b", c.alexSpace, "", "b.txt", "bbb")
	c.addFile("d", c.alexSpace, "", "d.txt", "ddd")
	c.exec(`UPDATE users SET quota_bytes = 11 WHERE id = ?`, c.alex.ID) // 6 used, room for one copy
	var second *httptest.ResponseRecorder
	var asked atomic.Bool // not a sync.Once: a second copy let through calls the hook again
	withCopyHook(t, func(context.Context, int) {
		if asked.CompareAndSwap(false, true) {
			second = c.post(c.alexC, map[string]any{"ids": []string{"d"}, "spaceId": c.alexSpace})
		}
	})
	wantStatus(t, c.post(c.alexC, map[string]any{"ids": []string{"b"}, "spaceId": c.alexSpace}), http.StatusCreated)
	wantStatus(t, second, http.StatusRequestEntityTooLarge)
}

// An upload that finishes during a copy fills the quota: the copy's own
// check at its end refuses it, and nothing of it stays.
func TestCopyQuotaFilledMeanwhile(t *testing.T) {
	c := newCopyTest(t)
	c.addFile("b", c.alexSpace, "", "b.txt", "bbb")
	c.exec(`UPDATE users SET quota_bytes = 10 WHERE id = ?`, c.alex.ID)
	withCopyHook(t, func(context.Context, int) { c.addFile("up", c.alexSpace, "", "up.txt", "uuuuu") })
	rec := c.post(c.alexC, map[string]any{"ids": []string{"b"}, "spaceId": c.alexSpace})
	wantStatus(t, rec, http.StatusRequestEntityTooLarge)
	if ids := c.liveNamed(c.alexSpace, "", "b (2).txt"); len(ids) != 0 || c.n(`SELECT count(*) FROM upload_intents`) != 0 {
		t.Errorf("left: %v, %d intents", ids, c.n(`SELECT count(*) FROM upload_intents`))
	}
}

// The hourly sweep during a copy takes none of its objects.
func TestCopySweepDuringCopy(t *testing.T) {
	c := newCopyTest(t)
	c.addFile("b", c.alexSpace, "", "b.txt", "bbb")
	withCopyHook(t, func(ctx context.Context, _ int) { c.srv.sweepIntents(ctx) })
	wantStatus(t, c.post(c.alexC, map[string]any{"ids": []string{"b"}, "spaceId": c.alexSpace}), http.StatusCreated)
	if c.content(c.alexSpace, "", "b (2).txt") != "bbb" {
		t.Error("the copy lost its content")
	}
}

// An intent taken from under the copy fails it, with nothing visible.
func TestCopyIntentGone(t *testing.T) {
	c := newCopyTest(t)
	c.addFile("b", c.alexSpace, "", "b.txt", "bbb")
	withCopyHook(t, func(context.Context, int) { c.exec(`DELETE FROM upload_intents`) })
	rec := c.post(c.alexC, map[string]any{"ids": []string{"b"}, "spaceId": c.alexSpace})
	if rec.Code < 500 {
		t.Fatalf("status %d", rec.Code)
	}
	if ids := c.liveNamed(c.alexSpace, "", "b (2).txt"); len(ids) != 0 {
		t.Error("a node was made")
	}
}

// failingStore fails every Put after the first ok ones: S3 going down.
type failingStore struct {
	storage.Storage
	ok   int32
	puts atomic.Int32
}

func (f *failingStore) Put(ctx context.Context, key string, r io.Reader) (int64, error) {
	if f.puts.Add(1) > f.ok {
		return 0, fmt.Errorf("put: %w", storage.ErrUnavailable)
	}
	return f.Storage.Put(ctx, key, r)
}

// copierStore counts the copies made inside the storage.
type copierStore struct {
	storage.Storage
	copies atomic.Int32
}

func (s *copierStore) Copy(ctx context.Context, src, dst string) (int64, error) {
	s.copies.Add(1)
	rc, err := s.Open(ctx, src)
	if err != nil {
		return 0, err
	}
	defer func() { _ = rc.Close() }()
	return s.Put(ctx, dst, rc)
}

// The storage failing during a copy: 503 storage_unavailable, nothing
// visible, no intent left.
func TestCopyStorageFailsMidway(t *testing.T) {
	c := newCopyTest(t)
	c.addNode("docs", c.alexSpace, "", "Docs", true)
	for i := range 3 {
		c.addFile(fmt.Sprint("f", i), c.alexSpace, "docs", fmt.Sprint(i, ".txt"), "content")
	}
	c.addNode("dest", c.alexSpace, "", "Dest", true)
	c.srv.storage = &failingStore{Storage: c.srv.currentStorage(), ok: 1}
	rec := c.post(c.alexC, map[string]any{"ids": []string{"docs"}, "spaceId": c.alexSpace, "parentId": "dest"})
	wantStatus(t, rec, http.StatusServiceUnavailable)
	var e copyErrBody
	_ = json.Unmarshal(rec.Body.Bytes(), &e)
	if e.Error.Code != "storage_unavailable" {
		t.Errorf("code %q", e.Error.Code)
	}
	if c.n(`SELECT count(*) FROM nodes WHERE parent_id = 'dest'`) != 0 || c.n(`SELECT count(*) FROM upload_intents`) != 0 {
		t.Error("something of the copy stayed")
	}
}

// A storage that copies inside itself is asked to.
func TestCopyUsesTheStorageCopy(t *testing.T) {
	c := newCopyTest(t)
	c.addFile("b", c.alexSpace, "", "b.txt", "bbb")
	cs := &copierStore{Storage: c.srv.currentStorage()}
	c.srv.storage = cs
	wantStatus(t, c.post(c.alexC, map[string]any{"ids": []string{"b"}, "spaceId": c.alexSpace}), http.StatusCreated)
	if cs.copies.Load() != 1 || c.content(c.alexSpace, "", "b (2).txt") != "bbb" {
		t.Errorf("%d storage copies", cs.copies.Load())
	}
}

// A copy into a folder the caller may only drop into tells nothing of the
// names there (REV98-A, 1 of PR #109): a name taken by another and a free
// one get the same 201, with no node; "replace" is refused before any name
// is read; a task's result names nothing made there, even cut.
func TestCopyIntoADropFolderNamesNothing(t *testing.T) {
	c := newCopyTest(t)
	c.newTeamSpace()
	c.addNode("tl", 200, "", "Drop box", true)
	c.cutInheritance("tl")
	c.grant("tl", "drop")
	c.addFile("bobs", 200, "tl", "notes-bob.txt", "bob's")
	c.addFile("taken", c.alexSpace, "", "notes-bob.txt", "mine")
	c.addFile("free", c.alexSpace, "", "notes-free.txt", "mine too")
	var bodies []string
	for _, id := range []string{"taken", "free"} {
		rec := c.post(c.alexC, map[string]any{"ids": []string{id}, "spaceId": 200, "parentId": "tl"})
		wantStatus(t, rec, http.StatusCreated)
		bodies = append(bodies, strings.TrimSpace(rec.Body.String()))
	}
	if bodies[0] != bodies[1] || bodies[0] != `{"nodes":[]}` {
		t.Errorf("answers %q and %q: a taken name and a free one must answer alike, with no node", bodies[0], bodies[1])
	}
	if len(c.liveNamed(200, "tl", "notes-bob (2).txt")) != 1 || c.content(200, "tl", "notes-bob.txt") != "bob's" {
		t.Error("the copy did not take the next free name beside the other one")
	}
	for _, id := range []string{"taken", "free"} {
		rec := c.post(c.alexC, map[string]any{"ids": []string{id}, "spaceId": 200, "parentId": "tl",
			"onConflict": map[string]string{id: "replace"}})
		wantStatus(t, rec, http.StatusForbidden)
	}
	// A task: its result names nothing, whole or cut.
	task := c.queueCopy(copyRequest{IDs: []string{"taken"}, SpaceID: 200, ParentID: ptr("tl")})
	if err := c.runCopy(t.Context(), task); err != nil {
		t.Fatal(err)
	}
	row, _ := c.srv.q.GetTask(t.Context(), task.ID)
	if strings.Contains(row.Result.String, "notes-bob") || !strings.Contains(row.Result.String, `"copied":1`) {
		t.Errorf("result %s", row.Result.String)
	}
	c.addNode("docs", c.alexSpace, "", "Docs", true)
	for i := range 7 {
		c.addFile(fmt.Sprint("f", i), c.alexSpace, "docs", fmt.Sprintf("%03d.txt", i), "x")
	}
	c.addNode("bobdocs", 200, "tl", "Docs", true)
	copyChunk = 3
	t.Cleanup(func() { copyChunk = 2000 })
	task = c.queueCopy(copyRequest{IDs: []string{"docs"}, SpaceID: 200, ParentID: ptr("tl")})
	ctx, cancel := context.WithCancel(t.Context())
	withCopyHook(t, func(_ context.Context, done int) {
		if done == 3 {
			cancel()
		}
	})
	if err := c.runCopy(ctx, task); err == nil {
		t.Fatal("a cancelled run succeeded")
	}
	if err := (copyKind{s: c.srv}).Cleanup(t.Context(), task); err != nil {
		t.Fatal(err)
	}
	row, _ = c.srv.q.GetTask(t.Context(), task.ID)
	if strings.Contains(row.Result.String, "Docs") || !strings.Contains(row.Result.String, `"copied":2`) {
		t.Errorf("result of the cut copy %s", row.Result.String)
	}
	if len(c.liveNamed(200, "tl", "Docs (2)")) != 1 {
		t.Error("the cut copy is not kept under the next free name")
	}
}

// A copy that does not fit on the server's disk is told so by a code of its
// own, disk_full, not the quota's: the page then says the disk is full.
// The status stays 413.
func TestCopyDiskFullHasItsOwnCode(t *testing.T) {
	c := newCopyTest(t)
	c.addFile("b", c.alexSpace, "", "b.txt", "bbb")
	c.srv.uploads.freeSpace = func(string) (uint64, error) { return uploadDiskMargin + 2, nil }
	d := wantError(t, c.post(c.alexC, map[string]any{"ids": []string{"b"}, "spaceId": c.alexSpace}),
		http.StatusRequestEntityTooLarge, "disk_full")
	if d.Message != errDiskFull.message {
		t.Errorf("message %q, want the disk's", d.Message)
	}
	if ids := c.liveNamed(c.alexSpace, "", "b (2).txt"); len(ids) != 0 {
		t.Errorf("a copy was made: %v", ids)
	}
}
