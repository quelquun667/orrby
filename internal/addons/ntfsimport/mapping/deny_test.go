package mapping

import (
	"slices"
	"strings"
	"testing"

	"github.com/quelquun667/orrby/internal/access"
)

// The Deny rules after the security review (owner's decisions, 2026-11-26,
// M1): a Deny on a person caps that person, a Deny on a group makes the
// folder manual.
func TestDenyCaps(t *testing.T) {
	for _, c := range []struct {
		name   string
		rules  []Rule
		caps   []string // principal=level
		manual string
	}{
		{"a person denied reading, with a group allowed Modify",
			[]Rule{rule(sidManagers, Modify, Allow, both, 0), rule(sidAlex, ReadData, Deny, both, 0)},
			[]string{"alex=none"}, ""},
		{"a person denied writing only", []Rule{rule(sidManagers, Modify, Allow, both, 0), rule(sidAlex, Write, Deny, both, 0)},
			[]string{"alex=read"}, ""},
		{"a person denied deleting only", []Rule{rule(sidAlex, Delete, Deny, both, 0)}, []string{"alex=read"}, ""},
		{"a generic read Deny takes reading away", []Rule{rule(sidAlex, GenericRead, Deny, both, 0)}, []string{"alex=none"}, ""},
		{"two SIDs of one person keep the lower cap",
			[]Rule{rule(sidAlex, Write, Deny, both, 0), rule(sidAlexOld, ReadData, Deny, both, 0)}, []string{"alex=none"}, ""},
		{"a group denied", []Rule{rule(sidManagers, Modify, Allow, both, 0), rule(sidInterns, Write, Deny, both, 0)},
			nil, ManualDenyGroup},
		{"an unknown SID denied locks the folder", []Rule{rule(sidOrphan, FullControl, Deny, both, 0)}, nil, ManualDenyUnknown},
		{"no Deny", []Rule{rule(sidAlex, Modify, Allow, both, 0)}, nil, ""},
	} {
		plan := Map(&Export{Folders: []Folder{{Path: "F", Rules: c.rules}}}, newDirectory().resolve)
		fp := plan.Folders[0]
		var caps []string
		for _, e := range fp.Caps {
			caps = append(caps, e.Principal.Name+"="+e.Level.String())
		}
		if !slices.Equal(caps, c.caps) || fp.Manual != c.manual {
			t.Errorf("%s: caps %v manual %q, want %v %q", c.name, caps, fp.Manual, c.caps, c.manual)
		}
		if fp.Manual != "" && (len(fp.Entries) != 0 ||
			fp.Manual == ManualDenyGroup && !slices.Contains(codes(fp.Warnings), "deny_group "+sidInterns)) {
			t.Errorf("%s: a manual folder keeps %v, warnings %v", c.name, fp.Entries, codes(fp.Warnings))
		}
	}
}

func TestRefusalsOfAFile(t *testing.T) {
	for _, c := range []struct {
		name string
		e    Export
		want []string
	}{
		{"complete", Export{Complete: true}, []string{}},
		{"not complete", Export{}, []string{RefuseIncomplete}},
		{"errors", Export{Complete: true, Errors: []ExportError{{Path: "HR"}}}, []string{RefuseErrors}},
		{"both", Export{Errors: []ExportError{{Path: "HR"}}}, []string{RefuseErrors, RefuseIncomplete}},
	} {
		if got := Refusals(&c.e); !slices.Equal(got, c.want) {
			t.Errorf("%s: %v, want %v", c.name, got, c.want)
		}
	}
	for body, want := range map[string]bool{
		`{"Format":"orrby-ntfs-rights","Version":1,"Complete":true,"Folders":[]}`:  true,
		`{"Format":"orrby-ntfs-rights","Version":1,"complete":true,"Folders":[]}`:  true,
		`{"Format":"orrby-ntfs-rights","Version":1,"Complete":false,"Folders":[]}`: false,
		`{"Format":"orrby-ntfs-rights","Version":1,"Folders":[]}`:                  false,
	} {
		e, err := Parse(strings.NewReader(body))
		if err != nil || e.Complete != want {
			t.Errorf("%s: complete %v, %v; want %v", body, e != nil && e.Complete, err, want)
		}
	}
}

