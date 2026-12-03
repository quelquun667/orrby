package access

// SourceKind says why a person has their level on a node.
type SourceKind int

// Sources of a level.
const (
	// SourceNone: nothing gives the person any level.
	SourceNone SourceKind = iota
	// SourceEntry: an entry, the person's own or one of their groups'.
	SourceEntry
	// SourceOwner: the node is in the person's personal space.
	SourceOwner
	// SourceAdmin: the person is an administrator, on a shared or mounted
	// space. The caller passes IsAdmin false for a request made with an API
	// token: a token is never an administrator's.
	SourceAdmin
)

// Explanation is why a person has their effective level on a node.
type Explanation struct {
	// Level is Effective's level, always.
	Level  Level
	Source SourceKind
	// Entry is the entry that gives Level (SourceEntry only).
	Entry Entry
	// At is the index in the chain of the node that holds Entry
	// (len(chain)-1 is the space root); -1 when Source is not SourceEntry.
	At int
	// StopsAt is the index of the node where inheritance stops on the way
	// up (the first one whose InheritACL is false), -1 when the walk
	// reaches the space root.
	StopsAt int
	// Groups are the person's groups that have an entry on the nodes the
	// walk reads (the node up to StopsAt, or up to the root), each once, in
	// the order met: the groups that play on this node, never the others.
	Groups []int64
	// Hidden: the node, or a folder above it, is hidden from the person
	// (CanSee is false somewhere along the chain).
	Hidden bool
}

// Explain tells the person's effective level on the first node of chain,
// and why. It follows Effective exactly: the level is always Effective's.
// Among entries giving the same highest level, the nearest node wins, and
// on one node the person's own entry wins over a group's, then the first
// group entry in the node's order.
func Explain(p Person, s Space, chain Chain) Explanation {
	ex := Explanation{Level: Effective(p, s, chain), At: -1, StopsAt: -1}
	walked := len(chain)
	for i, n := range chain {
		if !n.InheritACL && i < len(chain)-1 {
			ex.StopsAt, walked = i, i+1
			break
		}
	}
	for i := range chain {
		if !CanSee(p, s, chain[i:]) {
			ex.Hidden = true
			break
		}
	}

	seen := map[int64]bool{}
	for _, n := range chain[:walked] {
		for _, e := range n.Entries {
			if e.Type == Group && p.matches(e) && !seen[e.ID] {
				seen[e.ID] = true
				ex.Groups = append(ex.Groups, e.ID)
			}
		}
	}

	switch {
	case s.Kind == Personal:
		if p.UserID == s.OwnerID {
			ex.Source = SourceOwner
		}
		return ex
	case p.IsAdmin:
		ex.Source = SourceAdmin
		return ex
	case ex.Level == None:
		return ex
	}
	for i, n := range chain[:walked] {
		best, found := Entry{}, false
		for _, e := range n.Entries {
			if e.Level != ex.Level || !p.matches(e) {
				continue
			}
			if !found || (e.Type == User && best.Type != User) {
				best, found = e, true
			}
		}
		if found {
			ex.Source, ex.Entry, ex.At = SourceEntry, best, i
			return ex
		}
	}
	return ex // not reached: a level above None comes from an entry
}
