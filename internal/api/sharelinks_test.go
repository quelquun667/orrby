package api

import (
	"archive/zip"
	"bytes"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/quelquun667/orrby/internal/auth"
	"github.com/quelquun667/orrby/internal/secrets"
)

// withVault gives the server an open secret store, which keeps the links'
// tokens.
func withVault(t *testing.T) func(*Options) {
	return func(o *Options) {
		v, err := secrets.Open(t.Context(), o.DB, o.Logger, filepath.Join(t.TempDir(), "secret.key"))
		if err != nil {
			t.Fatal(err)
		}
		o.Secrets = v
	}
}

type createdLink struct {
	Link  shareLinkJSON `json:"link"`
	URL   string        `json:"url"`
	token string
}

// newLink creates a link as the holder of cookie and returns it with its
// token.
func (f *filesTest) newLink(cookie *http.Cookie, body map[string]any) createdLink {
	f.t.Helper()
	rec := f.do(http.MethodPost, "/api/v1/links", body, withCookie(cookie))
	wantStatus(f.t, rec, http.StatusCreated)
	c := decodeAs[createdLink](f.t, rec)
	c.token = c.URL[strings.LastIndex(c.URL, "/s/")+3:]
	if !validLinkToken(c.token) {
		f.t.Fatalf("url %q: not a token", c.URL)
	}
	return c
}

// pub asks a public route of a link and checks the headers every public
// answer carries.
func (f *filesTest) pub(method, token, rest string, body any, opts ...reqOpt) *httptest.ResponseRecorder {
	f.t.Helper()
	rec := f.do(method, "/api/v1/public/"+token+rest, body, opts...)
	h := rec.Header()
	if h.Get("Referrer-Policy") != "no-referrer" || h.Get("X-Robots-Tag") != "noindex, nofollow" || h.Get("Cache-Control") != "no-store" {
		f.t.Errorf("%s %s: headers %v", method, rest, h)
	}
	return rec
}

// linkState reads the state of the link id in its owner's list.
func (f *filesTest) linkState(cookie *http.Cookie, id int64) string {
	f.t.Helper()
	rec := f.do(http.MethodGet, "/api/v1/links", nil, withCookie(cookie))
	wantStatus(f.t, rec, http.StatusOK)
	for _, l := range decodeAs[struct{ Links []shareLinkJSON }](f.t, rec).Links {
		if l.ID == id {
			return string(l.State)
		}
	}
	f.t.Fatalf("link %d not listed", id)
	return ""
}

