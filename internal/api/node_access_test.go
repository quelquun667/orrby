package api

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"

	"github.com/quelquun667/orrby/internal/db/store"
)

// accessWorld is a shared space 200 where staff (alex, kim) write at the
// root, "Docs" keeps inheritance with read for the group "Other" (alex is a
// member), and "Board" below it cuts inheritance, is hidden, and gives full
// to kim only. alex has full on "Docs" by his own entry.
type accessWorld struct {
	*filesTest
	kimID int64
	kimC  *http.Cookie
}

func newAccessWorld(t *testing.T) *accessWorld {
	t.Helper()
	f := newFilesTest(t)
	w := &accessWorld{filesTest: f}
	w.kimID = f.createUser(f.adminC, "kim", false)
	w.kimC = sessionCookieOf(t, f.login("kim", userPassword, false))
	f.exec(`INSERT INTO spaces (id, name, type) VALUES (200, 'Team', 'managed')`)
	f.exec(`INSERT INTO groups (id, name) VALUES (1, 'Staff'), (2, 'Other'), (3, 'Unused')`)
	f.exec(`INSERT INTO group_members (group_id, user_id) VALUES (1, ?), (1, ?), (2, ?), (3, ?)`, f.alex.ID, w.kimID, f.alex.ID, f.alex.ID)
	f.exec(`INSERT INTO acl_entries (space_id, node_id, principal_type, principal_id, level) VALUES (200, NULL, 'group', 1, 'write')`)
	f.addNode("docs", 200, "", "Docs", true)
	f.exec(`INSERT INTO acl_entries (space_id, node_id, principal_type, principal_id, level) VALUES (200, 'docs', 'group', 2, 'read'), (200, 'docs', 'user', ?, 'full')`, f.alex.ID)
	f.addNode("board", 200, "docs", "Board", true)
	f.exec(`UPDATE nodes SET inherit_acl = 0, hidden_without_access = 1 WHERE id = 'board'`)
	f.exec(`INSERT INTO acl_entries (space_id, node_id, principal_type, principal_id, level) VALUES (200, 'board', 'user', ?, 'full')`, w.kimID)
	f.addFile("plan", 200, "docs", "plan.txt", "p")
	return w
}

func accessBody(inherit, hidden bool, onCut string, entries ...map[string]any) map[string]any {
	b := map[string]any{"inherit": inherit, "hidden": hidden, "entries": entries}
	if onCut != "" {
		b["onCut"] = onCut
	}
	if entries == nil {
		b["entries"] = []any{}
	}
	return b
}

func entry(kind string, id int64, level string) map[string]any {
	return map[string]any{"principal": map[string]any{"kind": kind, "id": id}, "level": level}
}

