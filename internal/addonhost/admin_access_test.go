package addonhost

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// Who can use a component (#78) through the real API server and the real
// registry: the four routes of Administration, each of their errors, the
// lines of the journal, the count of the preview, and what deleting an
// account, a group or a component's data does to a rule.

// accessBody is AddonAccessResponse.
type accessBody struct {
	ID     string `json:"id"`
	Access struct {
		Everyone bool `json:"everyone"`
		Users    []struct {
			ID       int64  `json:"id"`
			Name     string `json:"name"`
			Disabled bool   `json:"disabled"`
		} `json:"users"`
		Groups []struct {
			ID                    int64  `json:"id"`
			Name                  string `json:"name"`
			Source                string `json:"source"`
			DirectoryMissingSince string `json:"directoryMissingSince"`
		} `json:"groups"`
		People int64 `json:"people"`
	} `json:"access"`
}

// summary is the rule as one line: "everyone 3" or "chosen u:sam,lee(off)
// g:Compta 2".
func (b accessBody) summary() string {
	if b.Access.Everyone {
		return fmt.Sprintf("everyone %d", b.Access.People)
	}
	var users, groups []string
	for _, u := range b.Access.Users {
		n := u.Name
		if u.Disabled {
			n += "(off)"
		}
		users = append(users, n)
	}
	for _, g := range b.Access.Groups {
		n := g.Name
		if g.Source != "local" {
			n += "(" + g.Source + ")"
		}
		if g.DirectoryMissingSince != "" {
			n += "(missing)"
		}
		groups = append(groups, n)
	}
	return fmt.Sprintf("chosen u:%s g:%s %d", strings.Join(users, ","), strings.Join(groups, ","), b.Access.People)
}

func (e *adminEnv) decode(rec *httptest.ResponseRecorder, v any) {
	e.t.Helper()
	if err := json.Unmarshal(rec.Body.Bytes(), v); err != nil {
		e.t.Fatalf("decode %s: %v", rec.Body, err)
	}
}

// accessOf is GET /admin/addons/{id}/access as the administrator.
func (e *adminEnv) accessOf(id string) accessBody {
	e.t.Helper()
	rec := e.do(http.MethodGet, "/api/v1/admin/addons/"+id+"/access", "", e.admin)
	e.want(rec, http.StatusOK)
	var b accessBody
	e.decode(rec, &b)
	return b
}

// putAccess is PUT /admin/addons/{id}/access as the administrator.
func (e *adminEnv) putAccess(id, body string) *httptest.ResponseRecorder {
	return e.do(http.MethodPut, "/api/v1/admin/addons/"+id+"/access", body, e.admin)
}

// newUser creates the person name and returns its id.
func (e *adminEnv) newUser(name string) int64 {
	e.t.Helper()
	e.want(e.do(http.MethodPost, "/api/v1/admin/users",
		`{"username":"`+name+`","password":"user-password-1","isAdmin":false}`, e.admin), http.StatusCreated)
	return e.idOf(name)
}

func (e *adminEnv) idOf(name string) int64 {
	e.t.Helper()
	var id int64
	if err := e.db.QueryRowContext(e.t.Context(), `SELECT id FROM users WHERE username = ?`, name).Scan(&id); err != nil {
		e.t.Fatalf("id of %s: %v", name, err)
	}
	return id
}

// accessLines are the details of the addon.access lines of the journal,
// oldest first, each as the database keeps it.
func (e *adminEnv) accessLines() []string {
	e.t.Helper()
	rows, err := e.db.QueryContext(e.t.Context(),
		`SELECT target_kind, target_id, actor_name, details FROM audit_log WHERE action = 'addon.access' ORDER BY id`)
	if err != nil {
		e.t.Fatal(err)
	}
	defer func() { _ = rows.Close() }()
	var out []string
	for rows.Next() {
		var kind, id, actor, details string
		if err := rows.Scan(&kind, &id, &actor, &details); err != nil {
			e.t.Fatal(err)
		}
		out = append(out, kind+" "+id+" "+actor+" "+details)
	}
	if err := rows.Err(); err != nil {
		e.t.Fatal(err)
	}
	return out
}

