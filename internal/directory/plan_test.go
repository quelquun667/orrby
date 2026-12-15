package directory

import (
	"errors"
	"fmt"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"github.com/quelquun667/orrby/internal/addon"
)

func dirUser(ext, name string) addon.DirectoryUser {
	return addon.DirectoryUser{ExternalID: ext, Username: name}
}

func ldapAccount(id int64, ext, name string) Account {
	return Account{ID: id, Username: name, Source: SourceLDAP, Kind: KindLDAP, ExternalID: ext}
}

func TestPlanSyncCreatesUpdatesAndNeverTouchesLocal(t *testing.T) {
	accounts := []Account{
		{ID: 1, Username: "alex", Source: SourceLocal, IsAdmin: true, HasPassword: true},
		ldapAccount(2, "g-2", "sam"),
		{ID: 3, Username: "kim", Source: SourceOIDC, ExternalID: "x"},
	}
	snap := addon.Snapshot{Users: []addon.DirectoryUser{
		dirUser("g-2", "Sam"), dirUser("g-4", "Lou"), dirUser("g-5", "alex"), dirUser("g-6", "KIM"),
	}}
	p := PlanSync(KindLDAP, snap, accounts, nil, nil)
	if len(p.Create) != 1 || p.Create[0].Username != "lou" {
		t.Errorf("Create = %+v, want lou alone", p.Create)
	}
	if len(p.Update) != 1 || p.Update[0].ID != 2 || p.Update[0].Username != "sam" {
		t.Errorf("Update = %+v, want account 2 as sam", p.Update)
	}
	// Same name as the local alex and the SSO kim: conflicts, never merged.
	if len(p.Conflicts) != 2 || p.Conflicts[0].LocalID != 1 || p.Conflicts[1].LocalID != 3 {
		t.Errorf("Conflicts = %+v, want alex (1) and kim (3)", p.Conflicts)
	}
	if len(p.Disable)+len(p.Missing)+len(p.Reenable) != 0 {
		t.Errorf("nothing to disable: %+v", p)
	}
}

func TestPlanSyncDisablesMissingAndDisabled(t *testing.T) {
	accounts := []Account{
		ldapAccount(2, "g-2", "sam"),
		ldapAccount(3, "g-3", "lou"),
		{ID: 4, Username: "kim", Source: SourceLDAP, Kind: KindLDAP, ExternalID: "g-4", Disabled: true, DisabledBy: ByDirectory},
		{ID: 5, Username: "max", Source: SourceLDAP, Kind: KindLDAP, ExternalID: "g-5", Disabled: true, DisabledBy: ByAdmin},
		{ID: 6, Username: "noa", Source: SourceLDAP, Kind: KindLDAP, ExternalID: "g-6", Disabled: true},
		{ID: 7, Username: "old", Source: SourceLocal, HasPassword: true},
	}
	sam := dirUser("g-2", "sam")
	sam.Disabled = true
	snap := addon.Snapshot{Users: []addon.DirectoryUser{sam, dirUser("g-4", "kim"), dirUser("g-5", "max"), dirUser("g-6", "noa")}}
	p := PlanSync(KindLDAP, snap, accounts, nil, nil)
	if fmt.Sprint(p.Disable) != "[2 3]" {
		t.Errorf("Disable = %v, want [2 3] (disabled in the directory, gone from it)", p.Disable)
	}
	if fmt.Sprint(p.Missing) != "[3]" {
		t.Errorf("Missing = %v, want [3]", p.Missing)
	}
	// Only what the directory disabled comes back; an admin's choice (or
	// one from before 0.7, NULL) stays.
	if fmt.Sprint(p.Reenable) != "[4]" {
		t.Errorf("Reenable = %v, want [4]", p.Reenable)
	}
}

func TestPlanSyncRenameToATakenNameKeepsTheOldOne(t *testing.T) {
	accounts := []Account{ldapAccount(2, "g-2", "sam"), {ID: 1, Username: "alex", Source: SourceLocal}}
	p := PlanSync(KindLDAP, addon.Snapshot{Users: []addon.DirectoryUser{dirUser("g-2", "alex")}}, accounts, nil, nil)
	if len(p.Update) != 1 || p.Update[0].Username != "sam" {
		t.Errorf("Update = %+v, want the old name sam", p.Update)
	}
	if len(p.Conflicts) != 1 || p.Conflicts[0].WantedName != "alex" || p.Conflicts[0].LocalID != 1 {
		t.Errorf("Conflicts = %+v", p.Conflicts)
	}
	p = PlanSync(KindLDAP, addon.Snapshot{Users: []addon.DirectoryUser{dirUser("g-2", "samuel")}}, accounts, nil, nil)
	if p.Update[0].Username != "samuel" || len(p.Conflicts) != 0 {
		t.Errorf("a free new name is taken: %+v", p)
	}
}

