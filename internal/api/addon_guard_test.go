package api

import (
	"context"
	"database/sql"
	"encoding/base64"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/quelquun667/orrby/internal/db/store"
)

// The guard "who can use it" on every path by which a person reaches a
// component (#78). A component closed to the account answers exactly as
// one never added (R3): same status, code, body and headers but Date.

// guardAddons is a fakeAddons whose states a test changes between two
// requests (closed, then absent), and whose Added follows them.
type guardAddons struct {
	mu       sync.Mutex
	states   map[string]AddonState
	handlers map[string]http.Handler
}

func (g *guardAddons) Route(id string) (http.Handler, AddonState) {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.handlers[id], g.states[id]
}

func (g *guardAddons) Added() []AddedAddon {
	g.mu.Lock()
	defer g.mu.Unlock()
	var out []AddedAddon
	for _, id := range slices.Sorted(maps.Keys(g.states)) {
		if s := g.states[id]; s != AddonAbsent {
			out = append(out, AddedAddon{ID: id, InError: s == AddonInError})
		}
	}
	return out
}

func (*guardAddons) ForServer(id string) bool { return id == "ldap" }

func (g *guardAddons) set(id string, s AddonState) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.states[id] = s
}

// guardEnv: admin, sam (in no group) and lee (in the group Compta, 7).
type guardEnv struct {
	*testEnv
	reg                *guardAddons
	admin, sam, lee    *http.Cookie
	samID, leeID       int64
	samToken, leeToken string
}

func newGuardEnv(t *testing.T) *guardEnv {
	t.Helper()
	teapot := func(id string) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("X-Addon", id)
			w.WriteHeader(http.StatusTeapot)
		})
	}
	reg := &guardAddons{states: map[string]AddonState{}, handlers: map[string]http.Handler{}}
	for _, id := range []string{"notes", "reminders", "caldav", "webdav", "broken", "ldap"} {
		reg.states[id], reg.handlers[id] = AddonRunning, teapot(id)
	}
	reg.states["broken"] = AddonInError
	e := newEnv(t, func(o *Options) { o.Addons = reg })
	g := &guardEnv{testEnv: e, reg: reg, admin: e.setupAdmin()}
	g.samID = e.createUser(g.admin, "sam", false)
	g.leeID = e.createUser(g.admin, "lee", false)
	g.sam = sessionCookieOf(t, e.login("sam", userPassword, false))
	g.lee = sessionCookieOf(t, e.login("lee", userPassword, false))
	e.exec(`INSERT INTO groups (id, name) VALUES (7, 'Compta')`)
	e.exec(`INSERT INTO group_members (group_id, user_id) VALUES (7, ?)`, g.leeID)
	g.samToken = e.newToken(g.sam, "read_write").Secret
	g.leeToken = e.newToken(g.lee, "read_write").Secret
	return g
}

// onlyCompta sets the rule of each addon to the group Compta: lee in, sam
// and the administrator out. A rule set after the migration.
func (g *guardEnv) onlyCompta(ids ...string) {
	g.t.Helper()
	for _, id := range ids {
		g.exec(`INSERT INTO addon_access (addon_id, updated_at) VALUES (?, 1)`, id)
		g.exec(`INSERT INTO addon_access_entries (addon_id, principal_type, principal_id) VALUES (?, 'group', 7)`, id)
	}
}

func basic(user, secret string) reqOpt {
	return withHeader("Authorization", "Basic "+base64.StdEncoding.EncodeToString([]byte(user+":"+secret)))
}

// sameAnswer fails unless closed and absent are the same answer: status,
// body and every header but Date.
func sameAnswer(t *testing.T, what string, closed, absent *httptest.ResponseRecorder) {
	t.Helper()
	if closed.Code != absent.Code || closed.Body.String() != absent.Body.String() {
		t.Errorf("%s: closed %d %q, absent %d %q", what, closed.Code, closed.Body.String(), absent.Code, absent.Body.String())
	}
	ch, ah := closed.Header().Clone(), absent.Header().Clone()
	ch.Del("Date")
	ah.Del("Date")
	if fmt.Sprint(ch) != fmt.Sprint(ah) {
		t.Errorf("%s: headers differ:\nclosed %v\nabsent %v", what, ch, ah)
	}
}

