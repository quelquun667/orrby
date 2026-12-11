package api

import (
	"bytes"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/quelquun667/orrby/internal/addon"
	"github.com/quelquun667/orrby/internal/addons/sso/ssotest"
)

// The corrections after the security review of #324 (2026-11-27).

// "Link" on a directory conflict whose local account the SSO created: the
// account becomes the directory's person's, and the SSO identity that was
// not hers is erased (it used to still open the account). The administrator
// is told where the account comes from, the journal says how many
// identities went, and the person links hers again from her account with
// her directory password.
func TestDirectoryLinkErasesTheSSOIdentity(t *testing.T) {
	e, f, admin := newLinkEnv(t)
	f.verify = dirOK("g-nina", "nina", true)
	f.identity = func(l addon.LoginFinish) (addon.Identity, error) {
		return addon.Identity{Issuer: linkIssuer, Subject: "sub-mallory", Nonce: l.Nonce, Allowed: true,
			Username: "nina", Email: "mallory@example.org"}, nil
	}
	signInSSO := func() *httptest.ResponseRecorder {
		rec := e.do(http.MethodGet, "/api/v1/auth/sso/start?return=/", nil)
		return e.do(http.MethodGet, "/api/v1/auth/sso/callback?"+url.Values{"code": {"c"}, "state": {f.started.State}}.Encode(),
			nil, withCookie(rec.Result().Cookies()[0]))
	}
	if !hasSession(signInSSO()) {
		t.Fatal("the first sign-in, as nina")
	}
	id := int64(e.count(`SELECT id FROM users WHERE username = 'nina'`))
	if e.count(`SELECT count(*) FROM user_identities WHERE user_id = ? AND name = 'nina'`, id) != 1 {
		t.Error("the identity of an account the SSO created keeps no name")
	}
	e.exec(`INSERT INTO directory_conflicts (kind, source, external_id, wanted_name, local_id, found_at)
		VALUES ('user', 'ldap', 'g-nina', 'nina', ?, 1)`, id)
	conflict := e.count(`SELECT id FROM directory_conflicts`)
	rec := e.do(http.MethodGet, "/api/v1/admin/directory/conflicts", nil, withCookie(admin))
	if !strings.Contains(rec.Body.String(), `"source":"oidc"`) {
		t.Errorf("the conflict does not say the account comes from the SSO: %s", rec.Body.String())
	}
	wantStatus(t, e.do(http.MethodPost, "/api/v1/admin/directory/conflicts/"+itoa(int64(conflict))+"/link",
		map[string]any{}, withCookie(admin)), http.StatusNoContent)
	if e.count(`SELECT count(*) FROM users WHERE id = ? AND source = 'ldap' AND external_id = 'g-nina'`, id) != 1 {
		t.Fatal("not the directory's nina")
	}
	if rec := signInSSO(); hasSession(rec) {
		t.Errorf("the identity sub-mallory still opens the directory's nina (back to %q)", rec.Header().Get("Location"))
	}
	if e.count(`SELECT count(*) FROM audit_log WHERE action = 'directory.conflict_linked'
		AND json_extract(details, '$.name') = 'nina' AND json_extract(details, '$.count') = 1`) != 1 {
		t.Error("the journal does not say that one SSO identity was unlinked")
	}
	// She links hers from her account, with her directory password.
	c := e.signIn("nina", "Directory-pass1")
	rec, _ = e.linkStart(c, map[string]any{"password": "Directory-pass1"})
	wantStatus(t, rec, http.StatusOK)
}

