package mapping

import (
	"math/rand/v2"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/quelquun667/orrby/internal/access"
)

const (
	sidDomainUsers = "S-1-5-21-1004336348-1177238915-682003330-513"
	sidAccounting  = "S-1-5-21-1004336348-1177238915-682003330-1105"
	sidAlex        = "S-1-5-21-1004336348-1177238915-682003330-1107"
	sidManagers    = "S-1-5-21-1004336348-1177238915-682003330-1108"
	sidInterns     = "S-1-5-21-1004336348-1177238915-682003330-1110"
	sidAlexOld     = "S-1-5-21-3623811015-3361044348-30300820-1013" // from a SID history
	sidOrphan      = "S-1-5-21-1004336348-1177238915-682003330-2001"
)

var (
	domainUsers = Principal{Type: access.Group, ID: 10, Name: "Domain Users"}
	accounting  = Principal{Type: access.Group, ID: 11, Name: "Accounting"}
	interns     = Principal{Type: access.Group, ID: 12, Name: "Interns"}
	managers    = Principal{Type: access.Group, ID: 13, Name: "Managers"}
	alex        = Principal{Type: access.User, ID: 3, Name: "alex"}
)

// directory is a fake directory: it knows these SIDs and records what it is
// asked.
type directory struct {
	known map[string]Principal
	asked []string
}

func newDirectory() *directory {
	return &directory{known: map[string]Principal{
		sidDomainUsers: domainUsers, sidAccounting: accounting, sidInterns: interns,
		sidManagers: managers, sidAlex: alex, sidAlexOld: alex,
	}}
}

func (d *directory) resolve(sids []string) map[string]Principal {
	d.asked = append(d.asked, sids...)
	out := map[string]Principal{}
	for _, s := range sids {
		if p, ok := d.known[s]; ok {
			out[s] = p
		}
	}
	return out
}

func codes(ws []Warning) []string {
	var out []string
	for _, w := range ws {
		out = append(out, string(w.Code)+" "+w.SID)
	}
	slices.Sort(out)
	return out
}

func entries(es []Entry) []string {
	var out []string
	for _, e := range es {
		out = append(out, e.Principal.Name+"="+e.Level.String())
	}
	return out
}

// TestShareFixture maps an export written by hand after the output of Get-Acl
// on a typical company share.
func TestShareFixture(t *testing.T) {
	f, err := os.Open("testdata/share.json")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	e, err := Parse(f)
	if err != nil {
		t.Fatal(err)
	}
	if len(e.Errors) != 1 || e.Errors[0].Path != `HR\Payroll` {
		t.Errorf("errors: %+v", e.Errors)
	}
	dir := newDirectory()
	plan := Map(e, dir.resolve)

	for _, s := range dir.asked {
		if _, sys := SystemName(s); sys {
			t.Errorf("the directory was asked for the system SID %s", s)
		}
	}
	want := []struct {
		path     string
		cut      bool
		entries  []string
		warnings []string
	}{
		{"", true, []string{"Domain Users=read"}, []string{
			"scope S-1-5-32-545", "system_sid S-1-3-0", "system_sid S-1-5-18", "system_sid S-1-5-32-544",
		}},
		// A Deny on a group (Interns, Accounting): the folder is manual,
		// without entries.
		{"Accounting", true, nil, []string{
			"deny " + sidInterns, "deny_group " + sidInterns, "no_delete " + sidInterns, "scope " + sidDomainUsers,
		}},
		{"Accounting/Archive", false, nil, []string{
			"deny " + sidAccounting, "deny_group " + sidAccounting,
		}},
		{"Inbox", false, nil, []string{"unknown_sid S-1-1-0", "unknown_sid " + sidOrphan}},
		{"Projects", false, []string{"alex=read", "Managers=full"}, []string{
			"no_delete " + sidAlex, "scope " + sidInterns,
		}},
	}
	if len(plan.Folders) != len(want) {
		t.Fatalf("%d folders, want %d", len(plan.Folders), len(want))
	}
	for i, w := range want {
		got := plan.Folders[i]
		if got.Path != w.path || got.CutInheritance != w.cut {
			t.Errorf("folder %d: %q cut=%v, want %q cut=%v", i, got.Path, got.CutInheritance, w.path, w.cut)
		}
		if g := entries(got.Entries); !slices.Equal(g, w.entries) {
			t.Errorf("%q entries: %v, want %v", w.path, g, w.entries)
		}
		if g := codes(got.Warnings); !slices.Equal(g, w.warnings) {
			t.Errorf("%q warnings: %v, want %v", w.path, g, w.warnings)
		}
	}
	var unknown []string
	for _, u := range plan.Unknown {
		unknown = append(unknown, u.SID+" "+u.Name+" "+strings.Join(u.Folders, ","))
	}
	wantUnknown := []string{"S-1-1-0 Everyone Inbox", sidOrphan + " " + sidOrphan + " Inbox"}
	if !slices.Equal(unknown, wantUnknown) {
		t.Errorf("unknown: %v, want %v", unknown, wantUnknown)
	}
}

