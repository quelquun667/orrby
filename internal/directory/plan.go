// Package directory is the core's identity layer for directory (LDAP) and
// SSO (OpenID Connect) accounts (#303): every decision is a pure function
// here (the sync plan, its brake, the rescue admin, the routing of a
// sign-in, the SSO decisions), tested without a database or HTTP; Apply
// and DisableAccount only carry them out in one transaction.
//
// The protocols live in addons (ldap, sso) that hand the core what the
// directory says, through addon.Directory, addon.PasswordVerifier and
// addon.ExternalLogin. Nothing the directory says is an instruction: names
// are checked against the core's rules, and the other fields are bounded.
package directory

import (
	"strings"
	"time"
	"unicode/utf8"

	"github.com/quelquun667/orrby/internal/addon"
	"github.com/quelquun667/orrby/internal/auth"
)

// The sources of an account (users.source).
const (
	SourceLocal = "local"
	SourceLDAP  = "ldap"
	SourceOIDC  = "oidc"
)

// The kinds of directory a synced account or group comes from
// (users.directory_kind, groups.directory_kind). Both keep source = "ldap":
// a sync picks its own by source and kind together (OfKind), never by the
// kind alone, which a local or oidc row holds too ("ldap", meaning nothing).
const (
	KindLDAP  = addon.DirectoryKindLDAP
	KindEntra = addon.DirectoryKindEntra
)

// Who disabled an account (users.disabled_by). An account disabled before
// 0.7 has none, read as ByAdmin.
const (
	ByAdmin     = "admin"
	ByDirectory = "directory"
)

// Bounds of what the directory says (the columns' CHECKs).
const (
	maxDisplayName = 256
	maxEmail       = 320
	maxExternalID  = 512
	maxSID         = 184
)

// Account is an Orrby account as a decision reads it.
type Account struct {
	ID         int64
	Username   string
	Source     string
	ExternalID string
	IsAdmin    bool
	Disabled   bool
	// DisabledBy is ByAdmin, ByDirectory, or "" (read as ByAdmin).
	DisabledBy string
	// MissingSince is the first sync that did not find it (0: found).
	MissingSince int64
	HasPassword  bool
	// Kind is users.directory_kind: KindLDAP or KindEntra for a directory
	// account, KindLDAP (meaning nothing) for any other.
	Kind string
}

// OfKind reports whether a is a directory account of the kind kind.
func (a Account) OfKind(kind string) bool { return a.Source == SourceLDAP && a.Kind == kind }

// HasDirectoryPassword reports whether a is an LDAP account, whose password
// the directory checks. An Entra ID account has no password anywhere.
func HasDirectoryPassword(a Account) bool { return a.OfKind(KindLDAP) }

// Group is an Orrby group as the sync plan reads it.
type Group struct {
	ID         int64
	Name       string
	Source     string
	ExternalID string
	// Members are its members' account ids (a synced group's only).
	Members []int64
	// Kind is groups.directory_kind, as Account.Kind.
	Kind string
}

// OfKind reports whether g is a directory group of the kind kind.
func (g Group) OfKind(kind string) bool { return g.Source == SourceLDAP && g.Kind == kind }

// Conflict is a directory account or group whose name is taken in Orrby:
// never merged, an administrator decides (owner's decision, 2026-11-26).
type Conflict struct {
	Kind       string // "user" or "group"
	ExternalID string
	WantedName string
	// LocalID is the account or group that holds the name.
	LocalID int64
	// Guest is an Entra ID guest's entry, and Origin the userPrincipalName
	// or mail its name came from: a guest picks its own mail, so "Link"
	// never gives it an administrator's account.
	Guest  bool
	Origin string
}

// Update is a directory account found again: its fields as the directory
// says them, under Username, the name it keeps (its old one while the new
// one is taken).
type Update struct {
	ID       int64
	Username string
	User     addon.DirectoryUser
	// Admin is the role it keeps or gets: the directory's only with
	// Snapshot.AdminGroupSet, its current one otherwise.
	Admin bool
}