func TestShareLinkFile(t *testing.T) {
	f := newFilesTest(t, withVault(t))
	f.addFile("f1", f.alexSpace, "", "notes.txt", "hello world")
	l := f.newLink(f.alexC, map[string]any{"kind": "share", "nodeId": "f1", "maxDownloads": 2, "password": "Open sesame 1"})
	if !strings.HasPrefix(l.URL, "http://example.com/s/") || !l.Link.HasPassword || *l.Link.MaxDownloads != 2 ||
		l.Link.State != "active" || l.Link.Item == nil || l.Link.Item.Name != "notes.txt" ||
		*l.Link.ExpiresAt != isoTime(f.clock.Add(7*24*time.Hour).Unix()) || l.Link.CreatedBy.Username != "alex" {
		t.Fatalf("created %+v, url %s", l.Link, l.URL)
	}
	// The token is kept as its hash only, and in the vault.
	var n int
	if err := f.db.QueryRowContext(t.Context(), `SELECT count(*) FROM share_links WHERE token_hash = ?`, auth.HashSessionToken(l.token)).Scan(&n); err != nil || n != 1 {
		t.Fatalf("hash lookup: %d, %v", n, err)
	}
	rec := f.do(http.MethodGet, "/api/v1/links/"+strconv.FormatInt(l.Link.ID, 10)+"/url", nil, withCookie(f.alexC))
	wantStatus(t, rec, http.StatusOK)
	if got := decodeAs[map[string]string](t, rec)["url"]; got != l.URL {
		t.Errorf("url again = %q, want %q", got, l.URL)
	}
	// Nobody else reads it, an administrator included.
	rec = f.do(http.MethodGet, "/api/v1/links/"+strconv.FormatInt(l.Link.ID, 10)+"/url", nil, withCookie(f.adminC))
	wantError(t, rec, http.StatusNotFound, "not_found")

	// Before the password: the kind only.
	rec = f.pub(http.MethodGet, l.token, "", nil)
	wantStatus(t, rec, http.StatusOK)
	if body := rec.Body.String(); !strings.Contains(body, `"passwordRequired":true`) || strings.Contains(body, "notes") {
		t.Errorf("before the password: %s", body)
	}
	wantError(t, f.pub(http.MethodGet, l.token, "/download", nil), http.StatusUnauthorized, "link_password_required")
	wantError(t, f.pub(http.MethodGet, l.token, "/content", nil), http.StatusUnauthorized, "link_password_required")
	wantError(t, f.pub(http.MethodPost, l.token, "/password", map[string]string{"password": "wrong one"}), http.StatusForbidden, "link_password_wrong")
	rec = f.pub(http.MethodPost, l.token, "/password", map[string]string{"password": "Open sesame 1"})
	wantStatus(t, rec, http.StatusNoContent)
	cookies := rec.Result().Cookies()
	if len(cookies) != 1 || cookies[0].Path != "/api/v1/public/"+l.token || !cookies[0].HttpOnly ||
		cookies[0].SameSite != http.SameSiteStrictMode || cookies[0].MaxAge != int(linkCookieLife/time.Second) {
		t.Fatalf("cookie %+v", cookies)
	}
	pass := withCookie(cookies[0])
	// The cookie of another link does not open this one.
	other := f.newLink(f.alexC, map[string]any{"kind": "share", "nodeId": "f1", "password": "Other pass 2"})
	wantError(t, f.pub(http.MethodGet, other.token, "/download", nil, withCookie(&http.Cookie{ //nolint:gosec // a test cookie
		Name: linkCookieName(f.srv.linkKey(linkCookiePurpose), other.Link.ID), Value: cookies[0].Value,
	})), http.StatusUnauthorized, "link_password_required")

	rec = f.pub(http.MethodGet, l.token, "", nil, pass)
	wantStatus(t, rec, http.StatusOK)
	if !strings.Contains(rec.Body.String(), `"name":"notes.txt"`) {
		t.Errorf("after the password: %s", rec.Body.String())
	}
	// A preview counts once and gives the ticket of the file: the download
	// and the ranges that follow with it do not count. A thumbnail never
	// counts.
	rec = f.pub(http.MethodGet, l.token, "/content", nil, pass)
	wantStatus(t, rec, http.StatusOK)
	ticket := withCookie(ticketOf(t, rec))
	wantError(t, f.pub(http.MethodGet, l.token, "/thumbnail", nil, pass), http.StatusNotFound, "thumbnail_unavailable")
	rec = f.pub(http.MethodGet, l.token, "/download", nil, pass, ticket, withHeader("Range", "bytes=6-"))
	if rec.Code != http.StatusPartialContent || rec.Body.String() != "world" || len(rec.Result().Cookies()) != 0 {
		t.Fatalf("range: %d %q", rec.Code, rec.Body.String())
	}
	rec = f.pub(http.MethodGet, l.token, "/download", nil, pass, ticket)
	if rec.Code != http.StatusOK || rec.Body.String() != "hello world" ||
		!strings.HasPrefix(rec.Header().Get("Content-Disposition"), "attachment") {
		t.Fatalf("download with the ticket: %d %q", rec.Code, rec.Body.String())
	}
	// Another visitor (no ticket) counts the second.
	wantStatus(t, f.pub(http.MethodGet, l.token, "/download", nil, pass), http.StatusOK)
	// The third is refused, and so is everything else of the link, but the
	// holders of a ticket still get their file.
	wantError(t, f.pub(http.MethodGet, l.token, "/download", nil, pass), http.StatusNotFound, "link_unavailable")
	wantStatus(t, f.pub(http.MethodGet, l.token, "/download", nil, pass, ticket, withHeader("Range", "bytes=0-4")), http.StatusPartialContent)
	wantError(t, f.pub(http.MethodGet, l.token, "", nil, pass), http.StatusNotFound, "link_unavailable")
	if got := f.linkState(f.alexC, l.Link.ID); got != "exhausted" {
		t.Errorf("state = %s, want exhausted", got)
	}
	// A change to a weak password is refused, and changes nothing.
	d := wantError(t, f.do(http.MethodPatch, "/api/v1/links/"+strconv.FormatInt(l.Link.ID, 10), map[string]any{"maxDownloads": 3, "password": "new password"}, withCookie(f.alexC)),
		http.StatusUnprocessableEntity, "validation")
	if d.Fields["password"] != "weak" {
		t.Errorf("weak password on a change: fields %v", d.Fields)
	}
	// Raising the limit brings it back; a new password ends the old cookie.
	rec = f.do(http.MethodPatch, "/api/v1/links/"+strconv.FormatInt(l.Link.ID, 10), map[string]any{"maxDownloads": 3, "password": "New password 3"}, withCookie(f.alexC))
	wantStatus(t, rec, http.StatusOK)
	wantError(t, f.pub(http.MethodGet, l.token, "/download", nil, pass), http.StatusUnauthorized, "link_password_required")
	// An unknown token, or one of another shape, answers the same.
	wantError(t, f.pub(http.MethodGet, strings.Repeat("A", 22), "", nil), http.StatusNotFound, "link_unavailable")
	wantError(t, f.pub(http.MethodGet, "short", "/download", nil), http.StatusNotFound, "link_unavailable")
}

