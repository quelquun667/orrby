package directory

import (
	"fmt"
	"slices"
	"testing"

	"github.com/quelquun667/orrby/internal/access"
	"github.com/quelquun667/orrby/internal/addon"
)

// A person's own entry does not lower what a group gives: access.Effective
// takes the highest level of all the entries that match. This is why a
// Deny's cap is checked by PlanRights instead of written as an entry
// (owner's decision 2026-11-26, M1, assumed the opposite).
func TestOwnEntryDoesNotOverrideAGroup(t *testing.T) {
	alex := access.Person{UserID: 3, GroupIDs: []int64{7}}
	chain := access.Chain{{Entries: []access.Entry{
		{Type: access.User, ID: 3, Level: access.Read},
		{Type: access.Group, ID: 7, Level: access.Write},
	}}}
	if got := access.Effective(alex, access.Space{Kind: access.Shared}, chain); got != access.Write {
		t.Fatalf("own read with a group write gives %v: the caps of PlanRights rely on the maximum", got)
	}
}

// space: root (group 1 write: the members), Paie (inherits), Docs.
func planState() RightsState {
	return RightsState{
		Folders: []StateFolder{
			{ID: "paie", Name: "Paie", Inherit: true},
			{ID: "docs", Name: "docs", Inherit: true},
		},
		Entries: []StateEntry{{NodeID: "", Kind: "group", ID: 1, Level: "write"}},
	}
}

func user(id int64, l access.Level) addon.RightsEntry {
	return addon.RightsEntry{Principal: addon.Principal{Kind: "user", ID: id}, Level: l}
}

func group(id int64, l access.Level) addon.RightsEntry {
	return addon.RightsEntry{Principal: addon.Principal{Kind: "group", ID: id}, Level: l}
}

func writeOf(p RightsPlan, path string) *FolderWrite {
	for i := range p.Writes {
		if p.Writes[i].Path == path {
			return &p.Writes[i]
		}
	}
	return nil
}

func TestPlanRightsCaps(t *testing.T) {
	found := map[string]string{"": "", "Paie": "paie"}
	member := map[int64][]int64{3: {7}}
	for _, c := range []struct {
		name   string
		folder addon.RightsFolder
		groups map[int64][]int64
		locked bool
	}{
		{"a person denied reading, member of a group allowed Modify",
			addon.RightsFolder{Path: "Paie", CutInheritance: true, Entries: []addon.RightsEntry{group(7, access.Write)},
				Caps: []addon.RightsEntry{user(3, access.None)}}, member, true},
		{"the same person outside the group",
			addon.RightsFolder{Path: "Paie", CutInheritance: true, Entries: []addon.RightsEntry{group(7, access.Write)},
				Caps: []addon.RightsEntry{user(3, access.None)}}, nil, false},
		{"a person denied writing, the group gives read",
			addon.RightsFolder{Path: "Paie", CutInheritance: true, Entries: []addon.RightsEntry{group(7, access.Read)},
				Caps: []addon.RightsEntry{user(3, access.Read)}}, member, false},
		{"a person denied writing, the group gives write",
			addon.RightsFolder{Path: "Paie", CutInheritance: true, Entries: []addon.RightsEntry{group(7, access.Write)},
				Caps: []addon.RightsEntry{user(3, access.Read)}}, member, true},
		{"a person denied reading reached by the kept space root",
			addon.RightsFolder{Path: "Paie", Caps: []addon.RightsEntry{user(3, access.None)}}, map[int64][]int64{3: {1}}, true},
		{"a person denied reading, inheritance cut from the space root",
			addon.RightsFolder{Path: "Paie", CutInheritance: true, Caps: []addon.RightsEntry{user(3, access.None)}},
			map[int64][]int64{3: {1}}, false},
		{"a group denied", addon.RightsFolder{Path: "Paie", Manual: "deny_group",
			Entries: []addon.RightsEntry{group(7, access.Write)}}, nil, true},
		{"a SID Orrby does not know denied", addon.RightsFolder{Path: "Paie", Manual: "deny_unknown",
			Entries: []addon.RightsEntry{group(7, access.Write)}}, member, true},
	} {
		p := PlanRights(planState(), found, []addon.RightsFolder{{Path: ""}, c.folder}, false, c.groups)
		w := writeOf(p, "Paie")
		if w == nil {
			t.Fatalf("%s: Paie is not written: %+v", c.name, p)
		}
		locked := w.Manual != "" && w.Cut && len(w.Entries) == 0
		if locked != c.locked || (len(p.Manual) == 1) != c.locked {
			t.Errorf("%s: write %+v, manual %+v; want locked %v", c.name, *w, p.Manual, c.locked)
		}
		if p.Blocked() {
			t.Errorf("%s: blocked", c.name)
		}
	}
}

