package api

import (
	"fmt"
	"net/http"
	"net/url"
	"testing"

	"github.com/quelquun667/orrby/internal/addon"
	"github.com/quelquun667/orrby/internal/directory"
)

// The per-target limits (a drop link, a link's password, the table of SSO
// sign-ins in flight) must not be filled by one client: one address, nor
// one IPv6 host, which commonly holds a /56 or a /48 (security review
// #329, before sign-in, findings 1 to 3).

// One address that sends creations refused for their size does not close
// a drop link to the other visitors.
func TestDropLinkNotClosedByOneAddress(t *testing.T) {
	d := newDropTest(t)
	l := d.dropLink(map[string]any{"maxFileBytes": 1})
	for range dropMaxPerLink {
		rec := d.dropCreate(l.token, 2, dropMeta("a.txt"), withRemote("198.51.100.1:1"))
		if rec.Code != http.StatusRequestEntityTooLarge && rec.Code != http.StatusTooManyRequests {
			t.Fatalf("status = %d, want 413 or 429; body %s", rec.Code, rec.Body)
		}
	}
	wantStatus(t, d.dropCreate(l.token, 1, dropMeta("b.txt"), withRemote("203.0.113.9:1")), http.StatusCreated)
}

// One IPv6 host (its /48, so every /64 of it) trying wrong passwords does
// not close a link to the visitors who know its password.
func TestLinkPasswordNotClosedByOneHost(t *testing.T) {
	f := newFilesTest(t, withVault(t))
	f.addFile("f1", f.alexSpace, "", "one.txt", "1")
	a := f.newLink(f.alexC, map[string]any{"kind": "share", "nodeId": "f1", "password": "Right pass 1"})
	wrong := map[string]string{"password": "wrong pass"}
	right := map[string]string{"password": "Right pass 1"}
	for i := range 64 {
		addr := fmt.Sprintf("[2001:db8:0:%x::1]:1", i)
		for range linkPasswordMaxPerIP {
			rec := f.pub(http.MethodPost, a.token, "/password", wrong, withRemote(addr))
			if rec.Code != http.StatusForbidden && rec.Code != http.StatusTooManyRequests {
				t.Fatalf("status = %d, want 403 or 429; body %s", rec.Code, rec.Body)
			}
		}
	}
	wantStatus(t, f.pub(http.MethodPost, a.token, "/password", right, withRemote("203.0.113.9:1")), http.StatusNoContent)
	wantStatus(t, f.pub(http.MethodPost, a.token, "/password", right, withRemote("[2001:db8:1::1]:1")), http.StatusNoContent)
}

// What one host may try on one link: linkPasswordMaxPerNetLink wrong
// passwords from any of its /64, then 429 there, while the same host may
// still try another link.
func TestLinkPasswordPerNetwork(t *testing.T) {
	f := newFilesTest(t, withVault(t))
	f.addFile("f1", f.alexSpace, "", "one.txt", "1")
	a := f.newLink(f.alexC, map[string]any{"kind": "share", "nodeId": "f1", "password": "Right pass 1"})
	b := f.newLink(f.alexC, map[string]any{"kind": "share", "nodeId": "f1", "password": "Right pass 1"})
	wrong := map[string]string{"password": "wrong pass"}
	for i := range linkPasswordMaxPerNetLink {
		addr := fmt.Sprintf("[2001:db8:9:%x::1]:1", i)
		wantError(t, f.pub(http.MethodPost, a.token, "/password", wrong, withRemote(addr)), http.StatusForbidden, "link_password_wrong")
	}
	wantError(t, f.pub(http.MethodPost, a.token, "/password", wrong, withRemote("[2001:db8:9:ff::1]:1")), http.StatusTooManyRequests, "rate_limited")
	wantError(t, f.pub(http.MethodPost, b.token, "/password", wrong, withRemote("[2001:db8:9:ff::1]:1")), http.StatusForbidden, "link_password_wrong")
}

// Closing a link's password takes 100 networks at their limit: 99 of them
// leave it open to the visitors who know the password.
func TestLinkPasswordNeedsAHundredNetworks(t *testing.T) {
	f := newFilesTest(t, withVault(t))
	f.addFile("f1", f.alexSpace, "", "one.txt", "1")
	a := f.newLink(f.alexC, map[string]any{"kind": "share", "nodeId": "f1", "password": "Right pass 1"})
	wrong := map[string]string{"password": "wrong pass"}
	for n := range 99 {
		for range linkPasswordMaxPerNetLink {
			wantError(t, f.pub(http.MethodPost, a.token, "/password", wrong, withRemote(fmt.Sprintf("198.51.100.%d:1", 1+n))),
				http.StatusForbidden, "link_password_wrong")
		}
	}
	wantStatus(t, f.pub(http.MethodPost, a.token, "/password", map[string]string{"password": "Right pass 1"},
		withRemote("203.0.113.9:1")), http.StatusNoContent)
}

