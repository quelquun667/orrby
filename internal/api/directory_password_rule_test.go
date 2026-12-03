package api

import (
	"context"
	"net/http"
	"testing"

	"github.com/quelquun667/orrby/internal/addon"
)

// The accounts' password rule follows the directory's (#307), and the least
// number of kinds of character.

func adminRulesOf(t *testing.T, e *testEnv, admin *http.Cookie) map[string]any {
	t.Helper()
	rec := e.do(http.MethodGet, "/api/v1/admin/password-rules", nil, withCookie(admin))
	wantStatus(t, rec, http.StatusOK)
	return decodeRules(t, rec.Body.Bytes())
}

func accountsOf(rules map[string]any) map[string]any { return rules["accounts"].(map[string]any) }

func reportPolicy(t *testing.T, e *testEnv, p addon.PasswordPolicy) {
	t.Helper()
	if err := e.srv.DirectoryLayer().ReportPasswordPolicy(context.Background(), p); err != nil {
		t.Fatalf("ReportPasswordPolicy: %v", err)
	}
}

func TestPasswordRuleMinKindsRoute(t *testing.T) {
	e := newEnv(t)
	admin := e.setupAdmin()
	body := rule(12, false, false, false, false)
	body["minKinds"] = 5
	rec := e.do(http.MethodPatch, "/api/v1/admin/password-rules", map[string]any{"accounts": body}, withCookie(admin))
	if d := wantError(t, rec, http.StatusUnprocessableEntity, "validation"); d.Fields["accounts.minKinds"] != "invalid" {
		t.Errorf("fields = %v", d.Fields)
	}
	body["minKinds"] = 3
	rec = e.do(http.MethodPatch, "/api/v1/admin/password-rules", map[string]any{"accounts": body}, withCookie(admin))
	wantStatus(t, rec, http.StatusOK)
	if got := accountsOf(adminRulesOf(t, e, admin)); got["minKinds"] != 3.0 || got["minLength"] != 12.0 {
		t.Errorf("accounts = %v", got)
	}
	// A rule sent without minKinds (an older client) keeps its own.
	wantStatus(t, e.do(http.MethodPatch, "/api/v1/admin/password-rules",
		map[string]any{"accounts": rule(14, false, false, false, false)}, withCookie(admin)), http.StatusOK)
	if got := accountsOf(adminRulesOf(t, e, admin)); got["minKinds"] != 3.0 || got["minLength"] != 14.0 {
		t.Errorf("accounts after an older client = %v", got)
	}
	// The public route carries the rules alone, nothing of the directory.
	pub := decodeRules(t, e.do(http.MethodGet, "/api/v1/auth/password-rules", nil).Body.Bytes())
	for _, k := range []string{"followDirectory", "directory", "directoryAvailable"} {
		if _, ok := pub[k]; ok {
			t.Errorf("GET /auth/password-rules gives %q", k)
		}
	}
	if accountsOf(pub)["minKinds"] != 3.0 {
		t.Errorf("public accounts = %v", accountsOf(pub))
	}
	// A password with 2 kinds is refused for a new account under 3 kinds.
	rec = e.do(http.MethodPost, "/api/v1/admin/users", map[string]any{"username": "sam", "password": "abcdefghij12345", "isAdmin": false}, withCookie(admin))
	if d := wantError(t, rec, http.StatusUnprocessableEntity, "validation"); d.Fields["password"] != "weak" {
		t.Errorf("a password of 2 kinds under minKinds 3: %v", d.Fields)
	}
	rec = e.do(http.MethodPost, "/api/v1/admin/users", map[string]any{"username": "sam", "password": "Abcdefghij12345", "isAdmin": false}, withCookie(admin))
	if rec.Code != http.StatusCreated && rec.Code != http.StatusOK {
		t.Errorf("a password of 3 kinds: %d %s", rec.Code, rec.Body.String())
	}
}

