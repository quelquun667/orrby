package api

import (
	"bytes"
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/quelquun667/orrby/internal/sharing"
)

// ticketOf is the download ticket an answer gives (fails without one).
func ticketOf(t *testing.T, rec *httptest.ResponseRecorder) *http.Cookie {
	t.Helper()
	for _, c := range rec.Result().Cookies() {
		if strings.HasPrefix(c.Name, linkTicketPrefix) {
			return c
		}
	}
	t.Fatalf("no ticket in %v", rec.Result().Cookies())
	return nil
}

// downloadsOf reads the downloads counted on link id.
func (f *filesTest) downloadsOf(id int64) int {
	f.t.Helper()
	var n int
	if err := f.db.QueryRowContext(f.t.Context(), `SELECT downloads FROM share_links WHERE id = ?`, id).Scan(&n); err != nil {
		f.t.Fatal(err)
	}
	return n
}

// Every request of a file without its ticket counts, whatever its Range,
// If-Range or conditional headers: no form of request fetches the file of
// a link whose limit is reached.
func TestShareLinkTicketCountsEveryForm(t *testing.T) {
	f := newFilesTest(t, withVault(t))
	key := f.addFile("f1", f.alexSpace, "", "notes.txt", "hello world")
	one := func() createdLink {
		return f.newLink(f.alexC, map[string]any{"kind": "share", "nodeId": "f1", "maxDownloads": 1})
	}
	cases := []struct {
		name, rest string
		opts       []reqOpt
		status     int
	}{
		{"suffix range", "/download", []reqOpt{withHeader("Range", "bytes=-99999999")}, http.StatusPartialContent},
		{"range from 5", "/download", []reqOpt{withHeader("Range", "bytes=5-")}, http.StatusPartialContent},
		{"if-range that fails", "/download", []reqOpt{withHeader("Range", "bytes=5-"), withHeader("If-Range", `"nope"`)}, http.StatusOK},
		{"preview", "/content", nil, http.StatusOK},
		{"not modified", "/download", []reqOpt{withHeader("If-Modified-Since", f.clock.Add(time.Hour).UTC().Format(http.TimeFormat))}, http.StatusNotModified},
	}
	for _, c := range cases {
		l := one()
		rec := f.pub(http.MethodGet, l.token, c.rest, nil, c.opts...)
		if rec.Code != c.status {
			t.Fatalf("%s: %d %q", c.name, rec.Code, rec.Body.String())
		}
		ticket := ticketOf(t, rec)
		if n := f.downloadsOf(l.Link.ID); n != 1 {
			t.Errorf("%s: downloads = %d, want 1", c.name, n)
		}
		// The same form again, without the ticket: refused.
		wantError(t, f.pub(http.MethodGet, l.token, c.rest, nil, c.opts...), http.StatusNotFound, "link_unavailable")
		wantError(t, f.pub(http.MethodGet, l.token, "/download", nil), http.StatusNotFound, "link_unavailable")
		// With it: the rest of the download, a preview, a resume, uncounted.
		rec = f.pub(http.MethodGet, l.token, "/download", nil, withCookie(ticket), withHeader("Range", "bytes=6-"))
		if rec.Code != http.StatusPartialContent || rec.Body.String() != "world" {
			t.Errorf("%s: resume with the ticket: %d %q", c.name, rec.Code, rec.Body.String())
		}
		wantStatus(t, f.pub(http.MethodGet, l.token, "/content", nil, withCookie(ticket)), http.StatusOK)
		if n := f.downloadsOf(l.Link.ID); n != 1 {
			t.Errorf("%s: downloads after the ticket = %d, want 1", c.name, n)
		}
	}

	// A file that cannot be opened counts nothing.
	l := one()
	if err := f.srv.storage.Delete(t.Context(), key); err != nil {
		t.Fatal(err)
	}
	if rec := f.pub(http.MethodGet, l.token, "/download", nil); rec.Code < 400 {
		t.Fatalf("a missing blob answered %d", rec.Code)
	}
	if n := f.downloadsOf(l.Link.ID); n != 0 {
		t.Errorf("a failed open counted %d", n)
	}
}

