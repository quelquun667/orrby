package api

import (
	"context"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/quelquun667/orrby/internal/auth"
)

// linkRow is what a refused change must leave as it was.
func (f *filesTest) linkRow(id int64) string {
	f.t.Helper()
	var s string
	err := f.db.QueryRowContext(f.t.Context(), `SELECT coalesce(expires_at, '') || ',' || coalesce(password_hash, '') || ',' ||
		coalesce(max_downloads, '') || ',' || coalesce(max_files, '') || ',' || coalesce(max_file_bytes, '') || ',' ||
		coalesce(disabled_at, '') FROM share_links WHERE id = ?`, id).Scan(&s)
	if err != nil {
		f.t.Fatal(err)
	}
	return s
}

// linkLocked reads optionsLocked of the link id in its owner's list.
func (f *filesTest) linkLocked(cookie *http.Cookie, id int64) bool {
	f.t.Helper()
	rec := f.do(http.MethodGet, "/api/v1/links", nil, withCookie(cookie))
	wantStatus(f.t, rec, http.StatusOK)
	for _, l := range decodeAs[struct{ Links []shareLinkJSON }](f.t, rec).Links {
		if l.ID == id {
			return l.OptionsLocked
		}
	}
	f.t.Fatalf("link %d not listed", id)
	return false
}

func shareLinkPath(id int64) string { return "/api/v1/links/" + strconv.FormatInt(id, 10) }

// wantEveryOptionLocked sends every change of an option of a share link and
// of a drop link: each is refused with link_options_locked, and the rows stay
// as they were (owner's decision, 2026-12-02).
func (f *filesTest) wantEveryOptionLocked(share, drop createdLink) {
	f.t.Helper()
	later := f.clock.Add(90 * 24 * time.Hour).Format(time.RFC3339)
	changes := []struct {
		link createdLink
		body map[string]any
	}{
		{share, map[string]any{"password": nil}},
		{share, map[string]any{"password": "Another-pass-9"}},
		{share, map[string]any{"expiresAt": nil}},
		{share, map[string]any{"expiresAt": later}},
		{share, map[string]any{"maxDownloads": nil}},
		{share, map[string]any{"maxDownloads": 50}},
		{share, map[string]any{}},
		{drop, map[string]any{"maxFiles": nil}},
		{drop, map[string]any{"maxFiles": 9}},
		{drop, map[string]any{"maxFileBytes": 1 << 30}},
		{drop, map[string]any{"expiresAt": nil}},
	}
	for _, c := range changes {
		before := f.linkRow(c.link.Link.ID)
		rec := f.do(http.MethodPatch, shareLinkPath(c.link.Link.ID), c.body, withCookie(f.alexC))
		if rec.Code != http.StatusForbidden {
			f.t.Errorf("%s %v: %d %s, want 403 link_options_locked", c.link.Link.Kind, c.body, rec.Code, rec.Body)
			continue
		}
		wantError(f.t, rec, http.StatusForbidden, "link_options_locked")
		if after := f.linkRow(c.link.Link.ID); after != before {
			f.t.Errorf("%s %v: the refused change wrote %q over %q", c.link.Link.Kind, c.body, after, before)
		}
	}
	for _, l := range []createdLink{share, drop} {
		if !f.linkLocked(f.alexC, l.Link.ID) {
			f.t.Errorf("%s link: optionsLocked false in the list", l.Link.Kind)
		}
	}
}

