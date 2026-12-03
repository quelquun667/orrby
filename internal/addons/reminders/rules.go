package reminders

import "github.com/quelquun667/orrby/internal/addon"

// Action is what a person does with a reminder.
type Action int

// The actions on a reminder.
const (
	// View reads it, finds it by search or sees it linked to a file.
	View Action = iota + 1
	// Edit changes it (title, note, date, repeat, done).
	Edit
	// Delete deletes it.
	Delete
	// Link links it to a file or folder, or removes one of its links.
	Link
)

// May reports whether caller may do action on a reminder owned by owner.
//
// A reminder is private to its author, as a note is (owner's decision,
// 2026-11-15): only the account that wrote it may see it, change it, delete
// it or link it, and being an administrator gives no more. A missing
// account (id 0) may do nothing, and so may anyone with an action this
// version does not know. Every route answers 404 when May is false, as for
// a reminder that does not exist.
func May(caller addon.Account, owner addon.UserID, action Action) bool {
	switch action {
	case View, Edit, Delete, Link:
		return caller.ID > 0 && caller.ID == owner
	}
	return false
}