// A local account has no identity to lose: no count in the journal.
func TestDirectoryLinkOfALocalAccountUnlinksNothing(t *testing.T) {
	e, _, admin := newLinkEnv(t)
	e.exec(`INSERT INTO directory_conflicts (kind, source, external_id, wanted_name, local_id, found_at)
		SELECT 'user', 'ldap', 'g-alex', 'alex', id, 1 FROM users WHERE username = 'alex'`)
	conflict := e.count(`SELECT id FROM directory_conflicts`)
	wantStatus(t, e.do(http.MethodPost, "/api/v1/admin/directory/conflicts/"+itoa(int64(conflict))+"/link",
		map[string]any{}, withCookie(admin)), http.StatusNoContent)
	if e.count(`SELECT count(*) FROM audit_log WHERE action = 'directory.conflict_linked'
		AND json_extract(details, '$.count') IS NULL`) != 1 {
		t.Error("a count of unlinked identities for a local account")
	}
}

// A link asks the provider to sign the person in again; a sign-in does not.
func TestSSOLinkAsksTheProviderAgain(t *testing.T) {
	e, _ := ssoFixEnv(t, nil)
	admin := e.signIn("admin", adminPassword)
	e.createUser(admin, "alex", false)
	c := e.signIn("alex", userPassword)
	rec, _ := e.linkStart(c, map[string]any{"password": userPassword})
	wantStatus(t, rec, http.StatusOK)
	u, err := url.Parse(decodeJSONBody[map[string]string](t, rec)["url"])
	if err != nil {
		t.Fatal(err)
	}
	if q := u.Query(); q.Get("prompt") != "login" || q.Get("max_age") != "0" {
		t.Errorf("the link's address does not ask a new sign-in at the provider: %s", u.RawQuery)
	}
	loc, _ := ssoFixStart(t, e)
	if u, err := url.Parse(loc); err != nil || u.Query().Get("prompt") != "" || u.Query().Get("max_age") != "" {
		t.Errorf("a sign-in's address asks one: %s (%v)", loc, err)
	}
}

// What the fake provider is told, and the fake's auth_time answers.
func TestSSOLinkAuthTime(t *testing.T) {
	var logs bytes.Buffer
	cases := []struct {
		name string
		at   func(start time.Time) time.Time
		want string
		note bool // the log says the token has no auth_time
	}{
		{"fresh", func(s time.Time) time.Time { return s.Add(3 * time.Second) }, "/account?sso=linked", false},
		{"a minute before the start: the clocks differ", func(s time.Time) time.Time { return s.Add(-time.Minute) },
			"/account?sso=linked", false},
		{"ten minutes before: the provider did not ask again", func(s time.Time) time.Time { return s.Add(-10 * time.Minute) },
			"/account?sso=stale_login", false},
		{"absent: accepted, and noted", func(time.Time) time.Time { return time.Time{} }, "/account?sso=linked", true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			logs.Reset()
			e, f, _ := newLinkEnv(t)
			e.srv.logger = slog.New(slog.NewTextHandler(&logs, nil))
			c := e.signIn("alex", userPassword)
			sso := e.startedLink(c)
			if !f.started.ForceLogin {
				t.Fatal("the link did not ask the provider for a new sign-in")
			}
			start := e.clock
			f.identity = func(l addon.LoginFinish) (addon.Identity, error) {
				return addon.Identity{Issuer: linkIssuer, Subject: "sub-1", Nonce: l.Nonce, Allowed: true,
					Username: "lou", AuthTime: tc.at(start)}, nil
			}
			if loc := e.linkBack(f, sso, withCookie(c)); loc != tc.want {
				t.Errorf("back to %q, want %q", loc, tc.want)
			}
			if noted := strings.Contains(logs.String(), "no auth_time"); noted != tc.note {
				t.Errorf("the log notes the missing auth_time = %v, want %v:\n%s", noted, tc.note, logs.String())
			}
			if tc.want != "/account?sso=linked" && e.identities("alex") != 0 {
				t.Error("linked all the same")
			}
			if strings.HasSuffix(tc.want, "stale_login") && e.count(`SELECT count(*) FROM audit_log WHERE action = 'directory.sso_refused'
				AND json_extract(details, '$.reason') = 'link_stale_login'`) != 1 {
				t.Error("the refusal is not journaled")
			}
		})
	}
	// A sign-in does not ask for one.
	e, f, _ := newLinkEnv(t)
	wantStatus(t, e.do(http.MethodGet, "/api/v1/auth/sso/start?return=/", nil), http.StatusFound)
	if f.started.ForceLogin {
		t.Error("a sign-in asked the provider for a new sign-in")
	}
}

