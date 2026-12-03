package access

import "testing"

// Every case of what a person learns of a link's node, and of what appears
// on a node: the rules alone, without the database.
func TestSightOfLink(t *testing.T) {
	cases := []struct {
		state            LinkNodeState
		readable, madeIt bool
		want             LinkSight
	}{
		{LinkNodeLive, true, true, SightLive},
		{LinkNodeLive, true, false, SightLive},        // shared with them, linked by another
		{LinkNodeLive, false, true, SightUnavailable}, // they lost access
		{LinkNodeLive, false, false, SightUnavailable},
		{LinkNodeTrashed, true, true, SightTrashed},
		{LinkNodeTrashed, true, false, SightTrashed},
		{LinkNodeTrashed, false, true, SightUnavailable}, // not in their trash: not told it is there
		{LinkNodeTrashed, false, false, SightUnavailable},
		{LinkNodeGone, true, true, SightGone}, // readable means nothing once gone
		{LinkNodeGone, false, true, SightGone},
		{LinkNodeGone, true, false, SightUnavailable},
		{LinkNodeGone, false, false, SightUnavailable},
		{LinkNodeState(9), true, true, SightUnavailable},
	}
	for _, c := range cases {
		if got := SightOfLink(c.state, c.readable, c.madeIt); got != c.want {
			t.Errorf("SightOfLink(%d, readable %v, madeIt %v) = %v, want %v", c.state, c.readable, c.madeIt, got, c.want)
		}
	}
	// A person who cannot read the node cannot tell a trashed node from a
	// deleted one, unless they made the link.
	if SightOfLink(LinkNodeTrashed, false, false) != SightOfLink(LinkNodeGone, false, false) {
		t.Error("trashed and gone differ for a person who cannot read the node")
	}
	names := map[LinkSight]string{
		SightLive: "live", SightTrashed: "trashed", SightGone: "gone",
		SightUnavailable: "unavailable", LinkSight(7): "unavailable",
	}
	for s, name := range names {
		if s.String() != name {
			t.Errorf("%d.String() = %q, want %q", s, s.String(), name)
		}
	}
}

func TestShowLinkedObjectAndLinkedByMe(t *testing.T) {
	for _, readable := range []bool{false, true} {
		for _, visible := range []bool{false, true} {
			if got := ShowLinkedObject(readable, visible); got != (readable && visible) {
				t.Errorf("ShowLinkedObject(%v, %v) = %v", readable, visible, got)
			}
			for _, mine := range []bool{false, true} {
				for _, madeIt := range []bool{false, true} {
					want := readable && visible && mine && madeIt
					if got := LinkedByMe(readable, visible, mine, madeIt); got != want {
						t.Errorf("LinkedByMe(%v, %v, %v, %v) = %v", readable, visible, mine, madeIt, got)
					}
				}
			}
		}
	}
}
