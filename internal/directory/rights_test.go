package directory

import (
	"slices"
	"testing"

	"github.com/quelquun667/orrby/internal/access"
	"github.com/quelquun667/orrby/internal/addon"
)

func TestMatchFolders(t *testing.T) {
	folders := []SpaceFolder{
		{ID: "a", Name: "Accounting"},
		{ID: "b", ParentID: "a", Name: "Archive"},
		{ID: "c", Name: "Projects"},
		{ID: "d", Name: "projects"},
		{ID: "e", ParentID: "c", Name: "Plans"},
	}
	found, missing := MatchFolders(folders, []string{
		"", "Accounting", "accounting/ARCHIVE", "PROJECTS", "Projects/plans", "projects", "Gone", "Accounting/Gone",
	})
	want := map[string]string{
		"": "", "Accounting": "a", "accounting/ARCHIVE": "b", "Projects/plans": "e", "projects": "d",
	}
	if len(found) != len(want) {
		t.Errorf("found %v, want %v", found, want)
	}
	for p, id := range want {
		if got, ok := found[p]; !ok || got != id {
			t.Errorf("%q: %q, %v; want %q", p, got, ok, id)
		}
	}
	// "PROJECTS" matches two folders without case: neither is taken.
	if !slices.Equal(missing, []string{"PROJECTS", "Gone", "Accounting/Gone"}) {
		t.Errorf("missing %v", missing)
	}
}

func TestImportedEntriesNeverAbove(t *testing.T) {
	alex := addon.Principal{Kind: "user", ID: 4}
	staff := addon.Principal{Kind: "group", ID: 1}
	got, ok := ImportedEntries([]addon.RightsEntry{
		{Principal: alex, Level: access.Full},
		{Principal: staff, Level: access.Write},
		{Principal: alex, Level: access.Read},
		{Principal: staff, Level: access.Full},
	})
	want := []access.Entry{{Type: access.User, ID: 4, Level: access.Read}, {Type: access.Group, ID: 1, Level: access.Write}}
	if !ok || !slices.Equal(got, want) {
		t.Errorf("got %v, %v; want %v", got, ok, want)
	}
	for name, e := range map[string]addon.RightsEntry{
		"none":       {Principal: alex, Level: access.None},
		"above full": {Principal: alex, Level: access.Full + 1},
		"a robot":    {Principal: addon.Principal{Kind: "robot", ID: 1}, Level: access.Read},
		"id zero":    {Principal: addon.Principal{Kind: "user"}, Level: access.Read},
		"below none": {Principal: alex, Level: -1},
	} {
		if _, ok := ImportedEntries([]addon.RightsEntry{e}); ok {
			t.Errorf("%s accepted", name)
		}
	}
}

func TestFingerprint(t *testing.T) {
	st := RightsState{
		Folders: []StateFolder{{ID: "a", Name: "A", Inherit: true}, {ID: "b", ParentID: "a", Name: "B"}},
		Entries: []StateEntry{{NodeID: "a", Kind: "user", ID: 4, Level: "read"}, {Kind: "group", ID: 1, Level: "write"}},
	}
	imp := []addon.RightsFolder{{Path: "A", Entries: []addon.RightsEntry{{Principal: addon.Principal{Kind: "user", ID: 4}, Level: access.Read}}}}
	fp := Fingerprint(7, st, imp, false)
	swapped := RightsState{
		Folders: []StateFolder{st.Folders[1], st.Folders[0]},
		Entries: []StateEntry{st.Entries[1], st.Entries[0]},
	}
	if Fingerprint(7, swapped, imp, false) != fp {
		t.Error("the order of the rows changed the fingerprint")
	}
	for name, f := range map[string]func() string{
		"space": func() string { return Fingerprint(8, st, imp, false) },
		"level": func() string {
			return Fingerprint(7, RightsState{Folders: st.Folders,
				Entries: []StateEntry{st.Entries[0], {Kind: "group", ID: 1, Level: "full"}}}, imp, false)
		},
		"inherit": func() string {
			return Fingerprint(7, RightsState{Entries: st.Entries,
				Folders: []StateFolder{st.Folders[0], {ID: "b", ParentID: "a", Name: "B", Inherit: true}}}, imp, false)
		},
		"import": func() string {
			return Fingerprint(7, st, []addon.RightsFolder{{Path: "A", CutInheritance: true, Entries: imp[0].Entries}}, false)
		},
		"replace root": func() string { return Fingerprint(7, st, imp, true) },
	} {
		if f() == fp {
			t.Errorf("a change of %s kept the fingerprint", name)
		}
	}
}