func TestShareLinkFolder(t *testing.T) {
	f := newFilesTest(t, withVault(t))
	f.addNode("docs", f.alexSpace, "", "Docs", true)
	f.addFile("a", f.alexSpace, "docs", "a.txt", "aaa")
	f.addNode("secret", f.alexSpace, "docs", "Secret", true)
	f.exec(`UPDATE nodes SET hidden_without_access = 1 WHERE id = 'secret'`)
	f.addFile("s", f.alexSpace, "secret", "s.txt", "sss")
	f.addNode("pub", f.alexSpace, "docs", "Pub", true)
	f.addFile("b", f.alexSpace, "pub", "b.txt", "bbb")
	f.addFile("out", f.alexSpace, "", "outside.txt", "ooo")
	l := f.newLink(f.alexC, map[string]any{"kind": "share", "nodeId": "docs", "expiresAt": nil})
	if l.Link.ExpiresAt != nil {
		t.Errorf("never expires: %v", *l.Link.ExpiresAt)
	}

	rec := f.pub(http.MethodGet, l.token, "/children", nil)
	wantStatus(t, rec, http.StatusOK)
	body := rec.Body.String()
	if !strings.Contains(body, "a.txt") || !strings.Contains(body, `"Pub"`) || strings.Contains(body, "Secret") || strings.Contains(body, "outside") {
		t.Errorf("children: %s", body)
	}
	rec = f.pub(http.MethodGet, l.token, "/children?folder=pub", nil)
	wantStatus(t, rec, http.StatusOK)
	if body := rec.Body.String(); !strings.Contains(body, "b.txt") ||
		!strings.Contains(body, `"path":[{"id":"docs","name":"Docs"},{"id":"pub","name":"Pub"}]`) {
		t.Errorf("children of pub: %s", body)
	}
	for _, rest := range []string{"/children?folder=secret", "/children?folder=a", "/download?node=s", "/download?node=out",
		"/content?node=s", "/download?node=docs", "/zip?folder=secret", "/zip?folder=a", "/children?folder=nope"} {
		wantError(t, f.pub(http.MethodGet, l.token, rest, nil), http.StatusNotFound, "link_unavailable")
	}
	rec = f.pub(http.MethodGet, l.token, "/download?node=b", nil)
	if rec.Code != http.StatusOK || rec.Body.String() != "bbb" {
		t.Fatalf("download b: %d %q", rec.Code, rec.Body.String())
	}

	names := func(rec *httptest.ResponseRecorder) []string {
		t.Helper()
		wantStatus(t, rec, http.StatusOK)
		zr, err := zip.NewReader(bytes.NewReader(rec.Body.Bytes()), int64(rec.Body.Len()))
		if err != nil {
			t.Fatal(err)
		}
		var out []string
		for _, e := range zr.File {
			out = append(out, e.Name)
		}
		slices.Sort(out)
		return out
	}
	if got := names(f.pub(http.MethodGet, l.token, "/zip", nil)); !slices.Equal(got, []string{"Docs/", "Docs/Pub/", "Docs/Pub/b.txt", "Docs/a.txt"}) {
		t.Errorf("zip: %v", got)
	}
	if got := names(f.pub(http.MethodGet, l.token, "/zip?folder=pub", nil)); !slices.Equal(got, []string{"Pub/", "Pub/b.txt"}) {
		t.Errorf("zip of pub: %v", got)
	}
	var downloads int
	if err := f.db.QueryRowContext(t.Context(), `SELECT downloads FROM share_links WHERE id = ?`, l.Link.ID).Scan(&downloads); err != nil || downloads != 3 {
		t.Errorf("downloads = %d, %v; want 3 (a file and two zips)", downloads, err)
	}

	// The explorer marks the shared folder for its creator only.
	rec = f.do(http.MethodGet, fmt.Sprintf("/api/v1/spaces/%d/children", f.alexSpace), nil, withCookie(f.alexC))
	wantStatus(t, rec, http.StatusOK)
	for _, c := range decodeAs[childrenResponse](t, rec).Children {
		if c.Shared != (c.ID == "docs") {
			t.Errorf("node %s: shared = %v", c.ID, c.Shared)
		}
	}
}