func TestGetNodeAccess(t *testing.T) {
	w := newAccessWorld(t)
	// kim writes on plan but has not full control: her own level, and no
	// name of anyone (no entry, no group, no person).
	rec := w.do(http.MethodGet, "/api/v1/nodes/plan/access", nil, withCookie(w.kimC))
	wantStatus(t, rec, http.StatusOK)
	for _, name := range []string{"Staff", "Other", "alex", "kim", "Docs", "Team", "entries", "inherited"} {
		if strings.Contains(rec.Body.String(), name) {
			t.Errorf("kim (write) reads %q: %s", name, rec.Body.String())
		}
	}
	got := decodeAs[nodeAccessJSON](t, rec)
	if got.CanChange || got.Level != "write" || got.NodeID != "plan" || got.SpaceID != 200 {
		t.Errorf("kim on plan: %+v", got)
	}
	// alex has full on Docs: he may change plan and reads its entries.
	got = decodeAs[nodeAccessJSON](t, w.do(http.MethodGet, "/api/v1/nodes/plan/access", nil, withCookie(w.alexC)))
	if !got.CanChange || got.Level != "full" || !got.Inherit || got.Hidden || len(got.Entries) != 0 || got.Mounted {
		t.Errorf("alex on plan: %+v", got)
	}
	// Inherited, nearest first: Docs's two entries, then the root's.
	if len(got.Inherited) != 3 || *got.Inherited[0].FromNodeID != "docs" || got.Inherited[0].FromName != "Docs" ||
		got.Inherited[2].FromNodeID != nil || got.Inherited[2].FromName != "Team" || got.Inherited[2].Principal.Name != "Staff" {
		t.Errorf("inherited: %+v", got.Inherited)
	}
	// Board is hidden from him.
	wantError(t, w.do(http.MethodGet, "/api/v1/nodes/board/access", nil, withCookie(w.alexC)), http.StatusNotFound, "not_found")
	wantError(t, w.do(http.MethodGet, "/api/v1/nodes/nope/access", nil, withCookie(w.alexC)), http.StatusNotFound, "not_found")
	got = decodeAs[nodeAccessJSON](t, w.do(http.MethodGet, "/api/v1/nodes/board/access", nil, withCookie(w.kimC)))
	if got.Inherit || !got.Hidden || len(got.Inherited) != 0 || len(got.Entries) != 1 || !got.CanChange {
		t.Errorf("kim on board: %+v", got)
	}
	// An admin by session may change anything in a shared space.
	got = decodeAs[nodeAccessJSON](t, w.do(http.MethodGet, "/api/v1/nodes/board/access", nil, withCookie(w.adminC)))
	if !got.CanChange {
		t.Error("admin may change board")
	}
	// A personal space is its owner's alone: entries there never count.
	w.addNode("mine", w.alexSpace, "", "Mine", true)
	got = decodeAs[nodeAccessJSON](t, w.do(http.MethodGet, "/api/v1/nodes/mine/access", nil, withCookie(w.alexC)))
	if got.CanChange || got.Level != "full" {
		t.Errorf("an entry in a personal space would never count: %+v", got)
	}
	wantStatus(t, w.do(http.MethodGet, "/api/v1/nodes/plan/access", nil), http.StatusUnauthorized)
}

func TestPutNodeAccessRefusals(t *testing.T) {
	w := newAccessWorld(t)
	put := func(id string, body any, c *http.Cookie) *httptest.ResponseRecorder {
		return w.do(http.MethodPut, "/api/v1/nodes/"+id+"/access", body, withCookie(c))
	}
	ok := accessBody(true, false, "", entry("user", w.kimID, "read"))
	wantStatus(t, w.do(http.MethodPut, "/api/v1/nodes/plan/access", ok), http.StatusUnauthorized)
	wantError(t, put("plan", ok, w.kimC), http.StatusForbidden, "forbidden")  // write only
	wantError(t, put("board", ok, w.alexC), http.StatusNotFound, "not_found") // hidden from him
	wantError(t, put("nope", ok, w.alexC), http.StatusNotFound, "not_found")  // no such node
	w.addNode("mine", w.alexSpace, "", "Mine", true)
	wantError(t, put("mine", ok, w.alexC), http.StatusForbidden, "forbidden") // personal space
	wantError(t, put("mine", ok, w.adminC), http.StatusNotFound, "not_found") // not the admin's
	for name, body := range map[string]any{
		"unknown kind":  accessBody(true, false, "", entry("robot", 1, "read")),
		"unknown level": accessBody(true, false, "", entry("user", w.kimID, "owner")),
		"level none":    accessBody(true, false, "", entry("user", w.kimID, "none")),
		"named twice":   accessBody(true, false, "", entry("user", w.kimID, "read"), entry("user", w.kimID, "write")),
		"no such user":  accessBody(true, false, "", entry("user", 999, "read")),
		"no such group": accessBody(true, false, "", entry("group", 999, "read")),
	} {
		if d := wantError(t, put("plan", body, w.alexC), http.StatusUnprocessableEntity, "validation"); d.Fields["entries"] != "invalid" {
			t.Errorf("%s: fields %v", name, d.Fields)
		}
	}
	if d := wantError(t, put("plan", accessBody(false, false, ""), w.alexC), http.StatusUnprocessableEntity, "validation"); d.Fields["onCut"] != "required" {
		t.Errorf("cut without onCut: %v", d.Fields)
	}
	if d := wantError(t, put("plan", map[string]any{"entries": []any{}}, w.alexC), http.StatusUnprocessableEntity, "validation"); d.Fields["inherit"] != "required" {
		t.Errorf("no flags: %v", d.Fields)
	}
	if w.count(`SELECT count(*) FROM acl_entries WHERE node_id = 'plan'`) != 0 {
		t.Error("a refused change wrote entries")
	}
	// In the trash: 409 for whoever finds it there.
	wantStatus(t, w.do(http.MethodDelete, "/api/v1/nodes/plan", nil, withCookie(w.alexC)), http.StatusNoContent)
	wantError(t, put("plan", ok, w.alexC), http.StatusConflict, "in_trash")
}

