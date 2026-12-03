package control

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"time"

	"github.com/quelquun667/orrby/internal/api"
)

// The changes saved while Orrby is stopped (#119): `orrby install` and
// `orrby uninstall` find nothing on the socket, so they add the change to
// <data>/addons-pending.json, and the next start applies the file with the
// registry's ApplyChanges (the same copy of the database, the same log
// lines, by "pending file uid=<n>"), then removes it.
//
// The file is written whole under a temporary name, then renamed: a reader
// sees the old list or the new one, never half of one. It is 0600 and
// belongs to Orrby's uid (root writing it gives it to the owner of the data
// directory); the start refuses a file of another uid or with a wider mode,
// and one it cannot read, by renaming it aside (logged), and starts anyway.
//
// A command and a starting Orrby never cross: both take a lock on the data
// directory (flock). The start holds it from before it reads the file until
// the socket listens, so a command that took the lock after it finds the
// socket; a command holds it while it looks for the socket and saves.
// Once started, Orrby keeps the lock shared until it stops, with or without
// its socket: a command that finds no socket but the lock held shared knows
// that Orrby runs, and saves nothing (an erase saved for a start weeks
// later would delete what was added meanwhile).

// PendingPath is the file of the changes saved for the next start.
func PendingPath(dataDir string) string {
	return filepath.Join(dataDir, "addons-pending.json")
}

const (
	// maxPendingSize and maxPending bound the file and its list.
	maxPendingSize = 64 << 10
	maxPending     = 100
	// bootLockWait bounds the start's wait for the lock (a command holds
	// it a moment).
	bootLockWait = 10 * time.Second
)

// lockWait bounds the command's wait for the lock: a starting Orrby holds
// it while it applies the changes saved earlier (a variable for the tests).
var lockWait = 2 * time.Minute

// errLockTimeout: the lock was not free within the wait.
var errLockTimeout = errors.New("the data directory is locked by another orrby")

// errRunning: a running Orrby holds the lock (shared) but its socket does
// not answer; errAnswered: Orrby answered while the command waited.
var (
	errRunning  = errors.New("orrby runs, but its control socket does not answer")
	errAnswered = errors.New("orrby answers on its control socket")
)

// PendingChange is one change saved for the next start.
type PendingChange struct {
	// Op is OpInstall or OpUninstall; ID the addon.
	Op string `json:"op"`
	ID string `json:"id"`
	// Erase (uninstall only) erases the data; Confirm is the name typed,
	// compared by the registry at the start as the page's.
	Erase   bool   `json:"erase,omitempty"`
	Confirm string `json:"confirm,omitempty"`
	// From (erase only) is the component's state when the command saved
	// the erase (api.AddonChange.From): the start refuses the erase, and
	// logs it, when the component is in another state then.
	From string `json:"from,omitempty"`
	// AddedAt (erase only) is the component's added_at then (RFC 3339), ""
	// without row: the start refuses the erase, and logs it, when the
	// component was added again since, even in the state From again.
	AddedAt string `json:"addedAt,omitempty"`
	// UID is the effective uid of the command that saved it.
	UID uint32 `json:"uid"`
	// At is when it was saved (RFC 3339, UTC).
	At string `json:"at"`
}

// pendingFile is the file's content.
type pendingFile struct {
	V       int             `json:"v"`
	Changes []PendingChange `json:"changes"`
}

// String is the change as the command line that saved it, without the
// name typed.
func (p PendingChange) String() string {
	s := p.Op + " " + p.ID
	if p.Erase {
		s += " --erase"
	}
	return s
}

// addonChange is the registry's change, built as the socket builds it.
func (p PendingChange) addonChange() api.AddonChange {
	if p.Op == OpInstall {
		return api.AddonChange{ID: p.ID, Action: "add"}
	}
	ch := api.AddonChange{ID: p.ID, Action: "remove"}
	if p.Erase {
		data, confirm := "erase", p.Confirm
		ch.Data, ch.ConfirmName = &data, &confirm
		if p.From != "" {
			from := p.From
			ch.From = &from
		}
		if p.AddedAt != "" {
			at := p.AddedAt
			ch.AddedAt = &at
		}
	}
	return ch
}

// parsePending reads the file's content: version 1, known fields only, at
// most maxPending changes, each an install or an uninstall of a named
// addon (the registry checks the name), --erase and the name typed only
// with an uninstall.
func parsePending(b []byte) ([]PendingChange, error) {
	if len(b) > maxPendingSize {
		return nil, fmt.Errorf("over %d bytes", maxPendingSize)
	}
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	var f pendingFile
	if err := dec.Decode(&f); err != nil {
		return nil, fmt.Errorf("not the expected JSON: %w", err)
	}
	if err := dec.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		return nil, errors.New("not the expected JSON: data after the object")
	}
	if f.V != Version {
		return nil, fmt.Errorf("version %d, this Orrby reads version %d", f.V, Version)
	}
	if len(f.Changes) > maxPending {
		return nil, fmt.Errorf("%d changes, at most %d", len(f.Changes), maxPending)
	}
	for i, c := range f.Changes {
		switch {
		case c.Op != OpInstall && c.Op != OpUninstall:
			return nil, fmt.Errorf("change %d: unknown op %q", i+1, c.Op)
		case c.ID == "":
			return nil, fmt.Errorf("change %d: no component", i+1)
		case (c.Erase || c.Confirm != "") && (c.Op != OpUninstall || !c.Erase):
			return nil, fmt.Errorf("change %d: erase goes with uninstall only, and confirm with erase only", i+1)
		case (c.From != "" || c.AddedAt != "") && !c.Erase:
			return nil, fmt.Errorf("change %d: from and addedAt go with erase only", i+1)
		}
	}
	return f.Changes, nil
}

