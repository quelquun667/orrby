package access

// Links between an addon's object (a note, an event, a reminder) and a file
// or folder (owner's decision, 15/11/2026). A link points at the node, not
// at its path, so it follows a rename or a move; a trashed node keeps its
// links and gets them back when restored; a node deleted for good leaves
// the link as a witness. A link gives no right: the rules below decide what
// a person learns through one, and they never reveal a node the person
// cannot read. The core works out readable with the same rules as the
// content (Effective, hidden folders, mounted spaces, the trash); the addon
// decides whether the person may see its object.

// LinkNodeState is the state of the node a link points to.
type LinkNodeState int

// Link node states.
const (
	// LinkNodeLive: the node exists and is not in the trash.
	LinkNodeLive LinkNodeState = iota
	// LinkNodeTrashed: the node is in the trash.
	LinkNodeTrashed
	// LinkNodeGone: the node was deleted for good; the link is a witness.
	LinkNodeGone
)

// LinkSight is what a person may learn of the node of a link.
type LinkSight int

// Link sights. SightUnavailable tells nothing: not whether the node exists,
// is in the trash or was deleted.
const (
	SightUnavailable LinkSight = iota
	SightLive
	SightTrashed
	SightGone
)

// String returns the name of the sight as the addon contract has it.
func (s LinkSight) String() string {
	switch s {
	case SightLive:
		return "live"
	case SightTrashed:
		return "trashed"
	case SightGone:
		return "gone"
	}
	return "unavailable"
}

// SightOfLink decides what a person learns of the node of a link to an
// object they may see (the addon checked the object):
//
//   - a live node they may read (Read or more, where it is): live, with its
//     name and path;
//   - a trashed node they may read in the trash (it is in their trash, or
//     inside a folder that is): trashed, with its name and path;
//   - a node deleted for good: gone, to the person who made the link only,
//     since nobody can read a node that no longer exists and the author is
//     the one who could read it when linking;
//   - anything else: unavailable.
func SightOfLink(state LinkNodeState, readable, madeIt bool) LinkSight {
	switch {
	case state == LinkNodeLive && readable:
		return SightLive
	case state == LinkNodeTrashed && readable:
		return SightTrashed
	case state == LinkNodeGone && madeIt:
		return SightGone
	}
	return SightUnavailable
}

// ShowLinkedObject decides whether an object linked to a node appears to a
// person on that node (the "Linked" section): they may read the live node
// and the addon shows them the object. Nothing else (who made the link, how
// many objects others linked) plays a part.
func ShowLinkedObject(nodeReadable, objectVisible bool) bool {
	return nodeReadable && objectVisible
}

// LinkedByMe decides the explorer badge of a node: an object linked to it
// appears to the person (ShowLinkedObject), the addon says the person owns
// it, and the person made the link. Links made by others never set it.
func LinkedByMe(nodeReadable, objectVisible, objectMine, madeIt bool) bool {
	return ShowLinkedObject(nodeReadable, objectVisible) && objectMine && madeIt
}