func TestPlanSyncRejectsBadEntries(t *testing.T) {
	snap := addon.Snapshot{Users: []addon.DirectoryUser{
		dirUser("", "lou"),                                   // no id
		dirUser("g-1", "*)(uid=*"),                           // not a username: To link (#329)
		dirUser("g-2", "lou\x00"),                            // NUL
		dirUser("g-3", "lou"),                                // ok
		dirUser("g-3", "lou2"),                               // same id twice
		dirUser("g-4", "LOU"),                                // same name as g-3: a conflict
		{ExternalID: "g-5", Username: "max", Disabled: true}, // never created disabled
	}}
	p := PlanSync(KindLDAP, snap, nil, nil, map[string]bool{})
	if p.Rejected != 3 {
		t.Errorf("Rejected = %d, want 3", p.Rejected)
	}
	if len(p.Create) != 1 || len(p.Conflicts) != 2 {
		t.Errorf("Create = %+v, Conflicts = %+v", p.Create, p.Conflicts)
	}
	long := dirUser("g-9", "kim")
	long.DisplayName = string(make([]byte, 300))
	long.SID = "not-a-sid"
	p = PlanSync(KindLDAP, addon.Snapshot{Users: []addon.DirectoryUser{long}}, nil, nil, nil)
	if p.Create[0].DisplayName != "" || p.Create[0].SID != "" {
		t.Errorf("unbounded fields kept: %+v", p.Create[0])
	}
}

func TestPlanSyncIgnoredConflict(t *testing.T) {
	accounts := []Account{{ID: 1, Username: "alex", Source: SourceLocal}}
	p := PlanSync(KindLDAP, addon.Snapshot{Users: []addon.DirectoryUser{dirUser("g-1", "alex")}}, accounts, nil, map[string]bool{"g-1": true})
	if len(p.Conflicts)+len(p.Create) != 0 {
		t.Errorf("an ignored entry is left alone: %+v", p)
	}
}

func TestPlanGroups(t *testing.T) {
	groups := []Group{{ID: 1, Name: "Sales", Source: SourceLocal}, {ID: 2, Name: "IT", Source: SourceLDAP, Kind: KindLDAP, ExternalID: "gg-2"},
		{ID: 3, Name: "Old", Source: SourceLDAP, Kind: KindLDAP, ExternalID: "gg-3"}}
	snap := addon.Snapshot{Users: []addon.DirectoryUser{dirUser("u", "lou")}, Groups: []addon.DirectoryGroup{
		{ExternalID: "gg-1", Name: "sales"}, {ExternalID: "gg-2", Name: "IT staff"}, {ExternalID: "gg-4", Name: "HR"},
	}}
	p := PlanSync(KindLDAP, snap, nil, groups, nil)
	if len(p.GroupCreate) != 1 || p.GroupCreate[0].Name != "HR" {
		t.Errorf("GroupCreate = %+v", p.GroupCreate)
	}
	if len(p.GroupUpdate) != 1 || p.GroupUpdate[0].Name != "IT staff" {
		t.Errorf("GroupUpdate = %+v", p.GroupUpdate)
	}
	if len(p.Conflicts) != 1 || p.Conflicts[0].Kind != "group" || p.Conflicts[0].LocalID != 1 {
		t.Errorf("Conflicts = %+v", p.Conflicts)
	}
	if fmt.Sprint(p.GroupMissing) != "[3]" {
		t.Errorf("GroupMissing = %v", p.GroupMissing)
	}
}

