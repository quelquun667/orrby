package entra

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/quelquun667/orrby/internal/addon"
	"github.com/quelquun667/orrby/internal/addons/entra/fakegraph"
)

// runTest posts "Test the connection" with s (and secret when not "").
func runTest(t *testing.T, e *env, s Settings, withSecret *string) TestReport {
	t.Helper()
	e.a.mu.Lock()
	e.a.tests = nil
	e.a.mu.Unlock()
	body := map[string]any{"settings": s}
	if withSecret != nil {
		body["secret"] = *withSecret
	}
	rec := e.call(t, http.MethodPost, "/test", body)
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /test: %d %s", rec.Code, rec.Body)
	}
	var rep TestReport
	if err := json.Unmarshal(rec.Body.Bytes(), &rep); err != nil {
		t.Fatal(err)
	}
	return rep
}

func TestTestConnectionSteps(t *testing.T) {
	two := baseSettings()
	two.Groups = []string{gStaff, gPublic}
	cases := []struct {
		name     string
		s        Settings
		prepare  func(e *env)
		secret   *string
		step     int
		key      string
		check    func(t *testing.T, rep TestReport)
		noSecret bool
	}{
		{name: "ok", s: two, check: func(t *testing.T, rep TestReport) {
			// gina, a guest, is left out as the sync leaves her (the trial of 1.11.0).
			if !rep.OK || rep.People != 3 || rep.GuestsSkipped != 1 || rep.PeopleAtLeast || len(rep.Groups) != 2 || rep.Groups[0].Name != "Staff" ||
				len(rep.Warnings) != 1 || rep.Warnings[0].Key != keyWarnGroupPublic || rep.Warnings[0].Group.ID != gPublic {
				t.Errorf("%+v", rep)
			}
		}},
		{name: "ok with the guests", s: func() Settings { g := two; g.IncludeGuests = true; return g }(), check: func(t *testing.T, rep TestReport) {
			if !rep.OK || rep.People != 4 || rep.GuestsSkipped != 0 {
				t.Errorf("%+v", rep)
			}
		}},
		{name: "tenant unknown", s: baseSettings(), prepare: func(e *env) { e.f.SetTokenFault(fakegraph.TokenNoTenant, "") }, step: 1, key: keyTenantUnknown},
		{name: "app unknown", s: baseSettings(), prepare: func(e *env) { e.f.SetTokenFault(fakegraph.TokenUnauthorized, "") }, step: 1, key: keyAppUnknown},
		{name: "secret wrong", s: baseSettings(), secret: ptr("wrong-secret"), step: 1, key: keySecretWrong},
		{name: "secret expired", s: baseSettings(), prepare: func(e *env) { e.f.SetTokenFault(fakegraph.TokenExpired, "") }, step: 1, key: keySecretExpired},
		{name: "scope", s: baseSettings(), prepare: func(e *env) { e.f.SetTokenFault(fakegraph.TokenBadScope, "") }, step: 1, key: keyScopeInvalid},
		{name: "unreachable", s: baseSettings(), prepare: func(e *env) { e.f.Close() }, step: 1, key: keyUnreachable},
		{name: "no secret", s: baseSettings(), noSecret: true, step: 1, key: keyNoSecret},
		{name: "users permission", s: baseSettings(), prepare: func(e *env) { e.f.Forbid("/v1.0/users") }, step: 2, key: keyPermission,
			check: func(t *testing.T, rep TestReport) {
				if rep.Permission != permUsers {
					t.Errorf("%+v", rep)
				}
			}},
		{name: "groups permission", s: baseSettings(), prepare: func(e *env) { e.f.Forbid("/v1.0/groups") }, step: 2, key: keyPermission,
			check: func(t *testing.T, rep TestReport) {
				if rep.Permission != permGroups {
					t.Errorf("%+v", rep)
				}
			}},
		{name: "members permission", s: baseSettings(), prepare: func(e *env) { e.f.Forbid("/v1.0/groups/" + gAdmins + "/") }, step: 3, key: keyPermission},
		{name: "group not found", s: Settings{Cloud: "global", TenantID: tenant, ClientID: clientID, Groups: []string{gMissing}, IntervalMinutes: 60},
			step: 3, key: keyGroupNotFound, check: func(t *testing.T, rep TestReport) {
				if rep.Group == nil || rep.Group.ID != gMissing {
					t.Errorf("%+v", rep)
				}
			}},
		{name: "group hidden", s: Settings{Cloud: "global", TenantID: tenant, ClientID: clientID, Groups: []string{gHidden}, IntervalMinutes: 60},
			step: 3, key: keyGroupHidden, check: func(t *testing.T, rep TestReport) {
				if rep.Group == nil || rep.Group.Name != "Secret club" {
					t.Errorf("%+v", rep)
				}
			}},
		{name: "admin group open", s: Settings{Cloud: "global", TenantID: tenant, ClientID: clientID, Groups: []string{gStaff}, AdminGroup: gPublic, IntervalMinutes: 60},
			step: 3, key: keyAdminOpen, check: func(t *testing.T, rep TestReport) {
				if rep.Group == nil || rep.Group.ID != gPublic || rep.Group.Name != "Everyone" {
					t.Errorf("%+v", rep)
				}
			}},
		{name: "sso missing", s: baseSettings(), prepare: func(e *env) { e.dir.sso = addon.SSOStatus{} }, step: 4, key: keySSOMissing},
		{name: "sso other tenant", s: baseSettings(), prepare: func(e *env) {
			e.dir.sso.Issuer = "https://login.microsoftonline.com/99999999-1111-4111-8111-111111111111/v2.0"
		}, step: 4, key: keySSOOtherTenant, check: func(t *testing.T, rep TestReport) {
			if rep.Issuer != ssoIssuer {
				t.Errorf("issuer %q", rep.Issuer)
			}
		}},
		{name: "sso no profile", s: baseSettings(), prepare: func(e *env) { e.dir.sso.Profile = false }, step: 4, key: keySSONoProfile},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			e := setup(t, tenantData(), baseSettings())
			if c.noSecret {
				_ = e.h.Secrets().Delete(t.Context(), secretField)
			}
			if c.prepare != nil {
				c.prepare(e)
			}
			before := len(e.dir.recorded())
			rep := runTest(t, e, c.s, c.secret)
			if c.step != 0 && (rep.OK || rep.Step != c.step || rep.Key != c.key) {
				t.Errorf("report %+v; want step %d %s", rep, c.step, c.key)
			}
			if c.check != nil {
				c.check(t, rep)
			}
			if n := len(e.dir.applied()); n != 0 {
				t.Error("the test handed a snapshot to the core")
			}
			evs := e.dir.recorded()[before:]
			want := "ok"
			if c.step != 0 {
				want = c.key
			}
			if len(evs) != 1 || evs[0].Action != addon.DirectoryEntraTested || evs[0].Reason != want || evs[0].Target != "global" {
				t.Errorf("lines %+v", evs)
			}
		})
	}
}

