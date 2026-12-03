package access

import (
	"maps"
	"slices"
	"testing"
)

// The outline of a space whose root is closed to the person (#321).

func outlineKeys(m map[string]bool) []string {
	return slices.Sorted(maps.Keys(m))
}

func dir(id string, n Node) Step  { return Step{ID: id, Name: id, Dir: true, Node: n} }
func file(id string, n Node) Step { return Step{ID: id, Name: id, Node: n} }

// keeps is a node without entries of its own that keeps inheritance.
var keeps = Node{InheritACL: true}

// closed breaks inheritance and grants nothing: a folder closed to everyone
// it does not name.
var closed = Node{}

func grant(level Level) Node {
	return Node{InheritACL: true, Entries: []Entry{{Type: Group, ID: 10, Level: level}}}
}

func TestOutlineOf(t *testing.T) {
	t.Parallel()
	alex := Person{UserID: 1, GroupIDs: []int64{10}}
	admin := Person{UserID: 2, IsAdmin: true}
	other := Person{UserID: 3, GroupIDs: []int64{20}}
	shared := Space{Kind: Shared}
	mounted := Space{Kind: Mounted}
	// The root of the issue: read for another group, on this folder only.
	root := Node{Entries: []Entry{{Type: Group, ID: 20, Level: Read}}}

	cases := []struct {
		name     string
		p        Person
		s        Space
		hideDots bool
		root     Node
		ways     []Way
		listed   bool
		rootLvl  Level
		open     []string
		passages []string
	}{
		{name: "an open folder one level down", p: alex, s: shared, root: root,
			ways:   []Way{{dir("rh", grant(Read))}},
			listed: true, open: []string{"rh"}},
		{name: "two levels down, through a closed folder", p: alex, s: shared, root: root,
			ways:   []Way{{dir("services", closed), dir("rh", grant(Write))}},
			listed: true, open: []string{"rh"}, passages: []string{"services"}},
		{name: "three levels down, through an inheriting folder too", p: alex, s: shared, root: root,
			ways:   []Way{{dir("a", keeps), dir("b", closed), dir("rh", grant(Full))}},
			listed: true, open: []string{"rh"}, passages: []string{"a", "b"}},
		{name: "the topmost open folder of a way ends it", p: alex, s: shared, root: root,
			ways:   []Way{{dir("a", grant(Read)), dir("b", closed), dir("c", grant(Write))}},
			listed: true, open: []string{"a"}},
		{name: "a drop box counts as open", p: alex, s: shared, root: root,
			ways:   []Way{{dir("a", closed), dir("inbox", grant(Drop))}},
			listed: true, open: []string{"inbox"}, passages: []string{"a"}},
		{name: "a hidden closed folder is never a passage", p: alex, s: shared, root: root,
			ways:   []Way{{dir("secret", Node{HiddenWithoutAccess: true}), dir("rh", grant(Read))}},
			listed: false},
		{name: "a hidden folder open to the person is open", p: alex, s: shared, root: root,
			ways: []Way{{dir("a", closed),
				dir("rh", Node{HiddenWithoutAccess: true, Entries: []Entry{{Type: User, ID: 1, Level: Read}}})}},
			listed: true, open: []string{"rh"}, passages: []string{"a"}},
		{name: "a file reaches nothing", p: alex, s: shared, root: root,
			ways:   []Way{{dir("a", closed), file("pay.pdf", grant(Read))}},
			listed: false},
		{name: "a closed file on the way ends it", p: alex, s: shared, root: root,
			ways:   []Way{{file("odd", closed), dir("rh", grant(Read))}},
			listed: false},
		{name: "no folder open: the space is not listed", p: alex, s: shared, root: root,
			ways:   []Way{{dir("a", closed), dir("b", keeps)}},
			listed: false},
		{name: "an entry for somebody else opens nothing", p: other, s: shared, root: Node{},
			ways:   []Way{{dir("rh", grant(Read))}},
			listed: false},
		{name: "an entry of level none opens nothing", p: alex, s: shared, root: root,
			ways:   []Way{{dir("rh", grant(None))}},
			listed: false},
		{name: "a root the person lists: browsing as always", p: other, s: shared, root: root,
			ways:   []Way{{dir("a", closed), dir("rh", Node{Entries: []Entry{{Type: User, ID: 3, Level: Read}}})}},
			listed: true, rootLvl: Read},
		{name: "a drop box at the root: as always", p: alex, s: shared,
			root:   Node{Entries: []Entry{{Type: User, ID: 1, Level: Drop}}},
			ways:   []Way{{dir("rh", grant(Read))}},
			listed: true, rootLvl: Drop},
		{name: "an admin reaches the root", p: admin, s: shared, root: root,
			ways:   []Way{{dir("rh", grant(Read))}},
			listed: true, rootLvl: Full},
		{name: "a mounted space that hides dot names: a dot folder ends the way", p: alex, s: mounted, hideDots: true, root: root,
			ways: []Way{
				{dir(".cache", closed), dir("rh", grant(Read))},
				{dir("a", closed), dir(".rh", grant(Read))},
				{dir("b", closed), dir("compta", grant(Read))},
			},
			listed: true, open: []string{"compta"}, passages: []string{"b"}},
		{name: "a mounted space that shows dot names", p: alex, s: mounted, root: root,
			ways:   []Way{{dir(".team", closed), dir("rh", grant(Read))}},
			listed: true, open: []string{"rh"}, passages: []string{".team"}},
		{name: "two ways share their passages", p: alex, s: shared, root: root,
			ways: []Way{
				{dir("s", closed), dir("rh", grant(Read))},
				{dir("s", closed), dir("it", closed), dir("ops", grant(Drop))},
			},
			listed: true, open: []string{"ops", "rh"}, passages: []string{"it", "s"}},
	}
	for _, c := range cases {
		o := OutlineOf(c.p, c.s, c.hideDots, c.root, c.ways)
		if o.Listed() != c.listed {
			t.Errorf("%s: Listed = %v, want %v", c.name, o.Listed(), c.listed)
		}
		if o.Root != c.rootLvl {
			t.Errorf("%s: Root = %v, want %v", c.name, o.Root, c.rootLvl)
		}
		if got := outlineKeys(o.Open); !slices.Equal(got, c.open) && len(got)+len(c.open) > 0 {
			t.Errorf("%s: Open = %v, want %v", c.name, got, c.open)
		}
		if got := outlineKeys(o.Passages); !slices.Equal(got, c.passages) && len(got)+len(c.passages) > 0 {
			t.Errorf("%s: Passages = %v, want %v", c.name, got, c.passages)
		}
	}
}

