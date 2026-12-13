package reminders

import (
	"errors"

	"github.com/quelquun667/orrby/internal/addonshare"
)

// Who may do what on a list and its reminders (1.9.0): a reminder takes the
// level of its list, which the core decides (addonshare.Decide, through
// Host.Shares): its owner may do everything, an account or a group it was
// shared with reads it or changes its reminders, and being an
// administrator gives no more. The routes ask permit with the action of
// the request (addonshare.Allows).

// The refusals of a level too low (fail answers them in 403).
var (
	// errReadOnly: a write on a list shared to read only.
	errReadOnly = errors.New("reminders: the list is shared to read only")
	// errNotOwner: what only the owner of a list does (rename, share,
	// link, export, delete it).
	errNotOwner = errors.New("reminders: only the owner of the list may do this")
)

// permit refuses action at level l: errNotFound below Read (S2, exactly as
// for an object that does not exist), errReadOnly for a write at Read,
// errNotOwner for what only the owner does (S3; the 403 tells nothing the
// person does not see already).
func permit(l addonshare.Level, action addonshare.Action) error {
	switch {
	case addonshare.Allows(l, action):
		return nil
	case l == addonshare.None:
		return errNotFound
	case action == addonshare.Write:
		return errReadOnly
	}
	return errNotOwner
}