// GroupUpdate is a directory group found again.
type GroupUpdate struct {
	ID    int64
	Name  string
	Group addon.DirectoryGroup
}

// SyncPlan is what one sync changes.
type SyncPlan struct {
	Create []addon.DirectoryUser
	Update []Update
	// Disable are enabled directory accounts the directory disabled, or
	// no longer lists.
	Disable []int64
	// Reenable are accounts the directory disabled (never an
	// administrator's) and enables again.
	Reenable []int64
	// Missing are directory accounts the snapshot does not list.
	Missing   []int64
	Conflicts []Conflict
	// Rejected counts the entries refused: an invalid id, an id listed
	// twice, or a name that cannot be shown (RefusedName). A name Orrby
	// only refuses is a conflict instead. Valid counts the accounts
	// accepted.
	Rejected int
	Valid    int
	// GrantAdmin and RevokeAdmin are the accounts found again that become
	// administrators, or no longer (only with Snapshot.AdminGroupSet). A
	// new account in Create becomes one when its Admin is set.
	GrantAdmin  []int64
	RevokeAdmin []int64

	GroupCreate []addon.DirectoryGroup
	GroupUpdate []GroupUpdate
	// GroupMissing are the synced groups the snapshot no longer lists: they
	// lose their members (owner's decision, 2026-11-26), MembersOut, and
	// keep their rights and quota, with no effect while they are empty.
	GroupMissing []int64
	MembersOut   []Membership
}

// Membership is one account in one group.
type Membership struct {
	Group, User int64
}

// NormalizeName is the Orrby name of a directory name: lowercased, then
// checked against the core's rule for usernames. ok is false when the
// name is not acceptable.
func NormalizeName(name string) (string, bool) {
	n := strings.ToLower(strings.TrimSpace(name))
	return n, auth.ValidateUsername(n) == ""
}

// clean bounds the fields of u; ok is false when its id or its name
// cannot be used.
func clean(u addon.DirectoryUser) (addon.DirectoryUser, bool) {
	u, ok := cleanFields(u)
	if !ok {
		return u, false
	}
	name, ok := NormalizeName(u.Username)
	if !ok {
		return u, false
	}
	u.Username = name
	return u, true
}

// maxListedName is the longest name listed "To link" (directory_conflicts
// .wanted_name).
const maxListedName = 256

// RefusedName is the outcome of a directory name Orrby refuses as a
// username (NormalizeName), in a sync (owner's decision, 2026-11-28, #329):
// listed is true when it can be shown (1 to 256 characters, no control
// character), and shown is the name to list "To link". Such an entry is
// left out, listed, and the rest of the sync applies: one odd name no
// longer holds every sync, which kept departures' sessions and tokens
// open. A name that cannot even be shown stays an invalid entry, which
// holds the sync (HoldInvalid), as an id empty or listed twice. Pure.
func RefusedName(name string) (shown string, listed bool) {
	n := strings.ToLower(strings.TrimSpace(name))
	if n == "" || utf8.RuneCountInString(n) > maxListedName || !utf8.ValidString(n) || hasControl(n) {
		return "", false
	}
	return n, true
}

// cleanFields bounds the fields of u but its name; ok is false when its id
// cannot be used.
func cleanFields(u addon.DirectoryUser) (addon.DirectoryUser, bool) {
	if u.ExternalID == "" || len(u.ExternalID) > maxExternalID || hasControl(u.ExternalID) {
		return u, false
	}
	u.DisplayName = bounded(u.DisplayName, maxDisplayName)
	u.Email = bounded(u.Email, maxEmail)
	u.Origin = bounded(u.Origin, maxEmail)
	if len(u.SID) > maxSID || !strings.HasPrefix(u.SID, "S-1-") || hasControl(u.SID) {
		u.SID = ""
	}
	return u, true
}