// The brake (owner's decisions, 2026-11-26): at least 2 accounts and over
// 10 % of the directory's, over 24 hours; an empty or invalid snapshot; more
// than one new administrator. The force is the core's route's only.
func TestHoldReasons(t *testing.T) {
	// first (the Entra ID addon's first sync) comes last, whatever the
	// others say.
	for _, c := range []struct {
		p     SyncPlan
		en    int
		first bool
		want  []string
	}{
		{SyncPlan{Valid: 5}, 0, false, nil},
		{SyncPlan{Valid: 5}, 0, true, []string{addon.HoldFirst}},
		{SyncPlan{}, 0, true, []string{addon.HoldEmpty, addon.HoldFirst}},
		{SyncPlan{Disable: []int64{1, 2, 3}, Valid: 5, Rejected: 1, GrantAdmin: []int64{4, 5}}, 10, true,
			[]string{addon.HoldDisable, addon.HoldInvalid, addon.HoldAdmins, addon.HoldFirst}},
		{SyncPlan{Disable: []int64{1, 2, 3}, Valid: 5}, 10, false, []string{addon.HoldDisable}},
	} {
		if got := HoldReasons(c.p, c.en, 0, c.first); !slices.Equal(got, c.want) {
			t.Errorf("HoldReasons(%+v, first %v) = %v, want %v", c.p, c.first, got, c.want)
		}
	}
	ids := func(n int) []int64 {
		out := make([]int64, n)
		for i := range out {
			out[i] = int64(i + 1)
		}
		return out
	}
	plan := func(disable, valid int) SyncPlan { return SyncPlan{Disable: ids(disable), Valid: valid} }
	cases := []struct {
		name            string
		p               SyncPlan
		enabled, recent int
		want            []string
	}{
		{"an empty snapshot", plan(0, 0), 10, 0, []string{addon.HoldEmpty}},
		{"1 out of 4: under the minimum", plan(1, 3), 4, 0, nil},
		{"2 out of 4", plan(2, 2), 4, 0, []string{addon.HoldDisable}},
		{"4 out of 4, one invalid entry", SyncPlan{Disable: ids(4), Rejected: 1}, 4, 0,
			[]string{addon.HoldDisable, addon.HoldEmpty, addon.HoldInvalid}},
		{"5 out of 50: 10 %, not more", plan(5, 45), 50, 0, nil},
		{"5 out of 49: over 10 %", plan(5, 44), 49, 0, []string{addon.HoldDisable}},
		{"4 now after 4 within 24 h, out of 50", plan(4, 42), 46, 4, []string{addon.HoldDisable}},
		{"40 within 24 h, none now", plan(0, 10), 10, 40, nil},
		{"37 out of 400", plan(37, 363), 400, 0, nil},
		{"41 out of 400", plan(41, 359), 400, 0, []string{addon.HoldDisable}},
		{"3 taken out of a gone group, out of 20",
			SyncPlan{Valid: 20, MembersOut: []Membership{{1, 1}, {1, 2}, {2, 2}, {2, 3}}}, 20, 0, []string{addon.HoldDisable}},
		{"1 taken out of a gone group, and disabled", SyncPlan{Valid: 20, Disable: []int64{1},
			MembersOut: []Membership{{1, 1}}}, 20, 0, nil},
		{"one new administrator", SyncPlan{Valid: 5, GrantAdmin: []int64{1}}, 5, 0, nil},
		{"two new administrators", SyncPlan{Valid: 5, GrantAdmin: []int64{1},
			Create: []addon.DirectoryUser{{Admin: true}}}, 5, 0, []string{addon.HoldAdmins}},
	}
	for _, c := range cases {
		if got := HoldReasons(c.p, c.enabled, c.recent, false); !slices.Equal(got, c.want) {
			t.Errorf("%s: HoldReasons = %v, want %v", c.name, got, c.want)
		}
	}
}

func TestKeepsRescueAdmin(t *testing.T) {
	rescue := Account{ID: 1, Source: SourceLocal, IsAdmin: true, HasPassword: true}
	demoted, disabled, linked, nopass := rescue, rescue, rescue, rescue
	demoted.IsAdmin = false
	disabled.Disabled = true
	linked.Source = SourceLDAP
	nopass.HasPassword = false
	for name, after := range map[string]*Account{"deleted": nil, "demoted": &demoted, "disabled": &disabled,
		"linked": &linked, "without a password": &nopass} {
		if KeepsRescueAdmin(1, rescue, after) {
			t.Errorf("the last rescue admin %s: kept", name)
		}
		if !KeepsRescueAdmin(2, rescue, after) {
			t.Errorf("one of two rescue admins %s: refused", name)
		}
	}
	other := Account{ID: 2, Source: SourceLDAP, IsAdmin: true}
	if !KeepsRescueAdmin(1, other, nil) {
		t.Error("a directory admin is never a rescue admin")
	}
	renamed := rescue
	renamed.Username = "x"
	if !KeepsRescueAdmin(1, rescue, &renamed) {
		t.Error("a change that keeps it a rescue admin is refused")
	}
}

