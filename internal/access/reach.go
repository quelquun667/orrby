package access

// Reach is how much of a space a person reaches by browsing it, which decides
// whether a figure about the whole space (its size, say) may be shown to them.
type Reach int

// Reaches.
const (
	// ReachNone: the person cannot list the space root, so a figure about
	// the space would say something about what they cannot browse.
	ReachNone Reach = iota
	// ReachSome: the person lists the root, but something below it may be out
	// of their reach (a folder that breaks inheritance, a hidden one, a name
	// the space does not show): a figure about the whole space would count it.
	ReachSome
	// ReachAll: every node of the space is theirs to browse.
	ReachAll
)

// SpaceReach says how much of a space the person reaches, from their level at
// the space root and one fact about what lies below it: narrowed is true when
// any node of the space breaks inheritance (inherit_acl off: a drop box, a
// folder closed to the person, a hidden one), or has a name the space does
// not show (a dot name of a mounted space that hides them). It is a
// conservative test: narrowed is true for a node that in fact grants the
// person the same level, and the caller then falls back to counting what the
// person reaches, which is exact.
//
// Entries only add levels (there is no deny), so a node that keeps
// inheritance never takes anything away from the root's level, hidden or not:
// "hidden without access" hides a node from those whose level on it is none,
// and a node that inherits has at least the root's.
//
//   - the owner of a personal space reaches all of it, nobody else anything;
//   - an admin reaches all of a shared or mounted space;
//   - the others need a level that lists the root (read at least: a drop box
//     shows nothing), and nothing narrowed below it.
func SpaceReach(p Person, s Space, rootLevel Level, narrowed bool) Reach {
	switch {
	case s.Kind == Personal:
		if p.UserID == s.OwnerID {
			return ReachAll
		}
		return ReachNone
	case p.IsAdmin:
		return ReachAll
	case !Allows(rootLevel, List):
		return ReachNone
	case narrowed:
		return ReachSome
	}
	return ReachAll
}
