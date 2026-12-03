// Package access resolves a person's effective access level on a node.
//
// It is pure: callers load the node chain, the space and the person from the
// database and pass them in. The rules:
//
//   - levels are ordered none < drop < read < write < full;
//   - a person's entries and their groups' entries add up: the effective
//     level is the highest one, and there is no deny;
//   - entries are collected from the target node up to the space root, and
//     the walk stops after the first node that breaks inheritance (its own
//     entries still count);
//   - a personal space belongs to its owner only: full for the owner, none for
//     everyone else, admins included (admins manage accounts, not content);
//   - admins get full control on shared and mounted spaces;
//   - a node marked hidden_without_access is not shown to someone whose
//     effective level on it is none.
package access

import "fmt"

// Level is an access level. The zero value is None.
type Level int

// Levels, from lowest to highest.
const (
	None  Level = iota
	Drop        // upload only
	Read        // list, view, download
	Write       // also create, rename, move, delete
	Full        // also change access entries and inheritance
)

var levelNames = [...]string{"none", "drop", "read", "write", "full"}

// String returns the name stored in the database ("none" ... "full").
func (l Level) String() string {
	if l < None || l > Full {
		return fmt.Sprintf("Level(%d)", int(l))
	}
	return levelNames[l]
}

// ParseLevel reads a level as stored in the database.
func ParseLevel(s string) (Level, error) {
	for i, name := range levelNames {
		if name == s {
			return Level(i), nil
		}
	}
	return None, fmt.Errorf("unknown access level %q", s)
}

// PrincipalType says whether an entry names a user or a group.
type PrincipalType int

// Principal types.
const (
	User PrincipalType = iota
	Group
)

// Entry grants a level to a user or a group.
type Entry struct {
	Type  PrincipalType
	ID    int64
	Level Level
}

// Node is one step of a Chain: a node's own entries and flags.
type Node struct {
	Entries             []Entry
	InheritACL          bool
	HiddenWithoutAccess bool
}

// Chain lists the target node first, then its parents, and ends with the
// space root (the entries stored with a NULL node_id). The root's InheritACL
// is ignored: nothing lies above it.
type Chain []Node

// SpaceKind is the kind of space a node belongs to.
type SpaceKind int

// Space kinds.
const (
	Personal SpaceKind = iota // a managed space with an owner
	Shared                    // a managed space without an owner
	Mounted                   // an existing folder on the server
)

// Space describes the space a chain belongs to.
type Space struct {
	Kind    SpaceKind
	OwnerID int64 // the owner of a personal space
}

// Person is who asks for access.
type Person struct {
	UserID   int64
	GroupIDs []int64
	IsAdmin  bool
}

func (p Person) matches(e Entry) bool {
	switch e.Type {
	case User:
		return e.ID == p.UserID
	case Group:
		for _, g := range p.GroupIDs {
			if g == e.ID {
				return true
			}
		}
	}
	return false
}

// Effective returns the person's effective level on the first node of chain.
func Effective(p Person, s Space, chain Chain) Level {
	switch {
	case s.Kind == Personal:
		if p.UserID == s.OwnerID {
			return Full
		}
		return None
	case p.IsAdmin:
		return Full
	}

	level := None
	for _, n := range chain {
		for _, e := range n.Entries {
			if e.Level > level && p.matches(e) {
				level = e.Level
			}
		}
		if !n.InheritACL {
			break
		}
	}
	return level
}

// CanSee reports whether the first node of chain may appear in a listing for
// the person: a hidden node needs at least some access. Whether the person may
// list the parent at all is the caller's check (Allows(level, List)).
func CanSee(p Person, s Space, chain Chain) bool {
	if len(chain) == 0 || !chain[0].HiddenWithoutAccess {
		return true
	}
	return Effective(p, s, chain) > None
}

// Action is something a person does on a node.
type Action int

// Actions.
const (
	List   Action = iota // see a folder's content
	View                 // open, preview, download
	Upload               // add new files
	Modify               // create folders, rename, move, delete, overwrite
	Manage               // change access entries, inheritance, hidden flag
)

var required = map[Action]Level{
	List:   Read,
	View:   Read,
	Upload: Drop, // and Write and above, not Read: see Allows
	Modify: Write,
	Manage: Full,
}

// Allows reports whether level is enough for action. Unknown actions are
// refused. Upload is the one action levels do not simply nest for: Drop
// (upload without seeing) and Write allow it, Read does not, since reading
// is not changing.
func Allows(level Level, action Action) bool {
	if action == Upload {
		return level == Drop || level >= Write
	}
	need, ok := required[action]
	return ok && level >= need
}
