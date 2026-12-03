package api

import (
	"database/sql"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

func TestSSOPublicInfo(t *testing.T) {
	get := func(e *testEnv) string {
		t.Helper()
		rec := e.do(http.MethodGet, "/api/v1/auth/sso", nil)
		wantStatus(t, rec, http.StatusOK)
		return strings.TrimSpace(rec.Body.String())
	}
	const off = `{"enabled":false,"label":""}`
	// No directory addon at all.
	e := newEnv(t)
	e.setupAdmin()
	if got := get(e); got != off {
		t.Errorf("no addon: %s", got)
	}
	// The SSO addon is not added (ldap only).
	f := &fakeDirectory{noLogin: true, open: true, label: "Sign in with Entra ID"}
	e, _ = newDirEnv(t, f)
	if got := get(e); got != off {
		t.Errorf("addon absent: %s", got)
	}
	// Added but closed (no access group nor domains): no button, no text.
	f.noLogin, f.open = false, false
	if got := get(e); got != off {
		t.Errorf("disabled: %s", got)
	}
	// Open: the button and its text, nothing else (no issuer, no client id).
	f.open = true
	body := get(e)
	if body != `{"enabled":true,"label":"Sign in with Entra ID"}` {
		t.Errorf("enabled: %s", body)
	}
	if strings.Contains(body, "idp.example") {
		t.Errorf("the issuer leaks: %s", body)
	}
}

func TestSSOPublicInfoIsLimitedPerAddress(t *testing.T) {
	e := newEnv(t)
	e.setupAdmin()
	for i := range ssoInfoMaxPerIP {
		if rec := e.do(http.MethodGet, "/api/v1/auth/sso", nil); rec.Code != http.StatusOK {
			t.Fatalf("request %d: %d", i+1, rec.Code)
		}
	}
	wantStatus(t, e.do(http.MethodGet, "/api/v1/auth/sso", nil), http.StatusTooManyRequests)
}

func TestGroupsTellWhenTheDirectoryNoLongerListsThem(t *testing.T) {
	e := newEnv(t)
	admin := e.setupAdmin()
	e.exec(`INSERT INTO groups (name, source, external_id, directory_missing_since) VALUES ('Compta', 'ldap', 'g-compta', 1764000000)`)
	e.exec(`INSERT INTO groups (name, source, external_id) VALUES ('RH', 'ldap', 'g-rh')`)
	e.exec(`INSERT INTO groups (name, source) VALUES ('Famille', 'local')`)
	rec := e.do(http.MethodGet, "/api/v1/admin/groups", nil, withCookie(admin))
	wantStatus(t, rec, http.StatusOK)
	var out struct {
		Groups []map[string]any `json:"groups"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	got := map[string]any{}
	for _, g := range out.Groups {
		got[g["name"].(string)] = g["directoryMissingSince"]
	}
	if got["Compta"] != isoTime(1764000000) || got["RH"] != nil || got["Famille"] != nil {
		t.Errorf("directoryMissingSince %v", got)
	}
}

func TestGroupMissingSinceOnlyForASyncedGroup(t *testing.T) {
	since := sql.NullInt64{Int64: 1764000000, Valid: true}
	if groupMissingSince("ldap", since) == "" || groupMissingSince("local", since) != "" ||
		groupMissingSince("ldap", sql.NullInt64{}) != "" {
		t.Error("groupMissingSince")
	}
}
