package access

import "testing"

// People and groups used across the tests.
const (
	alex  = 1 // in trainees and everyone
	sam   = 2 // in everyone and hr
	admin = 3 // admin, in everyone
	kim   = 4 // no group

	trainees = 10
	everyone = 20
	hr       = 30
)

var people = map[int64]Person{
	alex:  {UserID: alex, GroupIDs: []int64{trainees, everyone}},
	sam:   {UserID: sam, GroupIDs: []int64{everyone, hr}},
	admin: {UserID: admin, GroupIDs: []int64{everyone}, IsAdmin: true},
	kim:   {UserID: kim},
}

func user(id int64, l Level) Entry  { return Entry{Type: User, ID: id, Level: l} }
func group(id int64, l Level) Entry { return Entry{Type: Group, ID: id, Level: l} }

// inherits and breaks build chain steps.
func inherits(entries ...Entry) Node { return Node{Entries: entries, InheritACL: true} }
func breaks(entries ...Entry) Node   { return Node{Entries: entries, InheritACL: false} }

// root is the space root, always last in a chain.
func root(entries ...Entry) Node { return Node{Entries: entries, InheritACL: true} }

var (
	shared  = Space{Kind: Shared}
	mounted = Space{Kind: Mounted}
)

func personal(owner int64) Space { return Space{Kind: Personal, OwnerID: owner} }