func TestShareLinkStates(t *testing.T) {
	f := newFilesTest(t, withVault(t))
	f.addFile("f1", f.alexSpace, "", "one.txt", "1")
	f.addFile("f2", f.alexSpace, "", "two.txt", "2")
	works := func(token string) bool {
		t.Helper()
		rec := f.pub(http.MethodGet, token, "/download", nil)
		if rec.Code != http.StatusOK {
			wantError(t, rec, http.StatusNotFound, "link_unavailable")
		}
		return rec.Code == http.StatusOK
	}

	// Expired.
	exp := f.newLink(f.alexC, map[string]any{"kind": "share", "nodeId": "f1", "expiresAt": f.clock.Add(time.Hour).Format(time.RFC3339)})
	if !works(exp.token) {
		t.Fatal("a fresh link does not work")
	}
	f.clock = f.clock.Add(2 * time.Hour)
	if works(exp.token) || f.linkState(f.alexC, exp.Link.ID) != "expired" {
		t.Error("an expired link works")
	}

	// In the trash, then restored.
	l := f.newLink(f.alexC, map[string]any{"kind": "share", "nodeId": "f2"})
	wantStatus(t, f.do(http.MethodDelete, "/api/v1/nodes/f2", nil, withCookie(f.alexC)), http.StatusNoContent)
	if works(l.token) || f.linkState(f.alexC, l.Link.ID) != "trashed" {
		t.Error("a link to a trashed item works")
	}
	wantError(t, f.do(http.MethodPost, "/api/v1/links", map[string]any{"kind": "share", "nodeId": "f2"}, withCookie(f.alexC)),
		http.StatusUnprocessableEntity, "validation")
	wantStatus(t, f.do(http.MethodPost, "/api/v1/nodes/f2/restore", nil, withCookie(f.alexC)), http.StatusOK)
	if !works(l.token) {
		t.Error("a restored item's link does not work")
	}

	// The permission "Create links": lost, then given back.
	alex := "/api/v1/admin/users/" + strconv.FormatInt(f.alex.ID, 10)
	// Adapted (#329): the clock moved; an account's change asks a recent
	// confirmation.
	wantStatus(t, f.do(http.MethodPost, "/api/v1/auth/confirm", map[string]any{"password": adminPassword},
		withCookie(f.adminC)), http.StatusNoContent)
	wantStatus(t, f.do(http.MethodPatch, alex, map[string]any{"linkPermission": "forbidden"}, withCookie(f.adminC)), http.StatusOK)
	if works(l.token) || f.linkState(f.alexC, l.Link.ID) != "broken" {
		t.Error("a link of a creator without the permission works")
	}
	wantError(t, f.do(http.MethodPost, "/api/v1/links", map[string]any{"kind": "share", "nodeId": "f1"}, withCookie(f.alexC)),
		http.StatusForbidden, "link_not_allowed")
	rec := f.do(http.MethodGet, "/api/v1/auth/me", nil, withCookie(f.alexC))
	if me := decodeAs[meJSON](t, rec); me.CanCreateLinks || me.User.LinkPermission.Source != "own" {
		t.Errorf("me without the permission: %+v", me)
	}
	wantStatus(t, f.do(http.MethodPatch, alex, map[string]any{"linkPermission": "default"}, withCookie(f.adminC)), http.StatusOK)
	if !works(l.token) {
		t.Error("the permission back (default: everyone), the link does not work")
	}
	wantStatus(t, f.do(http.MethodPatch, "/api/v1/admin/settings", map[string]any{"linkCreation": "allowed_only"}, withCookie(f.adminC)), http.StatusOK)
	if works(l.token) {
		t.Error("default allowed_only, the link still works")
	}
	rec = f.do(http.MethodGet, "/api/v1/admin/users", nil, withCookie(f.adminC))
	for _, u := range decodeAs[struct{ Users []userJSON }](t, rec).Users {
		want := linkPermissionJSON{Setting: "default", Effective: u.IsAdmin, Source: "default"}
		if u.IsAdmin {
			want.Source = "admin"
		}
		if u.LinkPermission == nil || *u.LinkPermission != want {
			t.Errorf("user %s: %+v, want %+v", u.Username, u.LinkPermission, want)
		}
	}
	wantStatus(t, f.do(http.MethodPatch, alex, map[string]any{"linkPermission": "allowed"}, withCookie(f.adminC)), http.StatusOK)
	if !works(l.token) {
		t.Error("allowed on its own, the link does not work")
	}
	wantError(t, f.do(http.MethodPatch, alex, map[string]any{"linkPermission": "yes"}, withCookie(f.adminC)), http.StatusUnprocessableEntity, "validation")

	// A disabled account.
	wantStatus(t, f.do(http.MethodPatch, alex, map[string]any{"disabled": true}, withCookie(f.adminC)), http.StatusOK)
	if works(l.token) {
		t.Error("the link of a disabled account works")
	}
	wantStatus(t, f.do(http.MethodPatch, alex, map[string]any{"disabled": false}, withCookie(f.adminC)), http.StatusOK)
	if !works(l.token) {
		t.Error("the account enabled again, the link does not work")
	}
	// Disabling ended alex's sessions.
	f.alexC = sessionCookieOf(t, f.login("alex", userPassword, false))

	// An administrator lists every link, without the item of a space they
	// may not see, and disables one for good.
	rec = f.do(http.MethodGet, "/api/v1/admin/links", nil, withCookie(f.adminC))
	wantStatus(t, rec, http.StatusOK)
	got := decodeAs[struct{ Links []shareLinkJSON }](t, rec).Links
	if len(got) != 2 || got[0].ID != l.Link.ID || got[0].Item != nil || got[0].CreatedBy.Username != "alex" {
		t.Errorf("admin list: %+v", got)
	}
	wantStatus(t, f.do(http.MethodPost, "/api/v1/admin/links/"+strconv.FormatInt(l.Link.ID, 10)+"/disable", nil, withCookie(f.adminC)), http.StatusNoContent)
	if works(l.token) || f.linkState(f.alexC, l.Link.ID) != "disabled" {
		t.Error("a disabled link works")
	}
	wantError(t, f.do(http.MethodPatch, "/api/v1/links/"+strconv.FormatInt(l.Link.ID, 10), map[string]any{"maxDownloads": 1}, withCookie(f.alexC)),
		http.StatusConflict, "link_disabled")
	// Someone else's link is not found, for any change.
	wantError(t, f.do(http.MethodPost, "/api/v1/links/"+strconv.FormatInt(exp.Link.ID, 10)+"/disable", nil, withCookie(f.adminC)),
		http.StatusNotFound, "not_found")
	wantError(t, f.do(http.MethodPost, "/api/v1/admin/links/999/disable", nil, withCookie(f.adminC)), http.StatusNotFound, "not_found")
}