// readPending is the list saved so far (nil without a file), for the
// command, read as the start reads it: a regular file of the owner of the
// data directory (Orrby's uid), at most 0600 and maxPendingSize bytes, no
// symbolic link followed. A file the start would refuse is never taken
// into a new list that the start would then accept.
func readPending(dataDir string) ([]PendingChange, error) {
	path := PendingPath(dataDir)
	if _, err := os.Lstat(path); errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	fi, err := os.Stat(dataDir)
	if err != nil {
		return nil, err
	}
	owner, _ := ownerOf(fi)
	b, err := readOwned(path, owner, maxPendingSize)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return parsePending(b)
}

// pendingForbidden: the command runs with neither Orrby's uid (the owner
// of the data directory) nor root's.
type pendingForbidden struct{ uid, owner uint32 }

func (e *pendingForbidden) Error() string {
	return fmt.Sprintf("uid %d is neither the owner of the data directory (uid %d) nor root", e.uid, e.owner)
}

// errPendingFull: maxPending changes are saved already.
var errPendingFull = errors.New("too many changes saved")

// pendingUnreadable: the list saved so far cannot be read.
type pendingUnreadable struct{ err error }

func (e *pendingUnreadable) Error() string { return e.err.Error() }

// savePending adds ch to the file, the lock held: only Orrby's uid (the
// owner of the data directory) or root may, and root gives the file to
// that owner. The new list is written 0600 under a temporary name, synced,
// renamed over the file, and the directory synced.
func savePending(dataDir string, ch PendingChange) error {
	fi, err := os.Stat(dataDir)
	if err != nil {
		return err
	}
	owner, group := ownerOf(fi)
	if ch.UID != 0 && ch.UID != owner {
		return &pendingForbidden{uid: ch.UID, owner: owner}
	}
	changes, err := readPending(dataDir)
	if err != nil {
		return &pendingUnreadable{err: err}
	}
	if len(changes) >= maxPending {
		return errPendingFull
	}
	b, err := json.MarshalIndent(pendingFile{V: Version, Changes: append(changes, ch)}, "", "  ")
	if err != nil {
		return err
	}
	path := PendingPath(dataDir)
	tmp := path + ".tmp"
	// A temporary file left by a command that was killed (the lock is held).
	if err := os.Remove(tmp); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	f, err := createPrivate(tmp)
	if err != nil {
		return err
	}
	err = func() error {
		defer func() { _ = f.Close() }()
		if ch.UID == 0 {
			if err := f.Chown(int(owner), int(group)); err != nil {
				return err
			}
		}
		if _, err := f.Write(append(b, '\n')); err != nil {
			return err
		}
		if err := f.Sync(); err != nil {
			return err
		}
		return f.Close()
	}()
	if err == nil {
		err = os.Rename(tmp, path)
	}
	if err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return syncDir(dataDir)
}

// syncDir makes a rename in dir durable.
func syncDir(dir string) error {
	d, err := os.Open(dir) //nolint:gosec // the data directory
	if err != nil {
		return err
	}
	defer func() { _ = d.Close() }()
	return d.Sync()
}

// BootLock is the lock of the data directory a start takes (LockPending).
type BootLock struct {
	dataDir string
	d       *os.File
}

// LockPending takes the lock of the pending changes for the start, waiting
// up to bootLockWait for a command that holds it. ok is false when it was
// not taken (logged): the start then leaves the file for the next one.
// Call Running on the lock once the socket was started (or failed to).
func LockPending(dataDir string, logger *slog.Logger) (lock *BootLock, ok bool) {
	d, err := lockDirFile(dataDir, bootLockWait)
	if err != nil {
		logger.Error("pending addon changes: lock the data directory; they wait for the next start",
			"path", PendingPath(dataDir), "error", err.Error())
		return &BootLock{dataDir: dataDir}, false
	}
	return &BootLock{dataDir: dataDir, d: d}, true
}

// Running turns the lock shared, or takes it shared when LockPending could
// not, and keeps it until release (Orrby stops): a command that finds no
// socket then knows that Orrby runs. release is never nil.
func (l *BootLock) Running(logger *slog.Logger) (release func()) {
	var err error
	if l.d != nil {
		err = shareDir(l.d, bootLockWait)
	} else {
		l.d, err = flockShared(l.dataDir, bootLockWait)
	}
	if err != nil {
		logger.Error("data directory: keep it locked while Orrby runs; a command that finds no control socket may then save its change for the next start",
			"path", l.dataDir, "error", err.Error())
		if l.d != nil {
			releaseDir(l.d)
			l.d = nil
		}
	}
	d := l.d
	l.d = nil
	return func() {
		if d != nil {
			releaseDir(d)
		}
	}
}