func TestPutNodeAccessByTokenRefused(t *testing.T) {
	w := newAccessWorld(t)
	alex := w.alex
	alex.IsAdmin = true // a token is refused whoever owns it
	for _, h := range []http.HandlerFunc{w.srv.putNodeAccess, w.srv.listPrincipals, w.srv.getNodeAccess, w.srv.explainNodeAccess} {
		r := httptest.NewRequestWithContext(t.Context(), http.MethodPut, "/api/v1/nodes/plan/access", strings.NewReader(`{"inherit":true,"hidden":false,"entries":[]}`))
		r.Header.Set("Authorization", "Bearer orrby_abc")
		rctx := chi.NewRouteContext()
		rctx.URLParams.Add("id", "plan")
		ctx := context.WithValue(r.Context(), chi.RouteCtxKey, rctx)
		r = r.WithContext(context.WithValue(ctx, sessionKey{}, &session{user: alex}))
		rec := httptest.NewRecorder()
		h(rec, r)
		wantError(t, rec, http.StatusForbidden, "token_not_allowed")
	}
	if !accessByToken(httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/", nil)) == false {
		t.Error("no header is not a token")
	}
	rq := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/", nil)
	rq.Header.Set("Authorization", "bearer x")
	if !accessByToken(rq) {
		t.Error("the scheme is case-insensitive")
	}
}

func TestPutNodeAccessChanges(t *testing.T) {
	w := newAccessWorld(t)
	put := func(id string, body any, c *http.Cookie) nodeAccessJSON {
		t.Helper()
		rec := w.do(http.MethodPut, "/api/v1/nodes/"+id+"/access", body, withCookie(c))
		wantStatus(t, rec, http.StatusOK)
		return decodeAs[nodeAccessJSON](t, rec)
	}
	// Add kim with read on plan, keep inheritance.
	got := put("plan", accessBody(true, false, "", entry("user", w.kimID, "read")), w.alexC)
	if len(got.Entries) != 1 || got.Entries[0].Principal.Name != "kim" || got.Entries[0].Level != "read" || !got.CanChange {
		t.Errorf("after adding kim: %+v", got)
	}
	// Cut with copy on Docs: the root's Staff write becomes its own.
	got = put("docs", accessBody(false, false, "copy", entry("user", w.alex.ID, "full")), w.alexC)
	if got.Inherit || len(got.Inherited) != 0 || len(got.Entries) != 2 {
		t.Fatalf("after cut with copy: %+v", got)
	}
	if w.count(`SELECT count(*) FROM acl_entries WHERE node_id = 'docs' AND principal_type = 'group' AND principal_id = 1 AND level = 'write'`) != 1 {
		t.Error("the root's entry was not copied")
	}
	// Turning inheritance back on needs no onCut; hiding works.
	got = put("docs", accessBody(true, true, "", entry("user", w.alex.ID, "full")), w.alexC)
	if !got.Inherit || !got.Hidden || len(got.Entries) != 1 {
		t.Errorf("after inherit again: %+v", got)
	}
	// Cut with empty: only the own entries; kim loses Docs, and Docs (hidden)
	// disappears from her listing of the root.
	put("docs", accessBody(false, true, "empty", entry("user", w.alex.ID, "full")), w.alexC)
	wantError(t, w.do(http.MethodGet, "/api/v1/nodes/docs/children", nil, withCookie(w.kimC)), http.StatusNotFound, "not_found")
	if body := w.do(http.MethodGet, spacePath(200), nil, withCookie(w.kimC)).Body.String(); strings.Contains(body, "Docs") {
		t.Errorf("hidden Docs listed for kim: %s", body)
	}
	// Cutting one's own access is allowed: the answer says nothing more.
	got = put("docs", accessBody(false, false, "empty"), w.alexC)
	if got.CanChange || len(got.Entries) != 0 {
		t.Errorf("after alex cut himself: %+v", got)
	}
	wantError(t, w.do(http.MethodGet, "/api/v1/nodes/docs/access", nil, withCookie(w.alexC)), http.StatusNotFound, "not_found")
	// The admin still may.
	put("docs", accessBody(true, false, "", entry("user", w.alex.ID, "full")), w.adminC)
}

