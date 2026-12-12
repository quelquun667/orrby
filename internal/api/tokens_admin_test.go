package api

import (
	"context"
	"errors"
	"go/ast"
	"go/parser"
	"go/token"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

// A request made with an administrator's API token never gets the source
// `admin` of the effective access back, whatever path reads the account
// again by its id (#276, owner's decision, 2026-11-25): the token of an
// administrator reads, writes, converts and links nothing in a team space
// they have no entry on, where their session reaches everything.

// ctxOf returns the context a route sees for a request set up by set.
func (e *testEnv) ctxOf(set func(r *http.Request)) context.Context {
	e.t.Helper()
	var ctx context.Context
	h := e.srv.loadSession(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) { ctx = r.Context() }))
	r := httptest.NewRequestWithContext(e.t.Context(), http.MethodGet, "/api/v1/recent", nil)
	set(r)
	h.ServeHTTP(httptest.NewRecorder(), r)
	if ctx == nil {
		e.t.Fatal("the request did not reach the route")
	}
	return ctx
}

// teamAdminCtx is an installation with a team space (200) that has no
// entry for anyone, a folder "tf" and a file "tdoc" in it, and the contexts
// of a request of the administrator with their session and with their
// read_write token.
func teamAdminCtx(t *testing.T) (f *filesTest, session, token context.Context) {
	t.Helper()
	f = newFilesTest(t)
	f.exec(`INSERT INTO spaces (id, name, type) VALUES (200, 'Team', 'managed')`)
	f.exec(`INSERT INTO nodes (id, space_id, parent_id, name, is_dir) VALUES ('tf', 200, NULL, 'Plans', 1)`)
	f.addFile("tdoc", 200, "tf", "tdoc.txt", "team")
	f.exec(`INSERT INTO addons (id) VALUES ('notes')`)
	tok := f.newToken(f.adminC, "read_write")
	session = f.ctxOf(func(r *http.Request) { r.AddCookie(f.adminC) })
	token = f.ctxOf(func(r *http.Request) { r.Header.Set("Authorization", "Bearer "+tok.Secret) })
	return f, session, token
}

func TestAdminTokenNodeLevel(t *testing.T) {
	f, session, token := teamAdminCtx(t)
	if _, level, ok, err := f.srv.NodeLevel(session, f.admin.ID, "tdoc"); err != nil || !ok || level == 0 {
		t.Fatalf("session: NodeLevel = %v, %v, %v; want access", level, ok, err)
	}
	if _, level, ok, err := f.srv.NodeLevel(token, f.admin.ID, "tdoc"); err != nil || ok {
		t.Errorf("token: NodeLevel = %v, %v, %v; want no access", level, ok, err)
	}
	// readableNode (the addons' links) goes through NodeLevel.
	if _, ok, err := f.srv.readableNode(token, f.admin.ID, "tdoc"); err != nil || ok {
		t.Errorf("token: readableNode = %v, %v; want false", ok, err)
	}
}

func TestAdminTokenLinkNode(t *testing.T) {
	f, session, token := teamAdminCtx(t)
	if err := f.srv.LinkNode(token, "notes", f.admin.ID, "n1", "tdoc"); !errors.Is(err, ErrLinkNotFound) {
		t.Errorf("token: LinkNode = %v, want ErrLinkNotFound", err)
	}
	if err := f.srv.LinkNode(session, "notes", f.admin.ID, "n2", "tdoc"); err != nil {
		t.Fatalf("session: LinkNode = %v", err)
	}
	// The link the session made: its file shows by name to the session,
	// never to the token (links.go, ObjectsLinks).
	name := func(ctx context.Context) string {
		t.Helper()
		got, err := f.srv.ObjectsLinks(ctx, "notes", f.admin.ID, []string{"n2"})
		if err != nil || len(got["n2"]) != 1 {
			t.Fatalf("ObjectsLinks = %+v, %v", got, err)
		}
		return got["n2"][0].Name
	}
	if got := name(session); got != "tdoc.txt" {
		t.Errorf("session: link name = %q, want tdoc.txt", got)
	}
	if got := name(token); got != "" {
		t.Errorf("token: link name = %q, want hidden", got)
	}
}

func TestAdminTokenFinishUpload(t *testing.T) {
	f, session, token := teamAdminCtx(t)
	target := uploadTarget{SpaceID: 200, ParentID: "tf", Name: "new.txt"}
	if _, err := finishAllowed(session, f.srv.q, f.admin.ID, target); err != nil {
		t.Fatalf("session: finishAllowed = %v", err)
	}
	if _, err := finishAllowed(token, f.srv.q, f.admin.ID, target); err == nil {
		t.Error("token: finishAllowed = nil, want a refusal")
	}
}

func TestAdminTokenDerivedFile(t *testing.T) {
	f, session, token := teamAdminCtx(t)
	d := DerivedFile{UserID: f.admin.ID, NextTo: "tdoc", Name: "tdoc.pdf", Key: "convert:test:1"}
	if _, _, err := f.srv.derivedTarget(session, f.srv.q, d); err != nil {
		t.Fatalf("session: derivedTarget = %v", err)
	}
	if _, _, err := f.srv.derivedTarget(token, f.srv.q, d); !errors.Is(err, ErrNoFile) {
		t.Errorf("token: derivedTarget = %v, want ErrNoFile", err)
	}
}

