// Package addonshare decides what a person may do with an object a component
// shares (a calendar, a list of reminders; 1.9.0). Pure: no database, no
// HTTP.
//
// It is not internal/sharing, which keeps the public links of files.
package addonshare

import (
	"errors"
	"slices"

	"github.com/quelquun667/orrby/internal/addonaccess"
)

// Level is what a person may do with one shared object, in order.
type Level int

const (
	None  Level = iota // nothing: the object answers 404
	Read               // see it
	Edit               // see it and change its items
	Owner              // everything: rename, share, link, export, delete
)

// Kind names a principal.
const (
	KindUser  = "user"
	KindGroup = "group"
)

// Entry is one line of a share: an account or a group, Read or Edit.
type Entry struct {
	Kind  string // KindUser or KindGroup
	ID    int64
	Level Level // Read or Edit; any other value counts for nothing
}

// Decide is what p may do with an object owned by owner and shared by
// entries, when componentAllowed says whether p may use the component at
// all (#78). No administrator's privilege: addonaccess.Person has no
// IsAdmin, on purpose.
func Decide(owner int64, entries []Entry, p addonaccess.Person, componentAllowed bool) Level {
	if !componentAllowed || p.UserID <= 0 || owner <= 0 {
		return None
	}
	if p.UserID == owner {
		return Owner
	}
	best := None
	for _, e := range entries {
		if e.ID <= 0 || (e.Level != Read && e.Level != Edit) || e.Level <= best {
			continue
		}
		if (e.Kind == KindUser && e.ID == p.UserID) ||
			(e.Kind == KindGroup && slices.Contains(p.GroupIDs, e.ID)) {
			best = e.Level
		}
	}
	return best
}

// Action is what a request asks.
type Action int

const (
	View    Action = iota // see, search, see the links
	Write                 // create, change, delete an item, tick a reminder
	Arrange               // one's own colour, hidden, order (views)
	Manage                // rename, default colour, delete the object
	Share                 // change the share
	Link                  // link or unlink a file
	Export                // export, import into it
)

// Allows reports whether l permits a. Pure: the table of the study (2.5).
func Allows(l Level, a Action) bool {
	switch a {
	case View, Arrange:
		return l >= Read
	case Write:
		return l >= Edit
	case Manage, Share, Link, Export:
		return l == Owner
	}
	return false
}

// MaxEntries bounds the entries of one share (as addonaccess.MaxEntries).
const MaxEntries = 200

// The errors of Check.
var (
	ErrTooMany  = errors.New("addonshare: too many entries")
	ErrBadEntry = errors.New("addonshare: invalid entry") // kind, id <= 0, level
	ErrSelf     = errors.New("addonshare: the owner names itself")
)

// kindRank orders groups before accounts; an unknown kind comes last.
func kindRank(kind string) int {
	switch kind {
	case KindGroup:
		return 0
	case KindUser:
		return 1
	}
	return 2
}

func compare(a, b Entry) int {
	if ra, rb := kindRank(a.Kind), kindRank(b.Kind); ra != rb {
		return ra - rb
	}
	if a.Kind != b.Kind { // two unknown kinds: by name, for a stable order
		if a.Kind < b.Kind {
			return -1
		}
		return 1
	}
	switch {
	case a.ID < b.ID:
		return -1
	case a.ID > b.ID:
		return 1
	}
	return 0
}

// Normalize sorts entries (groups first, then accounts, each by id) and
// keeps one per principal, the highest level winning. The result is never
// nil and never shares entries' array.
func Normalize(entries []Entry) []Entry {
	out := slices.Clone(entries)
	if out == nil {
		out = []Entry{}
	}
	slices.SortStableFunc(out, func(a, b Entry) int {
		if c := compare(a, b); c != 0 {
			return c
		}
		return int(b.Level) - int(a.Level) // the highest first, kept below
	})
	return slices.CompactFunc(out, func(a, b Entry) bool { return compare(a, b) == 0 })
}

// Check refuses entries that cannot be stored, after Normalize: ErrBadEntry
// (a kind other than KindUser or KindGroup, an id <= 0, a level other than
// Read or Edit), ErrSelf (a KindUser entry with the owner's id), ErrTooMany
// (more than MaxEntries).
func Check(owner int64, entries []Entry) error {
	n := Normalize(entries)
	for _, e := range n {
		if (e.Kind != KindUser && e.Kind != KindGroup) || e.ID <= 0 || (e.Level != Read && e.Level != Edit) {
			return ErrBadEntry
		}
		if e.Kind == KindUser && e.ID == owner {
			return ErrSelf
		}
	}
	if len(n) > MaxEntries {
		return ErrTooMany
	}
	return nil
}

// Change is one line of the journal.
type Change struct {
	Kind     string // KindUser or KindGroup
	ID       int64
	Old, New Level // None when absent
}

// Changes lists what changed from before to after: groups, then accounts,
// each by id (as addonaccess.Changes). Both sides are normalized first.
func Changes(before, after []Entry) []Change {
	b, a := Normalize(before), Normalize(after)
	var out []Change
	i, j := 0, 0
	for i < len(b) || j < len(a) {
		var c int
		switch {
		case i == len(b):
			c = 1
		case j == len(a):
			c = -1
		default:
			c = compare(b[i], a[j])
		}
		switch {
		case c < 0:
			out = append(out, Change{Kind: b[i].Kind, ID: b[i].ID, Old: b[i].Level, New: None})
			i++
		case c > 0:
			out = append(out, Change{Kind: a[j].Kind, ID: a[j].ID, Old: None, New: a[j].Level})
			j++
		default:
			if b[i].Level != a[j].Level {
				out = append(out, Change{Kind: a[j].Kind, ID: a[j].ID, Old: b[i].Level, New: a[j].Level})
			}
			i++
			j++
		}
	}
	return out
}
