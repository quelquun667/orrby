package addonaccess

import (
	"errors"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"
)

func TestAllowed(t *testing.T) {
	chosen := Rule{Users: []int64{3}, Groups: []int64{10, 20}}
	cases := []struct {
		name string
		r    Rule
		p    Person
		want bool
	}{
		{"everyone", EveryoneRule, Person{UserID: 9}, true},
		{"everyone, no account", EveryoneRule, Person{}, true},
		{"account listed", chosen, Person{UserID: 3}, true},
		{"account listed, groups unknown", chosen, Person{UserID: 3, GroupIDs: nil}, true},
		{"one group of two listed", chosen, Person{UserID: 4, GroupIDs: []int64{11, 20}}, true},
		{"no group listed", chosen, Person{UserID: 4, GroupIDs: []int64{11, 12}}, false},
		{"group listed but the account has no group", chosen, Person{UserID: 4}, false},
		{"empty list: nobody", Rule{}, Person{UserID: 3, GroupIDs: []int64{10}}, false},
		{"empty, non-nil lists: nobody", Rule{Users: []int64{}, Groups: []int64{}}, Person{UserID: 1}, false},
		// An administrator is a person like any other: Person has no
		// IsAdmin, the rule holds for them too.
		{"administrator not listed", Rule{Users: []int64{5}}, Person{UserID: 1}, false},
		{"id zero never matches", Rule{Users: []int64{0}, Groups: []int64{0}}, Person{UserID: 0, GroupIDs: []int64{0}}, false},
		{"negative ids never match", Rule{Users: []int64{-1}, Groups: []int64{-2}}, Person{UserID: -1, GroupIDs: []int64{-2}}, false},
		{"a negative group does not hide a listed one", chosen, Person{UserID: -1, GroupIDs: []int64{-10, 10}}, true},
	}
	for _, c := range cases {
		if got := Allowed(c.r, c.p); got != c.want {
			t.Errorf("%s: Allowed(%+v, %+v) = %v, want %v", c.name, c.r, c.p, got, c.want)
		}
	}
}

func TestNeedsGroups(t *testing.T) {
	cases := []struct {
		name string
		r    Rule
		user int64
		want bool
	}{
		{"everyone", EveryoneRule, 3, false},
		{"no group", Rule{Users: []int64{4}}, 3, false},
		{"account listed itself", Rule{Users: []int64{3}, Groups: []int64{10}}, 3, false},
		{"groups, account not listed", Rule{Users: []int64{4}, Groups: []int64{10}}, 3, true},
		{"groups only", Rule{Groups: []int64{10}}, 3, true},
		{"no account", Rule{Users: []int64{0}, Groups: []int64{10}}, 0, true},
	}
	for _, c := range cases {
		if got := NeedsGroups(c.r, c.user); got != c.want {
			t.Errorf("%s: NeedsGroups = %v, want %v", c.name, got, c.want)
		}
		// Whenever NeedsGroups says no, Allowed answers the same without
		// the groups as with any of them.
		if !c.want {
			without := Allowed(c.r, Person{UserID: c.user})
			with := Allowed(c.r, Person{UserID: c.user, GroupIDs: []int64{10, 20}})
			if without != with {
				t.Errorf("%s: NeedsGroups said no, but the groups change Allowed (%v, %v)", c.name, without, with)
			}
		}
	}
}

func TestNormalize(t *testing.T) {
	in := Rule{Users: []int64{5, 3, 5, 1}, Groups: []int64{9, 9, 2}}
	got := Normalize(in)
	want := Rule{Users: []int64{1, 3, 5}, Groups: []int64{2, 9}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("Normalize = %+v, want %+v", got, want)
	}
	if !slices.Equal(in.Users, []int64{5, 3, 5, 1}) {
		t.Errorf("Normalize changed its argument: %v", in.Users)
	}
	if e := Normalize(EveryoneRule); !e.Everyone || e.Users == nil || e.Groups == nil || len(e.Users)+len(e.Groups) != 0 {
		t.Errorf("Normalize(everyone) = %+v", e)
	}
	// Everyone is kept as is, entries and all: Check refuses that pair.
	if e := Normalize(Rule{Everyone: true, Users: []int64{2, 2}}); !e.Everyone || !slices.Equal(e.Users, []int64{2}) {
		t.Errorf("Normalize(everyone with entries) = %+v", e)
	}
}

