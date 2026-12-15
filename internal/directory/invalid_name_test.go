package directory

import (
	"slices"
	"testing"
	"time"

	"github.com/quelquun667/orrby/internal/addon"
)

// #329 (composants-2, low 2): one name Orrby refuses ("2nd-line" starts
// with a digit) held every sync, so departures kept their sessions and
// tokens and a demoted administrator stayed one. Such a name is now left
// out and listed "To link"; the rest of the sync applies, and the brake on
// new administrators stays.
func TestPlanSyncListsARefusedNameAndAppliesTheRest(t *testing.T) {
	accounts := []Account{
		{ID: 1, Username: "admin", Source: SourceLocal, IsAdmin: true, HasPassword: true},
		{ID: 2, Username: "lea", Source: SourceLDAP, Kind: KindLDAP, ExternalID: "g-lea"},
		{ID: 3, Username: "max", Source: SourceLDAP, Kind: KindLDAP, ExternalID: "g-max", IsAdmin: true},
		{ID: 4, Username: "zoe", Source: SourceLDAP, Kind: KindLDAP, ExternalID: "g-zoe"},
	}
	for _, bad := range []string{"2nd-line", "jo", "josé.martin", "a-name-that-is-longer-than-32-chars"} {
		snap := addon.Snapshot{AdminGroupSet: true, Users: []addon.DirectoryUser{
			{ExternalID: "g-lea", Username: "lea", Disabled: true},
			{ExternalID: "g-max", Username: "max"},
			{ExternalID: "g-zoe", Username: "zoe"},
			{ExternalID: "g-new", Username: bad},
		}}
		p := PlanSync(KindLDAP, snap, accounts, nil, nil)
		if held := HoldReasons(p, 3, 0, false); len(held) != 0 {
			t.Errorf("%q: the sync is held for %v", bad, held)
		}
		if p.Rejected != 0 || len(p.Create) != 0 {
			t.Errorf("%q: Rejected = %d, Create = %+v", bad, p.Rejected, p.Create)
		}
		if !slices.Equal(p.Disable, []int64{2}) || !slices.Equal(p.RevokeAdmin, []int64{3}) {
			t.Errorf("%q: Disable = %v, RevokeAdmin = %v, want [2] and [3]", bad, p.Disable, p.RevokeAdmin)
		}
		if len(p.Conflicts) != 1 || p.Conflicts[0].ExternalID != "g-new" || p.Conflicts[0].LocalID != 0 {
			t.Errorf("%q: Conflicts = %+v, want g-new To link without a local account", bad, p.Conflicts)
		}
	}
}

// An account Orrby has, renamed in the directory to a name Orrby refuses:
// it keeps its name and is listed, never taken for gone (disabled).
func TestPlanSyncRenamedToARefusedNameKeepsItsName(t *testing.T) {
	accounts := []Account{{ID: 2, Username: "lea", Source: SourceLDAP, Kind: KindLDAP, ExternalID: "g-lea"}}
	p := PlanSync(KindLDAP, addon.Snapshot{Users: []addon.DirectoryUser{{ExternalID: "g-lea", Username: "2lea"}}}, accounts, nil, nil)
	if len(p.Disable)+len(p.Missing)+p.Rejected != 0 || len(HoldReasons(p, 1, 0, false)) != 0 {
		t.Fatalf("lea renamed to 2lea: %+v", p)
	}
	if len(p.Update) != 1 || p.Update[0].Username != "lea" || len(p.Conflicts) != 1 || p.Conflicts[0].WantedName != "2lea" {
		t.Errorf("lea renamed to 2lea: Update = %+v, Conflicts = %+v", p.Update, p.Conflicts)
	}
}

// #329: a departure (disabled in the directory) renamed to a name Orrby
// refuses is still disabled, so its sessions and tokens close on Apply.
func TestPlanSyncDisablesADepartureRenamedToARefusedName(t *testing.T) {
	accounts := []Account{{ID: 2, Username: "lea", Source: SourceLDAP, Kind: KindLDAP, ExternalID: "g-lea"}}
	for _, bad := range []string{"2nd-line", "josé.martin"} {
		snap := addon.Snapshot{Users: []addon.DirectoryUser{{ExternalID: "g-lea", Username: bad, Disabled: true}}}
		p := PlanSync(KindLDAP, snap, accounts, nil, nil)
		if !slices.Equal(p.Disable, []int64{2}) {
			t.Errorf("%q: Disable = %v, want [2]", bad, p.Disable)
		}
		if len(p.Update) != 1 || p.Update[0].Username != "lea" || len(p.Conflicts) != 1 || p.Conflicts[0].WantedName != bad {
			t.Errorf("%q: Update = %+v, Conflicts = %+v, want the old name kept and the new one listed", bad, p.Update, p.Conflicts)
		}
	}
}