func rule(sid string, rights Rights, typ ControlType, inh Inheritance, prop Propagation) Rule {
	return Rule{SID: sid, Rights: rights, Type: typ, Inheritance: inh, Propagation: prop}
}

const both = ContainerInherit | ObjectInherit

// TestRules maps one folder for each rule of the mapping.
func TestRules(t *testing.T) {
	for _, c := range []struct {
		name     string
		rules    []Rule
		entries  []string
		warnings []string
	}{
		{"FullControl gives full", []Rule{rule(sidManagers, FullControl, Allow, both, 0)}, []string{"Managers=full"}, nil},
		{"Modify gives write", []Rule{rule(sidManagers, Modify|Synchronize, Allow, both, 0)}, []string{"Managers=write"}, nil},
		{"Read and Write without Delete give read, and say why",
			[]Rule{rule(sidManagers, Read|Write, Allow, both, 0)}, []string{"Managers=read"}, []string{"no_delete " + sidManagers}},
		{"Read and Write and DeleteSubdirectoriesAndFiles still lack Delete",
			[]Rule{rule(sidManagers, Read|Write|DeleteSubdirectoriesAndFiles, Allow, both, 0)}, []string{"Managers=read"}, []string{"no_delete " + sidManagers}},
		{"Read, Write and Delete give write",
			[]Rule{rule(sidManagers, Read|Write|Delete, Allow, both, 0)}, []string{"Managers=write"}, nil},
		{"Read gives read", []Rule{rule(sidManagers, Read, Allow, both, 0)}, []string{"Managers=read"}, nil},
		{"ReadAndExecute gives read", []Rule{rule(sidManagers, ReadAndExecute, Allow, both, 0)}, []string{"Managers=read"}, nil},
		{"Write without Read gives drop", []Rule{rule(sidManagers, Write, Allow, both, 0)}, []string{"Managers=drop"}, nil},
		{"Traverse alone is too narrow", []Rule{rule(sidManagers, ExecuteFile, Allow, both, 0)}, nil, []string{"narrow_rights " + sidManagers}},
		{"a Deny alone is reported, not imported", []Rule{rule(sidAlex, FullControl, Deny, both, 0)}, nil, []string{"deny " + sidAlex}},
		{"a Deny of Delete takes write away",
			[]Rule{rule(sidAlex, FullControl, Allow, both, 0), rule(sidAlex, Delete, Deny, both, 0)},
			[]string{"alex=read"}, []string{"deny " + sidAlex, "no_delete " + sidAlex}},
		{"a Deny of Write leaves read", []Rule{rule(sidAlex, Modify, Allow, both, 0), rule(sidAlex, WriteData, Deny, both, 0)},
			[]string{"alex=read"}, []string{"deny " + sidAlex}},
		{"a Deny of a generic right counts", []Rule{rule(sidAlex, FullControl, Allow, both, 0), rule(sidAlex, GenericRead, Deny, both, 0)},
			[]string{"alex=drop"}, []string{"deny " + sidAlex}},
		{"a Deny of another SID does not lower", []Rule{rule(sidManagers, FullControl, Allow, both, 0), rule(sidAlex, FullControl, Deny, both, 0)},
			[]string{"Managers=full"}, []string{"deny " + sidAlex}},
		{"a narrow Deny still lowers", []Rule{rule(sidAlex, FullControl, Allow, both, 0), rule(sidAlex, Read, Deny, 0, 0)},
			[]string{"alex=drop"}, []string{"deny " + sidAlex}},
		{"this folder only", []Rule{rule(sidManagers, FullControl, Allow, 0, 0)}, nil, []string{"scope " + sidManagers}},
		{"subfolders only", []Rule{rule(sidManagers, FullControl, Allow, ContainerInherit, 0)}, nil, []string{"scope " + sidManagers}},
		{"files only", []Rule{rule(sidManagers, FullControl, Allow, ObjectInherit, 0)}, nil, []string{"scope " + sidManagers}},
		{"inherit only", []Rule{rule(sidManagers, FullControl, Allow, both, InheritOnly)}, nil, []string{"scope " + sidManagers}},
		{"one level only", []Rule{rule(sidManagers, FullControl, Allow, both, NoPropagateInherit)}, nil, []string{"scope " + sidManagers}},
		{"a narrow rule does not add to a whole one",
			[]Rule{rule(sidManagers, Read, Allow, both, 0), rule(sidManagers, Write, Allow, 0, 0)},
			[]string{"Managers=read"}, []string{"scope " + sidManagers}},
		{"SYSTEM is ignored", []Rule{rule("S-1-5-18", FullControl, Allow, both, 0)}, nil, []string{"system_sid S-1-5-18"}},
		{"BUILTIN\\Administrators is ignored", []Rule{rule("S-1-5-32-544", FullControl, Allow, both, 0)}, nil, []string{"system_sid S-1-5-32-544"}},
		{"CREATOR OWNER is ignored", []Rule{rule("S-1-3-0", GenericAll, Allow, both, InheritOnly)}, nil, []string{"system_sid S-1-3-0"}},
		{"TrustedInstaller is ignored",
			[]Rule{rule("S-1-5-80-956008885-3418522649-1831038044-1853292631-2271478464", FullControl, Allow, both, 0)},
			nil, []string{"system_sid S-1-5-80-956008885-3418522649-1831038044-1853292631-2271478464"}},
		{"an unknown SID is listed", []Rule{rule(sidOrphan, FullControl, Allow, both, 0)}, nil, []string{"unknown_sid " + sidOrphan}},
		{"Everyone is not a system SID", []Rule{rule("S-1-1-0", Read, Allow, both, 0)}, nil, []string{"unknown_sid S-1-1-0"}},
		{"two rules of one SID add up", []Rule{rule(sidAlex, Read, Allow, both, 0), rule(sidAlex, Write|Delete, Allow, both, 0)},
			[]string{"alex=write"}, nil},
		{"two SIDs of one person: the higher level",
			[]Rule{rule(sidAlex, Read, Allow, both, 0), rule(sidAlexOld, FullControl, Allow, both, 0)},
			[]string{"alex=full"}, nil},
		{"two SIDs of one person do not add up",
			[]Rule{rule(sidAlex, Read, Allow, both, 0), rule(sidAlexOld, Write, Allow, both, 0)},
			[]string{"alex=read"}, nil},
		{"a Deny of another SID of the same person lowers",
			[]Rule{rule(sidAlex, FullControl, Allow, both, 0), rule(sidAlexOld, Write, Deny, both, 0)},
			[]string{"alex=read"}, []string{"deny " + sidAlexOld}},
		{"an invalid rule takes the SID out of the folder",
			[]Rule{rule(sidAlex, FullControl, Allow, both, 0), {SID: sidAlex, Invalid: "AccessControlType: missing"}},
			nil, []string{"invalid_rule " + sidAlex}},
		// The folder is locked (TestInvalidRuleLocksTheFolder): no entry.
		{"an invalid rule locks the folder", []Rule{rule(sidManagers, Read, Allow, both, 0), {SID: sidAlex, Invalid: "x"}},
			nil, []string{"invalid_rule " + sidAlex}},
	} {
		t.Run(c.name, func(t *testing.T) {
			plan := Map(&Export{Folders: []Folder{{Path: "Shared", Rules: c.rules}}}, newDirectory().resolve)
			got := plan.Folders[0]
			if g := entries(got.Entries); !slices.Equal(g, c.entries) {
				t.Errorf("entries: %v, want %v", g, c.entries)
			}
			if g := codes(got.Warnings); !slices.Equal(g, c.warnings) {
				t.Errorf("warnings: %v, want %v", g, c.warnings)
			}
		})
	}
}

