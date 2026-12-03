package api

import (
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/quelquun667/orrby/internal/auth"
	"github.com/quelquun667/orrby/internal/db/store"
)

// The rules of groups and team spaces (#272), as pure functions: no
// database, no HTTP. The handlers of admin_groups.go, admin_spaces.go and
// admin_user_groups.go read the rows, then ask these.

const (
	// teamNameMax is the longest name of a group or a team space, in characters.
	teamNameMax = 64
	// teamSpaceRetention is how long a deleted team space can be restored
	// before the hourly purge deletes it (owner's decision, 2026-11-25).
	teamSpaceRetention = 30 * 24 * time.Hour
)

// teamNameCheck trims a group's or a team space's name and judges it: ""
// when it is fine, else the field code. slash says whether a "/" is
// allowed (a group's name, not a space's).
func teamNameCheck(raw string, slash bool) (string, string) {
	name := strings.TrimSpace(raw)
	if name == "" {
		return name, auth.FieldRequired
	}
	if utf8.RuneCountInString(name) > teamNameMax {
		return name, auth.FieldTooLong
	}
	if !utf8.ValidString(name) {
		return name, auth.FieldInvalid
	}
	for _, r := range name {
		if unicode.IsControl(r) || (!slash && r == '/') {
			return name, auth.FieldInvalid
		}
	}
	return name, ""
}

// teamNamed is a group or a team space as the uniqueness rule sees it.
type teamNamed struct {
	ID   int64
	Name string
}

// teamNameTaken says whether name is already the name of one of others,
// whatever the case, leaving out the one being renamed (except).
func teamNameTaken(name string, others []teamNamed, except int64) bool {
	for _, o := range others {
		if o.ID != except && strings.EqualFold(strings.TrimSpace(o.Name), name) {
			return true
		}
	}
	return false
}

// teamConfirmMatches says whether the name typed again to delete a team
// space is its name (after trimming, whatever the case).
func teamConfirmMatches(typed, name string) bool {
	typed = strings.TrimSpace(typed)
	return typed != "" && strings.EqualFold(typed, strings.TrimSpace(name))
}

// teamSpacePurgeAt is when a team space deleted at deletedAt (Unix seconds)
// is purged.
func teamSpacePurgeAt(deletedAt int64) int64 {
	return deletedAt + int64(teamSpaceRetention/time.Second)
}

// teamSpaceRestorable says whether a team space deleted at deletedAt can
// still be restored at now.
func teamSpaceRestorable(deletedAt int64, now time.Time) bool {
	return now.Unix() < teamSpacePurgeAt(deletedAt)
}

// teamEntry is one access entry of a request: a person or a group, a level.
type teamEntry struct {
	Principal struct {
		Kind string `json:"kind"`
		ID   int64  `json:"id"`
	} `json:"principal"`
	Level string `json:"level"`
}

// teamEntryLevels are the levels an access entry may give. Rights add up
// and an entry never takes one away, so "none" is refused, as on a folder
// (#273): to keep someone out of a team space, leave them out of its list.
var teamEntryLevels = []string{"drop", "read", "write", "full"}

// teamEntriesValid says whether a whole list of entries can be saved: each
// names a person of users or a group of groups, with one of the five
// levels, and nobody is named twice.
func teamEntriesValid(entries []teamEntry, users, groups map[int64]bool) bool {
	seen := map[[2]any]bool{}
	for _, e := range entries {
		if !slices.Contains(teamEntryLevels, e.Level) {
			return false
		}
		switch e.Principal.Kind {
		case "user":
			if !users[e.Principal.ID] {
				return false
			}
		case "group":
			if !groups[e.Principal.ID] {
				return false
			}
		default:
			return false
		}
		key := [2]any{e.Principal.Kind, e.Principal.ID}
		if seen[key] {
			return false
		}
		seen[key] = true
	}
	return true
}

// teamIDsKnown says whether every id of ids is in known (an empty list is
// fine; an id named twice counts once).
func teamIDsKnown(ids []int64, known map[int64]bool) bool {
	for _, id := range ids {
		if !known[id] {
			return false
		}
	}
	return true
}

// teamMemberDiff gives what turns the list current into wanted: the ids to
// add and the ids to remove, each sorted, without repeats.
func teamMemberDiff(current, wanted []int64) (add, remove []int64) {
	have := map[int64]bool{}
	for _, id := range current {
		have[id] = true
	}
	want := map[int64]bool{}
	for _, id := range wanted {
		if !want[id] && !have[id] {
			add = append(add, id)
		}
		want[id] = true
	}
	for id := range have {
		if !want[id] {
			remove = append(remove, id)
		}
	}
	slices.Sort(add)
	slices.Sort(remove)
	return add, remove
}

// groupDeletable says whether Administration may delete a group: only a
// local one. A directory group belongs to the directory sync (v0.7); deleted
// here, it would come back under a new id without its access (#272).
func groupDeletable(g store.Group) bool {
	return g.Source == "local"
}
