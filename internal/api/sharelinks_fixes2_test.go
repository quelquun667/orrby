package api

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/quelquun667/orrby/internal/auth"
)

// linkSecrets counts the vault entries named "link.<id>".
func (f *filesTest) linkSecrets(id int64) int {
	f.t.Helper()
	var n int
	if err := f.db.QueryRowContext(f.t.Context(), `SELECT count(*) FROM secrets WHERE name = ?`, linkSecretName(id)).Scan(&n); err != nil {
		f.t.Fatal(err)
	}
	return n
}

// A disabled link, by its owner or an administrator, leaves no token in the
// vault; the address of a disabled link and of a link whose token a vault
// reset forgot are told apart from a locked vault.
func TestShareLinkTokenForgotten(t *testing.T) {
	f := newFilesTest(t, withVault(t))
	f.addFile("f1", f.alexSpace, "", "notes.txt", "hello")
	own := f.newLink(f.alexC, map[string]any{"kind": "share", "nodeId": "f1"})
	adm := f.newLink(f.alexC, map[string]any{"kind": "share", "nodeId": "f1"})
	reset := f.newLink(f.alexC, map[string]any{"kind": "share", "nodeId": "f1"})
	id := func(l createdLink) string { return strconv.FormatInt(l.Link.ID, 10) }
	wantStatus(t, f.do(http.MethodGet, "/api/v1/links/"+id(own)+"/url", nil, withCookie(f.alexC)), http.StatusOK)
	if f.linkSecrets(own.Link.ID) != 1 {
		t.Fatal("no token kept for a new link")
	}

	wantStatus(t, f.do(http.MethodPost, "/api/v1/links/"+id(own)+"/disable", nil, withCookie(f.alexC)), http.StatusNoContent)
	wantStatus(t, f.do(http.MethodPost, "/api/v1/admin/links/"+id(adm)+"/disable", nil, withCookie(f.adminC)), http.StatusNoContent)
	for _, l := range []createdLink{own, adm} {
		if n := f.linkSecrets(l.Link.ID); n != 0 {
			t.Errorf("link %d disabled: %d tokens left in the vault", l.Link.ID, n)
		}
		wantError(t, f.do(http.MethodGet, "/api/v1/links/"+id(l)+"/url", nil, withCookie(f.alexC)), http.StatusConflict, "link_disabled")
	}
	// Disabling again is still a 204.
	wantStatus(t, f.do(http.MethodPost, "/api/v1/links/"+id(own)+"/disable", nil, withCookie(f.alexC)), http.StatusNoContent)

	// A vault reset forgot the token: not the answer of a locked vault.
	f.exec(`DELETE FROM secrets WHERE name = ?`, linkSecretName(reset.Link.ID))
	wantError(t, f.do(http.MethodGet, "/api/v1/links/"+id(reset)+"/url", nil, withCookie(f.alexC)), http.StatusConflict, "link_url_lost")
	wantStatus(t, f.pub(http.MethodGet, reset.token, "", nil), http.StatusOK)
}

// An account deleted takes the tokens of its links out of the vault.
func TestShareLinkTokenForgottenWithTheAccount(t *testing.T) {
	f := newFilesTest(t, withVault(t))
	f.addFile("f1", f.alexSpace, "", "notes.txt", "hello")
	l := f.newLink(f.alexC, map[string]any{"kind": "share", "nodeId": "f1"})
	if f.linkSecrets(l.Link.ID) != 1 {
		t.Fatal("no token kept")
	}
	wantStatus(t, f.do(http.MethodDelete, fmt.Sprintf("/api/v1/admin/users/%d", f.alex.ID), nil, withCookie(f.adminC)), http.StatusNoContent)
	if n := f.linkSecrets(l.Link.ID); n != 0 {
		t.Errorf("%d tokens left in the vault after the account", n)
	}
	wantError(t, f.pub(http.MethodGet, l.token, "", nil), http.StatusNotFound, "link_unavailable")
}

// Ten years are counted on the calendar: the same day ten years on is
// accepted (3 652 or 3 653 days away), a second more is not.
func TestShareLinkTenYearsOnTheCalendar(t *testing.T) {
	f := newFilesTest(t, withVault(t))
	f.addFile("f1", f.alexSpace, "", "notes.txt", "hello")
	limit := f.clock.AddDate(10, 0, 0)
	post := func(d time.Time) *httptest.ResponseRecorder {
		return f.do(http.MethodPost, "/api/v1/links", map[string]any{"kind": "share", "nodeId": "f1", "expiresAt": d.UTC().Format(time.RFC3339)}, withCookie(f.alexC))
	}
	wantStatus(t, post(limit), http.StatusCreated)
	wantError(t, post(limit.Add(time.Second)), http.StatusUnprocessableEntity, "validation")
}

