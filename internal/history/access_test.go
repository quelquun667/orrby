package history

import (
	"testing"

	"github.com/quelquun667/orrby/internal/access"
	"github.com/quelquun667/orrby/internal/addon"
)

// The rights at a date, without a database.

var (
	sam      = access.Person{UserID: 2}
	admin    = access.Person{UserID: 3, IsAdmin: true}
	shared   = access.Space{Kind: access.Shared}
	samRead  = []access.Entry{{Type: access.User, ID: 2, Level: access.Read}}
	samFull  = []access.Entry{{Type: access.User, ID: 2, Level: access.Full}}
	hiddenNo = access.Node{InheritACL: false, HiddenWithoutAccess: true}
)

func TestSeesAt(t *testing.T) {
	root := Chain(nil, samRead)
	tests := []struct {
		name   string
		j      Judge
		folder access.Chain
		item   Step
		want   bool
	}{
		{"plain item in a listable folder", Judge{Person: sam, Space: shared}, root, Step{Exists: true, Node: access.Node{InheritACL: true}}, true},
		{"item hidden today", Judge{Person: sam, Space: shared}, root, Step{Exists: true, Node: hiddenNo}, false},
		{"item hidden today, admin", Judge{Person: admin, Space: shared}, root, Step{Exists: true, Node: hiddenNo}, true},
		{"folder not listable", Judge{Person: sam, Space: shared}, Chain(nil, nil), Step{Exists: true, Node: access.Node{InheritACL: true}}, false},
		{"folder under a folder hidden today", Judge{Person: sam, Space: shared},
			Chain([]Step{{Exists: true, Node: access.Node{InheritACL: true}}, {Exists: true, Node: hiddenNo}}, samRead),
			Step{Exists: true, Node: access.Node{InheritACL: true}}, false},
		{"gone, not narrowed", Judge{Person: sam, Space: shared}, root, Step{}, true},
		{"gone, narrowed, read only", Judge{Person: sam, Space: shared}, root, Step{Narrowed: true}, false},
		{"gone, narrowed, manage", Judge{Person: sam, Space: shared}, Chain(nil, samFull), Step{Narrowed: true}, true},
		{"other's personal space", Judge{Person: sam, Space: access.Space{Kind: access.Personal, OwnerID: 1}}, root,
			Step{Exists: true, Node: access.Node{InheritACL: true}}, false},
		{"other's personal space, admin", Judge{Person: admin, Space: access.Space{Kind: access.Personal, OwnerID: 1}}, root,
			Step{Exists: true, Node: access.Node{InheritACL: true}}, false},
		{"drop box lists nothing", Judge{Person: sam, Space: shared},
			Chain(nil, []access.Entry{{Type: access.User, ID: 2, Level: access.Drop}}), Step{Exists: true, Node: access.Node{InheritACL: true}}, false},
		{"gone folder that was narrowed hides below it", Judge{Person: sam, Space: shared},
			Chain([]Step{{Narrowed: true}}, samFull), Step{Exists: true, Node: access.Node{InheritACL: true}}, false},
	}
	for _, tt := range tests {
		if got := SeesAt(tt.j, tt.folder, tt.item); got != tt.want {
			t.Errorf("%s: SeesAt = %v, want %v", tt.name, got, tt.want)
		}
	}
}

func TestFolderListableReadOnlyAndEmpty(t *testing.T) {
	j := Judge{Person: sam, Space: shared, ReadOnly: true}
	if !j.FolderListable(Chain(nil, samFull)) || j.Level(Chain(nil, samFull)) != access.Read {
		t.Error("read-only space: listable at read")
	}
	if j.FolderListable(nil) {
		t.Error("an empty chain is not listable")
	}
}

func TestNowOf(t *testing.T) {
	tests := []struct {
		f        NowFacts
		want     addon.ItemNow
		wantName string
	}{
		{NowFacts{}, addon.ItemGone, ""},
		{NowFacts{Exists: true, Name: "secret"}, addon.ItemElsewhere, ""},
		{NowFacts{Exists: true, Reachable: true, Trashed: true, Name: "x"}, addon.ItemTrashed, ""},
		{NowFacts{Exists: true, Reachable: true, Name: "b"}, addon.ItemMoved, "b"},
		{NowFacts{Exists: true, Reachable: true, SameParent: true, Name: "b"}, addon.ItemRenamed, "b"},
		{NowFacts{Exists: true, Reachable: true, SameParent: true, SameName: true, Name: "a"}, addon.ItemContent, ""},
		{NowFacts{Exists: true, Reachable: true, SameParent: true, SameName: true, SameContent: true, Name: "a"}, addon.ItemSame, ""},
	}
	for _, tt := range tests {
		got, name := NowOf(tt.f)
		if got != tt.want || name != tt.wantName {
			t.Errorf("NowOf(%+v) = %s %q, want %s %q", tt.f, got, name, tt.want, tt.wantName)
		}
	}
}

func TestUsageView(t *testing.T) {
	alexSpace := access.Space{Kind: access.Personal, OwnerID: 1}
	tests := []struct {
		name        string
		p           access.Person
		s           access.Space
		level       access.Level
		narrowed    bool
		shown, full bool
	}{
		{"owner", access.Person{UserID: 1}, alexSpace, access.None, false, true, true},
		{"admin, another's personal space: bytes only", admin, alexSpace, access.None, false, true, false},
		{"someone else's personal space", sam, alexSpace, access.None, false, false, false},
		{"shared, reaches all", sam, shared, access.Read, false, true, true},
		{"shared, narrowed", sam, shared, access.Read, true, false, false},
		{"shared, no access", sam, shared, access.None, false, false, false},
		{"shared, admin, narrowed", admin, shared, access.None, true, true, true},
		{"mounted", admin, access.Space{Kind: access.Mounted}, access.Full, false, false, false},
	}
	for _, tt := range tests {
		shown, full := UsageView(tt.p, tt.s, tt.level, tt.narrowed)
		if shown != tt.shown || full != tt.full {
			t.Errorf("%s: UsageView = %v %v, want %v %v", tt.name, shown, full, tt.shown, tt.full)
		}
	}
}
