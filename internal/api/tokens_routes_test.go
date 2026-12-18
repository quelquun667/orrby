package api

import (
	"fmt"
	"net/http"
	"regexp"
	"sort"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
)

// A good token is looked up before the limiter: the failures of others at
// its address never block it, and a full address still refuses unknown
// tokens (#276).
func TestTokenGoodTokenPassesAFullAddress(t *testing.T) {
	e, _, alex, _ := alexEnv(t)
	tok := e.newToken(alex, "read")
	wrong := bearer("orrby_" + strings.Repeat("C", 43))
	from := withRemote("192.0.2.9:1234")
	for range apiTokenFailMaxPerIP {
		wantError(t, e.do(http.MethodGet, "/api/v1/recent", nil, wrong, from), http.StatusUnauthorized, "unauthenticated")
	}
	wantError(t, e.do(http.MethodGet, "/api/v1/recent", nil, wrong, from), http.StatusTooManyRequests, "rate_limited")
	wantStatus(t, e.do(http.MethodGet, "/api/v1/recent", nil, bearer(tok.Secret), from), http.StatusOK)
	wantError(t, e.do(http.MethodGet, "/api/v1/recent", nil, wrong, from), http.StatusTooManyRequests, "rate_limited")
}

// The answer that shows the secret is never kept by a cache.
func TestTokenCreateIsNoStore(t *testing.T) {
	e, _, alex, _ := alexEnv(t)
	rec := e.do(http.MethodPost, "/api/v1/account/tokens", map[string]any{"name": "sync", "scope": "read"}, withCookie(alex))
	wantStatus(t, rec, http.StatusCreated)
	if got := rec.Header().Get("Cache-Control"); got != "no-store" {
		t.Errorf("Cache-Control = %q, want no-store", got)
	}
}

// The devices' WebSocket is refused to a token, before the addon.
func TestTokenDevicesSocketRefused(t *testing.T) {
	e, _, alex, _ := alexEnv(t)
	tok := e.newToken(alex, "read_write")
	for _, p := range []string{"/api/v1/addons/devices/ws", "/api/v1/addons/devices/ws/", "/api/v1/addons/%64evices/ws"} {
		wantError(t, e.do(http.MethodGet, p, nil, bearer(tok.Secret)), http.StatusForbidden, "token_not_allowed")
	}
}