// F3: an account disabled or missing from the directory is listed as such,
// never given rights; an unknown SID of another domain is a local account.
func TestInactiveAndLocalSIDs(t *testing.T) {
	const sidLocal = "S-1-5-21-111-222-333-500"
	d := newDirectory()
	d.known[sidAlex] = Principal{Type: access.User, ID: 3, Name: "alex", Inactive: InactiveDisabled}
	d.known[sidManagers] = Principal{Type: access.Group, ID: 13, Name: "Managers", Inactive: InactiveMissing}
	plan := Map(&Export{Folders: []Folder{{Path: "F", Rules: []Rule{
		rule(sidAlex, Modify, Allow, both, 0), rule(sidManagers, Modify, Allow, both, 0),
		rule(sidLocal, Modify, Allow, both, 0), rule(sidOrphan, Modify, Allow, both, 0),
		rule(sidAccounting, Modify, Allow, both, 0),
	}}}}, d.resolve)
	if g := entries(plan.Folders[0].Entries); !slices.Equal(g, []string{"Accounting=write"}) {
		t.Errorf("entries %v", g)
	}
	reasons := map[string]string{}
	for _, u := range plan.Unknown {
		reasons[u.SID] = u.Reason
	}
	want := map[string]string{sidAlex: InactiveDisabled, sidManagers: InactiveMissing, sidLocal: ReasonLocal, sidOrphan: ReasonUnknown}
	if len(reasons) != len(want) {
		t.Errorf("unknown %v, want %v", reasons, want)
	}
	for sid, r := range want {
		if reasons[sid] != r {
			t.Errorf("%s: reason %q, want %q", sid, reasons[sid], r)
		}
	}
	got := codes(plan.Folders[0].Warnings)
	for _, w := range []string{"inactive_account " + sidAlex, "inactive_account " + sidManagers, "unknown_sid " + sidLocal} {
		if !slices.Contains(got, w) {
			t.Errorf("warnings %v lack %q", got, w)
		}
	}
	// A disabled account denied is still capped: enabled again, it must
	// not get more than Windows allows.
	plan = Map(&Export{Folders: []Folder{{Path: "F", Rules: []Rule{rule(sidAlex, ReadData, Deny, both, 0)}}}}, d.resolve)
	if len(plan.Folders[0].Caps) != 1 || plan.Folders[0].Caps[0].Level != access.None {
		t.Errorf("a disabled account denied: caps %+v", plan.Folders[0].Caps)
	}
}