// Inventory 1, 2, 3, 16, 18 and 4: the routes of a closed component, by
// session, bearer token and Basic on the drive and calendar addresses,
// answer as for a component never added, in error, with the exports off,
// on its import routes, and the confirmation asked the same.
func TestAddonGuardRoutesAnswerAsAbsent(t *testing.T) {
	g := newGuardEnv(t)
	g.onlyCompta("notes", "broken", "caldav", "webdav")
	// The exports off (team audience): an export route of a closed
	// component is 404, not 403 export_disabled.
	g.exec(`UPDATE settings SET value = 'team' WHERE key = 'audience'`)

	cases := []struct {
		name, method, path, addon string
		opt                       reqOpt
	}{
		{"session", http.MethodGet, "/api/v1/addons/notes/items/1", "notes", withCookie(g.sam)},
		{"bearer", http.MethodGet, "/api/v1/addons/notes/items/1", "notes", bearer(g.samToken)},
		{"session, in error", http.MethodGet, "/api/v1/addons/broken/items", "broken", withCookie(g.sam)},
		{"bearer, in error", http.MethodGet, "/api/v1/addons/broken/items", "broken", bearer(g.samToken)},
		{"session, export off", http.MethodGet, "/api/v1/addons/notes/export", "notes", withCookie(g.sam)},
		{"session, import", http.MethodPost, "/api/v1/addons/notes/import/merge", "notes", withCookie(g.sam)},
		{"bearer, import", http.MethodPost, "/api/v1/addons/notes/import/merge", "notes", bearer(g.samToken)},
		{"basic, caldav", "PROPFIND", "/api/v1/addons/caldav/calendars/", "caldav", basic("sam", g.samToken)},
		{"basic, caldav item", http.MethodPut, "/api/v1/addons/caldav/calendars/2/events/a.ics", "caldav", basic("sam", g.samToken)},
		{"basic, webdav", "PROPFIND", "/api/v1/addons/webdav/", "webdav", basic("sam", g.samToken)},
	}
	for _, c := range cases {
		closed := g.do(c.method, c.path, "{}", c.opt)
		if closed.Code != http.StatusNotFound || !strings.Contains(closed.Body.String(), `"addon_not_found"`) {
			t.Errorf("%s: closed: %d %s, want 404 addon_not_found", c.name, closed.Code, closed.Body.String())
		}
		before := g.reg.states[c.addon]
		g.reg.set(c.addon, AddonAbsent)
		absent := g.do(c.method, c.path, "{}", c.opt)
		g.reg.set(c.addon, before)
		sameAnswer(t, c.name, closed, absent)
	}

	// The accounts in the rule, and a component without a rule (as after
	// the update from 1.6.0): served.
	for _, c := range []struct {
		name, method, path string
		opt                reqOpt
		want               int
	}{
		{"lee, session", http.MethodGet, "/api/v1/addons/notes/items/1", withCookie(g.lee), http.StatusTeapot},
		{"lee, bearer", http.MethodGet, "/api/v1/addons/notes/items/1", bearer(g.leeToken), http.StatusTeapot},
		{"lee, basic", "PROPFIND", "/api/v1/addons/caldav/calendars/", basic("lee", g.leeToken), http.StatusTeapot},
		{"lee, in error", http.MethodGet, "/api/v1/addons/broken/items", withCookie(g.lee), http.StatusServiceUnavailable},
		{"lee, export off", http.MethodGet, "/api/v1/addons/notes/export", withCookie(g.lee), http.StatusForbidden},
		{"sam, no rule", http.MethodGet, "/api/v1/addons/reminders/summary", withCookie(g.sam), http.StatusTeapot},
		{"sam, server component", http.MethodGet, "/api/v1/addons/ldap/status", withCookie(g.sam), http.StatusTeapot},
		{"admin, not in the rule", http.MethodGet, "/api/v1/addons/notes/items/1", withCookie(g.admin), http.StatusNotFound},
	} {
		if w := g.do(c.method, c.path, nil, c.opt); w.Code != c.want {
			t.Errorf("%s: %d %s, want %d", c.name, w.Code, w.Body.String(), c.want)
		}
	}

	// Inventory 4: a write that asks a recent confirmation is asked it the
	// same way, closed or absent.
	g.staleBy()
	closed := g.do(http.MethodPost, "/api/v1/addons/notes/import/replace", "{}", withCookie(g.sam))
	if closed.Code != http.StatusForbidden || !strings.Contains(closed.Body.String(), "confirm_required") {
		t.Errorf("import/replace with a stale confirmation: %d %s", closed.Code, closed.Body.String())
	}
	g.reg.set("notes", AddonAbsent)
	sameAnswer(t, "confirm_required", closed, g.do(http.MethodPost, "/api/v1/addons/notes/import/replace", "{}", withCookie(g.sam)))
	g.reg.set("notes", AddonRunning)

	// Opened again (the rule back to everyone): served at the next request.
	g.exec(`DELETE FROM addon_access WHERE addon_id = 'notes'`)
	if w := g.do(http.MethodGet, "/api/v1/addons/notes/items/1", nil, withCookie(g.sam)); w.Code != http.StatusTeapot {
		t.Errorf("opened again: %d", w.Code)
	}
	// A read error is a 500, never "allowed".
	breakRules(g.testEnv)
	if w := g.do(http.MethodGet, "/api/v1/addons/notes/items/1", nil, withCookie(g.sam)); w.Code != http.StatusInternalServerError {
		t.Errorf("the rules unreadable: %d %s, want 500", w.Code, w.Body.String())
	}
}

