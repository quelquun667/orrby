package api

import (
	"bytes"
	"net/http"
	"strconv"
	"strings"
	"testing"
)

// The password's cookie has an opaque name and a key from the secret key:
// the database and the logs together do not make one.
func TestShareLinkPasswordCookieKey(t *testing.T) {
	f := newFilesTest(t, withVault(t))
	f.addFile("f1", f.alexSpace, "", "notes.txt", "hello")
	l := f.newLink(f.alexC, map[string]any{"kind": "share", "nodeId": "f1", "password": "Open sesame 1"})
	rec := f.pub(http.MethodPost, l.token, "/password", map[string]string{"password": "Open sesame 1"})
	wantStatus(t, rec, http.StatusNoContent)
	cookies := rec.Result().Cookies()
	if len(cookies) != 1 {
		t.Fatalf("cookies %v", cookies)
	}
	c := cookies[0]
	id := strconv.FormatInt(l.Link.ID, 10)
	key := f.srv.linkKey(linkCookiePurpose)
	if c.Name == linkCookiePrefix+id || !strings.HasPrefix(c.Name, linkCookiePrefix) || c.Name != linkCookieName(key, l.Link.ID) {
		t.Errorf("cookie name %q: want an opaque name, not the link's id", c.Name)
	}
	// The key is the one derived from the secret key.
	want, err := f.srv.secrets.DeriveKey(linkCookiePurpose, 32)
	if err != nil || !bytes.Equal(key, want) {
		t.Errorf("cookie key: %v", err)
	}
	wantStatus(t, f.pub(http.MethodGet, l.token, "/download", nil, withCookie(c)), http.StatusOK)

	// What the database and the logs give (the password's hash, the token,
	// the link's id) does not make a cookie: one keyed by the hash is refused.
	var hash string
	if err := f.db.QueryRowContext(t.Context(), `SELECT password_hash FROM share_links WHERE id = ?`, l.Link.ID).Scan(&hash); err != nil {
		t.Fatal(err)
	}
	now := f.clock.Unix()
	forged := &http.Cookie{ //nolint:gosec // a test cookie
		Name:  c.Name,
		Value: strconv.FormatInt(now, 10) + "." + linkCookieMAC([]byte(hash), "cookie", l.Link.ID, hash, l.token, now),
	}
	wantError(t, f.pub(http.MethodGet, l.token, "/download", nil, withCookie(forged)), http.StatusUnauthorized, "link_password_required")
	// Nor does the old name, made of the link's id.
	old := *c //nolint:gosec // a test cookie
	old.Name = linkCookiePrefix + id
	wantError(t, f.pub(http.MethodGet, l.token, "/download", nil, withCookie(&old)), http.StatusUnauthorized, "link_password_required")
}

// A refused Range (416) keeps no-store, on a route of a link as on the
// others (pub checks the three headers of every answer).
func TestShareLink416KeepsNoStore(t *testing.T) {
	f := newFilesTest(t, withVault(t))
	f.addFile("f1", f.alexSpace, "", "notes.txt", "hello world")
	l := f.newLink(f.alexC, map[string]any{"kind": "share", "nodeId": "f1"})
	for _, rest := range []string{"/download", "/content"} {
		for _, rng := range []string{"bytes=99999-", "Bytes=0-"} {
			rec := f.pub(http.MethodGet, l.token, rest, nil, withHeader("Range", rng))
			if rec.Code != http.StatusRequestedRangeNotSatisfiable {
				t.Errorf("%s %s: %d, want 416", rest, rng, rec.Code)
			}
			if got := rec.Header().Get("Cache-Control"); got != "no-store" {
				t.Errorf("%s %s: Cache-Control %q", rest, rng, got)
			}
		}
	}
}