func TestDenyInherited(t *testing.T) {
	e := &Export{Folders: []Folder{
		{Path: "", Rules: []Rule{rule(sidAlex, Modify, Allow, both, 0)}},
		{Path: "A"},
		{Path: "A/B", Rules: []Rule{rule(sidAlex, Write, Deny, both, 0)}},
		{Path: "C", Protected: true, Rules: []Rule{rule(sidAlex, Write, Deny, both, 0)}},
		{Path: "D", Rules: []Rule{rule(sidManagers, Write, Deny, both, 0)}},
	}}
	plan := Map(e, newDirectory().resolve)
	if g := codes(plan.Folders[2].Warnings); !slices.Equal(g, []string{"deny " + sidAlex, "deny_inherited " + sidAlex}) {
		t.Errorf("A/B: %v", g)
	}
	if w := plan.Folders[2].Warnings; len(w) < 2 || !strings.Contains(w[1].Detail, "the share itself") {
		t.Errorf("A/B detail: %+v", plan.Folders[2].Warnings)
	}
	if g := codes(plan.Folders[3].Warnings); !slices.Equal(g, []string{"deny " + sidAlex}) {
		t.Errorf("C cuts inheritance: %v", g)
	}
	if g := codes(plan.Folders[4].Warnings); !slices.Equal(g, []string{"deny " + sidManagers, "deny_group " + sidManagers}) {
		t.Errorf("D: %v", g)
	}
}

