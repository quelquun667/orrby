package entra

import (
	"errors"
	"strings"
	"unicode/utf8"

	"github.com/quelquun667/orrby/internal/addon"
)

// GraphUser is what the reader keeps of a user of Graph.
type GraphUser struct {
	ID                string `json:"id"`
	UserPrincipalName string `json:"userPrincipalName"`
	DisplayName       string `json:"displayName"`
	Mail              string `json:"mail"`
	UserType          string `json:"userType"`
	// AccountEnabled is nil when Graph left it out.
	AccountEnabled *bool `json:"accountEnabled"`
}

// GraphGroup is a synced group as read: its members are ids only, the
// people are in one table shared by all the groups (a person in many
// groups is kept once).
type GraphGroup struct {
	ID, DisplayName string
	MemberIDs       []string
}

// GraphGroupInfo is what GET /groups/{id} says of a group.
type GraphGroupInfo struct {
	ID          string   `json:"id"`
	DisplayName string   `json:"displayName"`
	Visibility  string   `json:"visibility"`
	GroupTypes  []string `json:"groupTypes"`
	// SecurityEnabled is nil when Graph left it out (then: open).
	SecurityEnabled *bool `json:"securityEnabled"`
}

// unified reports whether g is a Microsoft 365 group.
func (g GraphGroupInfo) unified() bool {
	for _, t := range g.GroupTypes {
		if strings.EqualFold(t, "Unified") {
			return true
		}
	}
	return false
}

// public reports whether anyone of the tenant may join g.
func (g GraphGroupInfo) public() bool { return strings.EqualFold(g.Visibility, "Public") }

// hidden reports whether g hides its members.
func (g GraphGroupInfo) hidden() bool { return strings.EqualFold(g.Visibility, "HiddenMembership") }

// AdminGroupClosed reports whether g may be the administrators group: a
// security group (securityEnabled, absent meaning no), not a Microsoft 365
// group, not public. A group anyone of the tenant may join would make them
// Orrby administrators. Pure.
func AdminGroupClosed(g GraphGroupInfo) bool {
	if g.SecurityEnabled == nil || !*g.SecurityEnabled {
		return false
	}
	return !g.unified() && !g.public()
}

// SnapshotStats counts what ToSnapshot kept and left out.
type SnapshotStats struct {
	People, GuestsSkipped, Groups, MissingGroups int
}

// ErrTooManyPeople: the synced groups hold more people than a sync takes.
var ErrTooManyPeople = errors.New("entra: more than 50,000 people in the synced groups")

// The bounds of one read: people kept, groups set, entries read.
const MaxPeople, MaxGroups, MaxEntries = 50000, 1000, 500000

// maxOrigin bounds the UPN or mail kept with a "To link" row.
const maxOrigin = 320

// ToSnapshot turns one full read into the core's Snapshot: groups are the
// synced groups found (a 404 one is absent), people the table of every
// person read, adminIDs the transitive members of the administrators group
// (nil when it is not set). A person outside the synced groups is never in
// the snapshot, an administrator included. Pure.
func ToSnapshot(people map[string]GraphUser, groups []GraphGroup, adminIDs []string, s Settings) (addon.Snapshot, SnapshotStats, error) {
	admins := make(map[string]bool, len(adminIDs))
	for _, id := range adminIDs {
		admins[strings.ToLower(id)] = true
	}
	snap := addon.Snapshot{AdminGroupSet: s.AdminGroup != "", TenantID: strings.ToLower(s.TenantID)}
	var st SnapshotStats
	kept := map[string]bool{}
	skipped := map[string]bool{}
	found := map[string]bool{}
	for _, g := range groups {
		gid := strings.ToLower(g.ID)
		found[gid] = true
		dg := addon.DirectoryGroup{ExternalID: gid, Name: g.DisplayName, Members: []string{}}
		seen := map[string]bool{}
		for _, raw := range g.MemberIDs {
			id := strings.ToLower(raw)
			u, ok := people[id]
			if !ok || seen[id] {
				continue
			}
			guest := strings.EqualFold(u.UserType, "Guest")
			if guest && !s.IncludeGuests {
				skipped[id] = true
				continue
			}
			seen[id] = true
			dg.Members = append(dg.Members, id)
			if kept[id] {
				continue
			}
			kept[id] = true
			if len(kept) > MaxPeople {
				return addon.Snapshot{}, SnapshotStats{}, ErrTooManyPeople
			}
			snap.Users = append(snap.Users, directoryUser(id, u, guest, admins[id]))
		}
		snap.Groups = append(snap.Groups, dg)
	}
	for _, id := range s.Groups {
		if !found[strings.ToLower(id)] {
			st.MissingGroups++
		}
	}
	st.People, st.GuestsSkipped, st.Groups = len(kept), len(skipped), len(snap.Groups)
	return snap, st, nil
}

// directoryUser is one person as the core takes it. Pure.
func directoryUser(id string, u GraphUser, guest, admin bool) addon.DirectoryUser {
	origin := u.UserPrincipalName
	if guest {
		origin = u.Mail
	}
	return addon.DirectoryUser{
		ExternalID:  id,
		Username:    nameOf(origin),
		DisplayName: u.DisplayName,
		Email:       u.Mail,
		Disabled:    u.AccountEnabled == nil || !*u.AccountEnabled,
		Admin:       admin,
		Guest:       guest,
		Origin:      cut(origin, maxOrigin),
	}
}

// nameOf is the part of a UPN or a mail before its last "@", in lower
// case; "" when there is no "@" (the core rejects the entry). Pure.
func nameOf(address string) string {
	i := strings.LastIndex(address, "@")
	if i < 0 {
		return ""
	}
	return strings.ToLower(address[:i])
}

// cut keeps at most n bytes of s, on a rune boundary. Pure.
func cut(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n]
}
