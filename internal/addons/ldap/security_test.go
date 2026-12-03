package ldap

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	goldap "github.com/go-ldap/ldap/v3"

	"github.com/quelquun667/orrby/internal/addon"
	"github.com/quelquun667/orrby/internal/addon/addontest"
)

// The fixes of the security review of #312 (owner's decisions,
// 2026-11-26).

// postTest runs POST /test as the admin with settings and no password.
func postTest(t *testing.T, a *Addon, h *addontest.Host, s Settings) *httptest.ResponseRecorder {
	t.Helper()
	h.CallerID = 1
	body, _ := json.Marshal(map[string]any{"settings": s})
	w := httptest.NewRecorder()
	a.Handler().ServeHTTP(w, httptest.NewRequestWithContext(context.Background(), http.MethodPost, "/test",
		strings.NewReader(string(body))))
	return w
}

// serviceBinds counts the binds of the service account f received.
func serviceBinds(f *fakeLDAP) int {
	_, binds, _ := f.stats()
	n := 0
	for _, b := range binds {
		if b.dn == svcDN {
			n++
		}
	}
	return n
}

// The stored service password is tied to the servers, the custom CA and
// the service account's DN: a Test with any of the three changed never
// sends it, and saving any of them erases it. Each case against a fake
// server that answers and counts the binds.
func TestServicePasswordBoundToServersCAAndBindDN(t *testing.T) {
	cases := []struct {
		name   string
		change func(s *Settings, legit, evil *fakeLDAP)
		target func(legit, evil *fakeLDAP) *fakeLDAP
	}{
		{"servers", func(s *Settings, _, evil *fakeLDAP) {
			s.Servers, s.CACert = []string{evil.url()}, evil.caPEM
		}, func(_, evil *fakeLDAP) *fakeLDAP { return evil }},
		// The same address, held by someone else on the network, with
		// their own CA (M1 of the review).
		{"ca", func(s *Settings, _, evil *fakeLDAP) { s.CACert = evil.caPEM },
			func(_, evil *fakeLDAP) *fakeLDAP { return evil }},
		{"bindDn", func(s *Settings, _, _ *fakeLDAP) { s.BindDN = "cn=other,ou=service," + base },
			func(legit, _ *fakeLDAP) *fakeLDAP { return legit }},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			legit := startFake(t, true)
			fill(legit, KindAD)
			evil := startFake(t, true)
			fill(evil, KindAD)
			s := settingsFor(legit, KindAD)
			if c.name == "ca" {
				// The DC's address now leads to evil; the saved CA is the
				// right one, so TLS refuses evil.
				s.Servers = []string{evil.url()}
			}
			a, h, _ := started(t, s)
			ctx := context.Background()
			other := s
			c.change(&other, legit, evil)
			target := c.target(legit, evil)
			before := serviceBinds(target)

			// Test: never the stored password, and the answer says to type
			// it again.
			w := postTest(t, a, h, other)
			if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), keyPasswordAgain) {
				t.Fatalf("test: %d %s", w.Code, w.Body.String())
			}
			if n := serviceBinds(target) - before; n != 0 {
				t.Fatalf("test: the stored password was sent (%d binds)", n)
			}
			if _, err := h.Secrets().Get(ctx, secretField); err != nil {
				t.Fatalf("a test erased the password: %v", err)
			}

			// Save: the password is erased, and a sync sends nothing.
			raw, _ := json.Marshal(other)
			if err := a.Apply(ctx, raw); err != nil {
				t.Fatal(err)
			}
			if _, err := h.Secrets().Get(ctx, secretField); !errors.Is(err, addon.ErrNotFound) {
				t.Fatalf("save: the password is still there (%v)", err)
			}
			_, _ = a.Sync(ctx)
			if n := serviceBinds(target) - before; n != 0 {
				t.Fatalf("sync after save: the password was sent (%d binds)", n)
			}
		})
	}
}