// A creator who loses write on the item breaks the link at the next
// request; getting it back brings the link back.
func TestShareLinkCreatorLosesWrite(t *testing.T) {
	f := newFilesTest(t, withVault(t))
	f.exec(`INSERT INTO spaces (id, name, type) VALUES (200, 'Team', 'managed')`)
	f.exec(`INSERT INTO acl_entries (space_id, node_id, principal_type, principal_id, level) VALUES (200, NULL, 'user', ?, 'write')`, f.alex.ID)
	f.addFile("t1", 200, "", "plan.txt", "plan")
	l := f.newLink(f.alexC, map[string]any{"kind": "share", "nodeId": "t1"})
	wantStatus(t, f.pub(http.MethodGet, l.token, "/download", nil), http.StatusOK)
	f.exec(`UPDATE acl_entries SET level = 'read' WHERE space_id = 200`)
	wantError(t, f.pub(http.MethodGet, l.token, "/download", nil), http.StatusNotFound, "link_unavailable")
	if got := f.linkState(f.alexC, l.Link.ID); got != "broken" {
		t.Errorf("state = %s, want broken", got)
	}
	f.exec(`UPDATE acl_entries SET level = 'write' WHERE space_id = 200`)
	wantStatus(t, f.pub(http.MethodGet, l.token, "/download", nil), http.StatusOK)
	// Read only: no link at all.
	f.exec(`UPDATE acl_entries SET level = 'read' WHERE space_id = 200`)
	wantError(t, f.do(http.MethodPost, "/api/v1/links", map[string]any{"kind": "share", "nodeId": "t1"}, withCookie(f.alexC)),
		http.StatusForbidden, "forbidden")
}