// A creator taken out of the group that gave them the permission "Create
// links" changes no option of their links any more; turning one off still
// works; back in the group, they change them again.
func TestLinkOptionsLockedOutOfGroup(t *testing.T) {
	f := newFilesTest(t, withVault(t))
	f.addFile("f1", f.alexSpace, "", "one.txt", "1")
	f.addNode("d1", f.alexSpace, "", "Inbox", true)
	wantStatus(t, f.do(http.MethodPatch, "/api/v1/admin/settings", map[string]any{"linkCreation": "allowed_only"}, withCookie(f.adminC)), http.StatusOK)
	f.exec(`INSERT INTO groups (id, name) VALUES (300, 'Sharers')`)
	f.exec(`INSERT INTO link_permissions (principal_kind, principal_id, setting) VALUES ('group', 300, 'allowed')`)
	f.exec(`INSERT INTO group_members (group_id, user_id) VALUES (300, ?)`, f.alex.ID)
	expires := f.clock.Add(48 * time.Hour).Format(time.RFC3339)
	share := f.newLink(f.alexC, map[string]any{"kind": "share", "nodeId": "f1", "password": "Lagon-bleu-7", "expiresAt": expires, "maxDownloads": 3}) //nolint:gosec // a test password
	drop := f.newLink(f.alexC, map[string]any{"kind": "drop", "nodeId": "d1", "maxFiles": 2, "maxFileBytes": 1024, "expiresAt": expires})
	if f.linkLocked(f.alexC, share.Link.ID) || share.Link.OptionsLocked {
		t.Fatal("a link its creator may share is locked")
	}

	f.exec(`DELETE FROM group_members WHERE group_id = 300 AND user_id = ?`, f.alex.ID)
	f.wantEveryOptionLocked(share, drop)

	// Back in the group: the options change again.
	f.exec(`INSERT INTO group_members (group_id, user_id) VALUES (300, ?)`, f.alex.ID)
	rec := f.do(http.MethodPatch, shareLinkPath(share.Link.ID), map[string]any{"maxDownloads": 50}, withCookie(f.alexC))
	wantStatus(t, rec, http.StatusOK)
	if got := decodeAs[shareLinkJSON](t, rec); got.OptionsLocked || got.MaxDownloads == nil || *got.MaxDownloads != 50 {
		t.Errorf("after the right came back: %+v", got)
	}

	// Out again: turning the link off still works.
	f.exec(`DELETE FROM group_members WHERE group_id = 300 AND user_id = ?`, f.alex.ID)
	wantStatus(t, f.do(http.MethodPost, shareLinkPath(drop.Link.ID)+"/disable", nil, withCookie(f.alexC)), http.StatusNoContent)
	if got := f.linkState(f.alexC, drop.Link.ID); got != "disabled" {
		t.Errorf("drop link after turning it off: %s", got)
	}
}

// A creator whose level on the folder went down to read is locked the same
// way; write given back unlocks.
func TestLinkOptionsLockedLevelRead(t *testing.T) {
	f := newFilesTest(t, withVault(t))
	f.exec(`INSERT INTO spaces (id, name, type) VALUES (200, 'Team', 'managed')`)
	f.exec(`INSERT INTO acl_entries (space_id, node_id, principal_type, principal_id, level) VALUES (200, NULL, 'user', ?, 'write')`, f.alex.ID)
	f.addFile("t1", 200, "", "plan.txt", "plan")
	f.addNode("td", 200, "", "Drops", true)
	share := f.newLink(f.alexC, map[string]any{"kind": "share", "nodeId": "t1", "password": "Lagon-bleu-7", "maxDownloads": 3}) //nolint:gosec // a test password
	drop := f.newLink(f.alexC, map[string]any{"kind": "drop", "nodeId": "td", "maxFiles": 2})

	f.exec(`UPDATE acl_entries SET level = 'read' WHERE space_id = 200`)
	f.wantEveryOptionLocked(share, drop)

	f.exec(`UPDATE acl_entries SET level = 'write' WHERE space_id = 200`)
	wantStatus(t, f.do(http.MethodPatch, shareLinkPath(share.Link.ID), map[string]any{"password": nil}, withCookie(f.alexC)), http.StatusOK)
	if f.linkLocked(f.alexC, share.Link.ID) {
		t.Error("write back: still locked")
	}

	f.exec(`UPDATE acl_entries SET level = 'read' WHERE space_id = 200`)
	wantStatus(t, f.do(http.MethodPost, shareLinkPath(share.Link.ID)+"/disable", nil, withCookie(f.alexC)), http.StatusNoContent)
	// An administrator turns off a locked link too.
	wantStatus(t, f.do(http.MethodPost, "/api/v1/admin/links/"+strconv.FormatInt(drop.Link.ID, 10)+"/disable", nil, withCookie(f.adminC)), http.StatusNoContent)
	for _, l := range []createdLink{share, drop} {
		if got := f.linkState(f.alexC, l.Link.ID); got != "disabled" {
			t.Errorf("%s link: %s, want disabled", l.Link.Kind, got)
		}
	}
}