func jsonList(ids ...int64) string {
	parts := make([]string, len(ids))
	for i, id := range ids {
		parts[i] = strconv.FormatInt(id, 10)
	}
	return "[" + strings.Join(parts, ",") + "]"
}

func ruleBody(everyone bool, users, groups []int64) string {
	return fmt.Sprintf(`{"everyone":%t,"users":%s,"groups":%s}`, everyone, jsonList(users...), jsonList(groups...))
}

// Each error of the four routes, for the administrator, and the refusal
// of a person who is not one and of a token: nothing is written.
func TestAddonAccessRouteErrors(t *testing.T) {
	e := newAdminEnv(t, &fake{id: "notes"}, serverPlain{&fake{id: "ldap"}})
	sam := e.idOf("sam")
	e.exec(`INSERT INTO groups (id, name) VALUES (7, 'Compta')`)
	routes := []struct{ method, path, body string }{
		{http.MethodGet, "/api/v1/admin/addons/%s/access", ""},
		{http.MethodPut, "/api/v1/admin/addons/%s/access", ruleBody(false, []int64{sam}, nil)},
		{http.MethodGet, "/api/v1/admin/addons/%s/access/preview?everyone=false", ""},
	}

	// Admins only, never a token, even an administrator's that may write.
	rec := e.do(http.MethodPost, "/api/v1/account/tokens", `{"name":"sync","scope":"read_write"}`, e.admin)
	e.want(rec, http.StatusCreated)
	var tok struct{ Secret string }
	e.decode(rec, &tok)
	paths := []struct{ method, path, body string }{{http.MethodGet, "/api/v1/admin/users/" + strconv.FormatInt(sam, 10) + "/addons", ""}}
	for _, r := range routes {
		paths = append(paths, struct{ method, path, body string }{r.method, fmt.Sprintf(r.path, "notes"), r.body})
	}
	for _, p := range paths {
		e.wantError(e.do(p.method, p.path, p.body, e.user), http.StatusForbidden, "forbidden")
		e.wantError(e.do(p.method, p.path, p.body, nil, "Authorization", "Bearer "+tok.Secret), http.StatusForbidden, "token_not_allowed")
	}

	// A component this build does not have; one that serves the server.
	for _, r := range routes {
		e.wantError(e.do(r.method, fmt.Sprintf(r.path, "nope"), r.body, e.admin), http.StatusNotFound, "addon_not_found")
		e.wantError(e.do(r.method, fmt.Sprintf(r.path, "ldap"), r.body, e.admin), http.StatusBadRequest, "addon_for_server")
	}
	if got := e.do(http.MethodGet, "/api/v1/admin/addons/nope/access", "", e.admin).Body.String(); !strings.Contains(got, `"message":"No such component."`) {
		t.Errorf("unknown component: %s", got)
	}
	if got := e.do(http.MethodGet, "/api/v1/admin/addons/ldap/access", "", e.admin).Body.String(); !strings.Contains(got,
		`"message":"This component serves the server: it has no list of who can use it."`) {
		t.Errorf("server component: %s", got)
	}

	// Bodies and queries that cannot be read.
	for _, body := range []string{`{`, `{"everyone":false,"users":[],"groups":[],"extra":1}`, `{"users":[],"groups":[]}`,
		`{"everyone":"no","users":[],"groups":[]}`, `{"everyone":false,"users":["1"],"groups":[]}`} {
		e.wantError(e.putAccess("notes", body), http.StatusBadRequest, "bad_request")
	}
	for _, q := range []string{"", "everyone=maybe", "everyone=1", "everyone=false&user=abc", "everyone=false&group=1.5",
		"everyone=false&everyone=true", "everyone=false&role=2"} {
		e.wantError(e.do(http.MethodGet, "/api/v1/admin/addons/notes/access/preview?"+q, "", e.admin), http.StatusBadRequest, "bad_request")
	}

	// Rules that cannot be stored, with their field.
	many := make([]int64, 201)
	for i := range many {
		many[i] = int64(i + 1)
	}
	for _, c := range []struct{ body, query, fields string }{
		{ruleBody(true, []int64{sam}, nil), "everyone=true&user=" + strconv.FormatInt(sam, 10), `{"everyone":"with_entries"}`},
		{ruleBody(true, nil, []int64{7}), "everyone=true&group=7", `{"everyone":"with_entries"}`},
		{ruleBody(false, many[:150], many[150:]), "everyone=false" + queryOf("user", many), `{"entries":"too_many"}`},
		{ruleBody(false, []int64{9999}, nil), "", `{"users":"unknown"}`},
		{ruleBody(false, []int64{0}, nil), "everyone=false&user=0", `{"users":"unknown"}`},
		{ruleBody(false, []int64{-3}, []int64{7}), "everyone=false&user=-3", `{"users":"unknown"}`},
		{ruleBody(false, []int64{sam}, []int64{9999}), "", `{"groups":"unknown"}`},
		{ruleBody(false, nil, []int64{-1}), "everyone=false&group=-1", `{"groups":"unknown"}`},
		{ruleBody(false, []int64{9999}, []int64{9999}), "", `{"groups":"unknown","users":"unknown"}`},
	} {
		rec := e.putAccess("notes", c.body)
		e.wantError(rec, http.StatusUnprocessableEntity, "validation")
		var b struct {
			Error struct{ Fields json.RawMessage } `json:"error"`
		}
		e.decode(rec, &b)
		if string(b.Error.Fields) != c.fields {
			t.Errorf("PUT %.80s: fields %s, want %s", c.body, b.Error.Fields, c.fields)
		}
		if c.query == "" {
			continue
		}
		rec = e.do(http.MethodGet, "/api/v1/admin/addons/notes/access/preview?"+c.query, "", e.admin)
		e.wantError(rec, http.StatusUnprocessableEntity, "validation")
		e.decode(rec, &b)
		if string(b.Error.Fields) != c.fields {
			t.Errorf("preview %.80s: fields %s, want %s", c.query, b.Error.Fields, c.fields)
		}
	}
	// 200 entries pass; duplicates are dropped before they are counted.
	dup := slices.Repeat([]int64{sam}, 300)
	e.want(e.putAccess("notes", ruleBody(false, dup, []int64{7, 7})), http.StatusOK)
	if got := e.accessOf("notes").summary(); got != "chosen u:sam g:Compta 1" {
		t.Errorf("duplicates: %s", got)
	}
	e.want(e.putAccess("notes", ruleBody(true, nil, nil)), http.StatusOK)

	// The account of /admin/users/{id}/addons: as PATCH /admin/users/{id}.
	for _, id := range []string{"9999", "0", "abc"} {
		rec := e.do(http.MethodGet, "/api/v1/admin/users/"+id+"/addons", "", e.admin)
		e.wantError(rec, http.StatusNotFound, "not_found")
		patch := e.do(http.MethodPatch, "/api/v1/admin/users/"+id, `{}`, e.admin)
		if patch.Code != rec.Code || patch.Body.String() != rec.Body.String() {
			t.Errorf("user %s: %d %s, PATCH answers %d %s", id, rec.Code, rec.Body, patch.Code, patch.Body)
		}
	}

	// Nothing refused left a rule; the one saved and taken back left its lines.
	if n := count(t, e.db, `SELECT count(*) FROM addon_access`); n != 0 {
		t.Errorf("%d rules left", n)
	}
	if n := len(e.accessLines()); n != 6 {
		t.Errorf("%d lines in the journal, want the 6 of the two saves: %q", n, e.accessLines())
	}
}