// R3 of the review: a Test of other servers reaches no server with the
// stored password (no connection at all).
func TestTestOfOtherServersSendsNothing(t *testing.T) {
	f := startFake(t, true)
	fill(f, KindAD)
	a, h, _ := started(t, settingsFor(f, KindAD))
	evil := startFake(t, true)
	fill(evil, KindAD)
	s := settingsFor(evil, KindAD)
	w := postTest(t, a, h, s)
	conns, binds, _ := evil.stats()
	if conns != 0 || len(binds) != 0 || !strings.Contains(w.Body.String(), keyPasswordAgain) {
		t.Fatalf("%d %s: %d connections, %d binds", w.Code, w.Body.String(), conns, len(binds))
	}
}

// Same settings: the stored password is used (the binding is not too
// strict).
func TestTestSameSettingsUsesStoredPassword(t *testing.T) {
	f := startFake(t, true)
	fill(f, KindAD)
	s := settingsFor(f, KindAD)
	a, h, _ := started(t, s)
	w := postTest(t, a, h, s)
	if !strings.Contains(w.Body.String(), `"ok":true`) {
		t.Fatalf("%d %s", w.Code, w.Body.String())
	}
}

// Any answer but ok takes at least minRefusal from the start of
// VerifyPassword; ok does not wait. The clock is the test's.
func TestRefusalFloor(t *testing.T) {
	f := startFake(t, true)
	fill(f, KindAD)
	a, _, _ := started(t, settingsFor(f, KindAD))
	var waits []time.Duration
	t0 := time.Date(2026, 11, 26, 10, 0, 0, 0, time.UTC)
	calls := 0
	a.clock = func() time.Time {
		calls++
		if calls%2 == 0 {
			return t0.Add(150 * time.Millisecond) // the end of the check
		}
		return t0
	}
	a.pause = func(_ context.Context, d time.Duration) { waits = append(waits, d) }
	for _, c := range []struct{ name, pw string }{{"nobody", "x"}, {"alex", "wrong"}, {"alex", ""}, {"alex", "   "}} {
		waits = nil
		res, _ := verify(a, c.name, c.pw)
		if res.Status == addon.VerifyOK || len(waits) != 1 || waits[0] != minRefusal-150*time.Millisecond {
			t.Fatalf("%s/%q: %v, waits %v", c.name, c.pw, res.Status, waits)
		}
	}
	waits = nil
	if res, _ := verify(a, "alex", alexPass); res.Status != addon.VerifyOK || len(waits) != 0 {
		t.Fatalf("ok: %v, waits %v", res.Status, waits)
	}
}

// A password of spaces only is refused like an empty one, before any call.
func TestVerifySpacesPasswordNoCall(t *testing.T) {
	f := startFake(t, true)
	fill(f, KindAD)
	a, _, _ := started(t, settingsFor(f, KindAD))
	a.pause = func(context.Context, time.Duration) {}
	c0, b0, _ := f.stats()
	for _, pw := range []string{" ", "   ", "\t \t"} {
		if res, _ := verify(a, "alex", pw); res.Status != addon.VerifyWrong {
			t.Fatalf("%q: %v", pw, res.Status)
		}
	}
	if c1, b1, _ := f.stats(); c1 != c0 || len(b1) != len(b0) {
		t.Fatalf("calls made: %d connections, %d binds", c1-c0, len(b1)-len(b0))
	}
}

// A DN the directory gives empty, of spaces or that does not parse is
// never bound as.
func TestBindableDN(t *testing.T) {
	for dn, want := range map[string]bool{"": false, "   ": false, "cn=alex," + peopleDN: true, "not a dn": false} {
		if got := bindableDN(dn); got != want {
			t.Errorf("%q: %v, want %v", dn, got, want)
		}
	}
}

