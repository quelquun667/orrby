package quota

import (
	"slices"
	"sort"
	"strings"
)

// The overview of the server (Administration > Overview, issue #278): who
// takes the most room, and what needs a look. Pure functions over what the
// API read, tested without a database or HTTP.

// The kinds of Entry (OverviewEntry.kind in types.ts).
const (
	KindUser  = "user"
	KindGroup = "group"
	KindSpace = "space"
)

// OverviewTop is how many entries of each kind the overview lists.
const OverviewTop = 10

// Entry is a person, a group or a team space with the bytes it counts and
// where it stands against its quota. Limit nil: no limit (always for a
// group, whose quota is its members' default, not a pool).
type Entry struct {
	Kind  string
	ID    int64
	Name  string
	Used  int64
	Limit *int64
	State State
}

// Rank returns the n entries that take the most room, largest first (a tie
// by name, ignoring case, then by id), without the ones that take none.
// entries is not changed.
func Rank(entries []Entry, n int) []Entry {
	out := make([]Entry, 0, min(len(entries), max(n, 0)))
	for _, e := range entries {
		if e.Used > 0 {
			out = append(out, e)
		}
	}
	slices.SortFunc(out, func(a, b Entry) int {
		na, nb := strings.ToLower(a.Name), strings.ToLower(b.Name)
		switch {
		case a.Used != b.Used:
			if a.Used > b.Used {
				return -1
			}
			return 1
		case na != nb:
			return strings.Compare(na, nb)
		}
		return int(sign(a.ID - b.ID))
	})
	if n < 0 {
		n = 0
	}
	if len(out) > n {
		out = out[:n]
	}
	return out
}

// Watch returns the people and the team spaces whose quota is past its alert
// threshold, full or over (a group is never listed: it has no limit of its
// own). Those at 100 % or more (full, over) come first, then the alerts; in
// each, the fullest first (used over limit), then by name and id.
func Watch(entries []Entry) []Entry {
	var out []Entry
	for _, e := range entries {
		if e.Kind == KindGroup || e.Limit == nil || e.State == StateOK || e.State == "" {
			continue
		}
		out = append(out, e)
	}
	sort.SliceStable(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if ra, rb := watchRank(a.State), watchRank(b.State); ra != rb {
			return ra < rb
		}
		if fa, fb := fill(a), fill(b); fa != fb {
			return fa > fb
		}
		if na, nb := strings.ToLower(a.Name), strings.ToLower(b.Name); na != nb {
			return na < nb
		}
		return a.ID < b.ID
	})
	return out
}

func watchRank(s State) int {
	if s == StateAlert {
		return 1
	}
	return 0
}

// fill is used over limit (a limit of 0 is full whatever is used).
func fill(e Entry) float64 {
	if e.Limit == nil {
		return 0
	}
	if *e.Limit <= 0 {
		return 1e18
	}
	return float64(e.Used) / float64(*e.Limit)
}

// GroupUsed is, for each group, the sum of the bytes its members' personal
// spaces count (members: group id to user ids; used: user id to bytes). A
// person in two groups counts in both. Groups with no member are not in the
// answer.
func GroupUsed(members map[int64][]int64, used map[int64]int64) map[int64]int64 {
	out := make(map[int64]int64, len(members))
	for g, ids := range members {
		if len(ids) == 0 {
			continue
		}
		seen := make(map[int64]bool, len(ids))
		var sum int64
		for _, id := range ids {
			if !seen[id] {
				seen[id] = true
				sum += used[id]
			}
		}
		out[g] = sum
	}
	return out
}

func sign(n int64) int64 {
	switch {
	case n < 0:
		return -1
	case n > 0:
		return 1
	}
	return 0
}
