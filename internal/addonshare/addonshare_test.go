package addonshare

import (
	"errors"
	"go/parser"
	"go/token"
	"reflect"
	"slices"
	"strconv"
	"testing"

	"github.com/quelquun667/orrby/internal/addonaccess"
)

// TestLevel is the truth table of the contract: owner 1, person 2 in the
// groups 10 and 11 unless said otherwise.
func TestLevel(t *testing.T) {
	p := addonaccess.Person{UserID: 2, GroupIDs: []int64{10, 11}}
	owner := addonaccess.Person{UserID: 1, GroupIDs: []int64{10, 11}}
	u := func(id int64, l Level) Entry { return Entry{Kind: KindUser, ID: id, Level: l} }
	g := func(id int64, l Level) Entry { return Entry{Kind: KindGroup, ID: id, Level: l} }
	cases := []struct {
		n       int
		allowed bool
		owner   int64
		p       addonaccess.Person
		entries []Entry
		want    Level
	}{
		{1, false, 1, owner, nil, None},
		{2, false, 1, p, []Entry{u(2, Edit)}, None},
		{3, true, 1, owner, nil, Owner},
		{4, true, 1, owner, []Entry{u(1, Read)}, Owner},
		{5, true, 1, p, nil, None},
		{6, true, 1, p, []Entry{u(2, Read)}, Read},
		{7, true, 1, p, []Entry{u(2, Edit)}, Edit},
		{8, true, 1, p, []Entry{g(10, Read)}, Read},
		{9, true, 1, p, []Entry{g(10, Read), g(11, Edit)}, Edit},
		{10, true, 1, p, []Entry{u(2, Read), g(11, Edit)}, Edit},
		{11, true, 1, p, []Entry{u(2, Edit), g(10, Read)}, Edit},
		{12, true, 1, p, []Entry{g(12, Edit)}, None},
		{13, true, 1, p, []Entry{u(3, Edit)}, None},
		{14, true, 1, addonaccess.Person{UserID: 2}, []Entry{g(10, Edit)}, None},
		{15, true, 1, p, []Entry{u(2, Owner)}, None},
		{16, true, 1, p, []Entry{u(2, Level(0))}, None},
		{17, true, 1, addonaccess.Person{UserID: 0, GroupIDs: []int64{10}}, []Entry{u(0, Edit)}, None},
		{18, true, 1, addonaccess.Person{UserID: -2, GroupIDs: []int64{10}}, []Entry{u(-2, Edit)}, None},
		{19, true, 1, addonaccess.Person{UserID: 2, GroupIDs: []int64{0, 10}}, []Entry{g(0, Edit)}, None},
		{20, true, 0, p, []Entry{u(2, Edit)}, None},
		// 21: an administrator is a person like any other (Person has no
		// IsAdmin): without an entry, nothing.
		{21, true, 1, p, nil, None},
		{22, true, 1, p, []Entry{u(2, Read), u(2, Read)}, Read},
		// Beyond the table: an unknown kind never matches, and an entry of
		// level Owner (illegal) does not hide a lower legal one.
		{23, true, 1, p, []Entry{{Kind: "everyone", ID: 2, Level: Edit}}, None},
		{24, true, 1, p, []Entry{u(2, Owner), g(10, Read)}, Read},
		{25, true, 1, p, []Entry{g(10, Edit), u(2, Read)}, Edit},
	}
	for _, c := range cases {
		if got := Decide(c.owner, c.entries, c.p, c.allowed); got != c.want {
			t.Errorf("case %d: Decide = %d, want %d", c.n, got, c.want)
		}
	}
}

// TestAllows is the table of the study (2.5): 7 actions by 4 levels.
func TestAllows(t *testing.T) {
	want := map[Action][4]bool{ // None, Read, Edit, Owner
		View:    {false, true, true, true},
		Write:   {false, false, true, true},
		Arrange: {false, true, true, true},
		Manage:  {false, false, false, true},
		Share:   {false, false, false, true},
		Link:    {false, false, false, true},
		Export:  {false, false, false, true},
	}
	if len(want) != 7 {
		t.Fatal("seven actions")
	}
	for a, row := range want {
		for l := None; l <= Owner; l++ {
			if got := Allows(l, a); got != row[l] {
				t.Errorf("Allows(%d, %d) = %v, want %v", l, a, got, row[l])
			}
		}
	}
	if Allows(Owner, Action(99)) {
		t.Error("an unknown action is never allowed")
	}
}