// The ticket serves its link and its file only, while the link is active
// or merely exhausted; never once disabled, expired, or its item trashed.
func TestShareLinkTicketBounds(t *testing.T) {
	f := newFilesTest(t, withVault(t))
	f.addNode("docs", f.alexSpace, "", "Docs", true)
	f.addFile("a", f.alexSpace, "docs", "a.txt", "aaa")
	f.addFile("b", f.alexSpace, "docs", "b.txt", "bbb")
	l := f.newLink(f.alexC, map[string]any{"kind": "share", "nodeId": "docs", "maxDownloads": 1})
	other := f.newLink(f.alexC, map[string]any{"kind": "share", "nodeId": "docs"})
	rec := f.pub(http.MethodGet, l.token, "/download?node=a", nil)
	wantStatus(t, rec, http.StatusOK)
	ticket := ticketOf(t, rec)
	if ticket.Path != "/api/v1/public/"+l.token || !ticket.HttpOnly || ticket.SameSite != http.SameSiteStrictMode ||
		ticket.MaxAge != int(sharing.TicketLife/time.Second) || ticket.Name != ticketName(f.srv.linkTicketKey(), l.Link.ID, "a") ||
		len(ticket.Name) != len(linkTicketPrefix)+16 {
		t.Errorf("ticket %+v", ticket)
	}
	// Exhausted: a's ticket still gets a, never b, nor the zip, nor the list.
	wantStatus(t, f.pub(http.MethodGet, l.token, "/download?node=a", nil, withCookie(ticket)), http.StatusOK)
	for _, rest := range []string{"/download?node=b", "/content?node=b", "/zip", "/children", ""} {
		wantError(t, f.pub(http.MethodGet, l.token, rest, nil, withCookie(ticket)), http.StatusNotFound, "link_unavailable")
	}
	// Another link to the same folder counts its own.
	wantStatus(t, f.pub(http.MethodGet, other.token, "/download?node=a", nil, withCookie(ticket)), http.StatusOK)
	if n := f.downloadsOf(other.Link.ID); n != 1 {
		t.Errorf("another link's download with this ticket: downloads = %d, want 1", n)
	}
	// A forged or stale ticket counts like none.
	forged := *ticket //nolint:gosec // a test cookie
	forged.Value = strconv.FormatInt(f.clock.Unix(), 10) + ".AAAA"
	wantError(t, f.pub(http.MethodGet, l.token, "/download?node=a", nil, withCookie(&forged)), http.StatusNotFound, "link_unavailable")
	f.clock = f.clock.Add(sharing.TicketLife)
	wantError(t, f.pub(http.MethodGet, l.token, "/download?node=a", nil, withCookie(ticket)), http.StatusNotFound, "link_unavailable")
	f.clock = f.clock.Add(-sharing.TicketLife)

	for _, c := range []struct{ name, do, undo string }{
		{"trashed", `UPDATE nodes SET deleted_at = 1 WHERE id = 'docs'`, `UPDATE nodes SET deleted_at = NULL WHERE id = 'docs'`},
		{"expired", `UPDATE share_links SET expires_at = 1 WHERE id = ` + strconv.FormatInt(l.Link.ID, 10),
			`UPDATE share_links SET expires_at = NULL WHERE id = ` + strconv.FormatInt(l.Link.ID, 10)},
		{"broken", `UPDATE users SET disabled = 1 WHERE username = 'alex'`, `UPDATE users SET disabled = 0 WHERE username = 'alex'`},
		{"disabled", `UPDATE share_links SET disabled_at = 1 WHERE id = ` + strconv.FormatInt(l.Link.ID, 10), ``},
	} {
		f.exec(c.do)
		if rec := f.pub(http.MethodGet, l.token, "/download?node=a", nil, withCookie(ticket)); rec.Code != http.StatusNotFound {
			t.Errorf("%s: the ticket still served: %d", c.name, rec.Code)
		}
		if c.undo != "" {
			f.exec(c.undo)
			wantStatus(t, f.pub(http.MethodGet, l.token, "/download?node=a", nil, withCookie(ticket)), http.StatusOK)
		}
	}
	// The key comes from the secret key, not the database.
	want, err := f.srv.secrets.DeriveKey(linkTicketPurpose, 32)
	if err != nil || !bytes.Equal(f.srv.linkTicketKey(), want) {
		t.Errorf("ticket key: %v", err)
	}
}

