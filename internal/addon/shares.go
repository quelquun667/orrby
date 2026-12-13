package addon

import (
	"context"
	"database/sql"
	"errors"
	"slices"

	"github.com/quelquun667/orrby/internal/addonshare"
)

// CapShares is the capability of Host.Shares (1.9.0).
const CapShares = "shares"

// sharesAddons are the only addons the core hands Shares to (closed list,
// as calendarSyncAddons): Calendar and Reminders. Notes come later.
var sharesAddons = map[string]bool{"calendar": true, "reminders": true}

// SharesAllowed reports whether the core grants Host.Shares to the addon id
// with manifest m: in the list, and declaring CapShares. Pure.
func SharesAllowed(id string, m Manifest) bool {
	return sharesAddons[id] && m.ID == id && slices.Contains(m.Capabilities, CapShares)
}

// ShareView is one entry with what the window shows of its principal.
type ShareView struct {
	addonshare.Entry
	Name             string // the username or the group's name
	Disabled         bool   // an account turned off: kept, shown as such
	DirectoryMissing bool   // a directory group absent at the last sync
}

// SharedObject is an object of the addon shared with a person.
type SharedObject struct {
	ObjectID string
	Owner    UserID
	Level    addonshare.Level // Read or Edit
}

// Errors of Shares.
var (
	ErrNoShares     = errors.New("addon: shares are not granted to this addon")
	ErrShareTooMany = errors.New("addon: too many share entries")   // > addonshare.MaxEntries
	ErrShareInvalid = errors.New("addon: invalid share entry")      // addonshare.Check
	ErrShareUnknown = errors.New("addon: no such account or group") // with *ShareUnknown
	ErrShareOwner   = errors.New("addon: the object has another owner")
	// ErrShareNotAdmin is Reach's refusal of a caller that is not an active
	// administrator (S9); a request made with an API token never is one.
	ErrShareNotAdmin = errors.New("addon: only an administrator may count the people of a share")
)

// ShareUnknown names the field of an unknown principal ("users", "groups").
type ShareUnknown struct{ Field string }

// Error names the field of the unknown principal.
func (e *ShareUnknown) Error() string { return "addon: unknown " + e.Field }

// Unwrap is ErrShareUnknown.
func (e *ShareUnknown) Unwrap() error { return ErrShareUnknown }

// Shares is the core's table addon_shares, bound to the addon's id.
type Shares interface {
	// Set replaces the entries of objectID, owned by owner, in tx (the
	// addon's transaction, which has checked that owner owns objectID and
	// that by is owner). It refuses: entries addonshare.Check refuses
	// (ErrShareTooMany beyond addonshare.MaxEntries, ErrShareInvalid, which
	// wraps addonshare.ErrSelf when the owner names itself); an account or
	// group that does not exist, or an account turned off that was not
	// already among the stored entries (*ShareUnknown, "users"; as
	// /principals, which never lists a turned-off account); rows of
	// objectID kept under another owner (ErrShareOwner). It writes one
	// journal line per change (share.update) in tx, with ev.Actor set from by
	// (the account read in tx: a token has no session) and the address taken
	// from ctx when it carries one, and nothing when nothing changes.
	// Returns the entries as stored.
	Set(ctx context.Context, tx *sql.Tx, by, owner UserID, objectID string, entries []addonshare.Entry) ([]ShareView, error)
	// Of returns the entries of objectID, with their names, groups first.
	// An entry whose principal is gone is left out.
	Of(ctx context.Context, objectID string) ([]ShareView, error)
	// Reach counts the distinct enabled accounts entries would let in, the
	// owner left out ("12 people have access"); entries need not be stored.
	// S9: the core keeps the rule, not only the component. It refuses
	// ErrShareNotAdmin unless by, the account that asks, is an active
	// administrator (a request made with an API token never is one), so that
	// no one learns the size of a group or who is in it by comparing two
	// counts (owner's decision, 2026-11-25). The component still asks
	// Host.Caller's Account.IsAdmin first, to leave "people" out of its
	// answer; the error is the net under it.
	Reach(ctx context.Context, by, owner UserID, entries []addonshare.Entry) (int, error)
	// SharedWith returns the objects shared with person, directly or
	// through a group (the highest level wins), never person's own; at most
	// 1,000, by object id. Empty when the addon is closed to person (#78).
	SharedWith(ctx context.Context, person UserID) ([]SharedObject, error)
	// LevelOf is addonshare.Decide for person and objectID owned by owner:
	// the entries, person's groups and the rule of the component read in
	// one call. The caller passes owner, which it read from its own table.
	LevelOf(ctx context.Context, person, owner UserID, objectID string) (addonshare.Level, error)
	// LevelsOf is LevelOf for several objects at once (lists, search,
	// CalDAV home): the rule and the groups read once. objects maps an
	// object id to its owner.
	LevelsOf(ctx context.Context, person UserID, objects map[string]UserID) (map[string]addonshare.Level, error)
	// ForgetIn deletes the entries of objectID in tx, the transaction that
	// deletes the object, and writes one share.forget line (actor and
	// address as in Set) when there were some.
	ForgetIn(ctx context.Context, tx *sql.Tx, by UserID, objectID string) error
}
