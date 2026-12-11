package api

import (
	"net/http"
	"testing"

	"github.com/quelquun667/orrby/internal/addon"
)

// F5 crossed with an account the directory takes over: a local account that
// still holds a temporary password and is then linked to the directory must
// not stay stuck: a directory account cannot change its password in Orrby
// (409 not_local on /account/password) and every other route is 403.
func TestLinkedAccountIsNotStuckOnATemporaryPassword(t *testing.T) {
	e, admin := newDirEnv(t, &fakeDirectory{verify: dirOK("g-sam", "sam", true)})
	e.createUser(admin, "sam", false)
	if _, _, err := e.srv.ResetPassword(t.Context(), "test", "sam", false); err != nil {
		t.Fatal(err)
	}
	e.exec(`INSERT INTO directory_conflicts (kind, source, external_id, wanted_name, local_id, found_at)
		SELECT 'user', 'ldap', 'g-sam', 'sam', id, 1 FROM users WHERE username = 'sam'`)
	link := "/api/v1/admin/directory/conflicts/" + dirItoa(e.count(`SELECT id FROM directory_conflicts`)) + "/link"
	wantStatus(t, e.do(http.MethodPost, link, map[string]any{}, withCookie(admin)), http.StatusNoContent)
	c := sessionCookieOf(t, e.login("sam", "Directory-pass1", false))
	wantStatus(t, e.do(http.MethodGet, "/api/v1/home", nil, withCookie(c)), http.StatusOK)
}

// F4/F6 crossed with the directory: an account an administrator disabled,
// then linked to the directory, is not enabled again by a sync.
func TestLinkedAdminDisabledAccountStaysDisabled(t *testing.T) {
	e, admin := newDirEnv(t, &fakeDirectory{verify: dirOK("g-sam", "sam", true)})
	id := e.createUser(admin, "sam", false)
	wantStatus(t, e.do(http.MethodPatch, "/api/v1/admin/users/"+dirItoa(int(id)), map[string]any{"disabled": true}, withCookie(admin)), http.StatusOK)
	e.exec(`INSERT INTO directory_conflicts (kind, source, external_id, wanted_name, local_id, found_at)
		SELECT 'user', 'ldap', 'g-sam', 'sam', id, 1 FROM users WHERE username = 'sam'`)
	link := "/api/v1/admin/directory/conflicts/" + dirItoa(e.count(`SELECT id FROM directory_conflicts`)) + "/link"
	wantStatus(t, e.do(http.MethodPost, link, map[string]any{}, withCookie(admin)), http.StatusNoContent)
	if _, err := e.srv.DirectoryLayer().ApplySync(t.Context(), addon.Snapshot{Users: []addon.DirectoryUser{
		{ExternalID: "g-sam", Username: "sam"}, {ExternalID: "g-lou", Username: "lou"}}}); err != nil {
		t.Fatal(err)
	}
	if e.count(`SELECT count(*) FROM users WHERE username = 'sam' AND disabled = 1`) != 1 {
		t.Error("a sync enabled an account an administrator had disabled before the link")
	}
}

// M1 crossed with F8: the sign-in limiter (a 503 counted) and the SSO start
// limiter (60 per 15 minutes) are two counters: filling one never refuses
// the other, from the same address.
func TestSignInAndSSOLimitersAreIndependent(t *testing.T) {
	e, _ := newDirEnv(t, &fakeDirectory{verify: dirDown()})
	e.srv.envBaseURL = "https://orrby.example"
	const remote = "192.0.2.9:443"
	limited := 0
	for i := range 200 {
		if e.login("probe"+dirItoa(i), "Wrong-pass1", false, withRemote(remote)).Code == http.StatusTooManyRequests {
			limited++
		}
	}
	if limited == 0 {
		t.Fatal("the sign-in limiter never answered 429")
	}
	// Adapted: a refused start goes back to the sign-in page (owner's
	// decision, 2026-11-27); 429 stands for "/login?sso=busy".
	start := func(r string) int {
		return ssoStartCode(e.do(http.MethodGet, "/api/v1/auth/sso/start?return=/", nil, withRemote(r)))
	}
	if code := start(remote); code != http.StatusFound {
		t.Errorf("an SSO start after the sign-in limiter filled: %d", code)
	}
	const other = "192.0.2.10:443"
	for i := range ssoMaxPerIP {
		if code := start(other); code != http.StatusFound {
			t.Fatalf("SSO start %d: %d", i+1, code)
		}
	}
	if code := start(other); code != http.StatusTooManyRequests {
		t.Errorf("SSO start past the limit: %d", code)
	}
	if code := e.login("admin", adminPassword, false, withRemote(other)).Code; code != http.StatusOK {
		t.Errorf("a local sign-in with the right password after 60 SSO starts, directory down: %d", code)
	}
}