// One IPv6 host (a /48) starting SSO sign-ins from as many /64 as it
// takes to fill the table does not end the sign-ins in flight of others.
func TestSSOStartsOfOneHostKeepOthers(t *testing.T) {
	f := &fakeDirectory{}
	f.identity = func(l addon.LoginFinish) (addon.Identity, error) {
		return addon.Identity{Issuer: "https://idp.example", Subject: "sub-1", Nonce: l.Nonce, Username: "Noa", Allowed: true,
			AMR: []string{"mfa"}}, nil
	}
	e, _ := newDirEnv(t, f)
	e.srv.envBaseURL = "https://orrby.example"
	start := func(remote string) *http.Cookie {
		t.Helper()
		rec := e.do(http.MethodGet, "/api/v1/auth/sso/start?return=/", nil, withRemote(remote))
		wantStatus(t, rec, http.StatusFound)
		for _, c := range rec.Result().Cookies() {
			if isCookie(c, ssoCookie) && c.Value != "" {
				return c
			}
		}
		t.Fatal("no SSO cookie")
		return nil
	}
	c := start("203.0.113.9:1")
	state := f.started.State
	for i := range directory.PendingMax/directory.PendingPerKey + 1 {
		remote := fmt.Sprintf("[2001:db8:5:%x::1]:1", i)
		for range directory.PendingPerKey {
			start(remote)
		}
	}
	rec := e.do(http.MethodGet, "/api/v1/auth/sso/callback?code=c&state="+url.QueryEscape(state), nil,
		withCookie(c), withRemote("203.0.113.9:1"))
	if loc := rec.Header().Get("Location"); loc != "/" {
		t.Errorf("the sign-in in flight ended at %q, want /", loc)
	}
}

// A link started from the account page is kept under its network too
// (sso_link.go, the other place that fills the table): the sign-ins its
// own /48 starts end it, those of another /48 do not.
func TestSSOLinkStartCountsInItsNetwork(t *testing.T) {
	for _, c := range []struct {
		flood string
		kept  bool
	}{{"2001:db8:a:%x::1", false}, {"2001:db8:b:%x::1", true}} {
		e, f, _ := newLinkEnv(t)
		alex := e.signIn("alex", userPassword)
		rec, sso := e.linkStart(alex, map[string]any{"password": userPassword}, withRemote("[2001:db8:a:ff::1]:1"))
		wantStatus(t, rec, http.StatusOK)
		state := f.started.State
		for i := range directory.PendingPerNet {
			remote := fmt.Sprintf("["+c.flood+"]:1", i/directory.PendingPerKey)
			wantStatus(t, e.do(http.MethodGet, "/api/v1/auth/sso/start?return=/", nil, withRemote(remote)), http.StatusFound)
		}
		rec = e.do(http.MethodGet, "/api/v1/auth/sso/callback?"+url.Values{"code": {"c"}, "state": {state}}.Encode(), nil,
			withCookie(sso), withCookie(alex), withRemote("[2001:db8:a:ff::1]:1"))
		if loc := rec.Header().Get("Location"); (loc == "/account?sso=linked") != c.kept {
			t.Errorf("flood from %s: the link ended at %q", c.flood, loc)
		}
	}
}

// limitNet counts an IPv6 client by its /48 and keeps an IPv4 one as it is;
// netTargetKey tells the targets apart.
func TestLimitNet(t *testing.T) {
	for ip, want := range map[string]string{
		"2001:db8:0:400::1":     "2001:db8::/48",
		"2001:db8:0:ffff:1::9":  "2001:db8::/48",
		"2001:db8:1::1":         "2001:db8:1::/48",
		"198.51.100.7":          "198.51.100.7",
		"not an address":        "not an address",
		"2001:db8:abcd:12::abc": "2001:db8:abcd::/48",
	} {
		if got := limitNet(ip); got != want {
			t.Errorf("limitNet(%q) = %q, want %q", ip, got, want)
		}
	}
	if limitNet("2001:db8:0:1::1") != limitNet("2001:db8:0:ff00::1") || limitIP("2001:db8:0:1::1") == limitIP("2001:db8:0:ff00::1") {
		t.Error("two /64 of one /48 are one network and two addresses")
	}
	if netTargetKey("198.51.100.7", 1) == netTargetKey("198.51.100.7", 2) || netTargetKey("198.51.100.7", 1) == netTargetKey("198.51.100.8", 1) {
		t.Error("netTargetKey mixes networks or targets")
	}
}