// breakRules drops the rule tables (and their triggers): every read of a
// rule fails.
func breakRules(e *testEnv) {
	e.t.Helper()
	for _, q := range []string{
		`DROP TRIGGER users_delete_addon_access`, `DROP TRIGGER groups_delete_addon_access`,
		`DROP TRIGGER groups_insert_forget_addon_access`,
		`DROP TABLE addon_access_entries`, `DROP TABLE addon_access`,
	} {
		e.exec(q)
	}
}

// countingDB counts the queries by their sqlc name.
type countingDB struct {
	store.DBTX
	mu    sync.Mutex
	names map[string]int
}

func (c *countingDB) note(q string) {
	if name, ok := strings.CutPrefix(q, "-- name: "); ok {
		name, _, _ = strings.Cut(name, " ")
		c.mu.Lock()
		c.names[name]++
		c.mu.Unlock()
	}
}

func (c *countingDB) QueryContext(ctx context.Context, q string, args ...any) (*sql.Rows, error) {
	c.note(q)
	return c.DBTX.QueryContext(ctx, q, args...)
}

func (c *countingDB) QueryRowContext(ctx context.Context, q string, args ...any) *sql.Row {
	c.note(q)
	return c.DBTX.QueryRowContext(ctx, q, args...)
}

// countReads replaces the server's queries by counted ones; reads returns
// how many times the rules (any query of addon_access) and the account's
// groups were read since the last call.
func countReads(srv *Server, db *sql.DB) (reads func() (rules, groups int)) {
	c := &countingDB{DBTX: db, names: map[string]int{}}
	srv.q = store.New(c)
	return func() (int, int) {
		c.mu.Lock()
		defer c.mu.Unlock()
		rules := c.names["ListAddonAccessRules"] + c.names["GetAddonAccessRule"] + c.names["ListAddonAccessEntries"]
		groups := c.names["ListUserGroupIDs"]
		clear(c.names)
		return rules, groups
	}
}

// Inventory 5: GET /auth/me leaves out a closed component, in error or
// not; the rules are read once, the groups at most once.
func TestAuthMeLeavesClosedAddonsOut(t *testing.T) {
	g := newGuardEnv(t)
	me := func(c *http.Cookie) string {
		t.Helper()
		w := g.do(http.MethodGet, "/api/v1/auth/me", nil, withCookie(c))
		wantStatus(t, w, http.StatusOK)
		var ids []string
		for _, part := range strings.Split(w.Body.String(), `{"id":"`)[1:] {
			if id, rest, ok := strings.Cut(part, `","state":"`); ok {
				state, _, _ := strings.Cut(rest, `"`)
				ids = append(ids, id+":"+state)
			}
		}
		return strings.Join(ids, " ")
	}
	all := "broken:error caldav:added ldap:added notes:added reminders:added webdav:added"
	if got := me(g.sam); got != all {
		t.Fatalf("no rule (as after the update): %s, want %s", got, all)
	}
	reads := countReads(g.srv, g.db)
	g.onlyCompta("notes", "broken", "ldap")
	if got, want := me(g.sam), "caldav:added ldap:added reminders:added webdav:added"; got != want {
		t.Errorf("sam: %s, want %s", got, want)
	}
	if rules, groups := reads(); rules != 1 || groups != 1 {
		t.Errorf("/auth/me read the rules %d times and the groups %d times, want 1 and 1", rules, groups)
	}
	if got := me(g.lee); got != all {
		t.Errorf("lee, in the group: %s, want %s", got, all)
	}
	if got, want := me(g.admin), "caldav:added ldap:added reminders:added webdav:added"; got != want {
		t.Errorf("the administrator, not in the rule: %s, want %s", got, want)
	}
	w := g.do(http.MethodGet, "/api/v1/auth/me", nil, withCookie(g.sam))
	if strings.Contains(w.Body.String(), `"notes"`) || strings.Contains(w.Body.String(), `"broken"`) {
		t.Errorf("a closed component shows in /auth/me: %s", w.Body.String())
	}
	breakRules(g.testEnv)
	if w := g.do(http.MethodGet, "/api/v1/auth/me", nil, withCookie(g.sam)); w.Code != http.StatusInternalServerError {
		t.Errorf("the rules unreadable: %d, want 500", w.Code)
	}
}

