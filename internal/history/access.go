package history

// Rights at a date: today's rights applied to the tree of then. Everything
// in this file is pure (no database), and tested on its own.
//
// The rule: the viewer sees in the past only what they could reach today by
// browsing. A folder is judged by its chain at the date asked (its folders
// then, from itself up to the space root), each folder of the chain with
// its access entries and flags of today; an item in it is shown when the
// folder may be listed and the item is not hidden from the viewer, as a
// listing of today shows it (visibleChildren in internal/api). A node
// deleted for good has lost its entries (they went by cascade): it is judged
// by the flag `narrowed` of its line (Step).
//
// B3 (Restore, RestoreVersion) uses the same functions: Judge.Level on a
// chain for the 403 rule ("edit" on the target and on what it brings back,
// access.Allows(level, access.Modify)), SeesAt to leave out what the viewer
// may not see, and Judge.Level below Modify on a node the viewer sees for
// SkipNoAccess.

import (
	"github.com/quelquun667/orrby/internal/access"
	"github.com/quelquun667/orrby/internal/addon"
	"github.com/quelquun667/orrby/internal/db/store"
)

// Judge is what holds for every node of one space, for one viewer.
type Judge struct {
	Person access.Person
	Space  access.Space
	// ReadOnly caps everyone at read (a read-only space).
	ReadOnly bool
}

// Level is the viewer's level on the first node of chain (its own node
// first, the space root last), read at most in a read-only space.
func (j Judge) Level(chain access.Chain) access.Level {
	level := access.Effective(j.Person, j.Space, chain)
	if j.ReadOnly && level > access.Read {
		level = access.Read
	}
	return level
}

// FolderListable reports whether the viewer may list the folder whose chain
// is given: a level that lists it (read at least: a drop box lists
// nothing), and no folder of the chain hidden from them.
func (j Judge) FolderListable(chain access.Chain) bool {
	if len(chain) == 0 || !access.Allows(j.Level(chain), access.List) {
		return false
	}
	for i := range chain {
		if !access.CanSee(j.Person, j.Space, chain[i:]) {
			return false
		}
	}
	return true
}

// Step is one node of a chain at a date: the node as the rights see it
// today. Exists is false for a node deleted for good since: it has no
// entries any more, and Narrowed (from its line) says whether it cut the
// inheritance or hid itself.
type Step struct {
	Exists   bool
	Node     access.Node // today's entries and flags, when Exists
	Narrowed bool        // when not Exists
}

// chainNode is a step as a node of an access chain. A folder deleted for
// good that was narrowed hides what is under it from everyone but those
// whose level does not come from a chain (an administrator in a shared
// space, the owner of a personal space).
func (s Step) chainNode() access.Node {
	switch {
	case s.Exists:
		return s.Node
	case s.Narrowed:
		return access.Node{InheritACL: false, HiddenWithoutAccess: true}
	}
	return access.Node{InheritACL: true}
}

// Chain is the chain of a node at a date: steps from the node up to the
// last folder below the root, then the root's entries.
func Chain(steps []Step, root []access.Entry) access.Chain {
	chain := make(access.Chain, 0, len(steps)+1)
	for _, s := range steps {
		chain = append(chain, s.chainNode())
	}
	return append(chain, access.Node{Entries: root, InheritACL: true})
}

// SeesAt is the decision "does this viewer see this item at that date":
// item was in the folder whose chain at that date is folder. The folder
// must be listable; an item that still exists is shown unless hidden from
// the viewer (today's flags and entries); an item deleted for good since is
// shown, when it was narrowed, only to who may manage the folder (its own
// entries are gone), and otherwise as the folder's content.
func SeesAt(j Judge, folder access.Chain, item Step) bool {
	if !j.FolderListable(folder) {
		return false
	}
	if !item.Exists {
		return !item.Narrowed || access.Allows(j.Level(folder), access.Manage)
	}
	return access.CanSee(j.Person, j.Space, append(access.Chain{item.Node}, folder...))
}