// bounded drops a value that is too long or holds a control character:
// it is shown in the pages and must not be cut in the middle of a rune.
func bounded(s string, limit int) string {
	if len(s) > limit || hasControl(s) {
		return ""
	}
	return s
}

func hasControl(s string) bool {
	for _, r := range s {
		if r < 0x20 || r == 0x7f {
			return true
		}
	}
	return false
}

// PlanSync is the plan of one sync: snap, the directory's full read,
// against accounts and groups, all of Orrby's. ignored are the external
// ids of the directory accounts an administrator chose to ignore. kind is
// the kind of directory of the sync (KindLDAP, KindEntra). Pure.
//
// Rules (owner's decisions, 2026-11-26):
//   - an account of another source than ldap is never touched, nor one of
//     another kind of directory (owner's decision, 2026-12-15); an entry
//     whose external id is such an account's is rejected (HoldInvalid);
//     names stay shared: one taken by the other kind is a conflict;
//   - a directory account is found by its external id only, never by name
//     or email; a new one whose name is taken is a conflict, never merged;
//   - one renamed in the directory to a taken name keeps its old name and
//     is a conflict;
//   - disabled in the directory, or no longer listed: disabled in Orrby
//     (never deleted, its files kept), and listed as missing;
//   - enabled again only when the directory disabled it;
//   - the role of administrator follows the directory only when its
//     administrators group is set (snap.AdminGroupSet).
func PlanSync(kind string, snap addon.Snapshot, accounts []Account, groups []Group, ignored map[string]bool) SyncPlan {
	var p SyncPlan
	byExt := map[string]Account{}
	otherExt := map[string]bool{}
	byName := map[string]int64{}
	for _, a := range accounts {
		if a.OfKind(kind) {
			byExt[a.ExternalID] = a
		} else if a.Source == SourceLDAP {
			otherExt[a.ExternalID] = true
		}
		byName[strings.ToLower(a.Username)] = a.ID
	}
	seen := map[int64]bool{}
	seenExt := map[string]bool{}
	seenSID := map[string]bool{}
	for _, raw := range snap.Users {
		u, ok := cleanFields(raw)
		if !ok || seenExt[u.ExternalID] || otherExt[u.ExternalID] {
			p.Rejected++
			continue
		}
		// refused: a name Orrby does not take, listed "To link" and never
		// given (RefusedName); an account found again keeps its own.
		name, valid := NormalizeName(u.Username)
		refused := !valid
		if refused {
			if name, ok = RefusedName(u.Username); !ok {
				p.Rejected++
				continue
			}
		}
		u.Username = name
		seenExt[u.ExternalID] = true
		if _, found := byExt[u.ExternalID]; found || !refused {
			p.Valid++
		}
		u.Admin = u.Admin && snap.AdminGroupSet
		if u.SID != "" {
			if seenSID[u.SID] {
				u.SID = ""
			}
			seenSID[u.SID] = true
		}
		if a, found := byExt[u.ExternalID]; found {
			seen[a.ID] = true
			name := a.Username
			if !strings.EqualFold(u.Username, a.Username) {
				if refused || ReservedName(u.Username) {
					// A reserved name, held by a local account or not, is
					// tested before "taken": the conflict never points at
					// that account (the administrator's), so the page only
					// offers "Ignore". The account keeps its old name. So
					// does one renamed to a name Orrby refuses.
					p.Conflicts = append(p.Conflicts, Conflict{Kind: "user", ExternalID: u.ExternalID, WantedName: u.Username,
						Guest: u.Guest, Origin: u.Origin})
				} else if other, taken := byName[u.Username]; taken && other != a.ID {
					p.Conflicts = append(p.Conflicts, Conflict{Kind: "user", ExternalID: u.ExternalID, WantedName: u.Username, LocalID: other,
						Guest: u.Guest, Origin: u.Origin})
				} else {
					delete(byName, strings.ToLower(a.Username))
					byName[u.Username] = a.ID
					name = u.Username
				}
			}
			role := a.IsAdmin
			if snap.AdminGroupSet && u.Admin != a.IsAdmin {
				role = u.Admin
				if u.Admin {
					p.GrantAdmin = append(p.GrantAdmin, a.ID)
				} else {
					p.RevokeAdmin = append(p.RevokeAdmin, a.ID)
				}
			}
			p.Update = append(p.Update, Update{ID: a.ID, Username: name, User: u, Admin: role})
			switch {
			case u.Disabled && !a.Disabled:
				p.Disable = append(p.Disable, a.ID)
			case !u.Disabled && a.Disabled && a.DisabledBy == ByDirectory:
				p.Reenable = append(p.Reenable, a.ID)
			}
			continue
		}
		if ignored[u.ExternalID] {
			continue
		}
		if refused || ReservedName(u.Username) {
			// Never created under a reserved name (admin, root, orrby...),
			// as the SSO: listed "To link" without a local account, even
			// when one holds the name (owner's decision, 2026-11-26): the
			// directory's "admin" never becomes Orrby's by that page. A
			// name Orrby refuses is listed the same way (#329).
			p.Conflicts = append(p.Conflicts, Conflict{Kind: "user", ExternalID: u.ExternalID, WantedName: u.Username,
				Guest: u.Guest, Origin: u.Origin})
			continue
		}
		if other, taken := byName[u.Username]; taken {
			p.Conflicts = append(p.Conflicts, Conflict{Kind: "user", ExternalID: u.ExternalID, WantedName: u.Username, LocalID: other,
				Guest: u.Guest, Origin: u.Origin})
			continue
		}
		if u.Disabled {
			continue // never created disabled
		}
		byName[u.Username] = 0 // a second entry of the same name is a conflict
		p.Create = append(p.Create, u)
	}
	for _, a := range accounts {
		if !a.OfKind(kind) || seen[a.ID] {
			continue
		}
		p.Missing = append(p.Missing, a.ID)
		if !a.Disabled {
			p.Disable = append(p.Disable, a.ID)
		}
	}
	planGroups(&p, kind, snap.Groups, groups)
	return p
}