func TestTestConnectionRefusals(t *testing.T) {
	e := setup(t, tenantData(), baseSettings())
	if rec := e.call(t, http.MethodPost, "/test", map[string]any{"settings": map[string]any{"tenantId": "common"}}); rec.Code != http.StatusUnprocessableEntity ||
		problemKey(t, rec) != "addon_settings_invalid" {
		t.Errorf("bad settings: %d %s", rec.Code, rec.Body)
	}
	if rec := e.call(t, http.MethodPost, "/test", map[string]any{"settings": baseSettings(), "secret": ""}); rec.Code != http.StatusUnprocessableEntity ||
		problemKey(t, rec) != "addon_entra_secret_invalid" {
		t.Errorf("empty secret: %d %s", rec.Code, rec.Body)
	}
	other := baseSettings()
	other.TenantID = "99999999-1111-4111-8111-111111111111"
	if rep := runTest(t, e, other, nil); rep.Key != keyNoSecret {
		t.Errorf("the stored secret was sent to another tenant: %+v", rep)
	}
	if _, err := e.h.Secrets().Get(t.Context(), secretField); err != nil {
		t.Error("a test of other settings erased the stored secret")
	}
	for i := range testsPerMinute + 1 {
		rec := e.call(t, http.MethodPost, "/test", map[string]any{"settings": baseSettings()})
		if i == testsPerMinute && rec.Code != http.StatusTooManyRequests {
			t.Errorf("test %d: %d", i+1, rec.Code)
		}
	}
}

func TestSearchGroups(t *testing.T) {
	e := setup(t, tenantData(), baseSettings())
	rec := e.call(t, http.MethodGet, "/groups?q=e", nil)
	var out struct {
		Groups []GroupHit `json:"groups"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil || rec.Code != http.StatusOK {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	kinds := map[string]string{}
	for _, g := range out.Groups {
		kinds[g.Name] = g.Kind
	}
	if kinds["Everyone"] != "microsoft365" || kinds["Team"] != "security" || len(out.Groups) != 3 {
		t.Errorf("hits %+v", out.Groups)
	}
	rec = e.call(t, http.MethodGet, "/groups?q="+gStaff, nil)
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil || len(out.Groups) != 1 || out.Groups[0].Name != "Staff" {
		t.Errorf("by id: %s", rec.Body)
	}
	rec = e.call(t, http.MethodGet, "/groups?q="+gMissing, nil)
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil || rec.Code != http.StatusOK || len(out.Groups) != 0 {
		t.Errorf("unknown id: %d %s", rec.Code, rec.Body)
	}
	for _, q := range []string{"", "%01", "a%0Ab", string(make([]byte, 0)) + "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"} {
		if rec := e.call(t, http.MethodGet, "/groups?q="+q, nil); rec.Code != http.StatusUnprocessableEntity {
			t.Errorf("q=%q: %d", q, rec.Code)
		}
	}
	e.f.Forbid("/v1.0/groups")
	if rec := e.call(t, http.MethodGet, "/groups?q=x", nil); rec.Code != http.StatusBadGateway || problemKey(t, rec) != keyPermission {
		t.Errorf("403: %d %s", rec.Code, rec.Body)
	}
	_ = e.h.Secrets().Delete(t.Context(), secretField)
	if rec := e.call(t, http.MethodGet, "/groups?q=x", nil); rec.Code != http.StatusConflict {
		t.Errorf("no secret: %d", rec.Code)
	}
}

func TestSearchGroupsEscapes(t *testing.T) {
	e := setup(t, tenantData(), baseSettings())
	rec := e.call(t, http.MethodGet, "/groups?q="+"a%26%24top%3D999%23", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	rec = e.call(t, http.MethodGet, "/groups?q="+`%22%5C`, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	var searches []fakegraph.Request
	for _, r := range e.f.Requests() {
		if r.Path == "/v1.0/groups" {
			searches = append(searches, r)
		}
	}
	if len(searches) != 2 {
		t.Fatalf("%d searches", len(searches))
	}
	q := searches[0].Query
	if len(q["$search"]) != 1 || q.Get("$search") != `"displayName:a&$top=999#"` || len(q["$top"]) != 1 || q.Get("$top") != "25" ||
		q.Get("$count") != "true" || q.Get("$select") != selectSearch || searches[0].Header.Get("ConsistencyLevel") != "eventual" {
		t.Errorf("query %v", q)
	}
	if got := searches[1].Query.Get("$search"); got != `"displayName:\"\\"` {
		t.Errorf("escaped %q", got)
	}
}