// Changing one's own password leaves one's share links as they were: they
// keep working (owner's decision, 2026-12-02; the Account page lists the
// recent ones instead).
func TestOwnPasswordChangeKeepsLinks(t *testing.T) {
	f := newFilesTest(t, withVault(t))
	f.addFile("f1", f.alexSpace, "", "one.txt", "1")
	f.addNode("d1", f.alexSpace, "", "Inbox", true)
	share := f.newLink(f.alexC, map[string]any{"kind": "share", "nodeId": "f1"})
	drop := f.newLink(f.alexC, map[string]any{"kind": "drop", "nodeId": "d1"})
	rows := f.linkRow(share.Link.ID) + "|" + f.linkRow(drop.Link.ID)
	secrets := f.count(`SELECT count(*) FROM secrets WHERE name LIKE 'link.%'`)

	rec := f.do(http.MethodPost, "/api/v1/account/password",
		map[string]any{"currentPassword": userPassword, "newPassword": "A-new-password-1"}, withCookie(f.alexC))
	wantStatus(t, rec, http.StatusNoContent)
	f.alexC = sessionCookieOf(t, rec)

	if got := f.linkRow(share.Link.ID) + "|" + f.linkRow(drop.Link.ID); got != rows {
		t.Errorf("the change rewrote the links: %q, was %q", got, rows)
	}
	if got := f.count(`SELECT count(*) FROM secrets WHERE name LIKE 'link.%'`); got != secrets {
		t.Errorf("link tokens: %d, was %d", got, secrets)
	}
	wantStatus(t, f.pub(http.MethodGet, share.token, "/download", nil), http.StatusOK)
	wantStatus(t, f.pub(http.MethodGet, drop.token, "", nil), http.StatusOK)
	for _, l := range []createdLink{share, drop} {
		if got := f.linkState(f.alexC, l.Link.ID); got != "active" {
			t.Errorf("%s link after the change: %s", l.Link.Kind, got)
		}
	}
	wantStatus(t, f.do(http.MethodGet, shareLinkPath(share.Link.ID)+"/url", nil, withCookie(f.alexC)), http.StatusOK)
}

// A creator who lost the right to create the link and sends a password gets
// the refusal before any hashing (the early check of updateLink); one who
// still has the right does hash it (#329).
func TestLinkOptionsLockedNoHashBeforeRefusal(t *testing.T) {
	f := newFilesTest(t, withVault(t))
	f.exec(`INSERT INTO spaces (id, name, type) VALUES (200, 'Team', 'managed')`)
	f.exec(`INSERT INTO acl_entries (space_id, node_id, principal_type, principal_id, level) VALUES (200, NULL, 'user', ?, 'write')`, f.alex.ID)
	f.addFile("t1", 200, "", "plan.txt", "plan")
	share := f.newLink(f.alexC, map[string]any{"kind": "share", "nodeId": "t1"})
	hashes := 0
	f.srv.hashPassword = func(ctx context.Context, password string, p auth.Params) (string, error) {
		hashes++
		return auth.HashPassword(ctx, password, p)
	}

	f.exec(`UPDATE acl_entries SET level = 'read' WHERE space_id = 200`)
	wantError(t, f.do(http.MethodPatch, shareLinkPath(share.Link.ID), map[string]any{"password": "Another-pass-9"}, withCookie(f.alexC)), http.StatusForbidden, "link_options_locked") //nolint:gosec // a test password
	if hashes != 0 {
		t.Errorf("a locked creator made the server hash %d password(s) before the refusal", hashes)
	}

	f.exec(`UPDATE acl_entries SET level = 'write' WHERE space_id = 200`)
	wantStatus(t, f.do(http.MethodPatch, shareLinkPath(share.Link.ID), map[string]any{"password": "Another-pass-9"}, withCookie(f.alexC)), http.StatusOK) //nolint:gosec // a test password
	if hashes != 1 {
		t.Errorf("a creator with the right: %d hash(es), want 1", hashes)
	}
}

// The right can be lost between the early check and the write (the hash takes
// time): the check in the transaction is the one that decides, and nothing is
// written (#329). The hashing hook stands for that gap.
func TestLinkOptionsLockedRightLostWhileHashing(t *testing.T) {
	f := newFilesTest(t, withVault(t))
	f.exec(`INSERT INTO spaces (id, name, type) VALUES (200, 'Team', 'managed')`)
	f.exec(`INSERT INTO acl_entries (space_id, node_id, principal_type, principal_id, level) VALUES (200, NULL, 'user', ?, 'write')`, f.alex.ID)
	f.addFile("t1", 200, "", "plan.txt", "plan")
	share := f.newLink(f.alexC, map[string]any{"kind": "share", "nodeId": "t1"})
	before := f.linkRow(share.Link.ID)
	f.srv.hashPassword = func(ctx context.Context, password string, p auth.Params) (string, error) {
		f.exec(`UPDATE acl_entries SET level = 'read' WHERE space_id = 200`)
		return auth.HashPassword(ctx, password, p)
	}

	wantError(t, f.do(http.MethodPatch, shareLinkPath(share.Link.ID), map[string]any{"password": "Another-pass-9", "maxDownloads": 7}, withCookie(f.alexC)), http.StatusForbidden, "link_options_locked") //nolint:gosec // a test password
	if got := f.linkRow(share.Link.ID); got != before {
		t.Errorf("the link changed although the right was lost during the hash: %q, was %q", got, before)
	}
}