// tokenRouteDecisions is the written decision for every route of /api/v1:
// true when a token may reach it, false when it is refused (check 4). A
// route added without a line here fails TestTokenRouteDecisions, so that
// nobody opens a route to tokens without deciding it (owner's decision,
// 2026-11-25). A `read` token is still limited to its methods (check 5).
var tokenRouteDecisions = map[string]bool{
	"GET /api/v1/account/export":                    false, // the /account area: a token never takes all of a person's data out
	"POST /api/v1/account/export":                   false, // the same export, sealed with a passphrase: refused to tokens too
	"CONNECT /api/v1/addons/{id}/*":                 true,
	"COPY /api/v1/public/{token}/upload":            true, // #279: WebDAV's methods reach every route of all methods; tus answers 405
	"COPY /api/v1/public/{token}/upload/*":          true, // #279: WebDAV's methods reach every route of all methods; tus answers 405
	"COPY /api/v1/upload":                           true, // #279: WebDAV's methods reach every route of all methods; tus answers 405
	"COPY /api/v1/upload/*":                         true, // #279: WebDAV's methods reach every route of all methods; tus answers 405
	"LOCK /api/v1/public/{token}/upload":            true, // #279: WebDAV's methods reach every route of all methods; tus answers 405
	"LOCK /api/v1/public/{token}/upload/*":          true, // #279: WebDAV's methods reach every route of all methods; tus answers 405
	"LOCK /api/v1/upload":                           true, // #279: WebDAV's methods reach every route of all methods; tus answers 405
	"LOCK /api/v1/upload/*":                         true, // #279: WebDAV's methods reach every route of all methods; tus answers 405
	"MKCOL /api/v1/public/{token}/upload":           true, // #279: WebDAV's methods reach every route of all methods; tus answers 405
	"MKCOL /api/v1/public/{token}/upload/*":         true, // #279: WebDAV's methods reach every route of all methods; tus answers 405
	"MKCOL /api/v1/upload":                          true, // #279: WebDAV's methods reach every route of all methods; tus answers 405
	"MKCOL /api/v1/upload/*":                        true, // #279: WebDAV's methods reach every route of all methods; tus answers 405
	"MOVE /api/v1/public/{token}/upload":            true, // #279: WebDAV's methods reach every route of all methods; tus answers 405
	"MOVE /api/v1/public/{token}/upload/*":          true, // #279: WebDAV's methods reach every route of all methods; tus answers 405
	"MOVE /api/v1/upload":                           true, // #279: WebDAV's methods reach every route of all methods; tus answers 405
	"MOVE /api/v1/upload/*":                         true, // #279: WebDAV's methods reach every route of all methods; tus answers 405
	"PROPFIND /api/v1/public/{token}/upload":        true, // #279: WebDAV's methods reach every route of all methods; tus answers 405
	"PROPFIND /api/v1/public/{token}/upload/*":      true, // #279: WebDAV's methods reach every route of all methods; tus answers 405
	"PROPFIND /api/v1/upload":                       true, // #279: WebDAV's methods reach every route of all methods; tus answers 405
	"PROPFIND /api/v1/upload/*":                     true, // #279: WebDAV's methods reach every route of all methods; tus answers 405
	"PROPPATCH /api/v1/public/{token}/upload":       true, // #279: WebDAV's methods reach every route of all methods; tus answers 405
	"PROPPATCH /api/v1/public/{token}/upload/*":     true, // #279: WebDAV's methods reach every route of all methods; tus answers 405
	"PROPPATCH /api/v1/upload":                      true, // #279: WebDAV's methods reach every route of all methods; tus answers 405
	"PROPPATCH /api/v1/upload/*":                    true, // #279: WebDAV's methods reach every route of all methods; tus answers 405
	"UNLOCK /api/v1/public/{token}/upload":          true, // #279: WebDAV's methods reach every route of all methods; tus answers 405
	"REPORT /api/v1/public/{token}/upload":          true, // #68: CalDAV's methods reach every route of all methods; tus answers 405
	"MKCALENDAR /api/v1/public/{token}/upload":      true, // #68: CalDAV's methods reach every route of all methods; tus answers 405
	"UNLOCK /api/v1/public/{token}/upload/*":        true, // #279: WebDAV's methods reach every route of all methods; tus answers 405
	"REPORT /api/v1/public/{token}/upload/*":        true, // #68: CalDAV's methods reach every route of all methods; tus answers 405
	"MKCALENDAR /api/v1/public/{token}/upload/*":    true, // #68: CalDAV's methods reach every route of all methods; tus answers 405
	"UNLOCK /api/v1/upload":                         true, // #279: WebDAV's methods reach every route of all methods; tus answers 405
	"REPORT /api/v1/upload":                         true, // #68: CalDAV's methods reach every route of all methods; tus answers 405
	"MKCALENDAR /api/v1/upload":                     true, // #68: CalDAV's methods reach every route of all methods; tus answers 405
	"UNLOCK /api/v1/upload/*":                       true, // #279: WebDAV's methods reach every route of all methods; tus answers 405
	"REPORT /api/v1/upload/*":                       true, // #68: CalDAV's methods reach every route of all methods; tus answers 405
	"MKCALENDAR /api/v1/upload/*":                   true, // #68: CalDAV's methods reach every route of all methods; tus answers 405
	"COPY /api/v1/addons/{id}/*":                    true, // #279: the WebDAV drive
	"LOCK /api/v1/addons/{id}/*":                    true, // #279: the WebDAV drive
	"MKCOL /api/v1/addons/{id}/*":                   true, // #279: the WebDAV drive
	"MOVE /api/v1/addons/{id}/*":                    true, // #279: the WebDAV drive
	"PROPFIND /api/v1/addons/{id}/*":                true, // #279: the WebDAV drive
	"PROPPATCH /api/v1/addons/{id}/*":               true, // #279: the WebDAV drive
	"UNLOCK /api/v1/addons/{id}/*":                  true, // #279: the WebDAV drive
	"REPORT /api/v1/addons/{id}/*":                  true, // #68: the calendar sync (MKCALENDAR refused by the caldav addon)
	"MKCALENDAR /api/v1/addons/{id}/*":              true, // #68: the calendar sync (MKCALENDAR refused by the caldav addon)
	"CONNECT /api/v1/public/{token}/upload":         true,
	"CONNECT /api/v1/public/{token}/upload/*":       true,
	"CONNECT /api/v1/upload":                        true,
	"CONNECT /api/v1/upload/*":                      true,
	"DELETE /api/v1/account/tokens/{id}":            false,
	"DELETE /api/v1/addons/{id}/*":                  true,
	"DELETE /api/v1/admin/storage/mounts/{id}":      false,
	"DELETE /api/v1/admin/tokens/{id}":              false,
	"DELETE /api/v1/admin/users/{id}":               false,
	"DELETE /api/v1/favorites/{nodeId}":             true,
	"DELETE /api/v1/nodes/{id}":                     true,
	"DELETE /api/v1/public/{token}/upload":          true,
	"DELETE /api/v1/public/{token}/upload/*":        true,
	"DELETE /api/v1/trash":                          true,
	"DELETE /api/v1/trash/{id}":                     true,
	"DELETE /api/v1/upload":                         true,
	"DELETE /api/v1/upload/*":                       true,
	"GET /api/v1/account/tokens":                    false,
	"GET /api/v1/addons/{id}/*":                     true, // but not GET /addons/{id}/export (tokenRefusedRoutes): a token never takes all of a person's data out
	"GET /api/v1/admin/about":                       false,
	"GET /api/v1/admin/addons":                      false,
	"GET /api/v1/admin/addons/{id}/access":          false,
	"GET /api/v1/admin/addons/{id}/access/preview":  false,
	"GET /api/v1/admin/addons/{id}/impact":          false,
	"GET /api/v1/admin/addons/{id}/settings":        false,
	"GET /api/v1/admin/file-types":                  false,
	"GET /api/v1/admin/links":                       false,
	"GET /api/v1/admin/overview":                    false,
	"GET /api/v1/admin/quotas":                      false,
	"PATCH /api/v1/admin/quotas":                    false,
	"PUT /api/v1/admin/file-types":                  false,
	"GET /api/v1/admin/settings":                    false,
	"GET /api/v1/admin/storage":                     false,
	"GET /api/v1/admin/tokens":                      false,
	"GET /api/v1/admin/users":                       false,
	"GET /api/v1/admin/password-rules":              false,
	"GET /api/v1/auth/password-rules":               false,
	"PATCH /api/v1/admin/password-rules":            false,
	"POST /api/v1/account/import":                   false, // the /account area: a token never brings data into a personal space
	"POST /api/v1/account/password":                 false,
	"GET /api/v1/account/sso":                       false,
	"POST /api/v1/account/sso/link":                 false,
	"POST /api/v1/account/sso/unlink":               false,
	"DELETE /api/v1/admin/groups/{id}":              false,
	"DELETE /api/v1/admin/spaces/{id}":              false,
	"GET /api/v1/admin/groups":                      false,
	"GET /api/v1/admin/groups/{id}":                 false,
	"GET /api/v1/admin/spaces":                      false,
	"PATCH /api/v1/admin/groups/{id}":               false,
	"PATCH /api/v1/admin/spaces/{id}":               false,
	"POST /api/v1/admin/groups":                     false,
	"POST /api/v1/admin/spaces":                     false,
	"POST /api/v1/admin/spaces/{id}/restore":        false,
	"GET /api/v1/admin/users/{id}/access":           false,
	"GET /api/v1/admin/users/{id}/addons":           false,
	"GET /api/v1/admin/users/{id}/shares":           false,
	"GET /api/v1/admin/audit":                       false,
	"GET /api/v1/admin/audit.csv":                   false,
	"GET /api/v1/admin/audit/settings":              false,
	"PATCH /api/v1/admin/audit/settings":            false,
	"GET /api/v1/nodes/{id}/access":                 false,
	"GET /api/v1/nodes/{id}/access/explain":         false,
	"GET /api/v1/principals":                        false,
	"PUT /api/v1/nodes/{id}/access":                 false,
	"GET /api/v1/auth/2fa":                          false,
	"GET /api/v1/auth/me":                           false,
	"GET /api/v1/favorites":                         true,
	"GET /api/v1/home":                              true,
	"GET /api/v1/links":                             true,
	"GET /api/v1/links/{id}/received":               true,
	"GET /api/v1/links/{id}/url":                    true,
	"GET /api/v1/nodes/{id}":                        true,
	"GET /api/v1/nodes/{id}/archive":                true,
	"GET /api/v1/nodes/{id}/children":               true,
	"GET /api/v1/nodes/{id}/content":                true,
	"GET /api/v1/nodes/{id}/entries":                true, // #279: the drive's lean listing and name lookup, the rules of children
	"GET /api/v1/nodes/{id}/download":               true,
	"GET /api/v1/nodes/{id}/links":                  true,
	"GET /api/v1/nodes/{id}/related":                true, // 1.5.0: the files next to a glTF, the rules of /content
	"GET /api/v1/nodes/{id}/thumbnail":              true,
	"GET /api/v1/public/{token}/":                   true,
	"GET /api/v1/public/{token}/children":           true,
	"GET /api/v1/public/{token}/content":            true,
	"GET /api/v1/public/{token}/related":            true, // 1.5.0: a visitor's route, the rules of /content
	"GET /api/v1/public/{token}/download":           true,
	"GET /api/v1/public/{token}/thumbnail":          true,
	"GET /api/v1/public/{token}/upload":             true,
	"GET /api/v1/public/{token}/upload/*":           true,
	"GET /api/v1/public/{token}/zip":                true,
	"GET /api/v1/recent":                            true,
	"GET /api/v1/search":                            true,
	"GET /api/v1/setup/mounts":                      false,
	"GET /api/v1/setup/status":                      false,
	"GET /api/v1/spaces":                            true,
	"GET /api/v1/spaces/{id}/children":              true,
	"GET /api/v1/spaces/{id}/entries":               true, // #279: the drive's lean listing and name lookup, the rules of children
	"GET /api/v1/storage/duplicates":                true,
	"GET /api/v1/storage/folders/{id}":              true,
	"GET /api/v1/storage/report":                    true,
	"GET /api/v1/tasks":                             true,
	"GET /api/v1/trash":                             true,
	"GET /api/v1/upload":                            true,
	"GET /api/v1/upload/*":                          true,
	"GET /api/v1/zip/{token}":                       true,
	"HEAD /api/v1/addons/{id}/*":                    true,
	"HEAD /api/v1/public/{token}/upload":            true,
	"HEAD /api/v1/public/{token}/upload/*":          true,
	"HEAD /api/v1/upload":                           true,
	"HEAD /api/v1/upload/*":                         true,
	"OPTIONS /api/v1/addons/{id}/*":                 true,
	"OPTIONS /api/v1/public/{token}/upload":         true,
	"OPTIONS /api/v1/public/{token}/upload/*":       true,
	"OPTIONS /api/v1/upload":                        true,
	"OPTIONS /api/v1/upload/*":                      true,
	"PATCH /api/v1/addons/{id}/*":                   true,
	"PATCH /api/v1/admin/settings":                  false,
	"PATCH /api/v1/admin/storage/mounts/{id}":       false,
	"PATCH /api/v1/admin/users/{id}":                false,
	"PATCH /api/v1/links/{id}":                      false,
	"PATCH /api/v1/nodes/{id}":                      true,
	"PATCH /api/v1/public/{token}/upload":           true,
	"PATCH /api/v1/public/{token}/upload/*":         true,
	"PATCH /api/v1/upload":                          true,
	"PATCH /api/v1/upload/*":                        true,
	"POST /api/v1/account/tokens":                   false,
	"POST /api/v1/addons/{id}/*":                    true,
	"POST /api/v1/admin/addons/apply":               false,
	"POST /api/v1/admin/checkup":                    false,
	"POST /api/v1/admin/links/{id}/disable":         false,
	"POST /api/v1/admin/storage/mounts":             false,
	"POST /api/v1/admin/storage/mounts/{id}/rescan": false,
	"POST /api/v1/admin/storage/vault/reset":        false,
	"GET /api/v1/admin/storage/move":                false,
	"GET /api/v1/admin/storage/move/problems":       false,
	"POST /api/v1/admin/storage/move":               false,
	"POST /api/v1/admin/storage/move/approve":       false,
	"POST /api/v1/admin/storage/move/cancel":        false,
	"POST /api/v1/admin/storage/move/check":         false,
	"POST /api/v1/admin/storage/move/pause":         false,
	"POST /api/v1/admin/storage/move/resume":        false,
	"POST /api/v1/admin/storage/move/retry":         false,
	"POST /api/v1/admin/storage/old/erase":          false,
	"POST /api/v1/admin/storage/old/forget":         false,
	"POST /api/v1/admin/storage/old/remind-later":   false,
	"GET /api/v1/admin/storage/encryption/problems": false,
	"POST /api/v1/admin/storage/encryption/approve": false,
	"POST /api/v1/admin/storage/encryption/check":   false,
	"POST /api/v1/admin/storage/encryption/disable": false,
	"POST /api/v1/admin/storage/encryption/key":     false,
	"POST /api/v1/admin/storage/encryption/pause":   false,
	"POST /api/v1/admin/storage/encryption/resume":  false,
	"POST /api/v1/admin/storage/encryption/retry":   false,
	"POST /api/v1/admin/storage/encryption/start":   false,
	"POST /api/v1/admin/users":                      false,
	"POST /api/v1/auth/2fa/disable":                 false,
	"POST /api/v1/auth/confirm":                     false,
	"POST /api/v1/auth/confirm/sso":                 false,
	"POST /api/v1/auth/2fa/enable":                  false,
	"POST /api/v1/auth/2fa/recovery-codes":          false,
	"POST /api/v1/auth/2fa/setup":                   false,
	"POST /api/v1/auth/login":                       false,
	// #303: no new route of the administration nor of the directory.
	"GET /api/v1/auth/sso":                               false,
	"GET /api/v1/auth/sso/start":                         false,
	"GET /api/v1/auth/sso/callback":                      false,
	"GET /api/v1/admin/directory/conflicts":              false,
	"POST /api/v1/admin/directory/conflicts/{id}/link":   false,
	"POST /api/v1/admin/directory/conflicts/{id}/rename": false,
	"POST /api/v1/admin/directory/conflicts/{id}/ignore": false,
	// "Apply anyway" is an administrator's, on a session (#303).
	"GET /api/v1/admin/directory/sync/held":        false,
	"POST /api/v1/admin/directory/sync/held/apply": false,
	"POST /api/v1/auth/login/2fa":                  false,
	"POST /api/v1/auth/logout":                     false,
	"POST /api/v1/links":                           false,
	"POST /api/v1/links/{id}/disable":              true,
	"POST /api/v1/nodes":                           true,
	"POST /api/v1/nodes/copy":                      true, // a copy writes what the token could create and read itself (#98)
	"POST /api/v1/nodes/{id}/restore":              true,
	"POST /api/v1/public/{token}/password":         true,
	"POST /api/v1/public/{token}/upload":           true,
	"POST /api/v1/public/{token}/upload/*":         true,
	"POST /api/v1/setup":                           false,
	"POST /api/v1/setup/checkup":                   false,
	// The backup of the server (#23): the /admin area, refused to tokens by its prefix.
	"GET /api/v1/admin/backup":                 false, // the /admin area: a token never reads the state of the server's backup
	"POST /api/v1/admin/backup":                false, // the /admin area: a token never takes the whole server out
	"PUT /api/v1/admin/backup/schedule":        false, // the /admin area: a token never changes the automatic backup
	"POST /api/v1/admin/backup/run":            false, // the /admin area: a token never starts a backup
	"GET /api/v1/admin/backup/archives/{name}": false, // the /admin area: a token never downloads a backup of the folder
	"PUT /api/v1/admin/backup/offsite":         false, // the /admin area: a token never points the off-site copy elsewhere
	"POST /api/v1/admin/backup/offsite/run":    false, // the /admin area: a token never starts an off-site copy
	// Orrby's address (#95): the /admin area, refused to tokens by its prefix.
	"PUT /api/v1/admin/base-url": false, // the /admin area: a token never changes the address the origin check follows
	// The restore at setup (#23): no session, no token.
	"GET /api/v1/setup/restore":              false,
	"POST /api/v1/setup/restore":             false,
	"POST /api/v1/setup/restore/manifest":    false,
	"POST /api/v1/setup/restore/s3/list":     false, // the restore from a bucket (#54)
	"POST /api/v1/setup/restore/s3/download": false,
	"POST /api/v1/setup/restore/upload":      false,
	"HEAD /api/v1/setup/restore/upload":      false,
	"PATCH /api/v1/setup/restore/upload":     false,
	"POST /api/v1/setup/restore/upload/*":    false,
	"HEAD /api/v1/setup/restore/upload/*":    false,
	"PATCH /api/v1/setup/restore/upload/*":   false,
	"DELETE /api/v1/setup/restore/upload":    false,
	"DELETE /api/v1/setup/restore/upload/*":  false,
	"OPTIONS /api/v1/setup/restore/upload":   false,
	"OPTIONS /api/v1/setup/restore/upload/*": false,
	"POST /api/v1/setup/test-storage":        false,
	"POST /api/v1/setup/verify-code":         false,
	"POST /api/v1/tasks/{id}/cancel":         true,
	"POST /api/v1/tasks/{id}/retry":          true,
	"POST /api/v1/upload":                    true,
	"POST /api/v1/upload/*":                  true,
	"POST /api/v1/zip":                       true,
	"PUT /api/v1/addons/{id}/*":              true,
	"PUT /api/v1/admin/addons/{id}/access":   false,
	"PUT /api/v1/admin/addons/{id}/settings": false,
	"PUT /api/v1/admin/storage/s3/keys":      false,
	"PUT /api/v1/favorites/{nodeId}":         true,
	"PUT /api/v1/home/layout":                true,
	"PUT /api/v1/public/{token}/upload":      true,
	"PUT /api/v1/public/{token}/upload/*":    true,
	"PUT /api/v1/upload":                     true,
	"PUT /api/v1/upload/*":                   true,
	"QUERY /api/v1/addons/{id}/*":            true,
	"QUERY /api/v1/public/{token}/upload":    true,
	"QUERY /api/v1/public/{token}/upload/*":  true,
	"QUERY /api/v1/upload":                   true,
	"QUERY /api/v1/upload/*":                 true,
	"TRACE /api/v1/addons/{id}/*":            true,
	"TRACE /api/v1/public/{token}/upload":    true,
	"TRACE /api/v1/public/{token}/upload/*":  true,
	"TRACE /api/v1/upload":                   true,
	"TRACE /api/v1/upload/*":                 true,
}

