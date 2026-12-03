// Package reserve holds the rules of what an unfinished upload reserves
// before its bytes come: room on the disk that receives them (and on a
// mounted space's disk), room in a quota, a place under a drop link's
// maxFiles (owner's decision, 2026-11-23). Nobody may hold the room of
// everyone by announcing a big upload and then sending nothing, so an
// upload reserves only while it is active; an idle one takes its
// reservations back before it receives more bytes, and its file is checked
// against the quota again when it is made. The rules are the same for a
// signed-in person's upload and for a drop link's; the limits a drop link
// adds on top are in package sharing.
package reserve

import "time"

// ActiveFor is how long an upload stays active after its creation or its
// last received byte.
const ActiveFor = time.Hour

// Upload is an unfinished upload, at one instant.
type Upload struct {
	// Creating: its creation request still runs.
	Creating bool
	// LastWrite is when it last received bytes, or was created.
	LastWrite time.Time
	// Received is how many bytes arrived; Size how many it announced.
	Received, Size int64
}

// Holds reports whether an upload holds its reservations at now: while
// its creation runs, while it is active (created or written within
// ActiveFor), or once all its bytes arrived (it is about to become a file,
// however long its finish waits for the storage). A LastWrite ahead of now
// (the clock went back) counts as now: the upload is active, never for
// more than ActiveFor past it (owner's decision, 2026-11-23).
func Holds(u Upload, now time.Time) bool {
	last := u.LastWrite
	if last.After(now) {
		last = now
	}
	return u.Creating || u.Received >= u.Size || now.Sub(last) < ActiveFor
}

// Owes is what an upload reserves on the disk that receives its bytes at
// now: the bytes it may still write while it Holds, nothing once it
// stopped. The bytes that arrived are on that disk already, so they count
// there whatever the upload's state.
func Owes(u Upload, now time.Time) int64 {
	if !Holds(u, now) || u.Received >= u.Size {
		return 0
	}
	return u.Size - u.Received
}
