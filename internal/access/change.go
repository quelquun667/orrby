package access

// MayManage reports whether the person may change the access of the first
// node of chain (its entries, its inheritance, its hidden flag): "Full
// control" on it, an administrator's included (Effective gives them Full on
// shared and mounted spaces; the caller passes IsAdmin false for a request
// made with an API token). Never in a personal space: it belongs to its owner
// alone, and an entry there would never count (Effective ignores them).
//
// The level is not capped by a read-only space: a node's access is Orrby's
// own data, not a change on the disk.
func MayManage(p Person, s Space, chain Chain) bool {
	return s.Kind != Personal && Allows(Effective(p, s, chain), Manage)
}

// CopyInherited is the entries a node keeps when its inheritance is cut with
// "copy": its own entries (as requested), then each person or group of the
// inherited entries not named there, at the highest level they inherit, in
// the order first met. inherited lists the entries the node inherits, nearest
// first. An inherited "none" entry gives nothing and is not copied.
func CopyInherited(own, inherited []Entry) []Entry {
	type key struct {
		t  PrincipalType
		id int64
	}
	out := append([]Entry(nil), own...)
	named := map[key]bool{}
	for _, e := range own {
		named[key{e.Type, e.ID}] = true
	}
	at := map[key]int{}
	for _, e := range inherited {
		k := key{e.Type, e.ID}
		if named[k] || e.Level == None {
			continue
		}
		if i, ok := at[k]; ok {
			if e.Level > out[i].Level {
				out[i].Level = e.Level
			}
			continue
		}
		at[k] = len(out)
		out = append(out, e)
	}
	return out
}

// Inherited lists the entries the first node of chain inherits, nearest
// first: those of the nodes above it up to the first that cuts inheritance
// (its own entries included), or up to the space root. A node that cuts its
// own inheritance inherits nothing. Each entry comes with the index in chain
// of the node that holds it.
func Inherited(chain Chain) (entries []Entry, at []int) {
	if len(chain) == 0 || (!chain[0].InheritACL && len(chain) > 1) {
		return nil, nil
	}
	for i, n := range chain {
		if i == 0 {
			continue
		}
		for _, e := range n.Entries {
			entries = append(entries, e)
			at = append(at, i)
		}
		if !n.InheritACL {
			break
		}
	}
	return entries, at
}

// InOwnPersonalSpace reports whether the space is a personal space and the
// person is its owner: the one person who is told, when a change of
// permissions is refused, that permissions cannot be changed there (owner's
// decision, 2026-12-03). Anyone else who reaches such a node gets the plain
// refusal, which tells nothing about the kind of space.
func InOwnPersonalSpace(p Person, s Space) bool {
	return s.Kind == Personal && p.UserID == s.OwnerID
}