// planGroups adds the groups to p: a synced group of the kind kind is found
// by its external id; a new one whose name is taken is a conflict; an entry
// whose external id is a group of the other kind is rejected.
func planGroups(p *SyncPlan, kind string, snap []addon.DirectoryGroup, groups []Group) {
	byExt := map[string]Group{}
	otherExt := map[string]bool{}
	byName := map[string]int64{}
	for _, g := range groups {
		if g.OfKind(kind) {
			byExt[g.ExternalID] = g
		} else if g.Source == SourceLDAP {
			otherExt[g.ExternalID] = true
		}
		byName[strings.ToLower(g.Name)] = g.ID
	}
	seen := map[int64]bool{}
	seenExt := map[string]bool{}
	for _, g := range snap {
		g.Name = strings.TrimSpace(g.Name)
		if g.ExternalID == "" || len(g.ExternalID) > maxExternalID || hasControl(g.ExternalID) ||
			g.Name == "" || len(g.Name) > 128 || hasControl(g.Name) || seenExt[g.ExternalID] || otherExt[g.ExternalID] {
			p.Rejected++
			continue
		}
		seenExt[g.ExternalID] = true
		if len(g.SID) > maxSID || !strings.HasPrefix(g.SID, "S-1-") || hasControl(g.SID) {
			g.SID = ""
		}
		key := strings.ToLower(g.Name)
		if cur, found := byExt[g.ExternalID]; found {
			seen[cur.ID] = true
			name := cur.Name
			if !strings.EqualFold(g.Name, cur.Name) {
				if other, taken := byName[key]; taken && other != cur.ID {
					p.Conflicts = append(p.Conflicts, Conflict{Kind: "group", ExternalID: g.ExternalID, WantedName: g.Name, LocalID: other})
				} else {
					delete(byName, strings.ToLower(cur.Name))
					byName[key] = cur.ID
					name = g.Name
				}
			}
			p.GroupUpdate = append(p.GroupUpdate, GroupUpdate{ID: cur.ID, Name: name, Group: g})
			continue
		}
		if other, taken := byName[key]; taken {
			p.Conflicts = append(p.Conflicts, Conflict{Kind: "group", ExternalID: g.ExternalID, WantedName: g.Name, LocalID: other})
			continue
		}
		byName[key] = 0
		p.GroupCreate = append(p.GroupCreate, g)
	}
	for _, g := range groups {
		if g.OfKind(kind) && !seen[g.ID] {
			p.GroupMissing = append(p.GroupMissing, g.ID)
			for _, uid := range g.Members {
				p.MembersOut = append(p.MembersOut, Membership{Group: g.ID, User: uid})
			}
		}
	}
}