// The zips of links have their own slots (1 per link, 2 in all) and a rate
// per address: a visitor never takes an account's slot.
func TestShareLinkZipSlots(t *testing.T) {
	old := zipSlotWait
	zipSlotWait = 30 * time.Millisecond
	t.Cleanup(func() { zipSlotWait = old })
	f := newFilesTest(t, withVault(t))
	f.addNode("docs", f.alexSpace, "", "Docs", true)
	f.addFile("a", f.alexSpace, "docs", "a.txt", "aaa")
	l := f.newLink(f.alexC, map[string]any{"kind": "share", "nodeId": "docs"})
	other := f.newLink(f.alexC, map[string]any{"kind": "share", "nodeId": "docs"})
	ip := func(n int) reqOpt { return withRemote(fmt.Sprintf("198.51.100.%d:1", n)) }

	// The accounts' slots all taken: a link still zips.
	for range maxZips {
		f.srv.zipSlots <- struct{}{}
	}
	wantStatus(t, f.pub(http.MethodGet, l.token, "/zip", nil, ip(1)), http.StatusOK)
	for range maxZips {
		<-f.srv.zipSlots
	}
	// A link's own slot taken: that link waits, another does not.
	release, err := takeSlot(t.Context(), &f.srv.linkZipUsers, f.srv.linkZipSlots, maxLinkZipsPerLink, l.Link.ID)
	if err != nil {
		t.Fatal(err)
	}
	wantError(t, f.pub(http.MethodGet, l.token, "/zip", nil, ip(2)), http.StatusServiceUnavailable, "busy")
	wantStatus(t, f.pub(http.MethodGet, other.token, "/zip", nil, ip(3)), http.StatusOK)
	// The links' slots all taken: every link waits, accounts do not.
	release2, err := takeSlot(t.Context(), &f.srv.linkZipUsers, f.srv.linkZipSlots, maxLinkZipsPerLink, 1<<40)
	if err != nil {
		t.Fatal(err)
	}
	wantError(t, f.pub(http.MethodGet, other.token, "/zip", nil, ip(4)), http.StatusServiceUnavailable, "busy")
	acct, err := takeSlot(t.Context(), &f.srv.zipUsers, f.srv.zipSlots, maxZipsPerUser, f.alex.ID)
	if err != nil {
		t.Fatalf("an account's zip waits for the links': %v", err)
	}
	acct()
	release()
	release2()
	// One address: linkZipMaxPerIP zips, then 429 (ip(1) made one above).
	for range linkZipMaxPerIP - 1 {
		wantStatus(t, f.pub(http.MethodGet, l.token, "/zip", nil, ip(1)), http.StatusOK)
	}
	rec := f.pub(http.MethodGet, other.token, "/zip", nil, ip(1))
	wantError(t, rec, http.StatusTooManyRequests, "rate_limited")
	if rec.Header().Get("Retry-After") == "" {
		t.Error("429 without Retry-After")
	}
	wantStatus(t, f.pub(http.MethodGet, l.token, "/zip", nil, ip(5)), http.StatusOK)
}

// Right passwords are limited per address before the hash, like sign-in.
func TestShareLinkPasswordRightLimit(t *testing.T) {
	f := newFilesTest(t, withVault(t))
	f.addFile("f1", f.alexSpace, "", "one.txt", "1")
	l := f.newLink(f.alexC, map[string]any{"kind": "share", "nodeId": "f1", "password": "Right pass 1"})
	right := map[string]string{"password": "Right pass 1"}
	for range linkPasswordOKMax {
		wantStatus(t, f.pub(http.MethodPost, l.token, "/password", right, withRemote("198.51.100.1:1")), http.StatusNoContent)
	}
	wantError(t, f.pub(http.MethodPost, l.token, "/password", right, withRemote("198.51.100.1:1")), http.StatusTooManyRequests, "rate_limited")
	// The address full of right ones: a wrong one is refused before the
	// hash too, and counts nothing against the link.
	wantError(t, f.pub(http.MethodPost, l.token, "/password", map[string]string{"password": "nope"}, withRemote("198.51.100.1:1")),
		http.StatusTooManyRequests, "rate_limited")
	wantStatus(t, f.pub(http.MethodPost, l.token, "/password", right, withRemote("198.51.100.2:1")), http.StatusNoContent)
}