// What one host may do on one drop link: dropMaxPerNetLink creations,
// then 429, while another network and another link stay open.
func TestDropLinkPerNetwork(t *testing.T) {
	d := newDropTest(t)
	l := d.dropLink(map[string]any{"maxFileBytes": 1})
	other := d.dropLink(map[string]any{"maxFileBytes": 1})
	for i := range dropMaxPerNetLink {
		// Every /64 of one /48 is one network.
		remote := fmt.Sprintf("[2001:db8:7:%x::1]:1", i)
		wantStatus(t, d.dropCreate(l.token, 2, dropMeta("a.txt"), withRemote(remote)), http.StatusRequestEntityTooLarge)
	}
	wantError(t, d.dropCreate(l.token, 1, dropMeta("a.txt"), withRemote("[2001:db8:7:ff::1]:1")), http.StatusTooManyRequests, "rate_limited")
	wantStatus(t, d.dropCreate(other.token, 1, dropMeta("a.txt"), withRemote("[2001:db8:7:ff::1]:1")), http.StatusCreated)
	wantStatus(t, d.dropCreate(l.token, 1, dropMeta("a.txt"), withRemote("[2001:db8:8::1]:1")), http.StatusCreated)
}

// Refused creations from as many networks as the link's limit takes do not
// count for the link: it stays open.
func TestDropLinkRefusalsDoNotCountForLink(t *testing.T) {
	d := newDropTest(t)
	l := d.dropLink(map[string]any{"maxFileBytes": 1})
	for i := range dropMaxPerLink {
		remote := fmt.Sprintf("198.51.100.%d:1", 1+i/dropMaxPerNetLink)
		wantStatus(t, d.dropCreate(l.token, 2, dropMeta("a.txt"), withRemote(remote)), http.StatusRequestEntityTooLarge)
	}
	wantStatus(t, d.dropCreate(l.token, 1, dropMeta("b.txt"), withRemote("203.0.113.9:1")), http.StatusCreated)
}

// The link's own limit counts the accepted creations: dropMaxPerLink of
// them, from enough networks, close it.
func TestDropLinkCountsAccepted(t *testing.T) {
	d := newDropTest(t)
	l := d.dropLink(nil)
	for i := range dropMaxPerLink {
		remote := fmt.Sprintf("198.51.100.%d:1", 1+i/dropMaxPerNetLink)
		rec := d.dropCreate(l.token, 1, dropMeta(fmt.Sprintf("f%d.txt", i)), withRemote(remote))
		wantStatus(t, rec, http.StatusCreated)
		// Finished, so that it does not hold one of the uploads in
		// progress under the link (sharing.MaxUploadsInProgress).
		wantStatus(t, d.tus(http.MethodPatch, rec.Header().Get("Location"), 0, "x", nil), http.StatusNoContent)
	}
	wantError(t, d.dropCreate(l.token, 1, dropMeta("late.txt"), withRemote("203.0.113.9:1")), http.StatusTooManyRequests, "rate_limited")
}

// One visitor keeps what an hour allowed before security review #329: 60
// accepted files in a link (written out on purpose, it must not follow the
// constant), then 429, while another network still gets through.
func TestDropOneVisitorDepositsAnHourOfFiles(t *testing.T) {
	d := newDropTest(t)
	l := d.dropLink(nil)
	for i := range 60 {
		rec := d.dropCreate(l.token, 1, dropMeta(fmt.Sprintf("p%d.jpg", i)), withRemote("198.51.100.1:1"))
		wantStatus(t, rec, http.StatusCreated)
		wantStatus(t, d.tus(http.MethodPatch, rec.Header().Get("Location"), 0, "x", nil), http.StatusNoContent)
	}
	wantError(t, d.dropCreate(l.token, 1, dropMeta("late.jpg"), withRemote("198.51.100.1:1")), http.StatusTooManyRequests, "rate_limited")
	wantStatus(t, d.dropCreate(l.token, 1, dropMeta("other.jpg"), withRemote("203.0.113.9:1")), http.StatusCreated)
}