// Inventory 6: a closed component is not asked, nor listed unavailable;
// the rules are read once for the request.
func TestSearchSkipsClosedAddons(t *testing.T) {
	f := searchWorld(t)
	f.srv.searchers = func() []Searcher {
		return []Searcher{fakeSearcher{id: "notes"}, fakeSearcher{id: "calendar", err: fmt.Errorf("boom")},
			fakeSearcher{id: "reminders"}}
	}
	reads := countReads(f.srv, f.db)
	got := f.search(f.alexC, "ecole")
	if len(got.Addons) != 2 || !slices.Equal(got.Unavailable, []string{"calendar"}) {
		t.Fatalf("no rule: %+v %v", got.Addons, got.Unavailable)
	}
	// The search of the files reads the account's groups too: base.
	rules, base := reads()
	if rules != 1 {
		t.Errorf("no rule: the rules read %d times, want 1", rules)
	}
	// notes and calendar: the group 9, which alex is not in.
	f.exec(`INSERT INTO groups (id, name) VALUES (9, 'RH')`)
	for _, id := range []string{"notes", "calendar"} {
		f.exec(`INSERT INTO addon_access (addon_id, updated_at) VALUES (?, 1)`, id)
		f.exec(`INSERT INTO addon_access_entries (addon_id, principal_type, principal_id) VALUES (?, 'group', 9)`, id)
	}
	got = f.search(f.alexC, "ecole")
	if len(got.Addons) != 1 || got.Addons[0].Addon != "reminders" || len(got.Unavailable) != 0 {
		t.Errorf("notes and calendar closed: %+v %v, want reminders only and none unavailable", got.Addons, got.Unavailable)
	}
	if rules, groups := reads(); rules != 1 || groups != base+1 {
		t.Errorf("two rules that need the groups: the rules read %d times and the groups %d more, want 1 and 1", rules, groups-base)
	}
	got = f.search(f.adminC, "ecole")
	if len(got.Addons) != 1 || got.Addons[0].Addon != "reminders" {
		t.Errorf("the administrator, not in the rules: %+v", got.Addons)
	}
}

// Inventory 7 and 8: the links of a closed component are neither shown,
// asked about, nor listed unavailable, even linked by someone else on a
// shared file; the linked-by-me badge ignores them; the rules are read
// once per request.
func TestLinksSkipClosedAddons(t *testing.T) {
	f := newLinksTest(t)
	alex, admin := f.alex.ID, f.admin.ID
	f.entry(200, nil, admin, "read")
	f.addNode("proj", 200, "", "Projects", true)
	f.addFile("plan", 200, "proj", "plan.txt", "p")
	f.notes.own("a1", alex, "Kickoff notes")
	f.link(alex, "a1", "plan")
	f.setAddons(LinkingAddon{ID: "notes", Target: f.notes}, LinkingAddon{ID: "cal"})

	open := `{"groups":[{"addon":"notes","items":[{"id":"a1","title":"Kickoff notes","path":"/a/notes/a1"}]}],"unavailable":["cal"]}` + "\n"
	if got := f.linksBody(f.alexC, "plan"); got != open {
		t.Fatalf("no rule: %s, want %s", got, open)
	}
	if list := f.body(f.alexC, "/api/v1/nodes/proj/children"); !strings.Contains(list, `"linkedByMe":true`) {
		t.Fatalf("no rule: alex's link is not marked: %s", list)
	}
	// Both closed to alex: the rules name the administrator only.
	for _, id := range []string{"notes", "cal"} {
		f.exec(`INSERT INTO addon_access (addon_id, updated_at) VALUES (?, 1)`, id)
		f.exec(`INSERT INTO addon_access_entries (addon_id, principal_type, principal_id) VALUES (?, 'user', ?)`, id, admin)
	}
	reads := countReads(f.srv, f.db)
	asked := f.notes.asked()
	if got, want := f.linksBody(f.alexC, "plan"), `{"groups":[],"unavailable":[]}`+"\n"; got != want {
		t.Errorf("closed: %s, want %s", got, want)
	}
	if rules, _ := reads(); rules != 1 {
		t.Errorf("GET /links read the rules %d times, want 1", rules)
	}
	for _, target := range []string{"/api/v1/nodes/proj/children", "/api/v1/nodes/plan", "/api/v1/recent"} {
		if body := f.body(f.alexC, target); strings.Contains(body, `"linkedByMe":true`) {
			t.Errorf("%s: a link of a closed component is marked: %s", target, body)
		}
	}
	if n := f.notes.asked(); n != asked {
		t.Errorf("the closed component was asked %d times", n-asked)
	}
	// The administrator, in the rule, sees the link alex made: the
	// component is open to them.
	if got := f.linksBody(f.adminC, "plan"); !strings.Contains(got, `"addon":"notes"`) {
		t.Errorf("the administrator, in the rule: %s", got)
	}
}