func TestFollowDirectoryNeedsADirectory(t *testing.T) {
	e := newEnv(t)
	admin := e.setupAdmin()
	if got := adminRulesOf(t, e, admin); got["directoryAvailable"] != false || got["followDirectory"] != false || got["directory"] != nil {
		t.Errorf("fresh = %v", got)
	}
	rec := e.do(http.MethodPatch, "/api/v1/admin/password-rules", map[string]any{"followDirectory": true}, withCookie(admin))
	if d := wantError(t, rec, http.StatusUnprocessableEntity, "validation"); d.Fields["followDirectory"] != "invalid" {
		t.Errorf("fields = %v", d.Fields)
	}
	if e.count(`SELECT count(*) FROM settings WHERE key = 'password_follow_directory'`) != 0 {
		t.Error("a refused change was written")
	}
}

func TestFollowDirectoryChecked(t *testing.T) {
	e, admin := newDirEnv(t, &fakeDirectory{verify: dirOK("g-lou", "lou", true)})
	// Links get their own rule first: it must never move.
	wantStatus(t, e.do(http.MethodPatch, "/api/v1/admin/password-rules",
		map[string]any{"links": rule(20, true, false, false, false)}, withCookie(admin)), http.StatusOK)
	// Nothing read yet: turning the case on leaves the accounts' rule.
	rec := e.do(http.MethodPatch, "/api/v1/admin/password-rules", map[string]any{"followDirectory": true}, withCookie(admin))
	wantStatus(t, rec, http.StatusOK)
	got := adminRulesOf(t, e, admin)
	if got["followDirectory"] != true || got["directoryAvailable"] != true || got["directory"] != nil || accountsOf(got)["minLength"] != 10.0 {
		t.Fatalf("after turning on = %v", got)
	}

	reportPolicy(t, e, addon.PasswordPolicy{MinLength: 12, Complex: true})
	got = adminRulesOf(t, e, admin)
	if acc := accountsOf(got); acc["minLength"] != 12.0 || acc["minKinds"] != 3.0 || acc["upper"] != false {
		t.Errorf("accounts after the reading = %v", acc)
	}
	dir, _ := got["directory"].(map[string]any)
	if dir["minLength"] != 12.0 || dir["complex"] != true || dir["readAt"] == "" {
		t.Errorf("last reading = %v", dir)
	}
	if links := got["links"].(map[string]any); links["minLength"] != 20.0 || links["upper"] != true || links["minKinds"] != 0.0 {
		t.Errorf("the links' rule moved: %v", links)
	}
	const line = `SELECT count(*) FROM audit_log WHERE action = 'directory.password_rule' AND area = 'directory'`
	if n := e.count(line + ` AND details LIKE '%"old":"min_length=10 min_kinds=0"%' AND details LIKE '%"new":"min_length=12 min_kinds=3"%'`); n != 1 {
		t.Fatalf("journal lines = %d, want 1", n)
	}
	// The same reading again: no new line.
	reportPolicy(t, e, addon.PasswordPolicy{MinLength: 12, Complex: true})
	if n := e.count(line); n != 1 {
		t.Errorf("an unchanged reading wrote a line: %d", n)
	}
	// The domain relaxes: a second line, and the rule follows.
	reportPolicy(t, e, addon.PasswordPolicy{MinLength: 4, Complex: false})
	if acc := accountsOf(adminRulesOf(t, e, admin)); acc["minLength"] != 8.0 || acc["minKinds"] != 0.0 {
		t.Errorf("accounts after the relaxed reading = %v", acc)
	}
	if n := e.count(line); n != 2 {
		t.Errorf("journal lines = %d, want 2", n)
	}
	// An accounts rule sent while following is ignored.
	wantStatus(t, e.do(http.MethodPatch, "/api/v1/admin/password-rules",
		map[string]any{"accounts": rule(99, true, true, true, true)}, withCookie(admin)), http.StatusOK)
	if acc := accountsOf(adminRulesOf(t, e, admin)); acc["minLength"] != 8.0 || acc["upper"] != false {
		t.Errorf("an accounts rule sent while following was kept: %v", acc)
	}
}

