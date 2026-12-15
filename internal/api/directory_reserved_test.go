package api

import (
	"context"
	"fmt"
	"net/http"
	"strconv"
	"testing"
	"time"

	"github.com/quelquun667/orrby/internal/db/store"
	"github.com/quelquun667/orrby/internal/directory"
)

// Link and Rename refuse a conflict no local account holds (409), and
// Ignore still works (204): the guards of linkDirectoryConflict and
// renameDirectoryConflict, proved end to end.
func TestConflictWithoutLocalAccountOnlyIgnores(t *testing.T) {
	e, admin := newDirEnv(t, &fakeDirectory{})
	if err := e.srv.q.UpsertDirectoryConflict(context.Background(), store.UpsertDirectoryConflictParams{Kind: "user",
		Source: directory.SourceLDAP, ExternalID: "g-root", WantedName: "root", FoundAt: time.Now().Unix(),
		DirectoryKind: directory.KindLDAP}); err != nil {
		t.Fatal(err)
	}
	id := e.count(`SELECT id FROM directory_conflicts WHERE wanted_name = 'root'`)
	base := "/api/v1/admin/directory/conflicts/" + strconv.Itoa(id)
	wantStatus(t, e.do(http.MethodPost, base+"/rename", map[string]any{"name": "rooty"}, withCookie(admin)), http.StatusConflict)
	wantStatus(t, e.do(http.MethodPost, base+"/link", map[string]any{"confirmName": "root"}, withCookie(admin)), http.StatusConflict)
	if n := e.count(`SELECT count(*) FROM users WHERE username IN ('root', 'rooty')`); n != 0 {
		t.Errorf("%d accounts", n)
	}
	wantStatus(t, e.do(http.MethodPost, base+"/ignore", nil, withCookie(admin)), http.StatusNoContent)
}

// GET /auth/sso lets the browser keep its answer a minute.
func TestSSOInfoIsCachedByTheBrowserForAMinute(t *testing.T) {
	e := newEnv(t)
	e.setupAdmin()
	rec := e.do(http.MethodGet, "/api/v1/auth/sso", nil)
	wantStatus(t, rec, http.StatusOK)
	if got := rec.Header().Get("Cache-Control"); got != "private, max-age=60" {
		t.Errorf("Cache-Control %q", got)
	}
}

// GET /auth/sso counts a /64 as one address, and keeps counting, in its
// sketch, once its table is full.
func TestSSOInfoLimitPer64AndWhenFull(t *testing.T) {
	e := newEnv(t)
	e.setupAdmin()
	for i := range ssoInfoMaxPerIP {
		rec := e.do(http.MethodGet, "/api/v1/auth/sso", nil, withRemote(fmt.Sprintf("[2001:db8:1:2::%x]:1", i+1)))
		if rec.Code != http.StatusOK {
			t.Fatalf("request %d: %d", i+1, rec.Code)
		}
	}
	wantStatus(t, e.do(http.MethodGet, "/api/v1/auth/sso", nil, withRemote("[2001:db8:1:2:ffff::9]:1")), http.StatusTooManyRequests)
	wantStatus(t, e.do(http.MethodGet, "/api/v1/auth/sso", nil, withRemote("[2001:db8:1:3::1]:1")), http.StatusOK)
}