func TestEffective(t *testing.T) {
	tests := []struct {
		name   string
		person int64
		space  Space
		chain  Chain
		want   Level
	}{
		// Entries add up: the highest level wins, whatever the order.
		{"user entry only", alex, shared, Chain{root(user(alex, Read))}, Read},
		{"group entry only", alex, shared, Chain{root(group(trainees, Write))}, Write},
		{"user and group, group higher", alex, shared, Chain{root(user(alex, Read), group(everyone, Write))}, Write},
		{"user and group, user higher", alex, shared, Chain{root(user(alex, Full), group(everyone, Drop))}, Full},
		{"two groups, higher first", alex, shared, Chain{root(group(trainees, Write), group(everyone, Read))}, Write},
		{"two groups, higher last", alex, shared, Chain{root(group(trainees, Read), group(everyone, Write))}, Write},
		{"node and root add up", alex, shared, Chain{inherits(user(alex, Drop)), root(group(trainees, Read))}, Read},
		{"node higher than root", alex, shared, Chain{inherits(group(everyone, Write)), root(user(alex, Read))}, Write},

		// There is no deny: an explicit none does not lower anything.
		{"none entry does not deny", alex, shared, Chain{inherits(user(alex, None)), root(group(everyone, Read))}, Read},

		// Entries for someone else do not count.
		{"other user's entry", kim, shared, Chain{root(user(alex, Full))}, None},
		{"other group's entry", kim, shared, Chain{root(group(everyone, Full))}, None},
		{"no entries at all", alex, shared, Chain{inherits(), root()}, None},

		// Inheritance: entries flow down until a node breaks it.
		{"inherits from root", alex, shared, Chain{inherits(), inherits(), root(user(alex, Read))}, Read},
		{"break stops root entries", alex, shared, Chain{breaks(), root(user(alex, Full))}, None},
		{"breaking node's own entries count", alex, shared, Chain{breaks(user(alex, Read)), root(user(alex, Full))}, Read},
		{"break higher up stops above it only", alex, shared,
			Chain{inherits(user(alex, Drop)), breaks(group(trainees, Write)), inherits(user(alex, Full)), root(user(alex, Full))}, Write},
		{"first break wins", alex, shared,
			Chain{breaks(user(alex, Read)), breaks(user(alex, Full)), root(user(alex, Full))}, Read},
		{"target is the space root", alex, mounted, Chain{root(group(everyone, Read))}, Read},

		// Personal spaces belong to their owner only.
		{"owner of personal space", alex, personal(alex), Chain{inherits(), root()}, Full},
		{"owner despite a broken, empty chain", alex, personal(alex), Chain{breaks(user(alex, None)), root()}, Full},
		{"someone else in a personal space", sam, personal(alex), Chain{root(user(sam, Write))}, None},
		{"admin in someone's personal space", admin, personal(alex), Chain{root(user(admin, Read))}, None},
		{"admin in own personal space", admin, personal(admin), Chain{root()}, Full},

		// Admins have full control on shared and mounted spaces.
		{"admin on shared space", admin, shared, Chain{root()}, Full},
		{"admin on mounted space", admin, mounted, Chain{root()}, Full},
		{"admin under a broken chain", admin, shared, Chain{breaks(), root()}, Full},
		{"non-admin on mounted space", kim, mounted, Chain{inherits(), root(user(kim, Read))}, Read},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := Effective(people[tc.person], tc.space, tc.chain); got != tc.want {
				t.Errorf("Effective() = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestCanSee(t *testing.T) {
	hidden := Node{HiddenWithoutAccess: true, InheritACL: true}
	hiddenWith := func(e ...Entry) Node { n := hidden; n.Entries = e; return n }

	tests := []struct {
		name   string
		person int64
		space  Space
		chain  Chain
		want   bool
	}{
		{"hidden, no access", kim, shared, Chain{hidden, root()}, false},
		{"hidden, drop is enough", kim, shared, Chain{hiddenWith(user(kim, Drop)), root()}, true},
		{"hidden, access inherited", kim, shared, Chain{hidden, root(user(kim, Read))}, true},
		{"hidden, explicit none", kim, shared, Chain{hiddenWith(user(kim, None)), root()}, false},
		{"not hidden, no access", kim, shared, Chain{inherits(), root()}, true},
		{"hidden parent does not hide the child", kim, shared, Chain{inherits(), hidden, root()}, true},
		{"hidden, admin on shared space", admin, shared, Chain{hidden, root()}, true},
		{"hidden, owner of personal space", alex, personal(alex), Chain{hidden, root()}, true},
		{"hidden, admin in someone's personal space", admin, personal(alex), Chain{hidden, root()}, false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := CanSee(people[tc.person], tc.space, tc.chain); got != tc.want {
				t.Errorf("CanSee() = %v, want %v", got, tc.want)
			}
		})
	}
}

// TestOwnerScenario follows the owner's data: trainees read one space,
// everyone writes in another, where a hidden HR folder breaks inheritance.
func TestOwnerScenario(t *testing.T) {
	proceduresRoot := root(group(trainees, Read))
	commonRoot := root(group(everyone, Write))
	hrFolder := Node{Entries: []Entry{group(hr, Full)}, InheritACL: false, HiddenWithoutAccess: true}

	procedure := Chain{inherits(), proceduresRoot}           // Procedures/onboarding.pdf
	report := Chain{inherits(), commonRoot}                  // Common/report.docx
	hrDir := Chain{hrFolder, commonRoot}                     // Common/HR
	payroll := Chain{inherits(), hrFolder, commonRoot}       // Common/HR/payroll.xlsx
	emptyCommon := Chain{inherits(), inherits(), commonRoot} // Common/a/b

	tests := []struct {
		name      string
		person    int64
		chain     Chain
		wantLevel Level
		wantSee   bool
	}{
		{"trainee reads procedures", alex, procedure, Read, true},
		{"trainee writes in common", alex, report, Write, true},
		{"trainee deep in common", alex, emptyCommon, Write, true},
		{"trainee does not see HR", alex, hrDir, None, false},
		{"trainee cannot reach payroll", alex, payroll, None, true},
		{"HR member controls HR", sam, hrDir, Full, true},
		{"HR member controls payroll", sam, payroll, Full, true},
		{"HR member is not a trainee", sam, procedure, None, true},
		{"admin sees HR", admin, hrDir, Full, true},
		{"no group: nothing in common", kim, report, None, true},
		{"no group: HR hidden", kim, hrDir, None, false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			p := people[tc.person]
			if got := Effective(p, shared, tc.chain); got != tc.wantLevel {
				t.Errorf("Effective() = %v, want %v", got, tc.wantLevel)
			}
			if got := CanSee(p, shared, tc.chain); got != tc.wantSee {
				t.Errorf("CanSee() = %v, want %v", got, tc.wantSee)
			}
		})
	}

	// What the trainee may do with a procedure: read, not change.
	l := Effective(people[alex], shared, procedure)
	if !Allows(l, View) || Allows(l, Modify) || Allows(l, Upload) {
		t.Errorf("trainee on a procedure: View=%v Modify=%v Upload=%v", Allows(l, View), Allows(l, Modify), Allows(l, Upload))
	}
}

func TestAllows(t *testing.T) {
	// want[level] lists, for each action, whether it is allowed.
	actions := []Action{List, View, Upload, Modify, Manage}
	want := map[Level][]bool{
		None:  {false, false, false, false, false},
		Drop:  {false, false, true, false, false},
		Read:  {true, true, false, false, false}, // reading is not changing: no upload
		Write: {true, true, true, true, false},
		Full:  {true, true, true, true, true},
	}
	for level, row := range want {
		for i, a := range actions {
			if got := Allows(level, a); got != row[i] {
				t.Errorf("Allows(%v, %d) = %v, want %v", level, a, got, row[i])
			}
		}
	}
	if Allows(Full, Action(99)) {
		t.Error("Allows(Full, unknown action) = true, want false")
	}
}

func TestLevels(t *testing.T) {
	order := []Level{None, Drop, Read, Write, Full}
	for i := 1; i < len(order); i++ {
		if order[i-1] >= order[i] {
			t.Errorf("%v is not below %v", order[i-1], order[i])
		}
	}
	for _, l := range order {
		got, err := ParseLevel(l.String())
		if err != nil || got != l {
			t.Errorf("ParseLevel(%q) = %v, %v; want %v", l.String(), got, err, l)
		}
	}
	for _, s := range []string{"", "owner", "Read"} {
		if _, err := ParseLevel(s); err == nil {
			t.Errorf("ParseLevel(%q): want an error, got nil", s)
		}
	}
	if s := Level(9).String(); s != "Level(9)" {
		t.Errorf("Level(9).String() = %q", s)
	}
}
