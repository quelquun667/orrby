package api

import (
	"go/ast"
	"go/parser"
	"go/token"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
)

// The API tokens of an account are revoked by one path, revokeUserTokens,
// at each of its three callers: an administrator's reset of the password,
// the disabling of the account, and the person's own change of password
// (owner's decision, 2026-11-25). Each test uses a real token before and
// after, and checks that another account's token is untouched.

// revokeEnv is alexEnv with a read token of alex and one of the
// administrator, both working.
func revokeEnv(t *testing.T) (e *testEnv, admin, alex *http.Cookie, alexID int64, alexTok, adminTok string) {
	t.Helper()
	e, admin, alex, alexID = alexEnv(t)
	alexTok, adminTok = e.newToken(alex, "read").Secret, e.newToken(admin, "read").Secret
	for _, s := range []string{alexTok, adminTok} {
		wantStatus(t, e.do(http.MethodGet, "/api/v1/recent", nil, bearer(s)), http.StatusOK)
	}
	return e, admin, alex, alexID, alexTok, adminTok
}

// revokedAt checks every token of the account is revoked, dated by the
// server's clock.
func revokedAt(t *testing.T, e *testEnv, userID int64) {
	t.Helper()
	if n := e.count(`SELECT count(*) FROM api_tokens WHERE user_id = ? AND (revoked_at IS NULL OR revoked_at <> ?)`,
		userID, e.srv.now().Unix()); n != 0 {
		t.Errorf("%d tokens of the account not revoked at the server's time", n)
	}
}

func TestTokensRevokedByAdminReset(t *testing.T) {
	e, admin, _, alexID, alexTok, adminTok := revokeEnv(t)
	wantStatus(t, e.do(http.MethodPatch, userPath(alexID), map[string]any{"password": "another-password-2"}, withCookie(admin)), http.StatusOK)
	wantError(t, e.do(http.MethodGet, "/api/v1/recent", nil, bearer(alexTok)), http.StatusUnauthorized, "unauthenticated")
	wantStatus(t, e.do(http.MethodGet, "/api/v1/recent", nil, bearer(adminTok)), http.StatusOK)
	revokedAt(t, e, alexID)
}

func TestTokensRevokedByDisabling(t *testing.T) {
	e, admin, _, alexID, alexTok, adminTok := revokeEnv(t)
	wantStatus(t, e.do(http.MethodPatch, userPath(alexID), map[string]any{"disabled": true}, withCookie(admin)), http.StatusOK)
	// Enabled again, the account's tokens stay revoked.
	wantStatus(t, e.do(http.MethodPatch, userPath(alexID), map[string]any{"disabled": false}, withCookie(admin)), http.StatusOK)
	wantError(t, e.do(http.MethodGet, "/api/v1/recent", nil, bearer(alexTok)), http.StatusUnauthorized, "unauthenticated")
	wantStatus(t, e.do(http.MethodGet, "/api/v1/recent", nil, bearer(adminTok)), http.StatusOK)
	revokedAt(t, e, alexID)
}

func TestTokensRevokedByOwnPasswordChange(t *testing.T) {
	e, _, alex, alexID, alexTok, adminTok := revokeEnv(t)
	wantStatus(t, e.do(http.MethodPost, "/api/v1/account/password",
		map[string]any{"currentPassword": userPassword, "newPassword": "A-new-password-1"}, withCookie(alex)), http.StatusNoContent)
	wantError(t, e.do(http.MethodGet, "/api/v1/recent", nil, bearer(alexTok)), http.StatusUnauthorized, "unauthenticated")
	wantStatus(t, e.do(http.MethodGet, "/api/v1/recent", nil, bearer(adminTok)), http.StatusOK)
	revokedAt(t, e, alexID)
}

// TestRevokeUserTokensOnePath: RevokeAPITokensOfUser is called by
// revokeUserTokens only, so a new caller cannot revoke the tokens another
// way (with another date, or outside the change's transaction).
func TestRevokeUserTokensOnePath(t *testing.T) {
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	fset := token.NewFileSet()
	var sites []string
	for _, name := range files {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		file, err := parser.ParseFile(fset, name, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		for _, decl := range file.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok {
				continue
			}
			ast.Inspect(fn, func(n ast.Node) bool {
				if sel, ok := n.(*ast.SelectorExpr); ok && sel.Sel.Name == "RevokeAPITokensOfUser" {
					sites = append(sites, name+":"+fn.Name.Name)
				}
				return true
			})
		}
	}
	if len(sites) != 1 || sites[0] != "admin_user_tokens.go:revokeUserTokens" {
		t.Errorf("RevokeAPITokensOfUser called from %v, want revokeUserTokens only", sites)
	}
}
