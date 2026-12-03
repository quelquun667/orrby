package access

import (
	"math/rand/v2"
	"reflect"
	"testing"
)

func TestExplainSources(t *testing.T) {
	tests := []struct {
		name  string
		p     int64
		s     Space
		chain Chain
		want  Explanation
	}{
		{
			name:  "nothing",
			p:     kim,
			s:     shared,
			chain: Chain{inherits(), root(group(everyone, Read))},
			want:  Explanation{Level: None, Source: SourceNone, At: -1, StopsAt: -1},
		},
		{
			name:  "a group entry on the root",
			p:     alex,
			s:     shared,
			chain: Chain{inherits(), inherits(), root(group(everyone, Read))},
			want: Explanation{Level: Read, Source: SourceEntry, Entry: group(everyone, Read), At: 2,
				StopsAt: -1, Groups: []int64{everyone}},
		},
		{
			name: "the highest level wins, wherever it is",
			p:    alex,
			s:    shared,
			chain: Chain{
				inherits(group(trainees, Read)),
				inherits(),
				root(group(everyone, Write)),
			},
			want: Explanation{Level: Write, Source: SourceEntry, Entry: group(everyone, Write), At: 2,
				StopsAt: -1, Groups: []int64{trainees, everyone}},
		},
		{
			name: "at the same level the nearest node wins",
			p:    alex,
			s:    shared,
			chain: Chain{
				inherits(),
				inherits(group(trainees, Write)),
				root(user(alex, Write)),
			},
			want: Explanation{Level: Write, Source: SourceEntry, Entry: group(trainees, Write), At: 1,
				StopsAt: -1, Groups: []int64{trainees}},
		},
		{
			name: "on one node the person's own entry wins over a group's",
			p:    alex,
			s:    shared,
			chain: Chain{
				inherits(group(everyone, Full), user(alex, Full)),
				root(),
			},
			want: Explanation{Level: Full, Source: SourceEntry, Entry: user(alex, Full), At: 0,
				StopsAt: -1, Groups: []int64{everyone}},
		},
		{
			name: "a cut stops the walk, and groups above it do not play",
			p:    sam,
			s:    shared,
			chain: Chain{
				inherits(),
				breaks(group(hr, Read)),
				inherits(group(everyone, Full)),
				root(group(everyone, Full)),
			},
			want: Explanation{Level: Read, Source: SourceEntry, Entry: group(hr, Read), At: 1,
				StopsAt: 1, Groups: []int64{hr}},
		},
		{
			name: "a cut on the node itself with nothing for the person",
			p:    alex,
			s:    shared,
			chain: Chain{
				breaks(user(sam, Full)),
				root(group(everyone, Write)),
			},
			want: Explanation{Level: None, Source: SourceNone, At: -1, StopsAt: 0},
		},
		{
			name:  "the root's flag is ignored",
			p:     alex,
			s:     shared,
			chain: Chain{inherits(), Node{Entries: []Entry{user(alex, Drop)}}},
			want:  Explanation{Level: Drop, Source: SourceEntry, Entry: user(alex, Drop), At: 1, StopsAt: -1},
		},
		{
			name:  "the owner of a personal space",
			p:     alex,
			s:     personal(alex),
			chain: Chain{breaks(), root()},
			want:  Explanation{Level: Full, Source: SourceOwner, At: -1, StopsAt: 0},
		},
		{
			name:  "someone else in a personal space, an admin included",
			p:     admin,
			s:     personal(alex),
			chain: Chain{inherits(group(everyone, Full)), root()},
			want:  Explanation{Level: None, Source: SourceNone, At: -1, StopsAt: -1, Groups: []int64{everyone}},
		},
		{
			name:  "an admin on a mounted space",
			p:     admin,
			s:     mounted,
			chain: Chain{breaks(), root()},
			want:  Explanation{Level: Full, Source: SourceAdmin, At: -1, StopsAt: 0},
		},
		{
			name: "an admin without the admin flag (an API token) has only their entries",
			p:    kim,
			s:    mounted,
			chain: Chain{
				inherits(user(kim, Read)),
				root(),
			},
			want: Explanation{Level: Read, Source: SourceEntry, Entry: user(kim, Read), At: 0, StopsAt: -1},
		},
		{
			name: "hidden from a person without access",
			p:    kim,
			s:    shared,
			chain: Chain{
				inherits(),
				{Entries: []Entry{user(alex, Read)}, InheritACL: false, HiddenWithoutAccess: true},
				root(),
			},
			want: Explanation{Level: None, Source: SourceNone, At: -1, StopsAt: 1, Hidden: true},
		},
		{
			name: "a hidden folder is not hidden from a person with access",
			p:    alex,
			s:    shared,
			chain: Chain{
				{Entries: nil, InheritACL: true, HiddenWithoutAccess: true},
				root(user(alex, Read)),
			},
			want: Explanation{Level: Read, Source: SourceEntry, Entry: user(alex, Read), At: 1, StopsAt: -1},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := Explain(people[tt.p], tt.s, tt.chain)
			if !reflect.DeepEqual(got, tt.want) {
				t.Errorf("Explain = %+v\nwant      %+v", got, tt.want)
			}
		})
	}
}