func TestOutlineOfPersonalSpace(t *testing.T) {
	t.Parallel()
	personal := Space{Kind: Personal, OwnerID: 1}
	ways := []Way{{dir("a", Node{Entries: []Entry{{Type: User, ID: 2, Level: Full}}})}}
	if o := OutlineOf(Person{UserID: 2, IsAdmin: true}, personal, false, Node{}, ways); o.Listed() {
		t.Error("somebody else's personal space is listed")
	}
	if o := OutlineOf(Person{UserID: 1}, personal, false, Node{}, nil); o.Root != Full || !o.Listed() {
		t.Errorf("the owner: Root = %v, Listed = %v", o.Root, o.Listed())
	}
}

func TestOutlinePassageAndShows(t *testing.T) {
	t.Parallel()
	o := Outline{Open: map[string]bool{"rh": true}, Passages: map[string]bool{"s": true}}
	for id, want := range map[string]bool{"": true, "s": true, "rh": false, "x": false} {
		if got := o.Passage(id); got != want {
			t.Errorf("Passage(%q) = %v, want %v", id, got, want)
		}
	}
	for id, want := range map[string]bool{"s": true, "rh": true, "x": false, "": false} {
		if got := o.Shows(id); got != want {
			t.Errorf("Shows(%q) = %v, want %v", id, got, want)
		}
	}
	if (Outline{Passages: map[string]bool{"s": true}}).Passage("") {
		t.Error("a root that leads nowhere is a passage")
	}
	if (Outline{Root: Read, Open: map[string]bool{"rh": true}}).Passage("") {
		t.Error("a root the person lists is a passage")
	}
}

func TestGrants(t *testing.T) {
	t.Parallel()
	alex := Person{UserID: 1, GroupIDs: []int64{10}}
	cases := []struct {
		name string
		n    Node
		want bool
	}{
		{"no entries", Node{}, false},
		{"an entry for the person", Node{Entries: []Entry{{Type: User, ID: 1, Level: Drop}}}, true},
		{"an entry for their group", grant(Read), true},
		{"an entry for somebody else", Node{Entries: []Entry{{Type: User, ID: 2, Level: Full}}}, false},
		{"an entry of level none", grant(None), false},
	}
	for _, c := range cases {
		if got := Grants(alex, c.n); got != c.want {
			t.Errorf("%s: Grants = %v, want %v", c.name, got, c.want)
		}
	}
}