func queryOf(key string, ids []int64) string {
	var b strings.Builder
	for _, id := range ids {
		fmt.Fprintf(&b, "&%s=%d", key, id)
	}
	return b.String()
}

// PUT writes the rule and its lines of the journal in one transaction, and
// exactly the lines of the contract: the mode first, then the groups, then
// the accounts, each by id, with their old and new sides; a PUT that
// changes nothing writes nothing, not even updated_at. The component is not
// added yet: its rule is chosen before the add.
func TestAddonAccessJournal(t *testing.T) {
	e := newAdminEnv(t, &fake{id: "notes"})
	sam := e.idOf("sam")
	lee := e.newUser("lee")
	if sam > lee {
		t.Fatalf("sam %d after lee %d", sam, lee)
	}
	e.exec(`INSERT INTO groups (id, name) VALUES (7, 'Compta'), (8, 'RH')`)
	e.exec(`INSERT INTO group_members (group_id, user_id) VALUES (7, ?), (8, ?)`, lee, lee)
	// An installation from 1.6.0: no row, everyone.
	if got := e.accessOf("notes").summary(); got != "everyone 3" {
		t.Fatalf("no row: %s", got)
	}
	var lines []string
	put := func(body, summary string, added ...string) {
		t.Helper()
		rec := e.putAccess("notes", body)
		e.want(rec, http.StatusOK)
		var b accessBody
		e.decode(rec, &b)
		if b.ID != "notes" || b.summary() != summary {
			t.Fatalf("PUT %s: %s %s, want %s", body, b.ID, b.summary(), summary)
		}
		if got := e.accessOf("notes").summary(); got != summary {
			t.Fatalf("GET after PUT %s: %s, want %s", body, got, summary)
		}
		for _, d := range added {
			lines = append(lines, "addon notes admin "+d)
		}
		if got := e.accessLines(); !slices.Equal(got, lines) {
			t.Fatalf("PUT %s: the journal\n%s\nwant\n%s", body, strings.Join(got, "\n"), strings.Join(lines, "\n"))
		}
	}
	updatedAt := func() int {
		return count(t, e.db, `SELECT coalesce(max(updated_at), -1) FROM addon_access WHERE addon_id = 'notes'`)
	}

	put(ruleBody(false, []int64{sam, sam}, []int64{8, 7}), "chosen u:sam g:Compta,RH 2",
		`{"kind":"everyone","new":false,"old":true}`,
		`{"group":"Compta","kind":"group","new":"allowed","old":null}`,
		`{"group":"RH","kind":"group","new":"allowed","old":null}`,
		`{"kind":"user","member":"sam","new":"allowed","old":null}`)
	// The same rule in another order: nothing written.
	e.exec(`UPDATE addon_access SET updated_at = 1`)
	put(ruleBody(false, []int64{sam}, []int64{7, 8, 7}), "chosen u:sam g:Compta,RH 2")
	if got := updatedAt(); got != 1 {
		t.Fatalf("a PUT without change wrote updated_at %d", got)
	}
	put(ruleBody(false, []int64{lee}, []int64{7}), "chosen u:lee g:Compta 1",
		`{"group":"RH","kind":"group","new":null,"old":"allowed"}`,
		`{"kind":"user","member":"sam","new":null,"old":"allowed"}`,
		`{"kind":"user","member":"lee","new":"allowed","old":null}`)
	if got := updatedAt(); got <= 1 {
		t.Fatalf("a PUT with a change left updated_at %d", got)
	}
	put(ruleBody(true, nil, nil), "everyone 3",
		`{"kind":"everyone","new":true,"old":false}`,
		`{"group":"Compta","kind":"group","new":null,"old":"allowed"}`,
		`{"kind":"user","member":"lee","new":null,"old":"allowed"}`)
	if n := count(t, e.db, `SELECT (SELECT count(*) FROM addon_access) + (SELECT count(*) FROM addon_access_entries)`); n != 0 {
		t.Fatalf("everyone left %d rows", n)
	}
	put(ruleBody(true, nil, nil), "everyone 3")
	// Nobody: a row without an entry.
	put(ruleBody(false, nil, nil), "chosen u: g: 0", `{"kind":"everyone","new":false,"old":true}`)
	if n := count(t, e.db, `SELECT count(*) FROM addon_access WHERE addon_id = 'notes'`); n != 1 {
		t.Fatalf("nobody: %d rows", n)
	}

	// One transaction: a line the journal refuses (a group named like a
	// token) takes the rule back with it.
	e.exec(`INSERT INTO groups (id, name) VALUES (9, ?)`, "orrby_"+strings.Repeat("A", 43))
	e.wantError(e.putAccess("notes", ruleBody(false, nil, []int64{9})), http.StatusInternalServerError, "internal")
	if got := e.accessOf("notes").summary(); got != "chosen u: g: 0" {
		t.Fatalf("after a refused line of the journal: %s", got)
	}
	if got := e.accessLines(); !slices.Equal(got, lines) {
		t.Fatalf("after a refused line of the journal:\n%s", strings.Join(got, "\n"))
	}
}