func TestPlanRightsRoot(t *testing.T) {
	found := map[string]string{"": ""}
	// M3: ticked, a root of the share without entry leaves the space root.
	p := PlanRights(planState(), found, []addon.RightsFolder{{Path: ""}}, true, nil)
	if !p.RootEmpty || len(p.Writes) != 0 {
		t.Errorf("an empty root with the box ticked: %+v", p)
	}
	p = PlanRights(planState(), found, []addon.RightsFolder{{Path: "", Entries: []addon.RightsEntry{group(7, access.Read)}}}, true, nil)
	if p.RootEmpty || len(p.Writes) != 1 || p.Writes[0].Node != "" {
		t.Errorf("a root with an entry, ticked: %+v", p)
	}
	p = PlanRights(planState(), found, []addon.RightsFolder{{Path: ""}}, false, nil)
	if p.RootEmpty || len(p.Writes) != 0 {
		t.Errorf("an empty root, not ticked: %+v", p)
	}
	// A Deny at the root cannot be expressed: the space root cannot be
	// locked, so the whole import blocks.
	p = PlanRights(planState(), found, []addon.RightsFolder{{Path: "", Manual: "deny_group"}}, false, nil)
	if !p.RootManual || !p.Blocked() {
		t.Errorf("a group denied at the root: %+v", p)
	}
	p = PlanRights(planState(), found, []addon.RightsFolder{{Path: "", Caps: []addon.RightsEntry{user(3, access.None)}}},
		false, map[int64][]int64{3: {1}})
	if !p.RootManual || !p.Blocked() || len(p.Writes) != 0 {
		t.Errorf("a person denied at the root, member of the space: %+v", p)
	}
}

// F1: "Docs" and "Docſ" (U+017F) name one folder after case folding.
func TestPlanRightsConflicts(t *testing.T) {
	st := planState()
	folders := make([]SpaceFolder, len(st.Folders))
	for i, f := range st.Folders {
		folders[i] = SpaceFolder{ID: f.ID, ParentID: f.ParentID, Name: f.Name}
	}
	paths := []string{"Docs", "Paie", "Docſ"}
	found, _ := MatchFolders(folders, paths)
	in := []addon.RightsFolder{
		{Path: "Docs", Entries: []addon.RightsEntry{group(7, access.Read)}},
		{Path: "Paie"},
		{Path: "Docſ", Entries: []addon.RightsEntry{user(3, access.Full)}},
	}
	p := PlanRights(st, found, in, false, nil)
	if len(p.Conflicts) != 1 || !slices.Equal(p.Conflicts[0], []string{"Docs", "Docſ"}) || !p.Blocked() {
		t.Errorf("conflicts %v, blocked %v", p.Conflicts, p.Blocked())
	}
	p = PlanRights(st, found, in[:2], false, nil)
	if len(p.Conflicts) != 0 || p.Blocked() {
		t.Errorf("one path per folder: %v", p.Conflicts)
	}
	// NFC: a decomposed name finds the composed folder.
	found, missing := MatchFolders([]SpaceFolder{{ID: "e", Name: "été"}}, []string{"été"})
	if found["été"] != "e" || len(missing) != 0 {
		t.Errorf("NFC: found %v missing %v", found, missing)
	}
}

