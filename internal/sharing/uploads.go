package sharing

import (
	"errors"
	"time"

	"github.com/quelquun667/orrby/internal/reserve"
)

// The limits a drop link adds to the reservations of its uploads (owner's
// decision, 2026-11-23). What an unfinished upload reserves, and until
// when, is package reserve's rule, the same for every upload; an anonymous
// visitor's link gets, on top, a bounded share of the disk and of the
// uploads in progress at a time. The uploads of a signed-in person have
// neither limit.

// MaxUploadsInProgress is the most uploads under one link that hold their
// reservations (reserve.Holds) at a time.
const MaxUploadsInProgress = 10

// ErrTooManyUploads refuses an upload past MaxUploadsInProgress; ErrNoRoom
// one whose bytes would take more than the link's share of the disk.
var (
	ErrTooManyUploads = errors.New("too many uploads in progress under the link")
	ErrNoRoom         = errors.New("the link's share of the disk is full")
)

// MayReserve decides whether one more upload under a link may take its
// reservations, wanting want bytes of the disk: ErrTooManyUploads when
// inProgress uploads of the link reserve already (MaxUploadsInProgress);
// ErrNoRoom when the link's owed bytes (linkOwed) and want together pass
// half of the disk's free room (free, bytes). The caller checks maxFiles,
// the quota and the disk itself apart, under the same lock.
func MayReserve(inProgress int, linkOwed, want int64, free uint64) error {
	if inProgress >= MaxUploadsInProgress {
		return ErrTooManyUploads
	}
	half := free / 2
	if linkOwed < 0 || want < 0 || uint64(linkOwed) > half || uint64(want) > half-uint64(linkOwed) { //nolint:gosec // non-negative
		return ErrNoRoom
	}
	return nil
}

// UploadKept reports whether the hourly cleanup keeps a drop link's
// unfinished upload at now, for what the link decides (the general rule
// of age applies on top): never once the link is gone (exists false),
// disabled, expired, broken or its folder deleted, as nobody can finish
// nor cancel it any more; and not once it is inactive without having
// received a byte. A link whose folder is in the trash or that reached its
// limit of files may come back: its uploads stay.
func UploadKept(exists bool, state State, u reserve.Upload, now time.Time) bool {
	if !exists {
		return false
	}
	switch state {
	case Disabled, Expired, Broken, Deleted:
		return false
	}
	return u.Received > 0 || reserve.Holds(u, now)
}

// FinishedAnswered reports whether a link in state still answers its
// visitor that an upload it took finished: an active link, or one that
// reached its limit of files since (the last file may be the very one
// asked about); never a link disabled, expired, broken, or whose folder is
// in the trash or deleted.
func FinishedAnswered(state State) bool {
	return state == Active || state == Exhausted
}