func TestNormalize(t *testing.T) {
	in := []Entry{
		{KindUser, 5, Read}, {KindGroup, 9, Read}, {KindUser, 3, Edit},
		{KindUser, 5, Edit}, {KindGroup, 2, Edit}, {KindGroup, 9, Read}, {KindUser, 3, Read},
	}
	keep := slices.Clone(in)
	got := Normalize(in)
	want := []Entry{{KindGroup, 2, Edit}, {KindGroup, 9, Read}, {KindUser, 3, Edit}, {KindUser, 5, Edit}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("Normalize = %v, want %v", got, want)
	}
	if !reflect.DeepEqual(in, keep) {
		t.Error("Normalize changed its argument")
	}
	if n := Normalize(nil); n == nil || len(n) != 0 {
		t.Errorf("Normalize(nil) = %#v, want an empty list", n)
	}
}

func TestCheck(t *testing.T) {
	many := func(n int) []Entry {
		out := make([]Entry, n)
		for i := range out {
			out[i] = Entry{KindUser, int64(i + 2), Read}
		}
		return out
	}
	cases := []struct {
		name    string
		entries []Entry
		want    error
	}{
		{"none", nil, nil},
		{"one of each", []Entry{{KindUser, 2, Read}, {KindGroup, 1, Edit}}, nil},
		{"200 pass", many(200), nil},
		{"201 refused", many(201), ErrTooMany},
		{"201 with a duplicate: 200 after Normalize", append(many(200), Entry{KindUser, 2, Edit}), nil},
		{"the owner names itself", []Entry{{KindUser, 1, Read}}, ErrSelf},
		{"a group of the owner's id is fine", []Entry{{KindGroup, 1, Read}}, nil},
		{"unknown kind", []Entry{{"everyone", 2, Read}}, ErrBadEntry},
		{"id zero", []Entry{{KindUser, 0, Read}}, ErrBadEntry},
		{"negative group", []Entry{{KindGroup, -3, Read}}, ErrBadEntry},
		{"level none", []Entry{{KindUser, 2, None}}, ErrBadEntry},
		{"level owner", []Entry{{KindUser, 2, Owner}}, ErrBadEntry},
	}
	for _, c := range cases {
		if err := Check(1, c.entries); !errors.Is(err, c.want) || (c.want == nil && err != nil) {
			t.Errorf("%s: Check = %v, want %v", c.name, err, c.want)
		}
	}
}

func TestChanges(t *testing.T) {
	before := []Entry{{KindUser, 3, Read}, {KindGroup, 7, Read}, {KindUser, 4, Edit}}
	after := []Entry{{KindGroup, 7, Edit}, {KindUser, 4, Edit}, {KindUser, 9, Read}, {KindGroup, 2, Read}}
	got := Changes(before, after)
	want := []Change{
		{KindGroup, 2, None, Read},
		{KindGroup, 7, Read, Edit},
		{KindUser, 3, Read, None},
		{KindUser, 9, None, Read},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("Changes = %v, want %v", got, want)
	}
	if c := Changes(before, slices.Clone(before)); len(c) != 0 {
		t.Errorf("no change: %v", c)
	}
	if c := Changes(nil, nil); len(c) != 0 {
		t.Errorf("nothing: %v", c)
	}
}

// TestImports keeps the package pure: errors, slices and addonaccess only.
func TestImports(t *testing.T) {
	f, err := parser.ParseFile(token.NewFileSet(), "addonshare.go", nil, parser.ImportsOnly)
	if err != nil {
		t.Fatal(err)
	}
	allowed := map[string]bool{"errors": true, "slices": true, "github.com/quelquun667/orrby/internal/addonaccess": true}
	for _, imp := range f.Imports {
		path, _ := strconv.Unquote(imp.Path.Value)
		if !allowed[path] {
			t.Errorf("addonshare imports %s", path)
		}
	}
}