// preview counts the distinct enabled accounts a draft lets in, listed or
// members of a group, and says whether the administrator who asks is let
// in; it reads and writes no rule.
func TestAddonAccessPreview(t *testing.T) {
	e := newAdminEnv(t, &fake{id: "notes"})
	admin, sam := e.idOf("admin"), e.idOf("sam")
	lee, kim := e.newUser("lee"), e.newUser("kim")
	e.exec(`UPDATE users SET disabled = 1 WHERE id = ?`, kim)
	e.exec(`INSERT INTO groups (id, name) VALUES (7, 'Compta'), (8, 'RH')`)
	// A directory group absent at the last sync: the sync emptied it.
	e.exec(`INSERT INTO groups (id, name, source, external_id, directory_missing_since) VALUES (9, 'Ventes', 'ldap', 'cn=ventes', 1765000000)`)
	e.exec(`INSERT INTO group_members (group_id, user_id) VALUES (7, ?), (7, ?), (8, ?), (8, ?)`, sam, lee, lee, kim)
	preview := func(query, want string) {
		t.Helper()
		rec := e.do(http.MethodGet, "/api/v1/admin/addons/notes/access/preview?"+query, "", e.admin)
		e.want(rec, http.StatusOK)
		if got := strings.TrimSpace(rec.Body.String()); got != want {
			t.Errorf("preview %s: %s, want %s", query, got, want)
		}
	}
	id := func(n int64) string { return strconv.FormatInt(n, 10) }
	preview("everyone=true", `{"people":3,"includesYou":true}`)
	preview("everyone=false", `{"people":0,"includesYou":false}`)
	// Two groups that overlap (lee in both), a disabled member (kim).
	preview("everyone=false&group=7&group=8", `{"people":2,"includesYou":false}`)
	preview("everyone=false&group=8&user="+id(kim), `{"people":1,"includesYou":false}`)
	preview("everyone=false&user="+id(lee)+"&group=7&user="+id(lee), `{"people":2,"includesYou":false}`)
	preview("everyone=false&group=9", `{"people":0,"includesYou":false}`)
	preview("everyone=false&user="+id(admin), `{"people":1,"includesYou":true}`)
	preview("everyone=false&user=9999&group=9999", `{"people":0,"includesYou":false}`)
	e.exec(`INSERT INTO group_members (group_id, user_id) VALUES (8, ?)`, admin)
	preview("everyone=false&group=8", `{"people":2,"includesYou":true}`)
	if n := count(t, e.db, `SELECT count(*) FROM addon_access`) + len(e.accessLines()); n != 0 {
		t.Fatalf("the preview wrote %d rows", n)
	}

	// The same draft saved: the disabled account stays listed, the absent
	// group too, and neither counts.
	e.want(e.putAccess("notes", ruleBody(false, []int64{kim}, []int64{9})), http.StatusOK)
	if got := e.accessOf("notes").summary(); got != "chosen u:kim(off) g:Ventes(ldap)(missing) 0" {
		t.Errorf("saved: %s", got)
	}
}