func TestNoSIDNoCall(t *testing.T) {
	called := false
	Map(&Export{Folders: []Folder{{Rules: []Rule{rule("S-1-5-18", FullControl, Allow, both, 0)}}}},
		func([]string) map[string]Principal { called = true; return nil })
	if called {
		t.Error("the directory was asked although only system SIDs are named")
	}
}

// windowsNeeds is what an Orrby level lets a person do, in Windows rights,
// written apart from Level so that the test does not check the code against
// itself. Write leaves out Delete: Read and Write give write (the v0.7 plan
// of the import), and the plan warns about it.
func windowsNeeds(l access.Level) Rights {
	upload := WriteData | AppendData | WriteAttributes | WriteExtendedAttributes
	see := ReadData | ReadAttributes | ReadExtendedAttributes | ReadPermissions
	switch l {
	case access.Drop:
		return upload
	case access.Read:
		return see
	case access.Write:
		return see | upload
	case access.Full:
		return see | upload | ExecuteFile | Delete | DeleteSubdirectoriesAndFiles | ChangePermissions | TakeOwnership
	}
	return 0
}

// TestNeverAboveWindows draws random rules and checks that every imported
// entry stays within what Windows grants on the whole subtree: the Allow
// rules of that SID that reach everything below, less its Deny rules.
func TestNeverAboveWindows(t *testing.T) {
	r := rand.New(rand.NewPCG(1, 2)) // #nosec G404 -- a reproducible test
	sids := []string{sidAlex, sidAlexOld, sidManagers, sidInterns, "S-1-5-18", sidOrphan}
	bits := []Rights{ReadData, WriteData, AppendData, ReadExtendedAttributes, WriteExtendedAttributes,
		ExecuteFile, DeleteSubdirectoriesAndFiles, ReadAttributes, WriteAttributes, Delete, ReadPermissions,
		ChangePermissions, TakeOwnership, Synchronize, GenericAll, GenericRead, GenericWrite, GenericExecute,
		Read, Write, Modify, ReadAndExecute, FullControl}
	dir := newDirectory()
	imported := 0
	for range 20000 {
		var rules []Rule
		for range 1 + r.IntN(4) {
			var rights Rights
			for range 1 + r.IntN(4) {
				rights |= bits[r.IntN(len(bits))]
			}
			typ := Allow
			if r.IntN(4) == 0 {
				typ = Deny
			}
			// Half of the rules reach the whole subtree, the others any scope.
			inh, prop := both, Propagation(0)
			if r.IntN(2) == 0 {
				inh, prop = Inheritance(r.IntN(4)), Propagation(r.IntN(4)) // #nosec G115 -- 0 to 3
			}
			rules = append(rules, rule(sids[r.IntN(len(sids))], rights, typ, inh, prop))
		}
		plan := Map(&Export{Folders: []Folder{{Path: "X", Rules: rules}}}, dir.resolve)
		for _, e := range plan.Folders[0].Entries {
			imported++
			if _, sys := SystemName(e.SID); sys {
				t.Fatalf("a system SID was imported: %+v from %+v", e, rules)
			}
			// A Deny of any SID of the person counts. Two SIDs of one person
			// do not add up their Allow rules: one of them alone must cover
			// the level.
			var denied Rights
			for _, ru := range rules {
				if ru.Type == Deny && dir.known[ru.SID] == e.Principal {
					denied |= ru.Rights.expand()
				}
			}
			ok := false
			for _, sid := range sids {
				if dir.known[sid] != e.Principal {
					continue
				}
				var granted Rights
				for _, ru := range rules {
					if ru.SID == sid && ru.Type == Allow && ru.Inheritance == both && ru.Propagation == 0 {
						granted |= ru.Rights.expand()
					}
				}
				if (granted &^ denied).has(windowsNeeds(e.Level)) {
					ok = true
				}
			}
			if !ok {
				t.Fatalf("%s got %v, above Windows: %+v", e.Principal.Name, e.Level, rules)
			}
		}
	}
	if imported < 1000 {
		t.Errorf("only %d entries imported: the draw proves little", imported)
	}
}
