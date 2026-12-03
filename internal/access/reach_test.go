package access

import "testing"

func TestSpaceReach(t *testing.T) {
	t.Parallel()
	alex := Person{UserID: 1, GroupIDs: []int64{10}}
	admin := Person{UserID: 2, IsAdmin: true}
	shared := Space{Kind: Shared}
	mounted := Space{Kind: Mounted}
	personal := Space{Kind: Personal, OwnerID: 1}

	cases := []struct {
		name     string
		p        Person
		s        Space
		level    Level
		narrowed bool
		want     Reach
	}{
		{"owner of a personal space", alex, personal, Full, false, ReachAll},
		{"owner, whatever is below", alex, personal, Full, true, ReachAll},
		{"somebody else's personal space", admin, personal, None, false, ReachNone},
		{"admin of a shared space", admin, shared, Full, false, ReachAll},
		{"admin, whatever is below", admin, shared, Full, true, ReachAll},
		{"admin of a mounted space", admin, mounted, Full, true, ReachAll},
		{"read at the root, nothing narrowed", alex, shared, Read, false, ReachAll},
		{"write at the root, nothing narrowed", alex, shared, Write, false, ReachAll},
		{"read at the root, a restrictive entry or a hidden folder below", alex, shared, Read, true, ReachSome},
		{"read at the root of a mounted space that hides dot names", alex, mounted, Read, true, ReachSome},
		{"drop box at the root", alex, shared, Drop, false, ReachNone},
		{"drop box at the root, narrowed", alex, shared, Drop, true, ReachNone},
		{"no access at the root", alex, shared, None, false, ReachNone},
	}
	for _, c := range cases {
		if got := SpaceReach(c.p, c.s, c.level, c.narrowed); got != c.want {
			t.Errorf("%s: SpaceReach = %d, want %d", c.name, got, c.want)
		}
	}
}