func TestCheck(t *testing.T) {
	many := func(n int) []int64 {
		out := make([]int64, n)
		for i := range out {
			out[i] = int64(i + 1)
		}
		return out
	}
	cases := []struct {
		name string
		r    Rule
		want error
	}{
		{"everyone", EveryoneRule, nil},
		{"nobody", Rule{}, nil},
		{"chosen", Rule{Users: []int64{1}, Groups: []int64{1}}, nil},
		{"everyone with an account", Rule{Everyone: true, Users: []int64{1}}, ErrEveryoneWithEntries},
		{"everyone with a group", Rule{Everyone: true, Groups: []int64{1}}, ErrEveryoneWithEntries},
		{"200 entries", Rule{Users: many(150), Groups: many(50)}, nil},
		{"201 entries", Rule{Users: many(150), Groups: many(51)}, ErrTooMany},
		{"201 listed, 200 once duplicates are dropped", Rule{Users: append(many(150), 1), Groups: many(50)}, nil},
		{"account id zero", Rule{Users: []int64{0}}, ErrBadID},
		{"negative group id", Rule{Groups: []int64{4, -1}}, ErrBadID},
	}
	for _, c := range cases {
		if err := Check(c.r); !errors.Is(err, c.want) || (c.want == nil && err != nil) {
			t.Errorf("%s: Check = %v, want %v", c.name, err, c.want)
		}
	}
}

func TestReach(t *testing.T) {
	members := map[int64][]int64{10: {1, 2, 3}, 20: {3, 4}, 30: {}}
	enabled := map[int64]bool{1: true, 2: true, 3: true, 4: false, 5: true, 6: true}
	cases := []struct {
		name string
		r    Rule
		want int
	}{
		{"an account in two groups counts once", Rule{Groups: []int64{10, 20}}, 3},
		{"a disabled account does not count", Rule{Users: []int64{4}}, 0},
		{"a disabled member does not count", Rule{Groups: []int64{20}}, 1},
		{"an empty group", Rule{Groups: []int64{30}}, 0},
		{"an unknown group", Rule{Groups: []int64{99}}, 0},
		{"listed and member counts once", Rule{Users: []int64{1, 5}, Groups: []int64{10}}, 4},
		{"nobody", Rule{}, 0},
		{"everyone: the enabled accounts", EveryoneRule, 5},
	}
	for _, c := range cases {
		if got := Reach(c.r, members, enabled); got != c.want {
			t.Errorf("%s: Reach = %d, want %d", c.name, got, c.want)
		}
	}
}

func TestChanges(t *testing.T) {
	chosen := Rule{Users: []int64{7, 3}, Groups: []int64{20, 10}}
	cases := []struct {
		name          string
		before, after Rule
		want          []Change
	}{
		{"nothing", chosen, Rule{Users: []int64{3, 7, 3}, Groups: []int64{10, 20}}, nil},
		{"nothing, everyone", EveryoneRule, EveryoneRule, nil},
		{"mode only", EveryoneRule, Rule{}, []Change{{Kind: "everyone", Old: true, New: false}}},
		{"mode only, back", Rule{}, EveryoneRule, []Change{{Kind: "everyone", Old: false, New: true}}},
		{"entries only", chosen, Rule{Users: []int64{3, 9}, Groups: []int64{5, 10}}, []Change{
			{Kind: "group", ID: 5, New: true},
			{Kind: "group", ID: 20, Old: true},
			{Kind: "user", ID: 7, Old: true},
			{Kind: "user", ID: 9, New: true},
		}},
		{"both", EveryoneRule, chosen, []Change{
			{Kind: "everyone", Old: true},
			{Kind: "group", ID: 10, New: true},
			{Kind: "group", ID: 20, New: true},
			{Kind: "user", ID: 3, New: true},
			{Kind: "user", ID: 7, New: true},
		}},
		{"both, back to everyone", chosen, EveryoneRule, []Change{
			{Kind: "everyone", New: true},
			{Kind: "group", ID: 10, Old: true},
			{Kind: "group", ID: 20, Old: true},
			{Kind: "user", ID: 3, Old: true},
			{Kind: "user", ID: 7, Old: true},
		}},
	}
	for _, c := range cases {
		if got := Changes(c.before, c.after); !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s: Changes =\n%+v\nwant\n%+v", c.name, got, c.want)
		}
	}
}

// The package stays pure: it imports nothing but errors, slices and cmp.
func TestPure(t *testing.T) {
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	allowed := map[string]bool{"errors": true, "slices": true, "cmp": true}
	for _, name := range files {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		src, err := os.ReadFile(name) //nolint:gosec // G304: a file of this package
		if err != nil {
			t.Fatal(err)
		}
		f, err := parser.ParseFile(token.NewFileSet(), name, src, parser.ImportsOnly)
		if err != nil {
			t.Fatal(err)
		}
		for _, imp := range f.Imports {
			p, _ := strconv.Unquote(imp.Path.Value)
			if !allowed[p] {
				t.Errorf("%s imports %s", name, p)
			}
		}
	}
}