// A Deny on a SID Orrby does not know may name a group whose members Orrby
// knows: the folder is locked rather than left to what another group gives
// them (owner's decision, 2026-11-26). System accounts are never people of
// Orrby, and a known account that is disabled or missing is capped.
func TestDenyUnknownSIDLocksTheFolder(t *testing.T) {
	const (
		sidMachineGroup = "S-1-5-21-111-222-333-1001" // another domain: a machine's group
		sidSystem       = "S-1-5-18"
		sidBuiltin      = "S-1-5-32-555" // a BUILTIN group, not linked
		sidAdmins       = "S-1-5-32-544" // BUILTIN\Administrators: it holds people
		sidEveryone     = "S-1-1-0"
		sidUsers        = "S-1-5-32-545" // BUILTIN\Users
		sidCreatorOwner = "S-1-3-0"
	)
	d := newDirectory()
	d.known[sidAlex] = Principal{Type: access.User, ID: 3, Name: "alex", Inactive: InactiveDisabled}
	for _, c := range []struct {
		name   string
		rules  []Rule
		manual string
		caps   int
	}{
		{"a domain group Orrby does not know", []Rule{rule(sidManagers, Modify, Allow, both, 0), rule(sidOrphan, Write, Deny, both, 0)}, ManualDenyUnknown, 0},
		{"a group of a machine", []Rule{rule(sidAccounting, Modify, Allow, both, 0), rule(sidMachineGroup, ReadData, Deny, both, 0)}, ManualDenyUnknown, 0},
		{"a BUILTIN group not linked", []Rule{rule(sidBuiltin, ReadData, Deny, both, 0)}, ManualDenyUnknown, 0},
		{"Everyone, not linked", []Rule{rule(sidEveryone, Write, Deny, both, 0)}, ManualDenyUnknown, 0},
		{"BUILTIN\\Users, not linked", []Rule{rule(sidUsers, Write, Deny, both, 0)}, ManualDenyUnknown, 0},
		{"BUILTIN\\Administrators denied locks the folder", []Rule{rule(sidAccounting, Modify, Allow, both, 0), rule(sidAdmins, Write, Deny, both, 0)}, ManualDenyUnknown, 0},
		{"BUILTIN\\Administrators allowed is ignored", []Rule{rule(sidAccounting, Modify, Allow, both, 0), rule(sidAdmins, FullControl, Allow, both, 0)}, "", 0},
		{"CREATOR OWNER denied is ignored", []Rule{rule(sidAccounting, Modify, Allow, both, 0), rule(sidCreatorOwner, FullControl, Deny, both, 0)}, "", 0},
		{"TrustedInstaller denied is ignored", []Rule{rule(sidAccounting, Modify, Allow, both, 0), rule("S-1-5-80-956008885-3418522649-1831038044-1853292631-2271478464", FullControl, Deny, both, 0)}, "", 0},
		{"a system account is ignored", []Rule{rule(sidAccounting, Modify, Allow, both, 0), rule(sidSystem, FullControl, Deny, both, 0)}, "", 0},
		{"a known account, disabled, is capped", []Rule{rule(sidAlex, ReadData, Deny, both, 0)}, "", 1},
		{"a Deny on a known group outranks it", []Rule{rule(sidOrphan, Write, Deny, both, 0), rule(sidInterns, Write, Deny, both, 0)}, ManualDenyGroup, 0},
	} {
		if c.name == "a Deny on a known group outranks it" {
			// The order of the rules does not matter.
			rev := slices.Clone(c.rules)
			slices.Reverse(rev)
			if fp := Map(&Export{Folders: []Folder{{Path: "F", Rules: rev}}}, d.resolve).Folders[0]; fp.Manual != c.manual {
				t.Errorf("%s, reversed: manual %q, want %q", c.name, fp.Manual, c.manual)
			}
		}
		fp := Map(&Export{Folders: []Folder{{Path: "F", Rules: c.rules}}}, d.resolve).Folders[0]
		if fp.Manual != c.manual || len(fp.Caps) != c.caps {
			t.Errorf("%s: manual %q caps %v, want %q and %d", c.name, fp.Manual, fp.Caps, c.manual, c.caps)
		}
		if fp.Manual != "" && len(fp.Entries) != 0 {
			t.Errorf("%s: a locked folder keeps %v", c.name, fp.Entries)
		}
		if strings.Contains(c.name, "ignored") && slices.Contains(codes(fp.Warnings), "unknown_sid "+c.rules[1].SID) {
			t.Errorf("%s: the SID is listed as unknown: %v", c.name, codes(fp.Warnings))
		}
		if fp.Manual == "" && (c.name == "a system account is ignored" || strings.Contains(c.name, "ignored")) && entries(fp.Entries)[0] != "Accounting=write" {
			t.Errorf("%s: entries %v", c.name, entries(fp.Entries))
		}
	}
}

// The never-a-person list is the one place that tells an ignored Deny from a
// locking one: every account of the machine that is not in it locks.
func TestNeverPersonSIDs(t *testing.T) {
	for sid, want := range map[string]bool{
		"S-1-5-18": true, "S-1-5-19": true, "S-1-5-20": true, "S-1-3-0": true, "S-1-3-1": true,
		"S-1-5-80-956008885-3418522649-1831038044-1853292631-2271478464": true,
		"S-1-5-32-544": false, "S-1-5-32-548": false, "S-1-5-32-549": false, "S-1-5-32-550": false,
		"S-1-5-32-551": false, "S-1-5-32-555": false, "S-1-5-32-580": false, "S-1-1-0": false, "S-1-5-32-545": false,
	} {
		if _, got := NeverPerson(sid); got != want {
			t.Errorf("NeverPerson(%s) = %v, want %v", sid, got, want)
		}
	}
}