// A nested group or member the account cannot read makes the group
// incomplete: the snapshot holds an invalid entry, which the core holds
// the sync for, instead of taking its people out.
func TestUnreadableSubgroupMakesSnapshotInvalid(t *testing.T) {
	f := startFake(t, true)
	fill(f, KindLDAP)
	s := settingsFor(f, KindLDAP)
	a, _, dir := started(t, s)
	ctx := context.Background()
	if _, err := a.Sync(ctx); err != nil {
		t.Fatal(err)
	}
	if invalidGroups(dir.snaps[len(dir.snaps)-1]) != 0 {
		t.Fatal("a complete read holds an invalid group")
	}
	f.add(staffDN, map[string][]string{"objectClass": {"groupOfNames"}, "cn": {"staff"},
		"member":    {"cn=alex," + peopleDN, "cn=sam," + peopleDN, teamDN, "cn=gone,ou=groups," + base},
		"entryUUID": {"10000001-aaaa-bbbb-cccc-dddddddddddd"}})
	if _, err := a.Sync(ctx); err != nil {
		t.Fatal(err)
	}
	if invalidGroups(dir.snaps[len(dir.snaps)-1]) != 1 {
		t.Fatalf("an unreadable sub-group left no invalid entry: %+v", dir.snaps[len(dir.snaps)-1].Groups)
	}
}

func invalidGroups(s addon.Snapshot) int {
	n := 0
	for _, g := range s.Groups {
		if g.ExternalID == "" {
			n++
		}
	}
	return n
}

// An attribute kept past its bound makes the entry invalid, never cut
// short nor left out.
func TestOversizedAttributeIsInvalid(t *testing.T) {
	for _, attr := range []struct {
		name string
		size int
	}{{"displayName", maxDisplayNameBytes + 1}, {"mail", maxEmailBytes + 1}} {
		f := startFake(t, true)
		fill(f, KindLDAP)
		f.add("cn=alex,"+peopleDN, map[string][]string{"objectClass": {"inetOrgPerson"}, "uid": {"alex"},
			"displayName": {"ALEX"}, "mail": {"alex@orrby.test"}, attr.name: {strings.Repeat("a", attr.size)},
			"entryUUID": {"00000001-aaaa-bbbb-cccc-dddddddddddd"}})
		a, _, dir := started(t, settingsFor(f, KindLDAP))
		if _, err := a.Sync(context.Background()); err != nil {
			t.Fatal(err)
		}
		empty := 0
		for _, u := range dir.snaps[len(dir.snaps)-1].Users {
			if u.ExternalID == "" {
				empty++
			}
			if u.Username == "alex" {
				t.Fatalf("%s: alex kept", attr.name)
			}
		}
		if empty != 1 {
			t.Fatalf("%s: %d invalid entries", attr.name, empty)
		}
	}
}

// Outside AD a sign-in reads every person of the base once, then trusts
// the groups it read for 5 minutes; a sync empties the cache.
func TestGroupCacheOfSignIns(t *testing.T) {
	f := startFake(t, true)
	fill(f, KindLDAP)
	s := settingsFor(f, KindLDAP)
	a, h, _ := started(t, s)
	full := func() int {
		_, _, filters := f.stats()
		n := 0
		for _, q := range filters {
			if q == s.UserFilter {
				n++
			}
		}
		return n
	}
	for i := range 2 {
		if res, _ := verify(a, "alex", alexPass); res.Status != addon.VerifyOK {
			t.Fatalf("sign-in %d: %v", i, res.Status)
		}
	}
	if n := full(); n != 1 {
		t.Fatalf("two sign-ins read the whole base %d times, want 1", n)
	}
	h.SetClock(time.Now().Add(groupTTL))
	if res, _ := verify(a, "alex", alexPass); res.Status != addon.VerifyOK || full() != 2 {
		t.Fatalf("after 5 minutes: %v, %d full reads", res.Status, full())
	}
	h.SetClock(time.Time{})
	if _, err := a.Sync(context.Background()); err != nil {
		t.Fatal(err)
	}
	if a.groups.groups != nil {
		t.Fatal("a sync left the cache")
	}
}