func TestExplainNodeAccess(t *testing.T) {
	w := newAccessWorld(t)
	explain := func(node string, user int64, c *http.Cookie) *httptest.ResponseRecorder {
		return w.do(http.MethodGet, "/api/v1/nodes/"+node+"/access/explain?user="+strconv.FormatInt(user, 10), nil, withCookie(c))
	}
	wantError(t, explain("plan", w.alex.ID, w.kimC), http.StatusForbidden, "forbidden")
	wantError(t, explain("plan", 999, w.alexC), http.StatusNotFound, "not_found")
	wantError(t, explain("board", w.kimID, w.alexC), http.StatusNotFound, "not_found")

	rec := explain("plan", w.alex.ID, w.alexC)
	wantStatus(t, rec, http.StatusOK)
	got := decodeAs[effectiveAccessJSON](t, rec)
	src := got.Source
	if got.Level != "full" || src["kind"] != "entry" || src["fromNodeId"] != "docs" || got.StopsAt != nil || got.Hidden {
		t.Errorf("alex on plan: %+v", got)
	}
	// Only the groups that play here: Staff (root) and Other (Docs), never Unused.
	if len(got.Groups) != 2 || got.Groups[0].Name != "Other" || got.Groups[1].Name != "Staff" {
		t.Errorf("groups: %+v", got.Groups)
	}
	// kim on Board, asked by the admin: her entry, inheritance stops there.
	got = decodeAs[effectiveAccessJSON](t, explain("board", w.kimID, w.adminC))
	if got.Level != "full" || got.StopsAt == nil || got.StopsAt.NodeID != "board" || len(got.Groups) != 0 {
		t.Errorf("kim on board: %+v", got)
	}
	// alex on Board, asked by kim: nothing, and hidden from him.
	got = decodeAs[effectiveAccessJSON](t, explain("board", w.alex.ID, w.kimC))
	if got.Level != "none" || got.Source["kind"] != "none" || !got.Hidden {
		t.Errorf("alex on board: %+v", got)
	}
	got = decodeAs[effectiveAccessJSON](t, explain("plan", w.admin.ID, w.alexC))
	if got.Source["kind"] != "admin" {
		t.Errorf("admin source: %+v", got.Source)
	}
}

func TestListPrincipals(t *testing.T) {
	w := newAccessWorld(t)
	list := func(q string, c *http.Cookie) *httptest.ResponseRecorder {
		return w.do(http.MethodGet, "/api/v1/principals?q="+q, nil, withCookie(c))
	}
	// kim has full on Board: allowed; a person without any full: refused.
	other := w.createUser(w.adminC, "zed", false)
	_ = other
	zedC := sessionCookieOf(t, w.login("zed", userPassword, false))
	wantError(t, list("", zedC), http.StatusForbidden, "forbidden")
	wantError(t, list(strings.Repeat("a", 65), w.kimC), http.StatusUnprocessableEntity, "validation")
	wantStatus(t, list(strings.Repeat("é", 64), w.kimC), http.StatusOK)
	w.exec(`UPDATE users SET disabled = 1 WHERE username = 'zed'`)
	got := decodeAs[principalsResponse](t, list("", w.kimC))
	var names []string
	for _, p := range got.Principals {
		names = append(names, p.Kind+":"+p.Name)
	}
	if strings.Join(names, ",") != "group:Other,group:Staff,group:Unused,user:admin,user:alex,user:kim" {
		t.Errorf("principals: %v", names)
	}
	got = decodeAs[principalsResponse](t, list("STA", w.adminC))
	if len(got.Principals) != 1 || got.Principals[0].Name != "Staff" || got.Principals[0].ID != 1 {
		t.Errorf("q=STA: %+v", got.Principals)
	}
	// At most 20, groups first.
	for i := range 25 {
		w.exec(`INSERT INTO groups (id, name) VALUES (?, ?)`, 100+i, "g"+strconv.Itoa(100+i))
	}
	got = decodeAs[principalsResponse](t, list("", w.adminC))
	if len(got.Principals) != 20 || got.Principals[19].Kind != "group" {
		t.Errorf("limit: %d, last %+v", len(got.Principals), got.Principals[len(got.Principals)-1])
	}
	// A full entry in a personal space does not count (nobody has one, but
	// the owner's full is not an entry).
	if mayPickPrincipals(false, false, false) || !mayPickPrincipals(true, false, false) || !mayPickPrincipals(false, true, false) {
		t.Error("mayPickPrincipals")
	}
	if p := pickPrincipals([]store.SearchPrincipalGroupsRow{{ID: 1, Name: "a"}}, []store.SearchPrincipalUsersRow{{ID: 2, Username: "b"}, {ID: 3, Username: "c"}}, 2); len(p) != 2 || p[1].Name != "b" {
		t.Errorf("pickPrincipals: %+v", p)
	}
}