// PendingOptions are what ApplyPending needs.
type PendingOptions struct {
	DataDir string
	// Admin applies each change (ApplyChanges).
	Admin  Admin
	Logger *slog.Logger

	// selfUID replaces the server's uid when set (tests); now the clock.
	selfUID *uint32
	now     func() time.Time
}

// applyingPath is where ApplyPending moves the pending file before it
// applies the first change, so that each change runs at most once: a stop
// in the middle leaves the file there, and the next start sets it aside
// instead of applying it again (an erase run twice could delete what was
// added between the two starts).
func applyingPath(dataDir string) string {
	return PendingPath(dataDir) + ".applying"
}

// ApplyPending applies the changes saved while Orrby was stopped, in the
// order they were saved, each as its own ApplyChanges by "pending file
// uid=<n>" (a change refused, an erase whose name typed is not the
// component's, does not stop the next ones; the registry logs each). It
// first moves the file to applyingPath and removes it once done, so a
// change runs at most once; when the move fails, nothing is applied and the
// file waits for the next start. A file left at applyingPath by a start
// that stopped midway is renamed aside and logged, never applied again.
// A file that is not Orrby's, wider than 0600, not a regular file, or
// unreadable is renamed aside and logged, and nothing of it is applied.
// Call it with LockPending held, once the addons booted.
func ApplyPending(ctx context.Context, o PendingOptions) {
	self := uint32(os.Geteuid()) //nolint:gosec // a uid is never negative
	if o.selfUID != nil {
		self = *o.selfUID
	}
	now := time.Now
	if o.now != nil {
		now = o.now
	}
	stamp := now().UTC().Format("20060102T150405Z")
	if !setAsideInterrupted(o.DataDir, stamp, o.Logger) {
		return
	}
	path := PendingPath(o.DataDir)
	b, err := readOwned(path, self, maxPendingSize)
	if errors.Is(err, os.ErrNotExist) {
		return
	}
	var changes []PendingChange
	if err == nil {
		changes, err = parsePending(b)
	}
	if err != nil {
		aside := path + ".refused-" + stamp
		if rerr := os.Rename(path, aside); rerr != nil {
			o.Logger.Error("pending addon changes refused, and the file could not be set aside: Orrby starts without them; move it away",
				"path", path, "reason", err.Error(), "error", rerr.Error())
			return
		}
		o.Logger.Error("pending addon changes refused: nothing of them applied, the file set aside",
			"path", path, "kept_as", aside, "reason", err.Error())
		return
	}
	applying := applyingPath(o.DataDir)
	if err := os.Rename(path, applying); err != nil {
		o.Logger.Error("pending addon changes not applied: their file could not be moved before applying them; they wait for the next start",
			"path", path, "to", applying, "error", err.Error())
		return
	}
	o.Logger.Info("pending addon changes found", "path", path, "count", len(changes))
	for _, ch := range changes {
		actor := fmt.Sprintf("pending file uid=%d", ch.UID)
		if _, err := o.Admin.Apply(ctx, actor, []api.AddonChange{ch.addonChange()}); err != nil {
			o.Logger.Warn("pending addon change not applied", "by", actor, "change", ch.String(),
				"saved_at", ch.At, "error", err.Error())
			continue
		}
		o.Logger.Info("pending addon change applied", "by", actor, "change", ch.String(), "saved_at", ch.At)
	}
	if err := os.Remove(applying); err != nil && !errors.Is(err, os.ErrNotExist) {
		o.Logger.Error("pending addon changes applied, but their file could not be removed: the next start sets it aside without applying it",
			"path", applying, "error", err.Error())
	}
}

// setAsideInterrupted renames a file left at applyingPath (a start stopped
// while it applied the changes) to .interrupted-<stamp> and logs it: some of
// its changes may have run, so none runs again. ok is false when such a
// file is still there: the changes saved since then wait, so that moving
// them does not replace it.
func setAsideInterrupted(dataDir, stamp string, logger *slog.Logger) (ok bool) {
	applying := applyingPath(dataDir)
	if _, err := os.Lstat(applying); errors.Is(err, os.ErrNotExist) {
		return true
	}
	aside := PendingPath(dataDir) + ".interrupted-" + stamp
	if err := os.Rename(applying, aside); err != nil {
		logger.Error("pending addon changes: a previous start stopped while applying them, and their file could not be set aside; none of them is applied again, and the changes saved since then wait; move it away",
			"path", applying, "error", err.Error())
		return false
	}
	logger.Error("pending addon changes: a previous start stopped while applying them; none of them is applied again (some may have run, see the components page); the file set aside",
		"path", applying, "kept_as", aside)
	return true
}