// GET /admin/addons carries the audience and who can use each component
// that serves people; /admin/users/{id}/addons lists the added ones and
// whether the account may use each. An installation from 1.6.0 (no row)
// answers everyone everywhere.
func TestAdminAddonsCarryAccess(t *testing.T) {
	e := newAdminEnv(t, &fake{id: "calendar"}, serverPlain{&fake{id: "ldap"}}, &fake{id: "notes"}, &fake{id: "reminders"})
	e.want(e.apply(e.admin, `{"changes":[{"id":"notes","action":"add"},{"id":"ldap","action":"add"},{"id":"reminders","action":"add"}]}`), http.StatusOK)
	admin, sam := e.idOf("admin"), e.idOf("sam")
	shape := func(rec *httptest.ResponseRecorder) string {
		t.Helper()
		e.want(rec, http.StatusOK)
		var b struct {
			Addons []struct {
				ID       string          `json:"id"`
				Audience string          `json:"audience"`
				Access   json.RawMessage `json:"access"`
			} `json:"addons"`
		}
		e.decode(rec, &b)
		var out []string
		for _, a := range b.Addons {
			out = append(out, a.ID+" "+a.Audience+" "+string(a.Access))
		}
		return strings.Join(out, "\n")
	}
	list := func() string { return shape(e.do(http.MethodGet, "/api/v1/admin/addons", "", e.admin)) }
	addonsOf := func(user int64) string {
		t.Helper()
		rec := e.do(http.MethodGet, "/api/v1/admin/users/"+strconv.FormatInt(user, 10)+"/addons", "", e.admin)
		e.want(rec, http.StatusOK)
		return strings.TrimSpace(rec.Body.String())
	}
	everyone := `{"everyone":true,"users":[],"groups":[],"people":2}`
	if got, want := list(), "calendar people "+everyone+"\nldap server null\nnotes people "+everyone+"\nreminders people "+everyone; got != want {
		t.Fatalf("no row:\n%s\nwant\n%s", got, want)
	}
	if got := addonsOf(sam); got != `{"addons":[{"id":"notes","allowed":true},{"id":"reminders","allowed":true}]}` {
		t.Fatalf("sam, no row: %s", got)
	}

	e.exec(`INSERT INTO groups (id, name) VALUES (7, 'Compta')`)
	e.exec(`INSERT INTO group_members (group_id, user_id) VALUES (7, ?)`, admin)
	e.want(e.putAccess("notes", ruleBody(false, nil, []int64{7})), http.StatusOK)
	e.want(e.putAccess("calendar", ruleBody(false, []int64{sam}, nil)), http.StatusOK)
	if got := addonsOf(sam); got != `{"addons":[{"id":"notes","allowed":false},{"id":"reminders","allowed":true}]}` {
		t.Errorf("sam: %s", got)
	}
	if got := addonsOf(admin); got != `{"addons":[{"id":"notes","allowed":true},{"id":"reminders","allowed":true}]}` {
		t.Errorf("admin: %s", got)
	}
	notes := `{"everyone":false,"users":[],"groups":[{"id":7,"name":"Compta","source":"local"}],"people":1}`
	calendar := `{"everyone":false,"users":[{"id":` + strconv.FormatInt(sam, 10) + `,"name":"sam","disabled":false}],"groups":[],"people":1}`
	if got, want := list(), "calendar people "+calendar+"\nldap server null\nnotes people "+notes+"\nreminders people "+everyone; got != want {
		t.Errorf("with rules:\n%s\nwant\n%s", got, want)
	}
	// The answer of an apply carries them too; a removed component is no
	// longer listed for an account.
	applied := shape(e.apply(e.admin, `{"changes":[{"id":"reminders","action":"remove"}]}`))
	if want := "calendar people " + calendar + "\nldap server null\nnotes people " + notes + "\nreminders people " + everyone; applied != want {
		t.Errorf("apply:\n%s\nwant\n%s", applied, want)
	}
	if got := addonsOf(sam); got != `{"addons":[{"id":"notes","allowed":false}]}` {
		t.Errorf("sam after the removal: %s", got)
	}
}