// Probes of the review of #329 (security): the lock under an inheritance cut
// once the group that gave the write is left; the refusal and the list name
// nothing of the item.
func TestLinkOptionsLockedUnderInheritanceCut(t *testing.T) {
	f := newFilesTest(t, withVault(t))
	f.exec(`INSERT INTO spaces (id, name, type) VALUES (200, 'Team', 'managed')`)
	f.exec(`INSERT INTO acl_entries (space_id, node_id, principal_type, principal_id, level) VALUES (200, NULL, 'user', ?, 'write')`, f.alex.ID)
	f.addNode("c1", 200, "", "Cut", true)
	f.exec(`UPDATE nodes SET inherit_acl = 0 WHERE id = 'c1'`)
	f.exec(`INSERT INTO groups (id, name) VALUES (301, 'Cutters')`)
	f.exec(`INSERT INTO group_members (group_id, user_id) VALUES (301, ?)`, f.alex.ID)
	f.exec(`INSERT INTO acl_entries (space_id, node_id, principal_type, principal_id, level) VALUES (200, 'c1', 'group', 301, 'write')`)
	f.addFile("c1f", 200, "c1", "secret-plan.txt", "x")
	l := f.newLink(f.alexC, map[string]any{"kind": "share", "nodeId": "c1f"})
	wantStatus(t, f.do(http.MethodPatch, shareLinkPath(l.Link.ID), map[string]any{"maxDownloads": 5}, withCookie(f.alexC)), http.StatusOK)

	f.exec(`DELETE FROM group_members WHERE group_id = 301 AND user_id = ?`, f.alex.ID)
	rec := f.do(http.MethodPatch, shareLinkPath(l.Link.ID), map[string]any{"maxDownloads": 50}, withCookie(f.alexC))
	wantError(t, rec, http.StatusForbidden, "link_options_locked")
	if strings.Contains(rec.Body.String(), "secret-plan") {
		t.Errorf("the refusal names the item: %s", rec.Body)
	}
	if !f.linkLocked(f.alexC, l.Link.ID) {
		t.Error("not locked in the list")
	}
	if list := f.do(http.MethodGet, "/api/v1/links", nil, withCookie(f.alexC)); strings.Contains(list.Body.String(), "secret-plan") {
		t.Errorf("the list names the hidden item: %s", list.Body)
	}
	wantStatus(t, f.do(http.MethodPost, shareLinkPath(l.Link.ID)+"/disable", nil, withCookie(f.alexC)), http.StatusNoContent)
}

// An item in the trash locks the options of its link (#329); turning it off
// works.
func TestLinkOptionsLockedItemInTrash(t *testing.T) {
	f := newFilesTest(t, withVault(t))
	f.addFile("f1", f.alexSpace, "", "one.txt", "1")
	l := f.newLink(f.alexC, map[string]any{"kind": "share", "nodeId": "f1"})
	wantStatus(t, f.do(http.MethodDelete, "/api/v1/nodes/f1", nil, withCookie(f.alexC)), http.StatusNoContent)
	wantError(t, f.do(http.MethodPatch, shareLinkPath(l.Link.ID), map[string]any{"expiresAt": nil}, withCookie(f.alexC)), http.StatusForbidden, "link_options_locked")
	wantStatus(t, f.do(http.MethodPost, shareLinkPath(l.Link.ID)+"/disable", nil, withCookie(f.alexC)), http.StatusNoContent)
}

// Another account's link stays "not found" for a PATCH, an administrator's
// included: the lock opens no way to it (#329).
func TestLinkOptionsOfAnotherAccountNotFound(t *testing.T) {
	f := newFilesTest(t, withVault(t))
	f.addFile("f1", f.alexSpace, "", "one.txt", "1")
	l := f.newLink(f.alexC, map[string]any{"kind": "share", "nodeId": "f1"})
	rec := f.do(http.MethodPatch, shareLinkPath(l.Link.ID), map[string]any{"maxDownloads": 1}, withCookie(f.adminC))
	wantStatus(t, rec, http.StatusNotFound)
}
