// Package addonaccess decides who may use a component that serves people
// (#78). Pure: no database, no HTTP.
package addonaccess

import (
	"cmp"
	"errors"
	"slices"
)

// MaxEntries bounds the accounts and groups of one rule together.
const MaxEntries = 200

// Rule is who may use one component: everyone, or only the accounts and
// groups listed (none listed: nobody).
type Rule struct {
	Everyone bool
	Users    []int64
	Groups   []int64
}

// EveryoneRule is the rule of a component with no row.
var EveryoneRule = Rule{Everyone: true}

// Person is who asks: an account and every group it is a member of. No
// IsAdmin, on purpose: the rule holds for administrators too.
type Person struct {
	UserID   int64
	GroupIDs []int64
}

// The errors of Check.
var (
	ErrTooMany             = errors.New("addonaccess: too many entries")
	ErrEveryoneWithEntries = errors.New("addonaccess: everyone with entries")
	ErrBadID               = errors.New("addonaccess: invalid id")
)

// Allowed reports whether p may use the component of r. An id <= 0 never
// matches an entry: it names no account and no group.
func Allowed(r Rule, p Person) bool {
	if r.Everyone {
		return true
	}
	if p.UserID > 0 && slices.Contains(r.Users, p.UserID) {
		return true
	}
	for _, g := range p.GroupIDs {
		if g > 0 && slices.Contains(r.Groups, g) {
			return true
		}
	}
	return false
}

// NeedsGroups reports whether Allowed needs p's groups: false when r is
// everyone, has no group, or lists userID itself.
func NeedsGroups(r Rule, userID int64) bool {
	if r.Everyone || len(r.Groups) == 0 {
		return false
	}
	return userID <= 0 || !slices.Contains(r.Users, userID)
}

// Normalize sorts the lists and drops duplicates; Everyone is kept as is.
// The lists of the result are never nil, and never share r's arrays.
func Normalize(r Rule) Rule {
	return Rule{Everyone: r.Everyone, Users: sortedSet(r.Users), Groups: sortedSet(r.Groups)}
}

func sortedSet(ids []int64) []int64 {
	out := slices.Clone(ids)
	if out == nil {
		out = []int64{}
	}
	slices.Sort(out)
	return slices.Compact(out)
}

// Check refuses a rule that cannot be stored: ErrEveryoneWithEntries,
// ErrTooMany (after Normalize), ErrBadID (an id <= 0).
func Check(r Rule) error {
	if r.Everyone && (len(r.Users) > 0 || len(r.Groups) > 0) {
		return ErrEveryoneWithEntries
	}
	n := Normalize(r)
	if len(n.Users)+len(n.Groups) > MaxEntries {
		return ErrTooMany
	}
	for _, id := range slices.Concat(n.Users, n.Groups) {
		if id <= 0 {
			return ErrBadID
		}
	}
	return nil
}

// Reach counts the distinct enabled accounts r lets in. members maps a
// group to its accounts; enabled holds the enabled accounts. For everyone
// it is the number of enabled accounts.
func Reach(r Rule, members map[int64][]int64, enabled map[int64]bool) int {
	if r.Everyone {
		n := 0
		for _, on := range enabled {
			if on {
				n++
			}
		}
		return n
	}
	in := map[int64]bool{}
	add := func(id int64) {
		if enabled[id] {
			in[id] = true
		}
	}
	for _, u := range r.Users {
		add(u)
	}
	for _, g := range r.Groups {
		for _, u := range members[g] {
			add(u)
		}
	}
	return len(in)
}

// The kinds of Change.
const (
	KindEveryone = "everyone"
	KindUser     = "user"
	KindGroup    = "group"
)

// Change is one line of the journal: Kind "everyone", "user" or "group".
// For "everyone", Old and New are the mode before and after (ID is 0); for
// an entry, whether it was listed before and after.
type Change struct {
	Kind     string
	ID       int64
	Old, New bool
}

// Changes lists what changed from before to after, mode first, then
// groups, then accounts, each by id. The lists of a rule for everyone count
// as empty.
func Changes(before, after Rule) []Change {
	b, a := entries(before), entries(after)
	var out []Change
	if before.Everyone != after.Everyone {
		out = append(out, Change{Kind: KindEveryone, Old: before.Everyone, New: after.Everyone})
	}
	out = append(out, diff(KindGroup, b.Groups, a.Groups)...)
	return append(out, diff(KindUser, b.Users, a.Users)...)
}

// entries is r normalized, with no entry when it is for everyone.
func entries(r Rule) Rule {
	if r.Everyone {
		return Rule{Everyone: true, Users: []int64{}, Groups: []int64{}}
	}
	return Normalize(r)
}

// diff lists the ids added to or removed from a sorted set, by id.
func diff(kind string, before, after []int64) []Change {
	var out []Change
	for _, id := range sortedSet(slices.Concat(before, after)) {
		was, is := contains(before, id), contains(after, id)
		if was != is {
			out = append(out, Change{Kind: kind, ID: id, Old: was, New: is})
		}
	}
	return out
}

func contains(sorted []int64, id int64) bool {
	_, ok := slices.BinarySearchFunc(sorted, id, cmp.Compare[int64])
	return ok
}