func TestAuditPaths(t *testing.T) {
	var paths []string
	for i := range 203 {
		paths = append(paths, fmt.Sprint("f", i))
	}
	got := AuditPaths(paths)
	if len(got) != MaxAuditPaths+1 || got[MaxAuditPaths] != "… and 3 others" || got[0] != "f0" {
		t.Errorf("%d paths, last %q", len(got), got[len(got)-1])
	}
	if got := AuditPaths(paths[:MaxAuditPaths]); len(got) != MaxAuditPaths {
		t.Errorf("200 paths give %d", len(got))
	}
}

func TestSIDState(t *testing.T) {
	for _, c := range []struct {
		disabled, missing bool
		want              string
	}{{false, false, ""}, {true, false, "disabled"}, {false, true, "missing"}, {true, true, "disabled"}} {
		if got := SIDState(c.disabled, c.missing); got != c.want {
			t.Errorf("SIDState(%v, %v) = %q, want %q", c.disabled, c.missing, got, c.want)
		}
	}
}

// Windows names are case-insensitive and Unicode forms are one: a folder
// written "été" in NFC is found by the NFD "été", and the other way round.
func TestMatchFoldersNFC(t *testing.T) {
	const nfc, nfd = "\u00e9t\u00e9", "e\u0301te\u0301"
	for _, c := range []struct{ name, in, ask string }{
		{"NFC folder, NFD path", nfc, nfd},
		{"NFD folder, NFC path", nfd, nfc},
	} {
		folders := []SpaceFolder{{ID: "f1", Name: c.in}}
		found, missing := MatchFolders(folders, []string{c.ask})
		if found[c.ask] != "f1" || len(missing) != 0 {
			t.Errorf("%s: found %v, missing %v", c.name, found, missing)
		}
	}
}

func TestStateChanges(t *testing.T) {
	st := RightsState{
		Folders: []StateFolder{
			{ID: "a", Name: "a", Inherit: true},
			{ID: "cut", Name: "cut", Inherit: false},
			{ID: "new", Name: "new", Inherit: true},
		},
		Entries: []StateEntry{
			{NodeID: "", Kind: "group", ID: 1, Level: "write"},
			{NodeID: "a", Kind: "user", ID: 3, Level: "read"},
			{NodeID: "a", Kind: "group", ID: 7, Level: "full"},
		},
	}
	same := []access.Entry{{Type: access.Group, ID: 7, Level: access.Full}, {Type: access.User, ID: 3, Level: access.Read}}
	for _, c := range []struct {
		name string
		w    FolderWrite
		want bool
	}{
		{"same entries in another order, same inheritance", FolderWrite{Node: "a", Entries: same}, false},
		{"another level", FolderWrite{Node: "a", Entries: []access.Entry{{Type: access.User, ID: 3, Level: access.Write}, same[0]}}, true},
		{"an entry fewer", FolderWrite{Node: "a", Entries: same[:1]}, true},
		{"an entry more", FolderWrite{Node: "a", Entries: append(slices.Clone(same), access.Entry{Type: access.User, ID: 9, Level: access.Read})}, true},
		{"a user and a group of one id differ", FolderWrite{Node: "a", Entries: []access.Entry{{Type: access.Group, ID: 3, Level: access.Read}, same[0]}}, true},
		{"inheritance cut", FolderWrite{Node: "a", Cut: true, Entries: same}, true},
		{"already cut and locked", FolderWrite{Node: "cut", Cut: true, Manual: "deny_group"}, false},
		{"lock of a folder that inherited", FolderWrite{Node: "new", Cut: true, Manual: "deny_group"}, true},
		{"no entry, still inheriting", FolderWrite{Node: "new"}, false},
		{"root, same", FolderWrite{Node: "", Entries: []access.Entry{{Type: access.Group, ID: 1, Level: access.Write}}}, false},
		{"root, another level", FolderWrite{Node: "", Entries: []access.Entry{{Type: access.Group, ID: 1, Level: access.Read}}}, true},
		{"a folder the state does not hold", FolderWrite{Node: "gone"}, true},
	} {
		if got := st.Changes(c.w); got != c.want {
			t.Errorf("%s: Changes = %v, want %v", c.name, got, c.want)
		}
	}
}
