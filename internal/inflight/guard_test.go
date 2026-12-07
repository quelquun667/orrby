package inflight

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// The queries that delete or replace sessions: only EndSessions and
// RenewSession call them (#329).
var sessionQueries = []string{"DeleteSession", "DeleteUserSessions", "DeleteOtherUserSessions", "ReplaceSession"}

// The queries that change what lets an account's sessions or tokens in:
// its password, disabled flag, administrator role, two-step sign-in, its
// source (a local account linked to the directory) or the account itself.
// A function that calls one also calls EndSessions or AccountChanged, so
// the requests in flight that the old state let in end (#329).
var stateQueries = []string{
	"SetUserDisabled", "SetUserDisabledBy", "SetUserAdmin",
	"SetUserPasswordHash", "SetUserPasswordHashNow", "SetOwnPasswordHash", "SetMustChangePassword",
	"LinkLocalUser", "UpdateDirectoryUser", "DeleteUser",
	"CreateUserTOTP", "DeleteUserTOTP",
	"RevokeAPIToken", "RevokeAnyAPIToken", "RevokeAPITokensOfUser",
}

// stateExempt are the functions that call a state query without the gate,
// each with why nothing in flight needs to end.
var stateExempt = map[string]string{ //nolint:gosec // function names and their reason, no credential
	// Enabling an account lets requests in; it ends none.
	"internal/directory/apply.go:EnableAccount": "enables",
	// Writes again the hash updateUser just set, in its transaction, which
	// ended the sessions (EndSessions) before.
	"internal/api/admin_user_password.go:applyUserPassword": "updateUser's transaction",
	// A token's revocation runs in revokeTokenAudited, which ends the
	// token's requests (AccountChanged, Scope.TokenID) in its transaction.
	"internal/api/tokens.go:revokeOwnToken": "revokeTokenAudited",
	"internal/api/tokens.go:revokeAnyToken": "revokeTokenAudited",
	// Its callers (a reset, a disabling, one's own password) end the
	// tokens' requests with EndSessions{Tokens: true}.
	"internal/api/admin_user_tokens.go:revokeUserTokens": "its callers' EndSessions",
}

// The calls that put a session in a request's context: only next to Enter.
var sessionCtxExempt = map[string]string{
	// Exported for the tests of the addon host, which have no request.
	"internal/api/addons_route.go:ContextWithUser":             "tests",
	"internal/api/addons_route.go:ContextWithAPIToken":         "tests",
	"internal/api/addons_route.go:ContextWithSession":          "tests",
	"internal/api/calsync_host.go:ContextWithReadOnlyAPIToken": "tests",
}

func repoRoot(t *testing.T) string {
	t.Helper()
	root, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(root, "go.mod")); err != nil {
		t.Fatalf("repository root not found from %s: %v", root, err)
	}
	return root
}

// callName is the method or function name a call expression names.
func callName(c *ast.CallExpr) string {
	switch f := c.Fun.(type) {
	case *ast.SelectorExpr:
		return f.Sel.Name
	case *ast.Ident:
		return f.Name
	}
	return ""
}

func callsAny(n ast.Node, names ...string) bool {
	found := false
	ast.Inspect(n, func(n ast.Node) bool {
		if c, ok := n.(*ast.CallExpr); ok && slices.Contains(names, callName(c)) {
			found = true
		}
		return !found
	})
	return found
}

// isSessionCtx reports whether c is context.WithValue(_, sessionKey{}, _).
func isSessionCtx(c *ast.CallExpr) bool {
	if callName(c) != "WithValue" || len(c.Args) != 3 {
		return false
	}
	lit, ok := c.Args[1].(*ast.CompositeLit)
	if !ok {
		return false
	}
	id, ok := lit.Type.(*ast.Ident)
	return ok && id.Name == "sessionKey"
}

// TestEveryAccountChangeGoesThroughTheGate reads the source of the server
// (internal and cmd, tests and generated queries aside): no code deletes
// sessions but EndSessions, every function that changes an account's state
// also calls the gate, and every session put in a request's context was
// entered in the gate.
func TestEveryAccountChangeGoesThroughTheGate(t *testing.T) {
	root := repoRoot(t)
	// The names must still be queries: a renamed one would leave this
	// guard looking for nothing.
	storeSrc, err := os.ReadFile(filepath.Join(root, "internal", "db", "store", "users.sql.go")) //nolint:gosec // a file of the repository
	if err != nil {
		t.Fatal(err)
	}
	all := string(storeSrc)
	for _, f := range []string{"sessions.sql.go", "passwords.sql.go", "directory.sql.go", "two_factor.sql.go", "api_tokens.sql.go"} {
		b, err := os.ReadFile(filepath.Join(root, "internal", "db", "store", f)) //nolint:gosec // a file of the repository
		if err != nil {
			t.Fatal(err)
		}
		all += string(b)
	}
	for _, name := range slices.Concat(sessionQueries, stateQueries) {
		if !strings.Contains(all, ") "+name+"(ctx context.Context") {
			t.Errorf("query %s is gone from internal/db/store: update the guard", name)
		}
	}

	fset := token.NewFileSet()
	checked := 0
	for _, dir := range []string{"internal", "cmd"} {
		err := filepath.WalkDir(filepath.Join(root, dir), func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			rel, _ := filepath.Rel(root, path)
			rel = filepath.ToSlash(rel)
			if d.IsDir() {
				if rel == "internal/db/store" || rel == "internal/inflight" {
					return filepath.SkipDir
				}
				return nil
			}
			if !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
				return nil
			}
			file, err := parser.ParseFile(fset, path, nil, 0)
			if err != nil {
				return err
			}
			checked++
			for _, decl := range file.Decls {
				fn, ok := decl.(*ast.FuncDecl)
				if !ok || fn.Body == nil {
					continue
				}
				key := rel + ":" + fn.Name.Name
				usesGate := callsAny(fn.Body, "EndSessions", "AccountChanged")
				entered := callsAny(fn.Body, "Enter", "EnterToken")
				ast.Inspect(fn.Body, func(n ast.Node) bool {
					c, ok := n.(*ast.CallExpr)
					if !ok {
						return true
					}
					name := callName(c)
					pos := fset.Position(c.Pos())
					where := rel + ":" + strconv.Itoa(pos.Line)
					switch {
					case slices.Contains(sessionQueries, name):
						t.Errorf("%s (%s): %s deletes sessions outside inflight.Gate.EndSessions (#329)", where, fn.Name.Name, name)
					case slices.Contains(stateQueries, name) && !usesGate && stateExempt[key] == "":
						t.Errorf("%s (%s): %s changes an account without the gate: call EndSessions or AccountChanged in the same transaction (#329)", where, fn.Name.Name, name)
					case isSessionCtx(c) && !entered && sessionCtxExempt[key] == "":
						t.Errorf("%s (%s): a session put in a request's context without inflight.Gate.Enter (#329)", where, fn.Name.Name)
					}
					return true
				})
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	if checked < 100 {
		t.Fatalf("only %d files read: the walk went wrong", checked)
	}
}
