package sharing

import (
	"errors"
	"testing"

	"github.com/quelquun667/orrby/internal/access"
)

func TestCanCreateNow(t *testing.T) {
	ok := CreatorState{Exists: true, Level: access.Write, MayCreateLinks: true}
	live := ItemState{Exists: true}
	with := func(edit func(*CreatorState)) CreatorState {
		c := ok
		edit(&c)
		return c
	}
	cases := []struct {
		name    string
		kind    Kind
		creator CreatorState
		item    ItemState
		isDir   bool
		want    bool
	}{
		{"write and the permission", Share, ok, live, false, true},
		{"full on a folder, drop", Drop, with(func(c *CreatorState) { c.Level = access.Full }), live, true, true},
		{"permission lost", Share, with(func(c *CreatorState) { c.MayCreateLinks = false }), live, false, false},
		{"level down to read", Share, with(func(c *CreatorState) { c.Level = access.Read }), live, false, false},
		{"level drop only", Drop, with(func(c *CreatorState) { c.Level = access.Drop }), live, true, false},
		{"no access", Share, with(func(c *CreatorState) { c.Level = access.None }), live, false, false},
		{"account deleted", Share, CreatorState{}, live, false, false},
		{"account disabled", Share, with(func(c *CreatorState) { c.Disabled = true }), live, false, false},
		{"item in the trash", Share, ok, ItemState{Exists: true, Trashed: true}, false, false},
		{"item deleted for good", Share, ok, ItemState{}, false, false},
		{"drop link on a file", Drop, ok, live, false, false},
	}
	for _, c := range cases {
		if got := CanCreateNow(c.kind, c.creator, c.item, c.isDir); got != c.want {
			t.Errorf("%s: CanCreateNow = %v, want %v", c.name, got, c.want)
		}
	}
}

// Turning a link off is always allowed; its options change only while the
// owner could create it now (owner's decision, 2026-12-02). There is no
// route that deletes one link: turning it off is for good.
func TestMayEditLink(t *testing.T) {
	cases := []struct {
		canCreate bool
		action    LinkAction
		want      error
	}{
		{true, EditOptions, nil},
		{true, TurnOff, nil},
		{false, EditOptions, ErrOptionsLocked},
		{false, TurnOff, nil},
	}
	for _, c := range cases {
		got := MayEditLink(c.canCreate, c.action)
		if !errors.Is(got, c.want) || (c.want == nil) != (got == nil) {
			t.Errorf("MayEditLink(%v, %d) = %v, want %v", c.canCreate, c.action, got, c.want)
		}
	}
}
