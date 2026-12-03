package sharing

import "errors"

// ErrOptionsLocked: the creator could no longer create this link, so its
// options do not change any more; turning it off still works.
var ErrOptionsLocked = errors.New("sharing: the creator can no longer share the item")

// CanCreateNow reports whether the creator of a link of kind could create it
// again now: their account still there and enabled, the permission "Create
// links" (creator.MayCreateLinks), and MayCreate on the item (write, out of
// the trash, a folder for a drop link). An item deleted for good cannot be
// shared any more. isDir is the item's, when it exists.
func CanCreateNow(kind Kind, creator CreatorState, item ItemState, isDir bool) bool {
	if !creator.Exists || creator.Disabled || !creator.MayCreateLinks || !item.Exists {
		return false
	}
	return MayCreate(kind, creator.Level, Item{IsDir: isDir, Trashed: item.Trashed}) == nil
}

// LinkAction is what the owner of a link asks of it.
type LinkAction int

const (
	// EditOptions is a change of the options (PATCH /links/{id}): the
	// expiration, the password, the limits, whatever the request sends.
	EditOptions LinkAction = iota
	// TurnOff disables the link for good (POST /links/{id}/disable).
	TurnOff
)

// MayEditLink decides whether the owner may do action on their link,
// canCreateNow being CanCreateNow's answer read in the transaction that
// writes. Turning the link off is always allowed. A change of its options
// needs that the owner could create this link now (owner's decision,
// 2026-12-02): a creator who lost the permission "Create links" or write on
// the item cannot remove a password or push an expiration back, so that the
// link never comes back weaker when the right does.
func MayEditLink(canCreateNow bool, action LinkAction) error {
	if action == TurnOff || canCreateNow {
		return nil
	}
	return ErrOptionsLocked
}
