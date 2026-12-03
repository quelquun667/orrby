package ldap

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	ber "github.com/go-asn1-ber/asn1-ber"
	goldap "github.com/go-ldap/ldap/v3"

	"github.com/quelquun667/orrby/internal/addon"
)

// The guards of the fixes of #312 that no other test pins down (owner's
// decisions, 2026-11-26).

// A server that ignores the size limit still cannot fill the memory: the
// count is made at each entry read, and the limit is asked too.
func TestSearchAllCountsEachEntryAndAsksTheLimit(t *testing.T) {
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
	f.mu.Lock()
	f.ignoreSizeLimit = true
	f.mu.Unlock()
	if _, err := searchAll(c, people(), 2); !errors.Is(err, errTooMany) {
		t.Fatalf("a server that ignores the limit: %v", err)
	}
	f.mu.Lock()
	f.ignoreSizeLimit = false
	f.mu.Unlock()
	if _, err := searchAll(c, people(), 4); err != nil {
		t.Fatal(err)
	}
	f.mu.Lock()
	last := f.sizes[len(f.sizes)-1]
	f.mu.Unlock()
	if last != 5 {
		t.Fatalf("the size limit asked is %d, want limit+1 = 5", last)
	}
}

// One message from the directory is bounded to 16 MiB.
func TestMessageSizeIsBounded(t *testing.T) {
	if maxMessageBytes != 16<<20 || ber.MaxPacketLengthBytes != maxMessageBytes {
		t.Fatalf("message bound: %d, const %d", ber.MaxPacketLengthBytes, maxMessageBytes)
	}
}

// An SID past its bound makes the entry invalid (AD).
func TestOversizedSIDIsInvalid(t *testing.T) {
	f := startFake(t, true)
	fill(f, KindAD)
	f.add("cn=alex,"+peopleDN, map[string][]string{"objectClass": {"user"}, "objectCategory": {"person"},
		"sAMAccountName": {"alex"}, "displayName": {"ALEX"}, "mail": {"alex@orrby.test"},
		"objectGUID": {guid(1)}, "objectSid": {strings.Repeat("S", maxSIDBytes+1)}, "userAccountControl": {"512"}})
	a, _, dir := started(t, settingsFor(f, KindAD))
	if _, err := a.Sync(context.Background()); err != nil {
		t.Fatal(err)
	}
	for _, u := range dir.snaps[len(dir.snaps)-1].Users {
		if u.Username == "alex" {
			t.Fatal("alex kept with an oversized SID")
		}
	}
}

// A person with an oversized attribute never signs in.
func TestOversizedAttributeNeverSignsIn(t *testing.T) {
	f := startFake(t, true)
	fill(f, KindLDAP)
	f.add("cn=alex,"+peopleDN, map[string][]string{"objectClass": {"inetOrgPerson"}, "uid": {"alex"},
		"displayName": {strings.Repeat("a", maxDisplayNameBytes+1)}, "mail": {"alex@orrby.test"},
		"entryUUID": {"00000001-aaaa-bbbb-cccc-dddddddddddd"}})
	a, _, _ := started(t, settingsFor(f, KindLDAP))
	if res, _ := verify(a, "alex", alexPass); res.Status == addon.VerifyOK {
		t.Fatal("a person with an oversized attribute signed in")
	}
}

// An unreadable member of the admin group makes the snapshot invalid too.
func TestUnreadableAdminSubgroupMakesSnapshotInvalid(t *testing.T) {
	f := startFake(t, true)
	fill(f, KindLDAP)
	f.add(adminsDN, map[string][]string{"objectClass": {"groupOfNames"}, "cn": {"admins"},
		"member":    {"cn=alex," + peopleDN, "cn=gone,ou=groups," + base},
		"entryUUID": {"10000009-aaaa-bbbb-cccc-dddddddddddd"}})
	a, _, dir := started(t, settingsFor(f, KindLDAP))
	if _, err := a.Sync(context.Background()); err != nil {
		t.Fatal(err)
	}
	if n := invalidGroups(dir.snaps[len(dir.snaps)-1]); n != 1 {
		t.Fatalf("%d invalid groups, want 1: %+v", n, dir.snaps[len(dir.snaps)-1].Groups)
	}
}

// A group read with a hole is never cached for the sign-ins, and saving the
// settings empties the cache.
func TestIncompleteGroupIsNotCachedAndApplyEmptiesTheCache(t *testing.T) {
	f := startFake(t, true)
	fill(f, KindLDAP)
	f.add(staffDN, map[string][]string{"objectClass": {"groupOfNames"}, "cn": {"staff"},
		"member":    {"cn=alex," + peopleDN, "cn=gone,ou=groups," + base},
		"entryUUID": {"10000001-aaaa-bbbb-cccc-dddddddddddd"}})
	a, _, _ := started(t, settingsFor(f, KindLDAP))
	_, _ = verify(a, "alex", alexPass)
	if _, ok := a.groups.get(staffDN, time.Now()); ok {
		t.Fatal("an incomplete group was cached")
	}
	g := startFake(t, true)
	fill(g, KindLDAP)
	s2 := settingsFor(g, KindLDAP)
	a2, _, _ := started(t, s2)
	if res, _ := verify(a2, "alex", alexPass); res.Status != addon.VerifyOK {
		t.Fatalf("sign-in: %v", res.Status)
	}
	if a2.groups.groups == nil {
		t.Fatal("the sign-in cached nothing")
	}
	raw, _ := json.Marshal(s2)
	if err := a2.Apply(context.Background(), raw); err != nil {
		t.Fatal(err)
	}
	if a2.groups.groups != nil {
		t.Fatal("saving the settings left the cache")
	}
}

// The servers written to the journal are cut at 256 bytes on a character.
func TestJournalTargetIsBounded(t *testing.T) {
	f := startFake(t, true)
	fill(f, KindAD)
	_, h, dir := started(t, settingsFor(f, KindAD))
	recordAdmin(context.Background(), h, addon.DirectoryEvent{Action: addon.DirectoryLDAPTested, Target: strings.Repeat("é", 300)})
	got := dir.recorded()
	if len(got) != 1 || len(got[0].Target) > maxAuditTarget || len(got[0].Target) < maxAuditTarget-1 || !utf8.ValidString(got[0].Target) {
		t.Fatalf("journal: %+v", got)
	}
}

// A directory that does not answer takes the floor too: the answer
// "unavailable" must not be quicker than a refusal.
func TestRefusalFloorWhenTheDirectoryIsDown(t *testing.T) {
	f := startFake(t, true)
	fill(f, KindAD)
	a, _, _ := started(t, settingsFor(f, KindAD))
	f.close()
	var waits []time.Duration
	t0 := time.Date(2026, 11, 26, 10, 0, 0, 0, time.UTC)
	calls := 0
	a.clock = func() time.Time {
		calls++
		if calls%2 == 0 {
			return t0.Add(100 * time.Millisecond)
		}
		return t0
	}
	a.pause = func(_ context.Context, d time.Duration) { waits = append(waits, d) }
	res, err := verify(a, "alex", alexPass)
	if res.Status != addon.VerifyUnavailable || err == nil || len(waits) != 1 || waits[0] != minRefusal-100*time.Millisecond {
		t.Fatalf("down: %v %v waits %v", res.Status, err, waits)
	}
}