// Deleting an account or a group takes it out of the rules, and the last
// one leaves nobody, never everyone; neither writes an addon.access line.
// Removing a component keeps its rule for the next add; erasing its data
// erases its rule, so the next add is open to everyone.
func TestAddonAccessAfterDeletions(t *testing.T) {
	e := newAdminEnv(t, &fake{id: "notes"}, &fake{id: "calendar"})
	e.want(e.apply(e.admin, `{"changes":[{"id":"notes","action":"add"},{"id":"calendar","action":"add"}]}`), http.StatusOK)
	sam, lee := e.idOf("sam"), e.newUser("lee")
	e.exec(`INSERT INTO groups (id, name) VALUES (7, 'Compta')`)
	e.want(e.putAccess("notes", ruleBody(false, []int64{lee}, nil)), http.StatusOK)
	e.want(e.putAccess("calendar", ruleBody(false, nil, []int64{7})), http.StatusOK)
	lines := len(e.accessLines())

	e.want(e.do(http.MethodDelete, "/api/v1/admin/users/"+strconv.FormatInt(lee, 10), "", e.admin), http.StatusNoContent)
	e.want(e.do(http.MethodDelete, "/api/v1/admin/groups/7", "", e.admin), http.StatusNoContent)
	for _, id := range []string{"notes", "calendar"} {
		if got := e.accessOf(id).summary(); got != "chosen u: g: 0" {
			t.Errorf("%s after the deletions: %s", id, got)
		}
	}
	if n := count(t, e.db, `SELECT count(*) FROM addon_access`); n != 2 {
		t.Errorf("%d rules left, want both, empty", n)
	}
	if got := len(e.accessLines()); got != lines {
		t.Errorf("the deletions wrote %d addon.access lines", got-lines)
	}

	// Removed with its data kept: the rule stays, and holds again once added.
	e.want(e.putAccess("notes", ruleBody(false, []int64{sam}, nil)), http.StatusOK)
	e.want(e.apply(e.admin, `{"changes":[{"id":"notes","action":"remove","data":"keep"}]}`), http.StatusOK)
	if got := e.accessOf("notes").summary(); got != "chosen u:sam g: 1" {
		t.Errorf("removed: %s", got)
	}
	e.want(e.apply(e.admin, `{"changes":[{"id":"notes","action":"add"}]}`), http.StatusOK)
	if got := e.accessOf("notes").summary(); got != "chosen u:sam g: 1" {
		t.Errorf("added again: %s", got)
	}

	// Erased: the rule goes in the same change, and only that one.
	e.want(e.apply(e.admin, e.erases(e.erase("notes", "added"))), http.StatusOK)
	if n := count(t, e.db, `SELECT count(*) FROM addon_access WHERE addon_id = 'notes'`) +
		count(t, e.db, `SELECT count(*) FROM addon_access_entries WHERE addon_id = 'notes'`); n != 0 {
		t.Errorf("erased: %d rows of its rule left", n)
	}
	if got := e.accessOf("calendar").summary(); got != "chosen u: g: 0" {
		t.Errorf("the other rule after the erase: %s", got)
	}
	e.want(e.apply(e.admin, `{"changes":[{"id":"notes","action":"add"}]}`), http.StatusOK)
	if got := e.accessOf("notes").summary(); got != "everyone 2" {
		t.Errorf("added after the erase: %s", got)
	}
}

// Saving who can use a component asks no recent confirmation, like PUT
// /nodes/{id}/access: from a session whose confirmation no longer holds,
// a write that asks one is refused, and the rule is still saved.
func TestAddonAccessAsksNoConfirmation(t *testing.T) {
	e := newAdminEnv(t, &fake{id: "notes"})
	sam := e.idOf("sam")
	e.exec(`UPDATE sessions SET confirmed_at = NULL`)
	e.wantError(e.do(http.MethodPost, "/api/v1/admin/users",
		`{"username":"ghost","password":"user-password-1","isAdmin":false}`, e.admin), http.StatusForbidden, "confirm_required")
	e.want(e.putAccess("notes", ruleBody(false, []int64{sam}, nil)), http.StatusOK)
	if got := e.accessOf("notes").summary(); got != "chosen u:sam g: 1" {
		t.Fatalf("after the unconfirmed PUT: %s", got)
	}
	e.want(e.putAccess("notes", ruleBody(true, nil, nil)), http.StatusOK)
	if got := e.accessOf("notes").summary(); !strings.HasPrefix(got, "everyone ") {
		t.Fatalf("back to everyone: %s", got)
	}
}