func TestCreateLinkRefusals(t *testing.T) {
	f := newFilesTest(t, withVault(t))
	f.addFile("f1", f.alexSpace, "", "one.txt", "1")
	f.addNode("d1", f.alexSpace, "", "Dir", true)
	f.addFile("adm", f.adminSpace, "", "admin.txt", "x")
	cases := []struct {
		body  map[string]any
		field string
		code  string
	}{
		{map[string]any{"kind": "other", "nodeId": "f1"}, "kind", "invalid"},
		{map[string]any{"kind": "share"}, "nodeId", "required"},
		{map[string]any{"kind": "drop", "nodeId": "f1"}, "nodeId", "invalid"},
		{map[string]any{"kind": "drop", "nodeId": "d1", "maxDownloads": 2}, "maxDownloads", "invalid"},
		{map[string]any{"kind": "share", "nodeId": "f1", "maxFiles": 2}, "maxFiles", "invalid"},
		{map[string]any{"kind": "share", "nodeId": "f1", "password": "abc"}, "password", "too_short"},
		{map[string]any{"kind": "share", "nodeId": "f1", "password": "lagon-bleu7"}, "password", "weak"}, //nolint:gosec // a test password
		{map[string]any{"kind": "drop", "nodeId": "d1", "password": "LAGON-BLEU7"}, "password", "weak"},  //nolint:gosec // a test password
		{map[string]any{"kind": "share", "nodeId": "f1", "expiresAt": f.clock.Add(-time.Minute).Format(time.RFC3339)}, "expiresAt", "invalid"},
		{map[string]any{"kind": "share", "nodeId": "f1", "expiresAt": "tomorrow"}, "expiresAt", "invalid"},
		{map[string]any{"kind": "share", "nodeId": "f1", "expiresAt": f.clock.AddDate(11, 0, 0).Format(time.RFC3339)}, "expiresAt", "too_long"},
		{map[string]any{"kind": "share", "nodeId": "f1", "maxDownloads": 0}, "maxDownloads", "invalid"},
	}
	for _, c := range cases {
		d := wantError(t, f.do(http.MethodPost, "/api/v1/links", c.body, withCookie(f.alexC)), http.StatusUnprocessableEntity, "validation")
		if d.Fields[c.field] != c.code {
			t.Errorf("%v: fields %v, want %s %s", c.body, d.Fields, c.field, c.code)
		}
	}
	wantError(t, f.do(http.MethodPost, "/api/v1/links", map[string]any{"kind": "share", "nodeId": "adm"}, withCookie(f.alexC)), http.StatusNotFound, "not_found")
	wantError(t, f.do(http.MethodPost, "/api/v1/links", map[string]any{"kind": "share", "nodeId": "f1", "extra": 1}, withCookie(f.alexC)), http.StatusBadRequest, "bad_request")
	var n int
	if err := f.db.QueryRowContext(t.Context(), `SELECT count(*) FROM share_links`).Scan(&n); err != nil || n != 0 {
		t.Errorf("refused creations left %d links, %v", n, err)
	}
	// A drop link is made on a folder; its uploads come with #246.
	drop := f.newLink(f.alexC, map[string]any{"kind": "drop", "nodeId": "d1", "maxFiles": 3})
	rec := f.pub(http.MethodGet, drop.token, "", nil)
	wantStatus(t, rec, http.StatusOK)
	if body := rec.Body.String(); !strings.Contains(body, `"folderName":"Dir"`) || !strings.Contains(body, `"filesLeft":3`) {
		t.Errorf("drop link: %s", body)
	}
	wantError(t, f.pub(http.MethodGet, drop.token, "/children", nil), http.StatusNotFound, "link_unavailable")

	// Without the vault, no link is made.
	g := newFilesTest(t)
	g.addFile("f1", g.alexSpace, "", "one.txt", "1")
	wantError(t, g.do(http.MethodPost, "/api/v1/links", map[string]any{"kind": "share", "nodeId": "f1"}, withCookie(g.alexC)), http.StatusConflict, "vault_locked")
}

