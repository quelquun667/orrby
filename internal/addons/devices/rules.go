package devices

import (
	"errors"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/quelquun667/orrby/internal/addon"
)

// The rules of the Devices addon, as pure functions: who may send to which
// device, what a send may still do, when it expires. The handlers and the
// socket only wire them.

// ExpireAfter is how long an unclaimed send waits before it is deleted.
const ExpireAfter = ExpireAfterHours * time.Hour

// StallAfter is how long the PUT of a send may wait for its next byte:
// past it the PUT is cut and the room it reserved on the disk and in the
// quota is given back at once; the device may send again (owner's
// decision, 2026-11-23). The whole PUT may last as long as it takes while
// bytes arrive.
const StallAfter = 2 * time.Minute

// StallDeadline is when a PUT that starts waiting for bytes at waitFrom is
// cut if none comes, after being StallAfter (or a shorter wait in the
// tests). Only the wait for the next bytes counts: neither the time spent
// receiving the earlier ones nor the time the storage takes to write them.
func StallDeadline(waitFrom time.Time, after time.Duration) time.Time {
	return waitFrom.Add(after)
}

// Stalled reports whether a PUT waiting for bytes since waitFrom is to be
// cut at now.
func Stalled(waitFrom, now time.Time, after time.Duration) bool {
	return !now.Before(StallDeadline(waitFrom, after))
}

// State is where a send stands (SendState in types.ts).
type State string

// The states of a send.
const (
	StateUploading  State = "uploading"
	StatePending    State = "pending"
	StateDownloaded State = "downloaded"
	StateSaved      State = "saved"
	StateDeclined   State = "declined"
	StateCancelled  State = "cancelled"
	StateExpired    State = "expired"
)

// Waiting reports whether a send in this state still holds its file.
func (s State) Waiting() bool {
	return s == StateUploading || s == StatePending || s == StateDownloaded
}

// Role is which end of a send asks: the device it comes from, or the
// device it goes to. The route says it: the target downloads, saves and
// declines; the sender uploads and cancels.
type Role int

// The two ends of a send.
const (
	Sender Role = iota
	Target
)

// Action is what is asked of a send.
type Action string

// The actions on a send.
const (
	Upload   Action = "upload"
	Download Action = "download"
	Save     Action = "save"
	Decline  Action = "decline"
	Cancel   Action = "cancel"
	Expire   Action = "expire"
)

// Device is one browser of an account. A forgotten device is not found:
// its zero value.
type Device struct {
	ID         string
	Owner      addon.UserID
	Name       string
	CreatedAt  time.Time
	LastSeenAt time.Time
}

// Send is one file sent from a device to another.
type Send struct {
	ID        string
	Owner     addon.UserID
	From, To  string
	Name      string
	Size      int64
	MIME      string
	State     State
	CreatedAt time.Time
}

// Errors of the rules.
var (
	// ErrNotYours: a device or a send that is not the caller's, or not
	// there any more (404).
	ErrNotYours = errors.New("devices: not one of the caller's")
	// ErrSameDevice: a send from a device to itself (422 to).
	ErrSameDevice = errors.New("devices: a device cannot send to itself")
	// ErrGone: the send is not waiting any more (410 devices_send_gone).
	ErrGone = errors.New("devices: the send is not waiting any more")
	// ErrNotReady: the target asks for a send whose bytes are not all
	// there yet (404: the target does not know it yet).
	ErrNotReady = errors.New("devices: the send is still uploading")
	// ErrWrongEnd: the action belongs to the other end of the send, or
	// to another state (409).
	ErrWrongEnd = errors.New("devices: not an action of this end or state")
	// ErrNotYet: an expiry asked before its time.
	ErrNotYet = errors.New("devices: the send has not expired")
	// ErrTooManyDevices: the account keeps MaxDevices devices already.
	ErrTooManyDevices = errors.New("devices: too many devices")
)

// MaySend decides whether caller may send a file from the device from to
// the device to: both are the caller's and not forgotten, and from is not
// to.
func MaySend(caller addon.UserID, from, to Device) error {
	if !Mine(caller, from) || !Mine(caller, to) {
		return ErrNotYours
	}
	if from.ID == to.ID {
		return ErrSameDevice
	}
	return nil
}

// Mine reports whether d is one of caller's devices, not forgotten.
func Mine(caller addon.UserID, d Device) bool {
	return d.ID != "" && caller != 0 && d.Owner == caller
}

// SendMine reports whether s is one of caller's sends.
func SendMine(caller addon.UserID, s Send) bool {
	return s.ID != "" && caller != 0 && s.Owner == caller
}

// ExpiresAt is when s expires: ExpireAfter after it was created.
func ExpiresAt(s Send) time.Time { return s.CreatedAt.Add(ExpireAfter) }

// Expired reports whether s is past its time at now.
func Expired(s Send, now time.Time) bool { return !now.Before(ExpiresAt(s)) }

// Next decides what act asked by the end by does to s at now: the state
// the send goes to, or why it may not. A send past its time is "expired"
// whatever is asked (ErrGone unless the expiry itself asks); a send that
// is over is ErrGone; only the target downloads, saves or declines, and
// only once the bytes are all there; only the sender uploads (once) and
// cancels.
func Next(s Send, by Role, act Action, now time.Time) (State, error) {
	if !s.State.Waiting() {
		return s.State, ErrGone
	}
	if Expired(s, now) {
		if act == Expire {
			return StateExpired, nil
		}
		return StateExpired, ErrGone
	}
	switch act {
	case Expire:
		return s.State, ErrNotYet
	case Upload:
		if by != Sender || s.State != StateUploading {
			return s.State, ErrWrongEnd
		}
		return StatePending, nil
	case Cancel:
		if by != Sender {
			return s.State, ErrWrongEnd
		}
		return StateCancelled, nil
	case Download, Save, Decline:
		if by != Target {
			return s.State, ErrWrongEnd
		}
		if s.State == StateUploading {
			return s.State, ErrNotReady
		}
		return map[Action]State{Download: StateDownloaded, Save: StateSaved, Decline: StateDeclined}[act], nil
	}
	return s.State, ErrWrongEnd
}

// MayRegister decides whether an account that keeps count devices may
// register one more.
func MayRegister(count int) error {
	if count >= MaxDevices {
		return ErrTooManyDevices
	}
	return nil
}

// MayConnect decides whether an account whose devices hold open sockets
// may open one more; a device that replaces its own socket always may.
func MayConnect(open int, replacing bool) bool { return replacing || open < MaxConnections }

// maxNameRunes is the longest device name.
const maxNameRunes = 60

// CleanName returns the device name trimmed, and whether it is valid: 1
// to 60 characters, no control or format character.
func CleanName(name string) (string, bool) {
	name = strings.TrimSpace(name)
	if name == "" || !utf8.ValidString(name) || utf8.RuneCountInString(name) > maxNameRunes {
		return name, false
	}
	for _, r := range name {
		if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) {
			return name, false
		}
	}
	return name, true
}

// previewTypes are the image types a send shows inline: those a browser
// shows without running anything.
var previewTypes = map[string]bool{"image/png": true, "image/jpeg": true, "image/gif": true, "image/webp": true}

// HasPreview reports whether a send of this type shows a preview.
func HasPreview(mime string) bool { return previewTypes[strings.ToLower(mime)] }
