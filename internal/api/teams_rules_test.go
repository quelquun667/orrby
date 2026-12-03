package api

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/quelquun667/orrby/internal/db/store"
	"github.com/quelquun667/orrby/internal/quota"
)

func TestTeamNameCheck(t *testing.T) {
	for _, c := range []struct {
		raw, name, code string
		slash           bool
	}{
		{"  RH  ", "RH", "", false},
		{"", "", "required", false},
		{" \t ", "", "required", true},
		{strings.Repeat("é", 64), strings.Repeat("é", 64), "", false},
		{strings.Repeat("é", 65), strings.Repeat("é", 65), "too_long", false},
		{"R\x07H", "R\x07H", "invalid", true},
		{"a/b", "a/b", "invalid", false},
		{"a/b", "a/b", "", true},
		{"a\u0085b", "a\u0085b", "invalid", true},
		{"bad\xffutf8", "bad\xffutf8", "invalid", true},
	} {
		name, code := teamNameCheck(c.raw, c.slash)
		if name != c.name || code != c.code {
			t.Errorf("teamNameCheck(%q, %v) = %q, %q; want %q, %q", c.raw, c.slash, name, code, c.name, c.code)
		}
	}
}

func TestTeamNameTaken(t *testing.T) {
	others := []teamNamed{{1, "Compta"}, {2, "Équipe"}}
	if !teamNameTaken("compta", others, 0) || !teamNameTaken("ÉQUIPE", others, 0) {
		t.Error("a name of another, whatever the case, is taken")
	}
	if teamNameTaken("compta", others, 1) {
		t.Error("renaming a space to its own name (another case) is not taken")
	}
	if teamNameTaken("RH", others, 0) || teamNameTaken("RH", nil, 0) {
		t.Error("a new name is free")
	}
}

func TestTeamConfirmMatches(t *testing.T) {
	if !teamConfirmMatches("  compta ", "Compta") {
		t.Error("trimmed, whatever the case: matches")
	}
	if teamConfirmMatches("Compt", "Compta") || teamConfirmMatches("", "") || teamConfirmMatches(" ", " ") {
		t.Error("another name or nothing typed: no match")
	}
}

func TestTeamSpaceRestorable(t *testing.T) {
	deleted := int64(1_000_000)
	at := func(d time.Duration) time.Time { return time.Unix(deleted, 0).Add(d) }
	if teamSpacePurgeAt(deleted) != deleted+30*24*3600 {
		t.Errorf("purge at = %d", teamSpacePurgeAt(deleted))
	}
	if !teamSpaceRestorable(deleted, at(0)) || !teamSpaceRestorable(deleted, at(30*24*time.Hour-time.Second)) {
		t.Error("restorable within 30 days")
	}
	if teamSpaceRestorable(deleted, at(30*24*time.Hour)) {
		t.Error("not restorable after 30 days")
	}
}

func teamEntryOf(kind string, id int64, level string) teamEntry {
	var e teamEntry
	e.Principal.Kind, e.Principal.ID, e.Level = kind, id, level
	return e
}

func TestTeamEntriesValid(t *testing.T) {
	users, groups := map[int64]bool{1: true, 2: true}, map[int64]bool{1: true}
	for _, c := range []struct {
		entries []teamEntry
		want    bool
	}{
		{nil, true},
		{[]teamEntry{teamEntryOf("user", 1, "full"), teamEntryOf("group", 1, "read")}, true},
		// "none" gives nothing (rights add up), refused as on a folder (#273).
		{[]teamEntry{teamEntryOf("user", 2, "none")}, false},
		{[]teamEntry{teamEntryOf("user", 1, "drop"), teamEntryOf("user", 2, "write")}, true},
		{[]teamEntry{teamEntryOf("user", 3, "read")}, false},
		{[]teamEntry{teamEntryOf("group", 2, "read")}, false},
		{[]teamEntry{teamEntryOf("user", 1, "owner")}, false},
		{[]teamEntry{teamEntryOf("team", 1, "read")}, false},
		{[]teamEntry{teamEntryOf("user", 1, "read"), teamEntryOf("user", 1, "write")}, false},
	} {
		if got := teamEntriesValid(c.entries, users, groups); got != c.want {
			t.Errorf("teamEntriesValid(%+v) = %v, want %v", c.entries, got, c.want)
		}
	}
}

func TestTeamMemberDiff(t *testing.T) {
	add, remove := teamMemberDiff([]int64{1, 2, 3}, []int64{5, 3, 4, 5})
	if !slices.Equal(add, []int64{4, 5}) || !slices.Equal(remove, []int64{1, 2}) {
		t.Errorf("diff = %v, %v", add, remove)
	}
	add, remove = teamMemberDiff(nil, nil)
	if len(add)+len(remove) != 0 {
		t.Errorf("nothing to do: %v, %v", add, remove)
	}
	if !teamIDsKnown(nil, nil) || !teamIDsKnown([]int64{1, 1}, map[int64]bool{1: true}) ||
		teamIDsKnown([]int64{2}, map[int64]bool{1: true, 2: false}) {
		t.Error("teamIDsKnown")
	}
}

// TestTeamQuotaState keeps #272's table of a team space's states, now read
// from quota.ForSpace (#274) as the team spaces' JSON does.
func TestTeamQuotaState(t *testing.T) {
	ten, zero := int64(10), int64(0)
	for _, c := range []struct {
		limit       *int64
		used, alert int64
		mode, want  string
	}{
		{nil, 1 << 40, 90, "block", "ok"},
		{&ten, 8, 90, "block", "ok"},
		{&ten, 9, 90, "block", "alert"},
		{&ten, 10, 90, "block", "full"},
		{&ten, 11, 90, "block", "full"},
		{&ten, 10, 90, "warn", "alert"},
		{&ten, 11, 90, "warn", "over"},
		{&zero, 0, 90, "block", "full"},
		{&zero, 0, 90, "warn", "alert"},
	} {
		alert := c.alert
		e := quota.ForSpace(quota.Settings{Bytes: c.limit, AlertPercent: &alert, Mode: quota.Mode(c.mode)}, quota.Defaults{})
		if got := toEffectiveQuotaJSON(e, c.used).State; got != c.want {
			t.Errorf("state(%v, %d, %d, %s) = %s, want %s", c.limit, c.used, c.alert, c.mode, got, c.want)
		}
	}
}

func TestGroupDeletable(t *testing.T) {
	if !groupDeletable(store.Group{Source: "local"}) || groupDeletable(store.Group{Source: "ldap"}) || groupDeletable(store.Group{Source: "oidc"}) {
		t.Error("only a local group is deleted")
	}
}