// ReachableNow reports whether the viewer reaches a node today by browsing:
// its folder today (chain parent) may be listed and the node is not hidden
// from them. The trash is the caller's: a node in the trash is judged where
// it was.
func ReachableNow(j Judge, parent access.Chain, node access.Node) bool {
	return j.FolderListable(parent) && access.CanSee(j.Person, j.Space, append(access.Chain{node}, parent...))
}

// NowFacts is what an item shown at a past date has become, as the viewer
// would find it by browsing now.
type NowFacts struct {
	// Exists: not deleted for good. Reachable: the viewer reaches it today
	// (ReachableNow). Trashed: in the trash now.
	Exists, Reachable, Trashed bool
	// Compared with then: same folder, same name, same content (object
	// and type).
	SameParent, SameName, SameContent bool
	// Name is its name now.
	Name string
}

// NowOf says what an item has become, from the strongest: gone, elsewhere
// (no name told), trashed, moved, renamed, content, same. nowName is set
// for moved and renamed only.
func NowOf(f NowFacts) (now addon.ItemNow, nowName string) {
	switch {
	case !f.Exists:
		return addon.ItemGone, ""
	case !f.Reachable:
		return addon.ItemElsewhere, ""
	case f.Trashed:
		return addon.ItemTrashed, ""
	case !f.SameParent:
		return addon.ItemMoved, f.Name
	case !f.SameName:
		return addon.ItemRenamed, f.Name
	case !f.SameContent:
		return addon.ItemContent, ""
	}
	return addon.ItemSame, ""
}

// SpaceKind maps a space row to its kind for the access rules.
func SpaceKind(sp store.Space) access.SpaceKind {
	switch {
	case sp.Type == "mounted":
		return access.Mounted
	case sp.OwnerID.Valid:
		return access.Personal
	default:
		return access.Shared
	}
}

// UsageView says how much of a space's history usage the viewer may see:
// none, its bytes and cap only (an administrator looking at another
// person's personal space), or all of it. rootLevel is their level at the
// space root, narrowed whether some node of the space cuts the inheritance
// (internal/access.SpaceReach): a shared space is shown only to who reaches
// the root and everything under it.
func UsageView(p access.Person, s access.Space, rootLevel access.Level, narrowed bool) (shown, full bool) {
	if s.Kind == access.Personal && s.OwnerID != p.UserID {
		return p.IsAdmin, false
	}
	if s.Kind == access.Mounted {
		return false, false
	}
	if access.SpaceReach(p, s, rootLevel, narrowed) == access.ReachAll {
		return true, true
	}
	return false, false
}

// aclIndex holds the access entries of one space by node.
type aclIndex struct {
	byNode map[string][]access.Entry
	root   []access.Entry
}

func newACLIndex(entries []store.AclEntry) aclIndex {
	ix := aclIndex{byNode: map[string][]access.Entry{}}
	for _, e := range entries {
		level, err := access.ParseLevel(e.Level)
		if err != nil {
			continue // the CHECK constraint keeps this from happening
		}
		pt := access.User
		if e.PrincipalType == "group" {
			pt = access.Group
		}
		entry := access.Entry{Type: pt, ID: e.PrincipalID, Level: level}
		if e.NodeID.Valid {
			ix.byNode[e.NodeID.String] = append(ix.byNode[e.NodeID.String], entry)
		} else {
			ix.root = append(ix.root, entry)
		}
	}
	return ix
}

// node is a live node's step: its entries and flags of today.
func (ix aclIndex) node(n store.Node) access.Node {
	return access.Node{Entries: ix.byNode[n.ID], InheritACL: n.InheritAcl, HiddenWithoutAccess: n.HiddenWithoutAccess}
}

// chain is the chain of the last node of path (from the root down) today.
func (ix aclIndex) chain(path []store.Node) access.Chain {
	chain := make(access.Chain, 0, len(path)+1)
	for i := len(path) - 1; i >= 0; i-- {
		chain = append(chain, ix.node(path[i]))
	}
	return append(chain, access.Node{Entries: ix.root, InheritACL: true})
}
