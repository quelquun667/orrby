package directory

import (
	"context"
	"database/sql"
	"errors"
	"slices"
	"strconv"
	"testing"
	"time"

	"github.com/quelquun667/orrby/internal/addon"
	"github.com/quelquun667/orrby/internal/db/store"
	"github.com/quelquun667/orrby/internal/inflight"
)

const (
	testTenant = "abcdef01-2222-3333-4444-555555555555"
	testIssuer = "https://login.microsoftonline.com/" + testTenant + "/v2.0"
)

var openGate = EntraGate{Open: true, Tenant: testTenant, Issuer: testIssuer}

// tenantID is an identity of the tenant of openGate, with the oid oid.
func tenantID(oid string) addon.Identity {
	return addon.Identity{Issuer: testIssuer, Subject: "sub-" + oid, TenantID: testTenant, ObjectID: oid,
		Username: "alex", Email: "alex@example.test"}
}

func entraAcct(oid string) *Account {
	return &Account{ID: 9, Username: "alex", Source: SourceLDAP, Kind: KindEntra, ExternalID: oid}
}

func TestEntraSSORefusal(t *testing.T) {
	oid := "aaaaaaaa-0000-0000-0000-000000000001"
	upper := tenantID("AAAAAAAA-0000-0000-0000-000000000001")
	other := tenantID("bbbbbbbb-0000-0000-0000-000000000002")
	noOID := tenantID("")
	otherIss := tenantID(oid)
	otherIss.Issuer = testIssuer + "/"
	noTID := tenantID(oid)
	noTID.TenantID = ""
	otherTID := tenantID(oid)
	otherTID.TenantID = "99999999-2222-3333-4444-555555555555"
	disabled := entraAcct(oid)
	disabled.Disabled = true
	gone := entraAcct(oid)
	gone.MissingSince = 1
	local := &Account{ID: 3, Source: SourceLocal, Kind: KindLDAP}
	ldapAcct := &Account{ID: 4, Source: SourceLDAP, Kind: KindLDAP, ExternalID: oid}
	oidc := &Account{ID: 5, Source: SourceOIDC, Kind: KindLDAP}
	for _, c := range []struct {
		name   string
		id     addon.Identity
		linked *Account
		gate   EntraGate
		want   string
	}{
		{"1: no oid", noOID, entraAcct(oid), openGate, EntraLinkMismatch},
		{"1: another oid", other, entraAcct(oid), openGate, EntraLinkMismatch},
		{"1: another oid, Entra ID not ready", other, entraAcct(oid), EntraGate{}, EntraLinkMismatch},
		{"2: another issuer", otherIss, entraAcct(oid), openGate, EntraLinkMismatch},
		{"2: no tid", noTID, entraAcct(oid), openGate, EntraLinkMismatch},
		{"2: another tid", otherTID, entraAcct(oid), openGate, EntraLinkMismatch},
		{"3: disabled", tenantID(oid), disabled, openGate, EntraLinkDisabled},
		{"4: gone", tenantID(oid), gone, openGate, EntraLinkGone},
		{"5: its own", tenantID(oid), entraAcct(oid), openGate, ""},
		{"5: its own oid in upper case", upper, entraAcct(oid), openGate, ""},
		{"5: another tid, Entra ID not ready", otherTID, entraAcct(oid), EntraGate{}, ""},
		{"6: no account", tenantID(oid), nil, openGate, EntraLinkNotSynced},
		{"6: an oidc account", tenantID(oid), oidc, openGate, EntraLinkNotSynced},
		{"7: a local account", tenantID(oid), local, openGate, ""},
		{"7: an LDAP account", tenantID(oid), ldapAcct, openGate, ""},
		{"7: an oidc account of another tid", otherTID, oidc, openGate, ""},
		{"7: an oidc account of another issuer", otherIss, oidc, openGate, ""},
		{"7: no account, Entra ID not ready", tenantID(oid), nil, EntraGate{}, ""},
		{"7: no account, another tid", otherTID, nil, openGate, ""},
		{"7: no account, no tid", noTID, nil, openGate, ""},
	} {
		if got := EntraSSORefusal(c.id, c.linked, c.gate); got != c.want {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
}

func TestDecideSSOEntraLinked(t *testing.T) {
	oid := "aaaaaaaa-0000-0000-0000-000000000001"
	id := tenantID(oid)
	allowed := id
	allowed.Allowed = true
	disabled := entraAcct(oid)
	disabled.Disabled = true
	gone := entraAcct(oid)
	gone.MissingSince = 1
	ldapAcct := &Account{ID: 4, Source: SourceLDAP, Kind: KindLDAP, ExternalID: "g-4"}
	local := &Account{ID: 3, Source: SourceLocal, Kind: KindLDAP}
	for _, c := range []struct {
		name   string
		id     addon.Identity
		linked *Account
		gate   EntraGate
		want   SSODecision
	}{
		{"ready, enabled, not Allowed", id, entraAcct(oid), openGate, SSOSignIn},
		{"ready, disabled", allowed, disabled, openGate, SSORefuse},
		{"ready, gone", allowed, gone, openGate, SSORefuse},
		{"ready, another oid", allowed, entraAcct("bbbbbbbb-0000-0000-0000-000000000002"), openGate, SSORefuse},
		{"not ready, not Allowed", id, entraAcct(oid), EntraGate{}, SSORefuse},
		{"not ready, Allowed", allowed, entraAcct(oid), EntraGate{}, SSOSignIn},
		{"the tenant's, no account", allowed, nil, openGate, SSORefuse},
		{"the tenant's, no account, name taken", allowed, nil, openGate, SSORefuse},
		{"an LDAP account, not Allowed", id, ldapAcct, openGate, SSORefuse},
		{"a local account of the tenant's identity, Allowed", allowed, local, openGate, SSOSignIn},
	} {
		taken := c.name == "the tenant's, no account, name taken"
		if got := DecideSSO(c.id, c.linked, taken, c.gate); got != c.want {
			t.Errorf("%s: %v, want %v", c.name, got, c.want)
		}
	}
}

func TestDecideEntraLink(t *testing.T) {
	oid := "aaaaaaaa-0000-0000-0000-000000000001"
	acct := entraAcct(oid)
	disabled := entraAcct(oid)
	disabled.Disabled = true
	gone := entraAcct(oid)
	gone.MissingSince = 1
	ldapAcct := &Account{ID: 4, Source: SourceLDAP, Kind: KindLDAP, ExternalID: oid}
	otherIss := tenantID(oid)
	otherIss.Issuer = testIssuer + "/"
	noTID := tenantID(oid)
	noTID.TenantID = ""
	otherTID := tenantID(oid)
	otherTID.TenantID = "99999999-2222-3333-4444-555555555555"
	upperTID := tenantID(oid)
	upperTID.TenantID = toUpper(testTenant)
	// Same name and email as the token, but no oid: never linked by name.
	sameName := tenantID("")
	denied := tenantID(oid)
	denied.Allowed = false
	for _, c := range []struct {
		name           string
		id             addon.Identity
		acct           *Account
		tenant, issuer string
		identities     int
		want           EntraLink
	}{
		{"1: no tenant", tenantID(oid), acct, "", testIssuer, 0, EntraLink{Refusal: EntraLinkOff, Fallback: true}},
		{"1: no issuer", tenantID(oid), acct, testTenant, "", 0, EntraLink{Refusal: EntraLinkOff, Fallback: true}},
		{"2: another issuer", tenantID(oid), acct, testTenant, "https://login.microsoftonline.com/x/v2.0", 0,
			EntraLink{Refusal: EntraLinkIssuer, Fallback: true}},
		{"2: a trailing slash", otherIss, acct, testTenant, testIssuer, 0, EntraLink{Refusal: EntraLinkIssuer, Fallback: true}},
		{"3: no tid", noTID, acct, testTenant, testIssuer, 0, EntraLink{Refusal: EntraLinkTenant, Fallback: true}},
		{"3: another tid", otherTID, acct, testTenant, testIssuer, 0, EntraLink{Refusal: EntraLinkTenant, Fallback: true}},
		{"4: no oid", tenantID(""), acct, testTenant, testIssuer, 0, EntraLink{Refusal: EntraLinkNoObjectID}},
		{"4: same name and email, no oid", sameName, &Account{ID: 9, Username: "alex", Source: SourceLDAP, Kind: KindEntra},
			testTenant, testIssuer, 0, EntraLink{Refusal: EntraLinkNoObjectID}},
		{"5: no account", tenantID(oid), nil, testTenant, testIssuer, 0, EntraLink{Refusal: EntraLinkNotSynced}},
		{"6: not an Entra ID account", tenantID(oid), ldapAcct, testTenant, testIssuer, 0, EntraLink{Refusal: EntraLinkNotEntra}},
		{"7: disabled", tenantID(oid), disabled, testTenant, testIssuer, 0, EntraLink{Refusal: EntraLinkDisabled}},
		{"8: gone", tenantID(oid), gone, testTenant, testIssuer, 0, EntraLink{Refusal: EntraLinkGone}},
		// [RELINK] (owner's decision, 2026-12-15): the one identity of the
		// issuer an old SSO application left is replaced; two or more are
		// refused.
		{"9a: one identity of the issuer", tenantID(oid), acct, testTenant, testIssuer, 1, EntraLink{Relink: true}},
		{"9a: one identity, not Allowed by the SSO's gate", denied, acct, testTenant, testIssuer, 1, EntraLink{Relink: true}},
		{"9b: two identities of the issuer", tenantID(oid), acct, testTenant, testIssuer, 2, EntraLink{Refusal: EntraLinkAccountLinked}},
		{"9b: three identities of the issuer", tenantID(oid), acct, testTenant, testIssuer, 3, EntraLink{Refusal: EntraLinkAccountLinked}},
		{"3 before 9a: one identity, another tid", otherTID, acct, testTenant, testIssuer, 1,
			EntraLink{Refusal: EntraLinkTenant, Fallback: true}},
		{"2 before 9a: one identity, another issuer", otherIss, acct, testTenant, testIssuer, 1,
			EntraLink{Refusal: EntraLinkIssuer, Fallback: true}},
		{"4 before 9a: one identity, no oid", tenantID(""), acct, testTenant, testIssuer, 1, EntraLink{Refusal: EntraLinkNoObjectID}},
		{"7 before 9a: one identity, disabled", tenantID(oid), disabled, testTenant, testIssuer, 1, EntraLink{Refusal: EntraLinkDisabled}},
		{"8 before 9a: one identity, gone", tenantID(oid), gone, testTenant, testIssuer, 1, EntraLink{Refusal: EntraLinkGone}},
		{"6 before 9a: one identity, an LDAP account", tenantID(oid), ldapAcct, testTenant, testIssuer, 1, EntraLink{Refusal: EntraLinkNotEntra}},
		{"10: link", tenantID(oid), acct, testTenant, testIssuer, 0, EntraLink{Link: true}},
		{"10: tid in upper case", upperTID, acct, testTenant, testIssuer, 0, EntraLink{Link: true}},
		{"10: not Allowed by the SSO's gate", denied, acct, testTenant, testIssuer, 0, EntraLink{Link: true}},
	} {
		if got := DecideEntraLink(c.id, c.acct, c.tenant, c.issuer, c.identities); got != c.want {
			t.Errorf("%s: %+v, want %+v", c.name, got, c.want)
		}
	}
}

func toUpper(s string) string {
	b := []byte(s)
	for i, c := range b {
		if c >= 'a' && c <= 'z' {
			b[i] = c - 'a' + 'A'
		}
	}
	return string(b)
}

func TestIsFirstEntra(t *testing.T) {
	for _, c := range []struct {
		at, stored, tenant string
		want               bool
	}{
		{"", "", "t1", true},
		{"1700000000", "t1", "t1", false},
		{"1700000000", "t1", "t2", true},
		{"1700000000", "", "t1", true},
		// A preview from before the tenant was kept stays in doubt, even for
		// a read that names no tenant.
		{"1700000000", "", "", true},
	} {
		if got := IsFirstEntra(c.at, c.stored, c.tenant); got != c.want {
			t.Errorf("IsFirstEntra(%q, %q, %q) = %v, want %v", c.at, c.stored, c.tenant, got, c.want)
		}
	}
}

func TestPublicSSOOfEntra(t *testing.T) {
	iss := "https://idp.example"
	for _, c := range []struct {
		name      string
		el        addon.ExternalLogin
		entraOpen bool
		want      bool
	}{
		{"no gate, no Entra ID", buttonSSO{issuer: iss}, false, false},
		{"Entra ID alone", buttonSSO{issuer: iss}, true, true},
		{"the gate alone", buttonSSO{issuer: iss, open: true}, false, true},
		{"no issuer", buttonSSO{open: true}, true, false},
	} {
		if got := PublicSSOOf(c.el, c.entraOpen).Enabled; got != c.want {
			t.Errorf("%s: %v, want %v", c.name, got, c.want)
		}
	}
}

func TestHeldSyncKind(t *testing.T) {
	var s HeldStore
	at := time.Unix(1_800_000_000, 0)
	s.Set(&HeldSync{At: at, Kind: KindEntra, Snapshot: addon.Snapshot{TenantID: testTenant}})
	h, found, same := s.Take(at)
	if !found || !same || h.Kind != KindEntra || h.Snapshot.TenantID != testTenant {
		t.Fatalf("held sync: %+v", h)
	}
}

// TestPlanSyncKind: a sync of one kind never touches the accounts nor the
// groups of the other, and rejects an entry that is one of theirs.
func TestPlanSyncKind(t *testing.T) {
	accounts := []Account{
		{ID: 1, Username: "lou", Source: SourceLocal, Kind: KindLDAP},
		{ID: 2, Username: "sam", Source: SourceLocal, Kind: KindLDAP},
		{ID: 3, Username: "oi", Source: SourceOIDC, Kind: KindLDAP, ExternalID: "h-3"},
		{ID: 4, Username: "lda", Source: SourceLDAP, Kind: KindLDAP, ExternalID: "g-4"},
		{ID: 5, Username: "ent", Source: SourceLDAP, Kind: KindEntra, ExternalID: "e-5"},
	}
	groups := []Group{
		{ID: 1, Name: "Local", Source: SourceLocal, Kind: KindLDAP},
		{ID: 2, Name: "LDAPGroup", Source: SourceLDAP, Kind: KindLDAP, ExternalID: "gg-2", Members: []int64{4}},
		{ID: 3, Name: "EntraGroup", Source: SourceLDAP, Kind: KindEntra, ExternalID: "ge-3", Members: []int64{5}},
	}
	u := func(ext, name string) addon.DirectoryUser {
		return addon.DirectoryUser{ExternalID: ext, Username: name}
	}

	// An Entra ID read: ent found, sam's name taken, nothing of LDAP's.
	p := PlanSync(KindEntra, addon.Snapshot{Users: []addon.DirectoryUser{u("e-5", "ent"), u("e-6", "sam")},
		Groups: []addon.DirectoryGroup{{ExternalID: "ge-3", Name: "EntraGroup"}}}, accounts, groups, nil)
	if len(p.Update) != 1 || p.Update[0].ID != 5 || len(p.Missing)+len(p.Disable)+p.Rejected != 0 ||
		len(p.Conflicts) != 1 || p.Conflicts[0].LocalID != 2 || len(p.GroupMissing) != 0 {
		t.Fatalf("entra read: %+v", p)
	}
	// An empty Entra ID read: ent missing and disabled, its group too;
	// never the LDAP account nor group.
	p = PlanSync(KindEntra, addon.Snapshot{}, accounts, groups, nil)
	if !slices.Equal(p.Missing, []int64{5}) || !slices.Equal(p.Disable, []int64{5}) ||
		!slices.Equal(p.GroupMissing, []int64{3}) || len(p.MembersOut) != 1 || p.MembersOut[0].User != 5 {
		t.Fatalf("empty entra read: %+v", p)
	}
	// The same from the LDAP side.
	p = PlanSync(KindLDAP, addon.Snapshot{}, accounts, groups, nil)
	if !slices.Equal(p.Missing, []int64{4}) || !slices.Equal(p.Disable, []int64{4}) ||
		!slices.Equal(p.GroupMissing, []int64{2}) || len(p.MembersOut) != 1 || p.MembersOut[0].User != 4 {
		t.Fatalf("empty ldap read: %+v", p)
	}
	// An entry that is the other kind's account or group: rejected.
	p = PlanSync(KindEntra, addon.Snapshot{Users: []addon.DirectoryUser{u("e-5", "ent"), u("g-4", "lda")}}, accounts, groups, nil)
	if p.Rejected != 1 || len(p.Update) != 1 {
		t.Fatalf("an LDAP account in an Entra ID read: %+v", p)
	}
	p = PlanSync(KindLDAP, addon.Snapshot{Users: []addon.DirectoryUser{u("g-4", "lda"), u("e-5", "ent")}}, accounts, groups, nil)
	if p.Rejected != 1 || len(p.Update) != 1 || p.Update[0].ID != 4 {
		t.Fatalf("an Entra ID account in an LDAP read: %+v", p)
	}
	p = PlanSync(KindEntra, addon.Snapshot{Users: []addon.DirectoryUser{u("e-5", "ent")},
		Groups: []addon.DirectoryGroup{{ExternalID: "gg-2", Name: "LDAPGroup"}}}, accounts, groups, nil)
	if p.Rejected != 1 || len(p.GroupCreate)+len(p.GroupUpdate) != 0 {
		t.Fatalf("an LDAP group in an Entra ID read: %+v", p)
	}
	if held := HoldReasons(p, 1, 0, false); !slices.Contains(held, addon.HoldInvalid) {
		t.Fatalf("not held: %v", held)
	}
	// A guest listed "To link" keeps its flag and origin.
	g := u("e-7", "lou")
	g.Guest, g.Origin = true, "lou@example.test"
	p = PlanSync(KindEntra, addon.Snapshot{Users: []addon.DirectoryUser{u("e-5", "ent"), g}}, accounts, groups, nil)
	if len(p.Conflicts) != 1 || !p.Conflicts[0].Guest || p.Conflicts[0].Origin != "lou@example.test" {
		t.Fatalf("guest conflict: %+v", p.Conflicts)
	}
}

func applyKindAt(t *testing.T, conn *sql.DB, kind string, snap addon.Snapshot, now time.Time, force bool) addon.SyncReport {
	t.Helper()
	tx, err := conn.BeginTx(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	gate := inflight.New()
	defer gate.Track(tx)()
	rep, err := Apply(context.Background(), gate, tx, kind, snap, now, force)
	if err != nil {
		_ = tx.Rollback()
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	return rep
}

type rowState struct {
	kind     string
	disabled bool
	missing  bool
}

func userState(t *testing.T, conn *sql.DB, ext string) rowState {
	t.Helper()
	var s rowState
	if err := conn.QueryRowContext(t.Context(), `SELECT directory_kind, disabled, directory_missing_since IS NOT NULL FROM users
		WHERE external_id = ?`, ext).Scan(&s.kind, &s.disabled, &s.missing); err != nil {
		t.Fatalf("account %s: %v", ext, err)
	}
	return s
}

func groupMembers(t *testing.T, conn *sql.DB, ext string) int {
	t.Helper()
	var n int
	if err := conn.QueryRowContext(t.Context(), `SELECT count(*) FROM group_members m JOIN groups g ON g.id = m.group_id
		WHERE g.external_id = ?`, ext).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// TestApplyKindIsolation: an LDAP sync then an Entra ID one on the same
// base; neither touches the other's accounts nor groups, and an empty
// Entra ID read disables no LDAP account.
func TestApplyKindIsolation(t *testing.T) {
	ctx := context.Background()
	conn := openDB(t)
	now := time.Unix(1_800_000_000, 0)
	ldapSnap := addon.Snapshot{Users: []addon.DirectoryUser{{ExternalID: "g-a", Username: "ana"}, {ExternalID: "g-b", Username: "ben"}},
		Groups: []addon.DirectoryGroup{{ExternalID: "gg-1", Name: "IT", Members: []string{"g-a", "g-b"}}}}
	if rep := applyKindAt(t, conn, KindLDAP, ldapSnap, now, false); rep.Created != 2 || rep.Held {
		t.Fatalf("ldap sync: %+v", rep)
	}
	entraSnap := addon.Snapshot{TenantID: testTenant,
		Users:  []addon.DirectoryUser{{ExternalID: "e-x", Username: "xia"}, {ExternalID: "e-y", Username: "yan"}},
		Groups: []addon.DirectoryGroup{{ExternalID: "ge-1", Name: "Sales", Members: []string{"e-x", "e-y"}}}}
	if rep := applyKindAt(t, conn, KindEntra, entraSnap, now.Add(time.Minute), true); rep.Created != 2 || rep.Held ||
		rep.Disabled != 0 || rep.Missing != 0 {
		t.Fatalf("entra sync: %+v", rep)
	}
	for ext, kind := range map[string]string{"g-a": KindLDAP, "g-b": KindLDAP, "e-x": KindEntra, "e-y": KindEntra} {
		if s := userState(t, conn, ext); s != (rowState{kind: kind}) {
			t.Errorf("%s after both syncs: %+v", ext, s)
		}
	}
	var gk string
	if err := conn.QueryRowContext(t.Context(), `SELECT directory_kind FROM groups WHERE external_id = 'ge-1'`).Scan(&gk); err != nil || gk != KindEntra {
		t.Fatalf("entra group kind %q: %v", gk, err)
	}
	// The LDAP sync again: the Entra ID accounts stay as they are.
	if rep := applyKindAt(t, conn, KindLDAP, ldapSnap, now.Add(2*time.Minute), false); rep.Held || rep.Disabled+rep.Missing != 0 {
		t.Fatalf("ldap sync again: %+v", rep)
	}
	// An empty Entra ID read, applied anyway: only the Entra ID accounts.
	applyKindAt(t, conn, KindEntra, addon.Snapshot{TenantID: testTenant}, now.Add(3*time.Minute), true)
	for ext, want := range map[string]rowState{"g-a": {kind: KindLDAP}, "g-b": {kind: KindLDAP},
		"e-x": {kind: KindEntra, disabled: true, missing: true}, "e-y": {kind: KindEntra, disabled: true, missing: true}} {
		if s := userState(t, conn, ext); s != want {
			t.Errorf("%s after an empty Entra ID read: %+v, want %+v", ext, s, want)
		}
	}
	if groupMembers(t, conn, "gg-1") != 2 || groupMembers(t, conn, "ge-1") != 0 {
		t.Errorf("members: ldap %d, entra %d", groupMembers(t, conn, "gg-1"), groupMembers(t, conn, "ge-1"))
	}
	// The queries filter the kind themselves, beside the plan.
	q := store.New(conn)
	var ldapID int64
	if err := conn.QueryRowContext(t.Context(), `SELECT id FROM users WHERE external_id = 'g-a'`).Scan(&ldapID); err != nil {
		t.Fatal(err)
	}
	if n, err := q.UpdateDirectoryUser(ctx, store.UpdateDirectoryUserParams{Username: "ana", ID: ldapID, DirectoryKind: KindEntra}); err != nil || n != 0 {
		t.Errorf("UpdateDirectoryUser of an LDAP account as Entra ID: %d rows, %v", n, err)
	}
	if n, err := q.MarkDirectoryMissing(ctx, store.MarkDirectoryMissingParams{ID: ldapID, DirectoryKind: KindEntra,
		DirectoryMissingSince: sql.NullInt64{Int64: 1, Valid: true}}); err != nil || n != 0 {
		t.Errorf("MarkDirectoryMissing of an LDAP account as Entra ID: %d rows, %v", n, err)
	}
	tx, err := conn.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback() }()
	gs, err := readGroups(ctx, tx, KindEntra)
	if err != nil {
		t.Fatal(err)
	}
	for _, g := range gs {
		if g.ExternalID == "gg-1" && len(g.Members) != 0 {
			t.Errorf("an Entra ID sync reads the LDAP group's members: %v", g.Members)
		}
	}
}

// TestApplyFirstSetting: the first Entra ID sync is held as a preview; once
// applied anyway, the setting is written and the next one applies; a read
// of another tenant is a first sync again. LDAP never is.
func TestApplyFirstSetting(t *testing.T) {
	ctx := context.Background()
	conn := openDB(t)
	q := store.New(conn)
	now := time.Unix(1_800_000_000, 0)
	snap := addon.Snapshot{TenantID: testTenant, Users: []addon.DirectoryUser{{ExternalID: "e-x", Username: "xia"}}}
	rep := applyKindAt(t, conn, KindEntra, snap, now, false)
	if !rep.Held || !slices.Equal(rep.HeldFor, []string{addon.HoldFirst}) || rep.Created != 1 { // the preview: what applying it creates
		t.Fatalf("first entra sync: %+v", rep)
	}
	if _, err := q.GetSetting(ctx, FirstAppliedSetting); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("setting written by a held sync: %v", err)
	}
	if rep := applyKindAt(t, conn, KindEntra, snap, now, true); rep.Held || rep.Created != 1 {
		t.Fatalf("applied anyway: %+v", rep)
	}
	at, err1 := q.GetSetting(ctx, FirstAppliedSetting)
	tenant, err2 := q.GetSetting(ctx, FirstAppliedTenantSetting)
	if err1 != nil || err2 != nil || at != strconv.FormatInt(now.Unix(), 10) || tenant != testTenant {
		t.Fatalf("settings %q %q: %v %v", at, tenant, err1, err2)
	}
	if rep := applyKindAt(t, conn, KindEntra, snap, now.Add(time.Hour), false); rep.Held {
		t.Fatalf("second entra sync held: %+v", rep)
	}
	other := snap
	other.TenantID = "99999999-2222-3333-4444-555555555555"
	other.Users = []addon.DirectoryUser{{ExternalID: "e-x", Username: "xia"}}
	if rep := applyKindAt(t, conn, KindEntra, other, now.Add(2*time.Hour), false); !rep.Held || !slices.Contains(rep.HeldFor, addon.HoldFirst) {
		t.Fatalf("a read of another tenant: %+v", rep)
	}
	// LDAP, on a fresh base: never a first sync.
	conn2 := openDB(t)
	if rep := applyKindAt(t, conn2, KindLDAP, addon.Snapshot{Users: []addon.DirectoryUser{{ExternalID: "g-a", Username: "ana"}}}, now, false); rep.Held {
		t.Fatalf("ldap held: %+v", rep)
	}
}
