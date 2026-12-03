package api

import (
	"net/http"
	"testing"
	"time"
)

// zipLink follows the link of token as c (no session when c is nil).
func (e *testEnv) zipLink(c *http.Cookie, token string) int {
	e.t.Helper()
	var opts []reqOpt
	if c != nil {
		opts = append(opts, withCookie(c))
	}
	return e.do(http.MethodGet, "/api/v1/zip/"+token, nil, opts...).Code
}

// A token is the session's that asked: another session of the same
// account, another account and no session at all get 404, and the ticket
// is still there for its own session. It serves once.
func TestZipTicketSession(t *testing.T) {
	f := newFilesTest(t)
	f.addFile("a", f.alexSpace, "", "a.txt", "alpha")
	other := sessionCookieOf(t, f.login("alex", userPassword, false))
	token := f.zipToken(f.alexC, "a")
	for name, c := range map[string]*http.Cookie{"other session": other, "other account": f.adminC, "no session": nil} {
		if code := f.zipLink(c, token); code != http.StatusNotFound {
			t.Errorf("%s: %d", name, code)
		}
	}
	if code := f.zipLink(f.alexC, token+"x"); code != http.StatusNotFound {
		t.Errorf("wrong token: %d", code)
	}
	readZip(t, f.do(http.MethodGet, "/api/v1/zip/"+token, nil, withCookie(f.alexC)))
	if code := f.zipLink(f.alexC, token); code != http.StatusNotFound {
		t.Errorf("served twice: %d", code)
	}
	if one, two := f.zipToken(f.alexC, "a"), f.zipToken(f.alexC, "a"); one == two {
		t.Error("two plans got one token")
	}
}

// A ticket lives two minutes on the server's clock.
func TestZipTicketExpires(t *testing.T) {
	f := newFilesTest(t)
	f.addFile("a", f.alexSpace, "", "a.txt", "alpha")
	token := f.zipToken(f.alexC, "a")
	f.clock = f.clock.Add(zipTicketLife - time.Second)
	readZip(t, f.do(http.MethodGet, "/api/v1/zip/"+token, nil, withCookie(f.alexC)))

	token = f.zipToken(f.alexC, "a")
	f.clock = f.clock.Add(zipTicketLife)
	if code := f.zipLink(f.alexC, token); code != http.StatusNotFound {
		t.Errorf("expired: %d", code)
	}
	// A clock moved back does not make a ticket live longer.
	token = f.zipToken(f.alexC, "a")
	f.clock = f.clock.Add(-time.Hour)
	if code := f.zipLink(f.alexC, token); code != http.StatusNotFound {
		t.Errorf("clock moved back: %d", code)
	}
}

// An account keeps two tickets, its third replacing its oldest; the
// server keeps eight, then refuses with 503 busy until one expires.
func TestZipTicketCaps(t *testing.T) {
	f := newFilesTest(t)
	f.addFile("a", f.alexSpace, "", "a.txt", "alpha")
	first := f.zipToken(f.alexC, "a")
	f.clock = f.clock.Add(time.Second)
	second := f.zipToken(f.alexC, "a")
	f.clock = f.clock.Add(time.Second)
	third := f.zipToken(f.alexC, "a")
	if n := f.srv.zipTickets.len(); n != maxZipTicketsPerUser {
		t.Errorf("%d tickets kept for one account", n)
	}
	if code := f.zipLink(f.alexC, first); code != http.StatusNotFound {
		t.Errorf("oldest kept: %d", code)
	}
	for _, token := range []string{second, third} {
		if code := f.zipLink(f.alexC, token); code != http.StatusOK {
			t.Errorf("newer gone: %d", code)
		}
	}

	// The server's cap, filled by other accounts.
	z := &f.srv.zipTickets
	// 32 in all, 2 per account, as numbers (see TestZipSlots).
	for i := range int64(32) {
		if _, err := z.put(&zipTicket{user: 1000 + i/2, made: f.clock}); err != nil {
			t.Fatal(err)
		}
	}
	rec := f.zipAsk(f.alexC, "a")
	wantError(t, rec, http.StatusServiceUnavailable, "busy")
	if rec.Header().Get("Retry-After") == "" {
		t.Error("no Retry-After")
	}
	// An account at its own cap replaces its oldest, even then.
	if _, err := z.put(&zipTicket{user: 1000, made: f.clock}); err != nil {
		t.Errorf("own cap: %v", err)
	}
	if n := z.len(); n != 32 {
		t.Errorf("%d tickets kept", n)
	}
	f.clock = f.clock.Add(zipTicketLife)
	wantStatus(t, f.zipAsk(f.alexC, "a"), http.StatusOK)
	if n := z.len(); n != 1 {
		t.Errorf("%d tickets left after they expired", n)
	}
	z.sweep(f.clock.Add(zipTicketLife))
	if n := z.len(); n != 0 {
		t.Errorf("%d tickets left after a sweep", n)
	}
}

// The zip sent is the one planned: a file added to the folder between the
// POST and the GET is not in it.
func TestZipTicketKeepsPlan(t *testing.T) {
	f := newFilesTest(t)
	f.addNode("docs", f.alexSpace, "", "Docs", true)
	f.addFile("a", f.alexSpace, "docs", "a.txt", "alpha")
	token := f.zipToken(f.alexC, "docs")
	// The ticket keeps the entries, not the trees read to make them.
	f.srv.zipTickets.mu.Lock()
	for _, tk := range f.srv.zipTickets.m {
		for _, r := range tk.roots {
			if r.Below != nil {
				t.Errorf("a ticket keeps %d nodes of a tree", len(r.Below))
			}
		}
	}
	f.srv.zipTickets.mu.Unlock()
	f.addFile("late", f.alexSpace, "docs", "late.txt", "late")
	got := readZip(t, f.do(http.MethodGet, "/api/v1/zip/"+token, nil, withCookie(f.alexC)))
	if zipNames(got) != "Docs/,Docs/a.txt" {
		t.Errorf("zip = %s", zipNames(got))
	}
}

// POST /zip is refused from another site, or with no origin at all, like
// every unsafe request.
func TestZipPrepareCSRF(t *testing.T) {
	f := newFilesTest(t)
	f.addFile("a", f.alexSpace, "", "a.txt", "alpha")
	for name, opt := range map[string]reqOpt{
		"foreign origin": withHeader("Origin", "https://evil.example"),
		"no origin":      withHeader("Origin", ""),
	} {
		rec := f.do(http.MethodPost, "/api/v1/zip", map[string]any{"ids": []string{"a"}}, withCookie(f.alexC), opt)
		if rec.Code != http.StatusForbidden {
			t.Errorf("%s: %d", name, rec.Code)
		}
	}
	if n := f.srv.zipTickets.len(); n != 0 {
		t.Errorf("%d tickets made by refused requests", n)
	}
}