// Affected counts the accounts plan p disables or takes out of a group the
// directory no longer lists, each once: what the brake counts. Pure.
func Affected(p SyncPlan) int {
	ids := map[int64]bool{}
	for _, id := range p.Disable {
		ids[id] = true
	}
	for _, m := range p.MembersOut {
		ids[m.User] = true
	}
	return len(ids)
}

// AdminChanges counts the accounts plan p makes administrators (found again
// or new) and those it no longer does. Pure.
func AdminChanges(p SyncPlan) (granted, revoked int) {
	granted = len(p.GrantAdmin)
	for _, u := range p.Create {
		if u.Admin {
			granted++
		}
	}
	return granted, len(p.RevokeAdmin)
}

// The brake of a sync (owner's decisions, 2026-11-26): a sync is held,
// nothing applied until an administrator applies it anyway, when
//   - over BrakeWindow, with the syncs applied before it, it would disable
//     (or take out of a group the directory no longer lists) more than
//     BrakePercent % of the directory's accounts and at least BrakeMin;
//   - its snapshot lists no valid account, or holds an invalid entry (an
//     id bad or repeated, a name that cannot be shown: RefusedName);
//   - it would make more than MaxAdminGrants accounts administrators.
//
// It covers a mistyped filter, a moved OU, a service account that lost its
// right to read, a too wide administrators group, and the same done by
// small steps.
const (
	BrakePercent   = 10
	BrakeMin       = 2
	BrakeWindow    = 24 * time.Hour
	MaxAdminGrants = 1
)

// HoldReasons are the reasons the brake holds plan p (addon.HoldDisable…,
// in that order; none: it applies). enabled is the count of enabled
// directory accounts before the sync, recent the accounts the syncs
// applied within BrakeWindow disabled or took out of a group. first adds
// addon.HoldFirst last, whatever the others say: the first sync of the
// Entra ID addon (or the first of another tenant) is a preview. Pure.
func HoldReasons(p SyncPlan, enabled, recent int, first bool) []string {
	var out []string
	if now := Affected(p); now > 0 {
		n, base := recent+now, enabled+recent
		if n >= BrakeMin && n*100 > base*BrakePercent {
			out = append(out, addon.HoldDisable)
		}
	}
	if p.Valid == 0 {
		out = append(out, addon.HoldEmpty)
	}
	if p.Rejected > 0 {
		out = append(out, addon.HoldInvalid)
	}
	if granted, _ := AdminChanges(p); granted > MaxAdminGrants {
		out = append(out, addon.HoldAdmins)
	}
	if first {
		out = append(out, addon.HoldFirst)
	}
	return out
}

// IsRescueAdmin reports whether a is a rescue administrator: a local
// account, an enabled administrator, with a password. There is always at
// least one (owner's decision, 2026-11-26): it signs in when the directory
// or the provider is down or wrongly set.
func IsRescueAdmin(a Account) bool {
	return a.Source == SourceLocal && a.IsAdmin && !a.Disabled && a.HasPassword
}