// Wrong passwords are limited per address (10), per network on a link (10)
// and per link (1000), right ones per address (30).
func TestShareLinkPasswordLimits(t *testing.T) {
	f := newFilesTest(t, withVault(t))
	f.addFile("f1", f.alexSpace, "", "one.txt", "1")
	a := f.newLink(f.alexC, map[string]any{"kind": "share", "nodeId": "f1", "password": "Right pass 1"})
	b := f.newLink(f.alexC, map[string]any{"kind": "share", "nodeId": "f1", "password": "Right pass 1"})
	wrong := map[string]string{"password": "wrong pass"}
	right := map[string]string{"password": "Right pass 1"}
	// One address full: it is refused, the right password included, but
	// the right password from another address still opens the link.
	for range linkPasswordMaxPerIP {
		wantError(t, f.pub(http.MethodPost, a.token, "/password", wrong, withRemote("198.51.100.1:1")), http.StatusForbidden, "link_password_wrong")
	}
	wantError(t, f.pub(http.MethodPost, a.token, "/password", right, withRemote("198.51.100.1:1")), http.StatusTooManyRequests, "rate_limited")
	wantStatus(t, f.pub(http.MethodPost, a.token, "/password", right, withRemote("198.51.100.2:1")), http.StatusNoContent)
	// The link full (1000 from 100 networks): closed to every address.
	for i := linkPasswordMaxPerIP; i < linkPasswordMaxPerLink; i++ {
		wantError(t, f.pub(http.MethodPost, a.token, "/password", wrong, withRemote(fmt.Sprintf("198.51.100.%d:1", 10+i/linkPasswordMaxPerIP))),
			http.StatusForbidden, "link_password_wrong")
	}
	rec := f.pub(http.MethodPost, a.token, "/password", right, withRemote("203.0.113.9:1"))
	wantError(t, rec, http.StatusTooManyRequests, "rate_limited")
	if rec.Header().Get("Retry-After") == "" {
		t.Error("429 without Retry-After")
	}
	// One address that tries many links is stopped too.
	for range linkPasswordMaxPerIP {
		wantError(t, f.pub(http.MethodPost, b.token, "/password", wrong, withRemote("203.0.113.7:1")), http.StatusForbidden, "link_password_wrong")
	}
	f2 := f.newLink(f.alexC, map[string]any{"kind": "share", "nodeId": "f1", "password": "Right pass 1"})
	wantError(t, f.pub(http.MethodPost, f2.token, "/password", wrong, withRemote("203.0.113.7:1")), http.StatusTooManyRequests, "rate_limited")
	wantStatus(t, f.pub(http.MethodPost, f2.token, "/password", map[string]string{"password": "Right pass 1"}, withRemote("203.0.113.8:1")), http.StatusNoContent)
}