func TestLoginRoute(t *testing.T) {
	// The kind of directory (owner's decision, 2026-12-15): an Entra ID
	// account never goes to a directory's password check.
	for _, c := range []struct {
		exists       bool
		source, kind string
		directory    bool
		want         Route
	}{
		{false, "", "", true, RouteDirectory},
		{false, "", "", false, RouteLocal},
		{true, SourceLocal, KindLDAP, true, RouteLocal},
		{true, SourceLDAP, KindLDAP, true, RouteDirectory},
		{true, SourceLDAP, KindLDAP, false, RouteNoPassword},
		{true, SourceLDAP, KindEntra, true, RouteNoPassword},
		{true, SourceLDAP, KindEntra, false, RouteNoPassword},
		{true, SourceOIDC, KindLDAP, true, RouteNoPassword},
	} {
		if got := LoginRoute(c.exists, c.source, c.kind, c.directory); got != c.want {
			t.Errorf("LoginRoute(%v, %q, %q, %v) = %v, want %v", c.exists, c.source, c.kind, c.directory, got, c.want)
		}
	}
	cases := []struct {
		exists    bool
		source    string
		directory bool
		want      Route
	}{
		{false, "", false, RouteLocal},
		{false, "", true, RouteDirectory},
		{true, SourceLocal, true, RouteLocal},
		{true, SourceLDAP, true, RouteDirectory},
		{true, SourceLDAP, false, RouteNoPassword},
		{true, SourceOIDC, true, RouteNoPassword},
		{true, SourceOIDC, false, RouteNoPassword},
	}
	for _, c := range cases {
		if got := LoginRoute(c.exists, c.source, KindLDAP, c.directory); got != c.want {
			t.Errorf("LoginRoute(%v, %q, %v) = %v, want %v", c.exists, c.source, c.directory, got, c.want)
		}
	}
}

func TestVerifyOutcome(t *testing.T) {
	cases := map[addon.VerifyStatus]Outcome{
		addon.VerifyOK: OutcomeOK, addon.VerifyWrong: OutcomeWrong, addon.VerifyLocked: OutcomeWrong,
		addon.VerifyExpired: OutcomeWrong, addon.VerifyMustChange: OutcomeWrong, "made-up": OutcomeWrong,
		addon.VerifyUnavailable: OutcomeUnavailable, addon.VerifyBusy: OutcomeBusy,
	}
	for st, want := range cases {
		if got := VerifyOutcome(addon.VerifyResult{Status: st}, nil); got != want {
			t.Errorf("%s: %v, want %v", st, got, want)
		}
	}
	if got := VerifyOutcome(addon.VerifyResult{Status: addon.VerifyOK}, errors.New("boom")); got != OutcomeUnavailable {
		t.Errorf("an error with ok: %v, want unavailable", got)
	}
}

func TestOnTheFly(t *testing.T) {
	u := dirUser("g-1", "lou")
	if !OnTheFly(addon.VerifyResult{Status: addon.VerifyOK, User: &u, Member: true}, false) {
		t.Error("a member with a free name is not created")
	}
	if OnTheFly(addon.VerifyResult{Status: addon.VerifyOK, User: &u, Member: false}, false) {
		t.Error("a non-member is created")
	}
	if OnTheFly(addon.VerifyResult{Status: addon.VerifyOK, User: &u, Member: true}, true) {
		t.Error("a taken name is created")
	}
}

