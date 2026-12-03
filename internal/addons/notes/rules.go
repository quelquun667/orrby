package notes

import "github.com/quelquun667/orrby/internal/addon"

// Action is what a person does with a note, a notebook or a tag.
type Action int

// The actions on a note. Notebooks and tags follow the rule of the notes
// they hold.
const (
	// View reads the object, finds it by search or sees it linked to a
	// file.
	View Action = iota + 1
	// Edit changes it (title, text, notebook, tags, pin).
	Edit
	// Delete deletes it.
	Delete
	// Link links it to a file or folder, or removes one of its links.
	Link
)

// May reports whether caller may do action on an object owned by owner.
//
// In v0.2 a note is private to its author (owner's decision, 2026-11-15):
// only the account that wrote it may see it, change it, delete it or link
// it, and being an administrator gives no more. A missing account (id 0)
// may do nothing, and so may anyone with an action this version does not
// know. Every route answers 404 when May is false, as for an object that
// does not exist, so that nothing tells the two apart.
func May(caller addon.Account, owner addon.UserID, action Action) bool {
	switch action {
	case View, Edit, Delete, Link:
		return caller.ID > 0 && caller.ID == owner
	}
	return false
}