// A link's token never reaches a log: the request line, an internal error
// and a panic.
func TestLinkTokenNotLogged(t *testing.T) {
	const token = "AbCdEfGhIjKlMnOpQrStUv" //nolint:gosec // a made-up token
	var buf bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&buf, nil))
	check := func(what string) {
		t.Helper()
		if strings.Contains(buf.String(), token) || !strings.Contains(buf.String(), "[redacted]") {
			t.Errorf("%s: %s", what, buf.String())
		}
		buf.Reset()
	}

	ok := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) })
	for _, p := range []string{"/s/" + token, "/api/v1/public/" + token + "/download"} {
		requestLogger(logger)(ok).ServeHTTP(httptest.NewRecorder(), httptest.NewRequestWithContext(t.Context(), http.MethodGet, p+"?node=x", nil))
		check("request " + p)
	}

	s := &Server{logger: logger}
	s.internalError(httptest.NewRecorder(), httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/api/v1/public/"+token+"/zip", nil), context.Canceled)
	check("internal error")

	boom := http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) { panic("boom at " + r.URL.String()) })
	rec := httptest.NewRecorder()
	requestLogger(logger)(recoverer(logger)(boom)).ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/api/v1/public/"+token+"/content", nil))
	if rec.Code != http.StatusInternalServerError {
		t.Errorf("panic answered %d", rec.Code)
	}
	if !strings.Contains(buf.String(), `"msg":"panic"`) {
		t.Errorf("panic not logged: %s", buf.String())
	}
	check("panic")
	if got := redactPath("/api/v1/files/s"); got != "/api/v1/files/s" {
		t.Errorf("redactPath changed a path without a token: %s", got)
	}
}

// The owner's list, and the answer of a change, show the item only while
// its creator still sees it and it is not in the trash.
func TestShareLinkOwnerListHidesItem(t *testing.T) {
	f := newFilesTest(t, withVault(t))
	f.exec(`INSERT INTO spaces (id, name, type) VALUES (200, 'Team', 'managed')`)
	f.exec(`INSERT INTO acl_entries (space_id, node_id, principal_type, principal_id, level) VALUES (200, NULL, 'user', ?, 'write')`, f.alex.ID)
	f.addFile("t1", 200, "", "plan.txt", "plan")
	f.addFile("mine", f.alexSpace, "", "mine.txt", "m")
	l := f.newLink(f.alexC, map[string]any{"kind": "share", "nodeId": "t1"})
	m := f.newLink(f.alexC, map[string]any{"kind": "share", "nodeId": "mine"})
	items := func() map[int64]*linkItemJSON {
		t.Helper()
		rec := f.do(http.MethodGet, "/api/v1/links", nil, withCookie(f.alexC))
		wantStatus(t, rec, http.StatusOK)
		out := map[int64]*linkItemJSON{}
		for _, x := range decodeAs[struct{ Links []shareLinkJSON }](t, rec).Links {
			out[x.ID] = x.Item
		}
		return out
	}
	if it := items(); it[l.Link.ID] == nil || it[m.Link.ID] == nil {
		t.Fatalf("items while seen: %+v", it)
	}
	f.exec(`DELETE FROM acl_entries WHERE space_id = 200`)
	f.exec(`UPDATE nodes SET name = 'Layoffs-2027.pdf' WHERE id = 't1'`)
	f.exec(`UPDATE nodes SET deleted_at = 1 WHERE id = 'mine'`)
	if it := items(); it[l.Link.ID] != nil || it[m.Link.ID] != nil {
		t.Errorf("items no longer seen: %+v %+v", it[l.Link.ID], it[m.Link.ID])
	}
	// Adapted (owner's decision, 2026-12-02): a creator who no longer sees
	// the item could not create the link, so the change is refused; the
	// refusal does not name the item either.
	rec := f.do(http.MethodPatch, "/api/v1/links/"+strconv.FormatInt(l.Link.ID, 10), map[string]any{"maxDownloads": 5}, withCookie(f.alexC))
	wantError(t, rec, http.StatusForbidden, "link_options_locked")
	if body := rec.Body.String(); strings.Contains(body, "Layoffs") {
		t.Errorf("PATCH: %s", body)
	}
}
