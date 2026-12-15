package directory

import (
	"testing"

	"github.com/quelquun667/orrby/internal/addon"
)

// A reserved name is tested before "taken" (owner's decision, 2026-11-26):
// the conflict never points at the local account that holds it, so the
// page only offers "Ignore" and the directory's "admin" never becomes
// Orrby's administrator by "Link" or "Rename".
func TestPlanSyncReservedNameWinsOverTaken(t *testing.T) {
	accounts := []Account{
		{ID: 1, Username: "admin", Source: SourceLocal, IsAdmin: true},
		{ID: 2, Username: "bob", Source: SourceLDAP, Kind: KindLDAP, ExternalID: "g-bob"},
	}
	// Renaming: bob becomes "Admin" in the directory.
	p := PlanSync(KindLDAP, addon.Snapshot{Users: []addon.DirectoryUser{{ExternalID: "g-bob", Username: "Admin"}}}, accounts, nil, nil)
	for _, u := range p.Update {
		if u.ID == 2 && u.Username != "bob" {
			t.Errorf("bob renamed to %q", u.Username)
		}
	}
	if len(p.Conflicts) != 1 || p.Conflicts[0].LocalID != 0 || p.Conflicts[0].WantedName != "admin" {
		t.Errorf("rename: conflicts %+v, want one without a local account", p.Conflicts)
	}
	// Creation: a new directory account "admin" while the local one holds it.
	p = PlanSync(KindLDAP, addon.Snapshot{Users: []addon.DirectoryUser{{ExternalID: "g-new", Username: "admin"}}}, accounts, nil, nil)
	if len(p.Create) != 0 || len(p.Conflicts) != 1 || p.Conflicts[0].LocalID != 0 {
		t.Errorf("creation: create %v conflicts %+v", p.Create, p.Conflicts)
	}
	// A name that is only taken still points at its holder.
	accounts = append(accounts, Account{ID: 3, Username: "lou", Source: SourceLocal})
	p = PlanSync(KindLDAP, addon.Snapshot{Users: []addon.DirectoryUser{{ExternalID: "g-lou", Username: "lou"}}}, accounts, nil, nil)
	if len(p.Conflicts) != 1 || p.Conflicts[0].LocalID != 3 {
		t.Errorf("taken: conflicts %+v, want the holder 3", p.Conflicts)
	}
}