// With the real component: the token's auth_time claim is read.
func TestSSOLinkAuthTimeThroughTheRealAddon(t *testing.T) {
	for _, tc := range []struct {
		name string
		edit func(claims map[string]any)
		want string
	}{
		{"old auth_time", func(c map[string]any) { c["auth_time"] = time.Now().Add(-time.Hour).Unix() }, "/account?sso=stale_login"},
		{"fresh auth_time", func(c map[string]any) { c["auth_time"] = time.Now().Unix() }, "/account?sso=linked"},
		{"no auth_time", func(map[string]any) {}, "/account?sso=linked"},
		{"auth_time that is not a number", func(c map[string]any) { c["auth_time"] = "yesterday" }, "/account?sso=linked"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e, p := ssoFixEnv(t, nil)
			p.Set(func(p *ssotest.Provider) { p.Edit = tc.edit })
			admin := e.signIn("admin", adminPassword)
			e.createUser(admin, "alex", false)
			c := e.signIn("alex", userPassword)
			rec, sso := e.linkStart(c, map[string]any{"password": userPassword})
			wantStatus(t, rec, http.StatusOK)
			code, state := p.Authorize(t, decodeJSONBody[map[string]string](t, rec)["url"])
			rec = e.do(http.MethodGet, "/api/v1/auth/sso/callback?"+url.Values{"code": {code}, "state": {state}}.Encode(), nil,
				withCookie(sso), withCookie(c))
			if loc := rec.Header().Get("Location"); loc != tc.want {
				t.Errorf("back to %q, want %q", loc, tc.want)
			}
		})
	}
}

// The linked identity is shown: its name in the account page, the journal
// line, and nothing else of the token.
func TestSSOLinkShowsTheIdentity(t *testing.T) {
	e, f, _ := newLinkEnv(t)
	c := e.signIn("alex", userPassword)
	if got := decodeJSONBody[map[string]any](t, e.do(http.MethodGet, "/api/v1/account/sso", nil, withCookie(c))); got["identity"] != nil {
		t.Errorf("an identity before the link: %v", got)
	}
	if loc := e.linkBack(f, e.startedLink(c), withCookie(c)); loc != "/account?sso=linked" {
		t.Fatalf("back to %q", loc)
	}
	got := decodeJSONBody[map[string]any](t, e.do(http.MethodGet, "/api/v1/account/sso", nil, withCookie(c)))
	if got["identity"] != "lou" || got["linked"] != true {
		t.Errorf("the account page says %v, want the identity lou", got)
	}
	if e.count(`SELECT count(*) FROM audit_log WHERE action = 'directory.sso_linked' AND json_extract(details, '$.name') = 'lou'`) != 1 {
		t.Error("the journal line does not carry the identity")
	}
	// No user name: the e-mail serves; a name with invisible characters is not kept.
	for email, want := range map[string]string{"lou@example.org": "lou@example.org", "l\u3164ou@example.org": ""} {
		e, f, _ := newLinkEnv(t)
		f.identity = func(l addon.LoginFinish) (addon.Identity, error) {
			return addon.Identity{Issuer: linkIssuer, Subject: "sub-1", Nonce: l.Nonce, Allowed: true, Email: email,
				Username: "Not A Name!"}, nil
		}
		c := e.signIn("alex", userPassword)
		e.linkBack(f, e.startedLink(c), withCookie(c))
		if got := e.count(`SELECT count(*) FROM user_identities WHERE coalesce(name, '') = ?`, want); got != 1 {
			t.Errorf("identity name for the e-mail %q: not %q", email, want)
		}
	}
}