// KeepsRescueAdmin reports whether changing account before into after
// (nil: deleting it) leaves at least one rescue administrator, rescue
// being their count before the change. Pure: every path that disables,
// demotes, deletes, links or takes the password of an account asks it.
func KeepsRescueAdmin(rescue int64, before Account, after *Account) bool {
	if !IsRescueAdmin(before) {
		return true
	}
	if after != nil && IsRescueAdmin(*after) {
		return true
	}
	return rescue-1 >= 1
}

// Route is how a sign-in with a password is checked.
type Route int

// The routes of a sign-in.
const (
	// RouteLocal: the account's own hash (a dummy one for an unknown name
	// without a directory).
	RouteLocal Route = iota
	// RouteDirectory: the directory's PasswordVerifier, for a directory
	// account, or for a name Orrby does not know while a directory is
	// added (the account may be created on the fly).
	RouteDirectory
	// RouteNoPassword: an account that has no password here (an SSO
	// account, or a directory account without a directory added). A dummy
	// hash runs, so the answer takes as long, and says "wrong name or
	// password", so it tells nothing about the account.
	RouteNoPassword
)

// LoginRoute is the route of a sign-in: exists says whether the name is an
// account, source and kind are its source and kind of directory, directory
// whether a directory checks passwords. An Entra ID account never signs in
// with a password: no directory checks it. Pure.
func LoginRoute(exists bool, source, kind string, directory bool) Route {
	switch {
	case !exists && directory:
		return RouteDirectory
	case !exists, source == SourceLocal:
		return RouteLocal
	case source == SourceLDAP && kind == KindLDAP && directory:
		return RouteDirectory
	default:
		return RouteNoPassword
	}
}

// Outcome is what the sign-in answers for a directory's verdict.
type Outcome int

// The outcomes of a directory's verdict.
const (
	// OutcomeOK signs in.
	OutcomeOK Outcome = iota
	// OutcomeWrong is a failed attempt, counted by the limiters, answered
	// "wrong name or password" whatever the reason (locked, expired).
	OutcomeWrong
	// OutcomeUnavailable answers 503 directory_unavailable and is not
	// counted: Orrby must not lock out directory accounts while the
	// directory is down, and no password was checked.
	OutcomeUnavailable
	// OutcomeBusy answers 503 busy, not counted.
	OutcomeBusy
)

// VerifyOutcome maps a PasswordVerifier's answer. An error, whatever it
// is, reads as unavailable: never as a wrong password, never as a gone
// account. Pure.
func VerifyOutcome(res addon.VerifyResult, err error) Outcome {
	if err != nil {
		return OutcomeUnavailable
	}
	switch res.Status {
	case addon.VerifyOK:
		return OutcomeOK
	case addon.VerifyUnavailable:
		return OutcomeUnavailable
	case addon.VerifyBusy:
		return OutcomeBusy
	default:
		return OutcomeWrong
	}
}

// OnTheFly reports whether a successful directory sign-in for a name Orrby
// does not know creates the account: the person is a member of a synced
// group, enabled, with an acceptable name that is free and not reserved
// (ReservedName). Otherwise the answer is "wrong name or password". Pure.
func OnTheFly(res addon.VerifyResult, nameTaken bool) bool {
	if res.User == nil || !res.Member || res.User.Disabled || nameTaken || ReservedName(res.User.Username) {
		return false
	}
	_, ok := clean(*res.User)
	return ok
}

// OnTheFlyAccount is the account a first directory sign-in creates for res,
// its fields bounded as a sync's; ok is false when none is (OnTheFly). It
// is never an administrator, whatever the directory says (owner's
// decision, 2026-11-28, #329): the role comes from the next sync, which
// the brake counts (MaxAdminGrants). Otherwise each member of a too wide
// administrators group became one by signing in, while the sync that
// would have done the same was held. Pure.
func OnTheFlyAccount(res addon.VerifyResult) (addon.DirectoryUser, bool) {
	if !OnTheFly(res, false) {
		return addon.DirectoryUser{}, false
	}
	u, _ := clean(*res.User)
	u.Admin = false
	return u, true
}