func TestSafeReturn(t *testing.T) {
	for in, want := range map[string]string{
		"/files/a?x=1": "/files/a?x=1", "": "/", "files": "/", "//evil.example": "/", "/\\evil": "/",
		"/%2F%2Fevil": "/", "/%5Cevil": "/", "https://evil.example/": "/", "/a\nb": "/", "/%0a": "/",
	} {
		if got := SafeReturn(in); got != want {
			t.Errorf("SafeReturn(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestDecideSSO(t *testing.T) {
	id := addon.Identity{Issuer: "https://idp.example", Subject: "s", Username: "lou", Allowed: true}
	if DecideSSO(id, nil, false, EntraGate{}) != SSOCreate || DecideSSO(id, nil, true, EntraGate{}) != SSOConflict {
		t.Error("create or conflict")
	}
	if DecideSSO(id, &Account{ID: 2}, true, EntraGate{}) != SSOSignIn {
		t.Error("a linked identity signs in whatever its name")
	}
	if DecideSSO(id, &Account{ID: 2, Disabled: true}, false, EntraGate{}) != SSORefuse {
		t.Error("a disabled account signs in")
	}
	denied := id
	denied.Allowed = false
	if DecideSSO(denied, &Account{ID: 2}, false, EntraGate{}) != SSORefuse {
		t.Error("outside the access group signs in")
	}
	bad := id
	bad.Username = "../x"
	if DecideSSO(bad, nil, false, EntraGate{}) != SSORefuse {
		t.Error("a bad name is created")
	}
	if ProviderDidMFA(false, []string{"mfa"}) || !ProviderDidMFA(true, []string{"pwd", "mfa"}) || ProviderDidMFA(true, []string{"pwd"}) {
		t.Error("ProviderDidMFA")
	}
}

func TestPendingStore(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	s := NewPendingStore(func() time.Time { return now })
	id, err := s.Put("k", "k", Pending{State: "st", Nonce: "n"})
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := s.Take(id, "wrong"); ok {
		t.Error("a wrong state is taken")
	}
	if _, ok := s.Take(id, "st"); ok {
		t.Error("an entry is read twice (the wrong state used it up)")
	}
	id, _ = s.Put("k", "k", Pending{State: "st"})
	if _, ok := s.Take(id, "st"); !ok {
		t.Error("the right state is refused")
	}
	if _, ok := s.Take(id, "st"); ok {
		t.Error("a state is used twice")
	}
	id, _ = s.Put("k", "k", Pending{State: "st"})
	now = now.Add(PendingTTL)
	if _, ok := s.Take(id, "st"); ok {
		t.Error("an expired entry is taken")
	}
}

func TestPendingStoreIsBounded(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	s := NewPendingStore(func() time.Time { return now })
	for range PendingMax {
		if _, err := s.Put(nextKey(), nextKey(), Pending{State: "x"}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.Put(nextKey(), nextKey(), Pending{State: "x"}); err != nil || s.Len() != PendingMax {
		t.Errorf("a full table: %v, %d entries, want the new one kept and %d", err, s.Len(), PendingMax)
	}
	now = now.Add(PendingTTL)
	if _, err := s.Put(nextKey(), nextKey(), Pending{State: "x"}); err != nil || s.Len() != 1 {
		t.Errorf("expired entries are not purged: %v, %d left", err, s.Len())
	}
}

// A full table drops the expired sign-ins, and only them, before it
// refuses: the ones still in flight end normally.
func TestPendingStoreFullDropsOnlyExpired(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	s := NewPendingStore(func() time.Time { return now })
	for range PendingMax / 2 {
		if _, err := s.Put(nextKey(), nextKey(), Pending{State: "old"}); err != nil {
			t.Fatal(err)
		}
	}
	now = now.Add(PendingTTL / 2)
	live, err := s.Put(nextKey(), nextKey(), Pending{State: "live"})
	if err != nil {
		t.Fatal(err)
	}
	for range PendingMax/2 - 1 {
		if _, err := s.Put(nextKey(), nextKey(), Pending{State: "new"}); err != nil {
			t.Fatal(err)
		}
	}
	now = now.Add(PendingTTL / 2) // the first half has just expired
	if _, err := s.Put(nextKey(), nextKey(), Pending{State: "x"}); err != nil || s.Len() != PendingMax/2+1 {
		t.Fatalf("full table with half expired: %v, %d entries, want %d", err, s.Len(), PendingMax/2+1)
	}
	if p, ok := s.Take(live, "live"); !ok || p.State != "live" {
		t.Error("a sign-in in flight was dropped")
	}
}

var pendingKeys atomic.Int64

// nextKey is a new address key: the entries of a loop never reach
// PendingPerKey.
func nextKey() string { return fmt.Sprint("k", pendingKeys.Add(1)) }

// F8: a full table drops its oldest sign-in in flight, never refuses the
// new one: a flood cannot lock everyone out of the SSO.
func TestPendingStoreFullDropsTheOldest(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	s := NewPendingStore(func() time.Time { return now })
	oldest, err := s.Put(nextKey(), nextKey(), Pending{State: "oldest"})
	if err != nil {
		t.Fatal(err)
	}
	now = now.Add(time.Second)
	second, _ := s.Put(nextKey(), nextKey(), Pending{State: "second"})
	for range PendingMax - 2 {
		if _, err := s.Put(nextKey(), nextKey(), Pending{State: "x"}); err != nil {
			t.Fatal(err)
		}
	}
	fresh, err := s.Put(nextKey(), nextKey(), Pending{State: "fresh"})
	if err != nil || s.Len() != PendingMax {
		t.Fatalf("full table: %v, %d entries", err, s.Len())
	}
	if _, ok := s.Take(oldest, "oldest"); ok {
		t.Error("the oldest sign-in was kept past PendingMax")
	}
	if _, ok := s.Take(second, "second"); !ok {
		t.Error("more than the oldest was dropped")
	}
	if _, ok := s.Take(fresh, "fresh"); !ok {
		t.Error("the new sign-in was not kept")
	}
}

// F8: one address keeps at most PendingPerKey sign-ins in flight; past
// it, its own oldest goes, and the other addresses keep theirs.
func TestPendingStorePerKey(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	s := NewPendingStore(func() time.Time { return now })
	other, _ := s.Put("2001:db8:1::/64", "2001:db8:1::/64", Pending{State: "other"})
	ids := make([]string, 0, PendingPerKey+1)
	for range PendingPerKey + 1 {
		id, err := s.Put("2001:db8:2::/64", "2001:db8:2::/64", Pending{State: "flood"})
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, id)
	}
	if s.Len() != PendingPerKey+1 {
		t.Errorf("%d entries, want %d for the flooding address and 1 for the other", s.Len(), PendingPerKey+1)
	}
	if _, ok := s.Take(ids[0], "flood"); ok {
		t.Error("an address kept more than PendingPerKey sign-ins")
	}
	if _, ok := s.Take(ids[1], "flood"); !ok {
		t.Error("more than the address's oldest was dropped")
	}
	if _, ok := s.Take(other, "other"); !ok {
		t.Error("another address lost its sign-in")
	}
}

// One network (an IPv6 host's /48) keeps at most PendingPerNet sign-ins in
// flight, whichever of its addresses it uses: flooding the table from it
// ends only its own (security review #329).
func TestPendingStorePerNet(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	s := NewPendingStore(func() time.Time { return now })
	other, _ := s.Put("2001:db8:1::/64", "2001:db8:1::/48", Pending{State: "other"})
	first, _ := s.Put("2001:db8:2::/64", "2001:db8:2::/48", Pending{State: "flood"})
	second, _ := s.Put("2001:db8:2::/64", "2001:db8:2::/48", Pending{State: "flood"})
	for i := range PendingMax + PendingPerNet {
		if _, err := s.Put(fmt.Sprintf("2001:db8:2:%x::/64", 1+i/PendingPerKey), "2001:db8:2::/48", Pending{State: "flood"}); err != nil {
			t.Fatal(err)
		}
	}
	if s.Len() != PendingPerNet+1 {
		t.Errorf("%d entries, want %d for the flooding network and 1 for the other", s.Len(), PendingPerNet+1)
	}
	if _, ok := s.Take(other, "other"); !ok {
		t.Error("another network lost its sign-in")
	}
	if _, ok := s.Take(first, "flood"); ok {
		t.Error("a network kept more than PendingPerNet sign-ins")
	}
	// The index of the network follows the drops: its oldest goes first.
	if _, ok := s.Take(second, "flood"); ok {
		t.Error("the network's oldest sign-ins were not the ones dropped")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.byNet) != 1 || len(s.byNet["2001:db8:2::/48"]) != PendingPerNet || len(s.byKey) != PendingPerNet/PendingPerKey {
		t.Errorf("indexes: %d networks, %d ids, %d addresses", len(s.byNet), len(s.byNet["2001:db8:2::/48"]), len(s.byKey))
	}
}