func TestAdminTokenAddonBlobPutNode(t *testing.T) {
	f, session, token := teamAdminCtx(t)
	tokErr := f.srv.AddonBlobPutNode(token, "notes", "k1", f.admin.ID, "tdoc")
	if tokErr == nil {
		t.Fatal("token: AddonBlobPutNode = nil, want a refusal")
	}
	if err := f.srv.AddonBlobPutNode(session, "notes", "k2", f.admin.ID, "tdoc"); errors.Is(err, tokErr) {
		t.Errorf("session: AddonBlobPutNode = %v, the token's refusal", err)
	}
}

// RequestPerson drops the flag for a token of the same account only.
func TestRequestPerson(t *testing.T) {
	f, session, token := teamAdminCtx(t)
	if !RequestPerson(session, f.admin).IsAdmin {
		t.Error("session: the flag was dropped")
	}
	if RequestPerson(token, f.admin).IsAdmin {
		t.Error("token: the flag was kept")
	}
	other := f.admin
	other.ID = f.admin.ID + 1000
	if !RequestPerson(token, other).IsAdmin {
		t.Error("token: another account lost its flag")
	}
	if !RequestPerson(t.Context(), f.admin).IsAdmin {
		t.Error("no request: the flag was dropped")
	}
}

// getUserByIDExempt are the functions of internal/api that read a person by
// id without RequestPerson, and why. A new read of a person by id either
// goes through RequestPerson or is added here with its reason, so that no
// path forgets the token's rule. The quota of a space's owner (spaceView,
// quotaRoomLocked, checkQuotaAtFinish, quotaLeftIn) is read by quota.Load
// and quota.LimitOf in internal/quota since #274: the owner's quota, no
// right, as before.
var getUserByIDExempt = map[string]string{ //nolint:gosec // function names and their reason, no credential
	"admin_user_password.go:applyUserPassword": "under /admin, refused to a token",
	"sso_link.go:finishSSOLink":                "the account a link was started for, by its own session (never a token), read to check it is still enabled",
	"confirm.go:finishSSOConfirm":              "the account a confirmation was started for, by its own session (never a token), read to check it is still enabled",
	"audit_events.go:auditUserAfter":           "under /admin, refused to a token: reads the account just changed, to log it",
	"session.go:loadSession":                   "a cookie session, never a token",
	"session.go:stillHolds":                    "a sign-in reads its account again to check it is enabled and its proof holds (#329); no right, never a token",
	"node_access.go:adminUserAccess":           "under /admin, refused to a token",
	"node_access.go:explainNodeAccess":         "reads the person explained, not the caller; refused to a token",
	"node_access.go:principalExists":           "an existence check of an entry's person, no right",
	"tokens.go:loadAPIToken":                   "drops the flag itself, for the whole request",
	"twofactor.go:loginCode":                   "under /auth, refused to a token",
	"admin.go:updateUser":                      "under /admin, refused to a token",
	"admin.go:deleteUser":                      "under /admin, refused to a token",
	"mounts.go:checkMountAccess":               "an existence check, no right",
	"addon_blobs.go:addonBlobRoom":             "the quota, no right",
	"addon_blobs.go:reserveAddonPut":           "the quota, no right",
	"addon_blobs.go:AddonBlobSaveAs":           "its rights are finishAllowed's, which drops the flag",
	"directory.go:checkDirectoryPassword":      "sign-in under /auth, refused to a token: rereads the account it just created",
	"directory.go:ssoCallback":                 "under /auth, refused to a token: opens a cookie session",
	"directory.go:listDirectoryConflicts":      "under /admin, refused to a token: names the local account of a conflict",
	"directory.go:linkDirectoryConflict":       "under /admin, refused to a token: the account to link",
	"addons_access_admin.go:userAddons":        "under /admin, refused to a token: reads the account its components are listed for, no right",
	"admin_user_shares.go:userShares":          "under /admin, refused to a token: only checks that the account exists, no right",
	"addon_shares.go:shareActor":               "names the actor of a journal line (its id and username): no right",
	"admin_deletions.go:pendingAccounts":       "under /admin, refused to a token: rereads each account being deleted, to count it as gone in a demotion, a disable, a deletion or the link of a directory conflict (#329); no right",
}

func TestGetUserByIDSites(t *testing.T) {
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	fset := token.NewFileSet()
	var missing []string
	seen := map[string]bool{}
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
			if !ok || fn.Body == nil {
				continue
			}
			reads, drops := false, false
			ast.Inspect(fn.Body, func(n ast.Node) bool {
				if call, ok := n.(*ast.CallExpr); ok {
					switch f := call.Fun.(type) {
					case *ast.SelectorExpr:
						reads = reads || f.Sel.Name == "GetUserByID"
					case *ast.Ident:
						drops = drops || f.Name == "RequestPerson"
					}
				}
				return true
			})
			key := name + ":" + fn.Name.Name
			if !reads {
				continue
			}
			seen[key] = true
			if _, ok := getUserByIDExempt[key]; !ok && !drops {
				missing = append(missing, key)
			}
		}
	}
	sort.Strings(missing)
	if len(missing) > 0 {
		t.Errorf("these functions read a person by id without RequestPerson; call it, or add them to getUserByIDExempt with the reason: %v", missing)
	}
	for key := range getUserByIDExempt {
		if !seen[key] {
			t.Errorf("getUserByIDExempt lists %s, which reads no person by id any more", key)
		}
	}
}