// TestExplainFollowsEffective draws random chains: Explain's level is always
// Effective's, its entry always gives that level to the person on a node the
// walk reads, its hidden flag is the opposite of the walk of CanSee, and no
// group it names is outside the person's groups or off the walk.
func TestExplainFollowsEffective(t *testing.T) {
	rng := rand.New(rand.NewPCG(7, 11)) //nolint:gosec // seeded on purpose: the same 5,000 chains each run
	ids := []int64{alex, sam, admin, kim, trainees, everyone, hr}
	spaces := []Space{shared, mounted, personal(alex)}
	for range 5000 {
		chain := make(Chain, 1+rng.IntN(5))
		for i := range chain {
			for range rng.IntN(3) {
				e := Entry{Type: PrincipalType(rng.IntN(2)), ID: ids[rng.IntN(len(ids))], Level: Level(rng.IntN(5))}
				chain[i].Entries = append(chain[i].Entries, e)
			}
			chain[i].InheritACL = rng.IntN(3) > 0
			chain[i].HiddenWithoutAccess = rng.IntN(4) == 0
		}
		s := spaces[rng.IntN(len(spaces))]
		for _, p := range people {
			ex := Explain(p, s, chain)
			if ex.Level != Effective(p, s, chain) {
				t.Fatalf("level %v, Effective %v, chain %+v", ex.Level, Effective(p, s, chain), chain)
			}
			visible := true
			for i := range chain {
				visible = visible && CanSee(p, s, chain[i:])
			}
			if ex.Hidden == visible {
				t.Fatalf("hidden %v, visible %v", ex.Hidden, visible)
			}
			last := len(chain) - 1
			if ex.StopsAt >= 0 {
				last = ex.StopsAt
			}
			if ex.Source == SourceEntry {
				if ex.At < 0 || ex.At > last || !p.matches(ex.Entry) || ex.Entry.Level != ex.Level {
					t.Fatalf("bad entry %+v at %d (stops at %d)", ex.Entry, ex.At, ex.StopsAt)
				}
				found := false
				for _, e := range chain[ex.At].Entries {
					found = found || e == ex.Entry
				}
				if !found {
					t.Fatalf("entry %+v is not on node %d", ex.Entry, ex.At)
				}
			}
			if ex.Level > None && s.Kind != Personal && !p.IsAdmin && ex.Source != SourceEntry {
				t.Fatalf("level %v without an entry", ex.Level)
			}
			for _, g := range ex.Groups {
				onWalk := false
				for _, n := range chain[:last+1] {
					for _, e := range n.Entries {
						onWalk = onWalk || (e.Type == Group && e.ID == g)
					}
				}
				if !p.matches(Entry{Type: Group, ID: g}) || !onWalk {
					t.Fatalf("group %d is not the person's, or plays nowhere", g)
				}
			}
		}
	}
}