var routeParam = regexp.MustCompile(`\{[^}]*\}`)

func TestTokenRouteDecisions(t *testing.T) {
	e := newEnv(t)
	r := chi.NewRouter()
	r.Route("/api/v1", e.srv.routes)
	seen := map[string]bool{}
	var missing, wrong []string
	err := chi.Walk(r, func(method, route string, _ http.Handler, _ ...func(http.Handler) http.Handler) error {
		route = strings.ReplaceAll(route, "/*/", "/")
		key := method + " " + route
		seen[key] = true
		p := strings.TrimSuffix(routeParam.ReplaceAllString(route, "x"), "*")
		got := tokenRouteAllowed(method, p, "")
		want, decided := tokenRouteDecisions[key]
		switch {
		case !decided:
			missing = append(missing, fmt.Sprintf("%q: %v,", key, got))
		case want != got:
			wrong = append(wrong, fmt.Sprintf("%s: decided %v, the guard says %v", key, want, got))
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	sort.Strings(missing)
	if len(missing) > 0 {
		t.Errorf("routes without a written decision for tokens (add them to tokenRouteDecisions):\n%s", strings.Join(missing, "\n"))
	}
	for _, w := range wrong {
		t.Error(w)
	}
	for key := range tokenRouteDecisions {
		if !seen[key] {
			t.Errorf("tokenRouteDecisions lists %s, which is no route any more", key)
		}
	}
}