// An unreadable rule may have been a Deny: the folder is locked rather than
// given what the readable rules say (owner's decision, 2026-11-26).
func TestInvalidRuleLocksTheFolder(t *testing.T) {
	for _, c := range []struct {
		name string
		bad  Rule
	}{
		{"an empty SID", Rule{Invalid: "SID: missing"}},
		{"a known SID, named by a readable rule too, with an unreadable type", Rule{SID: sidAlex, Invalid: "AccessControlType: unreadable"}},
		{"a malformed SID", Rule{SID: "S-1-oops", Invalid: "SID: malformed"}},
	} {
		plan := Map(&Export{Folders: []Folder{{Path: "F", Rules: []Rule{
			rule(sidManagers, Modify, Allow, both, 0), rule(sidAlex, Read, Allow, both, 0), c.bad,
		}}}}, newDirectory().resolve)
		fp := plan.Folders[0]
		if fp.Manual != ManualInvalidRule || len(fp.Entries) != 0 || len(fp.Caps) != 0 {
			t.Errorf("%s: manual %q entries %v caps %v, want %q and nothing", c.name, fp.Manual, fp.Entries, fp.Caps, ManualInvalidRule)
		}
		if !slices.Contains(codes(fp.Warnings), "invalid_rule "+c.bad.SID) {
			t.Errorf("%s: warnings %v", c.name, codes(fp.Warnings))
		}
	}
	// A Deny on a known group outranks it, as for an unknown SID.
	fp := Map(&Export{Folders: []Folder{{Path: "F", Rules: []Rule{
		{SID: sidAlex, Invalid: "x"}, rule(sidInterns, Write, Deny, both, 0),
	}}}}, newDirectory().resolve).Folders[0]
	if fp.Manual != ManualDenyGroup {
		t.Errorf("manual %q, want %q", fp.Manual, ManualDenyGroup)
	}
}

// A Deny on BUILTIN\Administrators is not ignored: with a group of Orrby
// linked to it, it is handled like a Deny on that group (or person).
func TestDenyOnAdministratorsLinkedToOrrby(t *testing.T) {
	const sidAdmins = "S-1-5-32-544"
	for _, c := range []struct {
		name   string
		linked Principal
		manual string
		caps   int
	}{
		{"linked to a group", interns, ManualDenyGroup, 0},
		{"linked to a person", alex, "", 1},
	} {
		d := newDirectory()
		d.known[sidAdmins] = c.linked
		fp := Map(&Export{Folders: []Folder{{Path: "F", Rules: []Rule{rule(sidAdmins, Write, Deny, both, 0)}}}}, d.resolve).Folders[0]
		if fp.Manual != c.manual || len(fp.Caps) != c.caps {
			t.Errorf("%s: manual %q caps %v, want %q and %d", c.name, fp.Manual, fp.Caps, c.manual, c.caps)
		}
	}
}

// A system SID whose Deny locks the folder is not "a system account,
// ignored": it is the Deny rule that was not imported. One that is truly
// ignored keeps its system warning.
func TestLockingDenyIsNotListedAsAnIgnoredSystemAccount(t *testing.T) {
	const (
		sidAdmins       = "S-1-5-32-544" // BUILTIN\Administrators: locks
		sidEveryone     = "S-1-1-0"      // locks
		sidCreatorOwner = "S-1-3-0"      // ignored
	)
	d := newDirectory()
	fp := Map(&Export{Folders: []Folder{{Path: "F", Rules: []Rule{
		rule(sidAccounting, Modify, Allow, both, 0),
		rule(sidAdmins, Write, Deny, both, 0),
		rule(sidEveryone, Write, Deny, both, 0),
		rule(sidCreatorOwner, FullControl, Deny, both, 0),
	}}}}, d.resolve).Folders[0]
	if fp.Manual != ManualDenyUnknown {
		t.Fatalf("manual %q, want %q", fp.Manual, ManualDenyUnknown)
	}
	got := codes(fp.Warnings)
	want := []string{"deny " + sidAdmins, "deny " + sidEveryone, "system_sid " + sidCreatorOwner}
	slices.Sort(want)
	if !slices.Equal(got, want) {
		t.Errorf("warnings %v, want %v", got, want)
	}
}