// Test, setting and clearing the service password are written to the
// journal (area directory), never with the password.
func TestJournalOfTheServicePassword(t *testing.T) {
	f := startFake(t, true)
	fill(f, KindAD)
	s := settingsFor(f, KindAD)
	a, h, dir := started(t, s)
	h.CallerID = 1
	do := func(method, path, body string) int {
		w := httptest.NewRecorder()
		a.Handler().ServeHTTP(w, httptest.NewRequestWithContext(context.Background(), method, path, strings.NewReader(body)))
		return w.Code
	}
	postTest(t, a, h, s)
	if c := do(http.MethodPut, "/password", `{"password":"`+svcPass+`"}`); c != http.StatusNoContent {
		t.Fatalf("put: %d", c)
	}
	if c := do(http.MethodPut, "/password", `{"password":"   "}`); c != http.StatusUnprocessableEntity {
		t.Fatalf("put of spaces: %d", c)
	}
	if c := do(http.MethodDelete, "/password", ""); c != http.StatusNoContent {
		t.Fatalf("delete: %d", c)
	}
	_ = setPassword(context.Background(), h, s, svcPass)
	other := s
	other.BindDN = "cn=other,ou=service," + base
	raw, _ := json.Marshal(other)
	if err := a.Apply(context.Background(), raw); err != nil {
		t.Fatal(err)
	}
	want := []addon.DirectoryEvent{
		{Action: addon.DirectoryLDAPTested, Target: f.url(), Reason: "ok"},
		{Action: addon.DirectoryLDAPSecretSet, Target: f.url()},
		{Action: addon.DirectoryLDAPSecretCleared, Reason: reasonByHand},
		{Action: addon.DirectoryLDAPSecretCleared, Reason: reasonSettingsChanged},
	}
	got := dir.recorded()
	if len(got) != len(want) {
		t.Fatalf("journal: %+v, want %+v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("line %d: %+v, want %+v", i, got[i], want[i])
		}
		if strings.Contains(got[i].Target+got[i].Reason, svcPass) {
			t.Errorf("line %d holds the password", i)
		}
	}
}

// A search stops past its limit of entries.
func TestSearchAllLimit(t *testing.T) {
	f := startFake(t, true)
	fill(f, KindLDAP)
	s := settingsFor(f, KindLDAP)
	c, done, err := serviceConn(context.Background(), s, svcPass)
	if err != nil {
		t.Fatal(err)
	}
	defer done()
	people := func() *goldap.SearchRequest {
		return goldap.NewSearchRequest(peopleDN, goldap.ScopeWholeSubtree, goldap.NeverDerefAliases,
			0, 30, false, s.UserFilter, []string{"uid"}, nil)
	}
	if _, err := searchAll(c, people(), 2); !errors.Is(err, errTooMany) {
		t.Fatalf("4 people with a limit of 2: %v", err)
	}
	if got, err := searchAll(c, people(), 4); err != nil || len(got) != 4 {
		t.Fatalf("4 people with a limit of 4: %d %v", len(got), err)
	}
}

// A sync launched by hand ("Sync now") is written to the journal with the
// report's counts; the automatic one is not.
func TestJournalOfASyncByHand(t *testing.T) {
	f := startFake(t, true)
	fill(f, KindAD)
	a, h, dir := started(t, settingsFor(f, KindAD))
	h.CallerID = 1
	_ = setPassword(context.Background(), h, a.settings, svcPass)
	if _, err := a.Sync(context.Background()); err != nil {
		t.Fatal(err)
	}
	if n := len(dir.recorded()); n != 0 {
		t.Fatalf("an automatic sync wrote %d journal lines", n)
	}
	w := httptest.NewRecorder()
	a.Handler().ServeHTTP(w, httptest.NewRequestWithContext(context.Background(), http.MethodPost, "/sync", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("sync: %d %s", w.Code, w.Body)
	}
	got := dir.recorded()
	if len(got) != 1 || got[0].Action != addon.DirectorySyncRun || got[0].Report == nil {
		t.Fatalf("journal: %+v", got)
	}
	if got[0].Report.Created+got[0].Report.Updated == 0 {
		t.Errorf("the line holds an empty report: %+v", got[0].Report)
	}
}