func TestAdminUserAccess(t *testing.T) {
	w := newAccessWorld(t)
	path := func(user int64, space string) string {
		return "/api/v1/admin/users/" + strconv.FormatInt(user, 10) + "/access?space=" + space
	}
	wantError(t, w.do(http.MethodGet, path(w.alex.ID, "200"), nil, withCookie(w.kimC)), http.StatusForbidden, "forbidden")
	wantError(t, w.do(http.MethodGet, path(999, "200"), nil, withCookie(w.adminC)), http.StatusNotFound, "not_found")
	wantError(t, w.do(http.MethodGet, path(w.alex.ID, "999"), nil, withCookie(w.adminC)), http.StatusNotFound, "not_found")
	rec := w.do(http.MethodGet, path(w.alex.ID, "200"), nil, withCookie(w.adminC))
	wantStatus(t, rec, http.StatusOK)
	got := decodeAs[struct {
		Items []userAccessItemJSON `json:"items"`
	}](t, rec)
	var lines []string
	for _, it := range got.Items {
		lines = append(lines, it.Path+"="+it.Level)
	}
	if strings.Join(lines, ",") != "/=write,/Docs/Board=none,/Docs=full" {
		t.Errorf("items: %v", lines)
	}
}

// The words of the refusal: the owner of a personal space is told that its
// permissions cannot be changed; anyone else keeps the plain ones, and a
// stranger to the space learns nothing (owner's decision, 2026-12-03).
func TestAccessRefusalWords(t *testing.T) {
	w := newAccessWorld(t)
	w.addNode("mine", w.alexSpace, "", "Mine", true)
	ok := accessBody(true, false, "", entry("user", w.kimID, "read"))
	put := func(id string, c *http.Cookie) errorDetail {
		t.Helper()
		rec := w.do(http.MethodPut, "/api/v1/nodes/"+id+"/access", ok, withCookie(c))
		return decodeAs[errorBody](t, rec).Error
	}
	explain := func(id string, c *http.Cookie) errorDetail {
		t.Helper()
		rec := w.do(http.MethodGet, "/api/v1/nodes/"+id+"/access/explain?user="+strconv.FormatInt(w.kimID, 10), nil, withCookie(c))
		return decodeAs[errorBody](t, rec).Error
	}
	const personal = "Permissions cannot be changed in a personal space."
	const plain = "You need full control to change the permissions."

	// Their own personal space: the same status and code as before, new words.
	for name, d := range map[string]errorDetail{"put": put("mine", w.alexC), "explain": explain("mine", w.alexC)} {
		if d.Code != "forbidden" || d.Message != personal {
			t.Errorf("%s in one's own personal space: %+v", name, d)
		}
	}
	// Another person's personal space is as unknown as before, and says nothing of its kind.
	for name, d := range map[string]errorDetail{"put": put("mine", w.adminC), "explain": explain("mine", w.adminC), "kim put": put("mine", w.kimC)} {
		if d.Code != "not_found" || strings.Contains(strings.ToLower(d.Message), "personal") {
			t.Errorf("%s in another's personal space: %+v", name, d)
		}
	}
	// A team space without full control: the plain words.
	for name, d := range map[string]errorDetail{"put": put("plan", w.kimC), "explain": explain("plan", w.kimC)} {
		if d.Code != "forbidden" || d.Message != plain {
			t.Errorf("%s in a team space without full control: %+v", name, d)
		}
	}
}
