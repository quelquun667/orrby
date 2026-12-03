package access

import "strings"

// What a person may browse of a shared or mounted space whose root gives
// them no access at all, while a folder below it is open to them (#321;
// owner's decision, 2026-11-27). It is common after an import of Windows
// rights: the root of a share gives a group read on "this folder only",
// which Orrby cannot import without giving more, and the members of that
// group have rights on some folders below it only.
//
// The rule is the one of a closed folder below a root the person lists: the
// folder is shown in its parent unless it is hidden from them, they cannot
// open it, and a folder open to them below it is reached by a direct link
// (a hidden closed folder hides everything inside it, even from a direct
// link). The one difference at a closed root: the space is listed, and its
// root and the closed folders on the way down to an open folder (the
// passages) show the folders that lead somewhere, and nothing else: no
// other folder, never a file. The person's level stays "none" at the root
// and in a passage: they change nothing there.
//
// Only a node with an entry of its own for the person can be open to them
// below a closed root: the root gives them nothing, and a node that inherits
// has the level of its parent at most, so the topmost open node of a path
// grants something itself (Grants). The caller reads the way down to those
// nodes only, never the whole space.

// Step is one node on the way down from the space root: its id, its name,
// whether it is a folder, and its own entries and flags.
type Step struct {
	ID   string
	Name string
	Dir  bool
	Node Node
}

// Way runs from a child of the space root down to a node, the root left out.
type Way []Step

// Outline is what a person may browse of a space, as far as its root and
// the passages below it go.
type Outline struct {
	// Root is the person's level at the space root. Above none, browsing
	// starts there as it always has, and Open and Passages stay empty.
	Root Level
	// Open holds the folders the person opens (a level above none, a drop
	// box included) that are reached from a closed root through passages
	// only: the topmost open folder of each way.
	Open map[string]bool
	// Passages holds the closed folders on the way to an open one.
	Passages map[string]bool
}

// Listed reports whether the space is listed for the person: they reach its
// root, or at least one folder below it.
func (o Outline) Listed() bool {
	return o.Root > None || len(o.Open) > 0
}

// Passage reports whether a listing of the folder id ("" for the space root)
// shows the person only the way to their folders: the root or a passage of
// a space whose root is closed to them, and listed.
func (o Outline) Passage(id string) bool {
	if o.Root > None || len(o.Open) == 0 {
		return false
	}
	return id == "" || o.Passages[id]
}

// Shows reports whether a child of the root or of a passage appears in its
// listing: a folder that is open to the person, or another passage.
func (o Outline) Shows(id string) bool {
	return o.Open[id] || o.Passages[id]
}

// Grants reports whether a node's own entries give the person a level above
// none: the only nodes worth a way down when the root is closed to them.
func Grants(p Person, n Node) bool {
	for _, e := range n.Entries {
		if e.Level > None && p.matches(e) {
			return true
		}
	}
	return false
}

// OutlineOf works out the outline of a space for the person, from the
// space root's entries and the ways down to the nodes that grant them
// something (the others can be passed too: they change nothing). hideDots
// is true for a mounted space that does not show the names starting with a
// dot: such a node is never shown, so nothing below it is reached.
//
// Each way is walked down from the root, the level of every node worked out
// by Effective on its whole chain:
//
//   - a node whose name is not shown ends the way, unreached;
//   - the first node with a level above none ends it: a folder is open, and
//     the closed folders above it are passages; a file reaches nothing (a
//     file in a closed folder is not reachable today either);
//   - a closed node hidden from the person (CanSee) ends the way, unreached:
//     a hidden folder is never a passage;
//   - a closed file ends it, unreached.
func OutlineOf(p Person, s Space, hideDots bool, root Node, ways []Way) Outline {
	root.InheritACL = true // nothing lies above the root
	o := Outline{Root: Effective(p, s, Chain{root})}
	if o.Root > None {
		return o
	}
	o.Open, o.Passages = map[string]bool{}, map[string]bool{}
	chain := make(Chain, 0, 16)
	for _, way := range ways {
		chain = append(chain[:0], root)
		for i, step := range way {
			if hideDots && strings.HasPrefix(step.Name, ".") {
				break
			}
			chain = append(Chain{step.Node}, chain...)
			if Effective(p, s, chain) > None {
				if step.Dir {
					o.Open[step.ID] = true
					for _, above := range way[:i] {
						o.Passages[above.ID] = true
					}
				}
				break
			}
			if !step.Dir || !CanSee(p, s, chain) {
				break
			}
		}
	}
	return o
}
