package sharing

import "testing"

// #329, #359: an entry of a public zip already begun goes while the link
// serves what it counted, no password was set or changed since the zip
// began, and nothing on its way below the link's item is hidden (the
// zipped folder included, when it is below the item).
func TestZipEntryFate(t *testing.T) {
	link := Link{Kind: Share, NodeID: "item"}
	seen := Child{Steps: []Step{{ID: "f"}, {ID: "d"}, {ID: "item", Hidden: true}}}
	hidden := Child{Steps: []Step{{ID: "f"}, {ID: "d", Hidden: true}, {ID: "item"}}}
	// The zip of the subfolder "sub" below the item: "sub" hidden since,
	// or moved out of the item (its way up no longer reaches it).
	subHidden := Child{Steps: []Step{{ID: "f"}, {ID: "sub", Hidden: true}, {ID: "item"}}}
	movedOut := Child{Steps: []Step{{ID: "f"}, {ID: "sub"}, {ID: "elsewhere"}}}
	active := ZipRun{State: Active}
	for _, c := range []struct {
		name string
		run  ZipRun
		node Child
		want ZipFate
	}{
		{"active", active, seen, ZipSend},
		{"its own count reached the limit", ZipRun{State: Exhausted}, seen, ZipSend},
		{"hidden since", active, hidden, ZipSkip},
		{"the zipped subfolder hidden since", active, subHidden, ZipSkip},
		{"the zipped subfolder moved out of the item", active, movedOut, ZipSkip},
		{"gone", active, Child{}, ZipSkip},
		{"disabled", ZipRun{State: Disabled}, seen, ZipStop},
		{"expired", ZipRun{State: Expired}, seen, ZipStop},
		{"deleted", ZipRun{State: Deleted}, seen, ZipStop},
		{"trashed", ZipRun{State: Trashed}, seen, ZipStop},
		{"broken", ZipRun{State: Broken}, hidden, ZipStop},
		{"password set", ZipRun{State: Active, PasswordNow: "h2"}, seen, ZipStop},
		{"password changed", ZipRun{State: Active, PasswordAtStart: "h1", PasswordNow: "h2"}, seen, ZipStop},
		{"password removed", ZipRun{State: Active, PasswordAtStart: "h1"}, seen, ZipSend},
		{"password kept", ZipRun{State: Active, PasswordAtStart: "h1", PasswordNow: "h1"}, seen, ZipSend},
	} {
		if got := ZipEntryFate(c.run, link, c.node); got != c.want {
			t.Errorf("%s: %v, want %v", c.name, got, c.want)
		}
	}
}