// The name of a refusal (and of a linked identity) is plain: no invisible
// character, no direction mark, and only visible ASCII in an e-mail.
func TestSSORefusedNameIsPlain(t *testing.T) {
	for what, email := range map[string]string{
		"hangul filler U+3164":            "adm\u3164in@example.org",
		"combining grapheme joiner U+34F": "ad\u034fmin@example.org",
		"variation selector U+FE0F":       "admin\ufe0f@example.org",
		"halfwidth hangul filler U+FFA0":  "adm\uffa0in@example.org",
		"right-to-left override":          "adm\u202ein@example.org",
		"right-to-left mark":              "a\u200fb@example.org",
		"zero-width space":                "a\u200bb@example.org",
		"cyrillic a":                      "\u0430dmin@example.org",
		"a space":                         "ad min@example.org",
		"too long":                        strings.Repeat("a", 125) + "@b.c",
	} {
		if got := ssoRefusedName(&addon.Identity{Email: email}); got != "" {
			t.Errorf("%s kept: %q", what, got)
		}
	}
	if got := ssoRefusedName(&addon.Identity{Email: "alex.d+x@example.org"}); got != "alex.d+x@example.org" {
		t.Errorf("a plain e-mail: %q", got)
	}
	if got := ssoRefusedName(&addon.Identity{Username: " Alex ", Email: "x@y.z"}); got != "alex" {
		t.Errorf("a user name: %q", got)
	}
}

// "Unlink" asks the code of the two-step sign-in, as the link does.
func TestSSOUnlinkNeedsTheCode(t *testing.T) {
	e, _, _, c := newTwoFactorEnv(t)
	f := &fakeDirectory{open: true, identity: func(l addon.LoginFinish) (addon.Identity, error) {
		return addon.Identity{Issuer: linkIssuer, Subject: "sub-1", Nonce: l.Nonce, Allowed: true, Username: "lou"}, nil
	}}
	e.srv.dirAddons = f
	e.srv.envBaseURL = "https://orrby.example"
	// Over https the session cookie is __Host- (#329).
	*c = http.Cookie{Name: hostPrefix + c.Name, Value: c.Value} //nolint:gosec // a request cookie
	secret, _ := e.enable(c)
	e.clock = e.clock.Add(time.Minute)
	rec, sso := e.linkStart(c, map[string]any{"password": userPassword, "code": codeAt(t, secret, e.clock)})
	wantStatus(t, rec, http.StatusOK)
	if loc := e.linkBack(f, sso, withCookie(c)); loc != "/account?sso=linked" {
		t.Fatalf("back to %q", loc)
	}
	unlink := func(body map[string]any) *httptest.ResponseRecorder {
		return e.do(http.MethodPost, "/api/v1/account/sso/unlink", body, withCookie(c))
	}
	wantCode(t, unlink(map[string]any{"password": userPassword}), http.StatusForbidden, "invalid_code")
	wantCode(t, unlink(map[string]any{"password": userPassword, "code": "000000"}), http.StatusForbidden, "invalid_code")
	if e.count(`SELECT count(*) FROM user_identities`) != 1 {
		t.Fatal("unlinked without the code")
	}
	e.clock = e.clock.Add(time.Minute)
	wantStatus(t, unlink(map[string]any{"password": userPassword, "code": codeAt(t, secret, e.clock)}), http.StatusNoContent)
	if e.count(`SELECT count(*) FROM user_identities`) != 0 {
		t.Error("not unlinked with the code")
	}
}

// The session read again in the transaction: closed between the check at the
// door and the transaction, the link is refused.
func TestSSOLinkSessionClosedBeforeTheTransaction(t *testing.T) {
	e, f, _ := newLinkEnv(t)
	c := e.signIn("alex", userPassword)
	sso := e.startedLink(c)
	e.srv.linkBeforeTxHook = func() { e.exec(`DELETE FROM sessions`) }
	if loc := e.linkBack(f, sso, withCookie(c)); loc != "/account?sso=session" {
		t.Errorf("back to %q, want /account?sso=session", loc)
	}
	if e.identities("alex") != 0 {
		t.Error("linked on a session that had ended")
	}
}