func TestFollowDirectoryUnchecked(t *testing.T) {
	e, admin := newDirEnv(t, &fakeDirectory{verify: dirOK("g-lou", "lou", true)})
	reportPolicy(t, e, addon.PasswordPolicy{MinLength: 16, Complex: true})
	got := adminRulesOf(t, e, admin)
	if acc := accountsOf(got); acc["minLength"] != 10.0 || acc["minKinds"] != 0.0 {
		t.Errorf("a reading changed the rule while not followed: %v", acc)
	}
	if dir, _ := got["directory"].(map[string]any); dir["minLength"] != 16.0 || dir["complex"] != true {
		t.Errorf("the last reading is not kept: %v", got["directory"])
	}
	if n := e.count(`SELECT count(*) FROM audit_log WHERE action = 'directory.password_rule'`); n != 0 {
		t.Errorf("journal lines = %d, want 0", n)
	}
	// Turning the case on takes the reading kept, at once.
	wantStatus(t, e.do(http.MethodPatch, "/api/v1/admin/password-rules", map[string]any{"followDirectory": true}, withCookie(admin)), http.StatusOK)
	if acc := accountsOf(adminRulesOf(t, e, admin)); acc["minLength"] != 16.0 || acc["minKinds"] != 3.0 {
		t.Errorf("accounts after turning on = %v", acc)
	}
	// Turning it off keeps the rule as it is, and the next reading leaves it.
	wantStatus(t, e.do(http.MethodPatch, "/api/v1/admin/password-rules", map[string]any{"followDirectory": false}, withCookie(admin)), http.StatusOK)
	reportPolicy(t, e, addon.PasswordPolicy{MinLength: 30, Complex: false})
	got = adminRulesOf(t, e, admin)
	if acc := accountsOf(got); acc["minLength"] != 16.0 || acc["minKinds"] != 3.0 {
		t.Errorf("accounts after turning off = %v", acc)
	}
	if dir, _ := got["directory"].(map[string]any); dir["minLength"] != 30.0 {
		t.Errorf("last reading = %v", dir)
	}
}

// The journal notes a setting whose effective value changes, not a default
// written down for the first time: following the directory is one line, not
// one more for the links' rule that did not move (found 26/11/2026).
func TestFollowDirectoryJournalsOnlyWhatChanges(t *testing.T) {
	e, admin := newDirEnv(t, &fakeDirectory{verify: dirOK("g-lou", "lou", true)})
	lines := func() int {
		return e.count(`SELECT count(*) FROM audit_log WHERE action = 'setting.update' AND target_label GLOB 'password_*'`)
	}
	before := lines()
	wantStatus(t, e.do(http.MethodPatch, "/api/v1/admin/password-rules", map[string]any{"followDirectory": true}, withCookie(admin)), http.StatusOK)
	if got := lines() - before; got != 1 {
		t.Fatalf("turning the case on wrote %d setting lines, want 1", got)
	}
	if e.count(`SELECT count(*) FROM audit_log WHERE target_label = 'password_follow_directory'`) != 1 ||
		e.count(`SELECT count(*) FROM audit_log WHERE target_label = 'password_links_digit'`) != 0 {
		t.Error("the line is not the case's, or the links' digit was noted though the rule did not move")
	}
	// Sending the same thing again writes nothing; a real change still does.
	wantStatus(t, e.do(http.MethodPatch, "/api/v1/admin/password-rules", map[string]any{"followDirectory": true}, withCookie(admin)), http.StatusOK)
	if got := lines() - before; got != 1 {
		t.Errorf("the same request again: %d lines", got)
	}
	wantStatus(t, e.do(http.MethodPatch, "/api/v1/admin/password-rules",
		map[string]any{"links": rule(8, true, true, false, true)}, withCookie(admin)), http.StatusOK)
	if e.count(`SELECT count(*) FROM audit_log WHERE target_label = 'password_links_digit'`) != 1 {
		t.Error("a real change of the links' rule was not noted")
	}
}