// #329: an administrator removed from the directory's admin group and
// renamed to a name Orrby refuses still loses the role.
func TestPlanSyncRevokesAnAdminRenamedToARefusedName(t *testing.T) {
	accounts := []Account{{ID: 3, Username: "max", Source: SourceLDAP, Kind: KindLDAP, ExternalID: "g-max", IsAdmin: true}}
	for _, bad := range []string{"2nd-line", "josé.martin"} {
		snap := addon.Snapshot{AdminGroupSet: true, Users: []addon.DirectoryUser{{ExternalID: "g-max", Username: bad}}}
		p := PlanSync(KindLDAP, snap, accounts, nil, nil)
		if !slices.Equal(p.RevokeAdmin, []int64{3}) {
			t.Errorf("%q: RevokeAdmin = %v, want [3]", bad, p.RevokeAdmin)
		}
		if len(p.Update) != 1 || p.Update[0].Admin {
			t.Errorf("%q: Update = %+v, want the role removed", bad, p.Update)
		}
	}
}

// What still holds: an entry without an id, an id listed twice, a name that
// cannot even be listed (a control character), and more than one new
// administrator.
func TestPlanSyncStillHoldsBadIDsAndAdmins(t *testing.T) {
	for name, users := range map[string][]addon.DirectoryUser{
		"no id":      {{ExternalID: "", Username: "lou"}, {ExternalID: "g-1", Username: "kim"}},
		"id twice":   {{ExternalID: "g-1", Username: "lou"}, {ExternalID: "g-1", Username: "kim"}},
		"NUL in it":  {{ExternalID: "g-1", Username: "lou\x00"}, {ExternalID: "g-2", Username: "kim"}},
		"empty name": {{ExternalID: "g-1", Username: " "}, {ExternalID: "g-2", Username: "kim"}},
	} {
		if held := HoldReasons(PlanSync(KindLDAP, addon.Snapshot{Users: users}, nil, nil, nil), 0, 0, false); !slices.Contains(held, addon.HoldInvalid) {
			t.Errorf("%s: held for %v, want invalid", name, held)
		}
	}
	snap := addon.Snapshot{AdminGroupSet: true, Users: []addon.DirectoryUser{
		{ExternalID: "g-1", Username: "lou", Admin: true}, {ExternalID: "g-2", Username: "kim", Admin: true},
		{ExternalID: "g-3", Username: "3rd", Admin: true},
	}}
	if held := HoldReasons(PlanSync(KindLDAP, snap, nil, nil, nil), 0, 0, false); !slices.Equal(held, []string{addon.HoldAdmins}) {
		t.Errorf("two new administrators and a refused name: held for %v, want [admins]", held)
	}
}

// End to end in a database: the departure is disabled, its sessions cut,
// and the refused name is written "To link".
func TestApplyWithARefusedNameDisablesDepartures(t *testing.T) {
	conn := openDB(t)
	now := time.Unix(1_800_000_000, 0)
	us := someUsers(20)
	applyTx(t, conn, addon.Snapshot{Users: us}, now)
	rep := applyTx(t, conn, addon.Snapshot{Users: append(us[1:], addon.DirectoryUser{ExternalID: "e-bad", Username: "2nd-line"})},
		now.Add(time.Hour))
	if rep.Held || rep.Disabled != 1 || rep.Conflicts != 1 {
		t.Fatalf("one departure and one refused name: %+v", rep)
	}
	if n := countRows(t, conn, `SELECT count(*) FROM users WHERE external_id = 'e0' AND disabled = 1`); n != 1 {
		t.Error("the departure is not disabled")
	}
	if n := countRows(t, conn, `SELECT count(*) FROM directory_conflicts WHERE external_id = 'e-bad' AND wanted_name = '2nd-line' AND local_id IS NULL`); n != 1 {
		t.Error("the refused name is not listed To link")
	}
}