// A mounted space that does not show hidden names hides them from the
// visitors of a link too: its listing and every route that names a node.
func TestShareLinkMountedHiddenNames(t *testing.T) {
	f := newFilesTest(t, withVault(t))
	f.exec(`INSERT INTO spaces (id, name, type) VALUES (200, 'Team', 'managed')`)
	f.exec(`INSERT INTO acl_entries (space_id, node_id, principal_type, principal_id, level) VALUES (200, NULL, 'user', ?, 'write')`, f.alex.ID)
	f.addNode("docs", 200, "", "Docs", true)
	f.addFile("ok", 200, "docs", "ok.txt", "ok")
	f.addFile("env", 200, "docs", ".env", "SECRET=1")
	f.addNode("dotdir", 200, "docs", ".git", true)
	f.addFile("inside", 200, "dotdir", "config", "x")
	l := f.newLink(f.alexC, map[string]any{"kind": "share", "nodeId": "docs"})
	f.exec(`UPDATE spaces SET type = 'mounted', root_path = '/nonexistent/team' WHERE id = 200`)
	f.exec(`INSERT OR REPLACE INTO mounts (space_id, state, show_hidden) VALUES (200, 'ready', 0)`)

	rec := f.pub(http.MethodGet, l.token, "/children", nil)
	wantStatus(t, rec, http.StatusOK)
	if body := rec.Body.String(); !strings.Contains(body, "ok.txt") || strings.Contains(body, ".env") || strings.Contains(body, ".git") {
		t.Errorf("children: %s", body)
	}
	for _, rest := range []string{"/download?node=env", "/content?node=env", "/thumbnail?node=env&size=256", "/children?folder=dotdir", "/download?node=inside", "/zip?folder=dotdir"} {
		wantError(t, f.pub(http.MethodGet, l.token, rest, nil), http.StatusNotFound, "link_unavailable")
	}
	// Shown again once the space shows hidden names.
	f.exec(`UPDATE mounts SET show_hidden = 1 WHERE space_id = 200`)
	if body := f.pub(http.MethodGet, l.token, "/children", nil).Body.String(); !strings.Contains(body, ".env") || !strings.Contains(body, ".git") {
		t.Errorf("children with hidden names shown: %s", body)
	}
}

// The mark "shared" is for a link a visitor can use: its creator still holds
// write on the item, it is out of the trash and the link is active.
func TestShareLinkMarkOnlyForUsableLinks(t *testing.T) {
	f := newFilesTest(t, withVault(t))
	f.exec(`INSERT INTO spaces (id, name, type) VALUES (200, 'Team', 'managed')`)
	f.exec(`INSERT INTO acl_entries (space_id, node_id, principal_type, principal_id, level) VALUES (200, NULL, 'user', ?, 'write')`, f.alex.ID)
	f.addFile("t1", 200, "", "plan.txt", "plan")
	l := f.newLink(f.alexC, map[string]any{"kind": "share", "nodeId": "t1"})
	marked := func() bool {
		t.Helper()
		rec := f.do(http.MethodGet, spacePath(200), nil, withCookie(f.alexC))
		wantStatus(t, rec, http.StatusOK)
		for _, c := range decodeAs[childrenResponse](t, rec).Children {
			if c.ID == "t1" {
				return c.Shared
			}
		}
		return false
	}
	// The trash is not a listing of the space: ask the mark itself.
	markedNode := func() bool {
		t.Helper()
		n := nodeJSON{ID: "t1"}
		if err := markShared(t.Context(), f.srv.q, f.alex.ID, f.clock, []*nodeJSON{&n}); err != nil {
			t.Fatal(err)
		}
		return n.Shared
	}
	if !marked() || !markedNode() {
		t.Fatal("an active link is not marked")
	}
	f.exec(`UPDATE acl_entries SET level = 'read' WHERE space_id = 200`)
	if marked() || markedNode() {
		t.Error("a creator who lost write: still marked")
	}
	f.exec(`UPDATE acl_entries SET level = 'write' WHERE space_id = 200`)
	f.exec(`UPDATE nodes SET deleted_at = 1 WHERE id = 't1'`)
	if markedNode() {
		t.Error("an item in the trash: still marked")
	}
	f.exec(`UPDATE nodes SET deleted_at = NULL WHERE id = 't1'`)
	if !markedNode() {
		t.Error("restored: not marked again")
	}
	f.exec(`UPDATE share_links SET disabled_at = 1 WHERE id = ?`, l.Link.ID)
	if markedNode() {
		t.Error("a disabled link: still marked")
	}
}

// A listing of a link is limited per address and at a number of items, and
// says when it is cut.
func TestShareLinkChildrenLimits(t *testing.T) {
	f := newFilesTest(t, withVault(t))
	f.addNode("docs", f.alexSpace, "", "Docs", true)
	for _, n := range []string{"a", "b", "c"} {
		f.addFile(n, f.alexSpace, "docs", n+".txt", n)
	}
	l := f.newLink(f.alexC, map[string]any{"kind": "share", "nodeId": "docs"})

	old := linkListMax
	linkListMax = 2
	t.Cleanup(func() { linkListMax = old })
	rec := f.pub(http.MethodGet, l.token, "/children", nil)
	wantStatus(t, rec, http.StatusOK)
	got := decodeAs[struct {
		Items     []publicItemJSON `json:"items"`
		Truncated bool             `json:"truncated"`
	}](t, rec)
	if len(got.Items) != 2 || !got.Truncated {
		t.Errorf("cut listing: %d items, truncated %v", len(got.Items), got.Truncated)
	}
	linkListMax = 3
	rec = f.pub(http.MethodGet, l.token, "/children", nil)
	got = decodeAs[struct {
		Items     []publicItemJSON `json:"items"`
		Truncated bool             `json:"truncated"`
	}](t, rec)
	if len(got.Items) != 3 || got.Truncated {
		t.Errorf("whole listing: %d items, truncated %v", len(got.Items), got.Truncated)
	}

	f.srv.linkListByIP = auth.NewLimiter(3, time.Minute, 100)
	for range 3 {
		wantStatus(t, f.pub(http.MethodGet, l.token, "/children", nil), http.StatusOK)
	}
	rec = f.pub(http.MethodGet, l.token, "/children", nil)
	if rec.Code != http.StatusTooManyRequests || rec.Header().Get("Retry-After") == "" {
		t.Errorf("past the rate: %d, Retry-After %q", rec.Code, rec.Header().Get("Retry-After"))
	}
	// Another address has its own.
	wantStatus(t, f.pub(http.MethodGet, l.token, "/children", nil, withRemote("198.51.100.9:1")), http.StatusOK)
}
