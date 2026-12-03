package space

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"slices"
	"strings"

	"github.com/google/uuid"
)

// purgePrefix starts the names, in .trash, of items being deleted for good.
const purgePrefix = ".purge-"

// fromSuffix ends the name of the file, next to .trash/.purge-<token>, that
// holds the rel path the item came from: after a crash, CleanPurges puts the
// item back when the index still keeps it there (the transaction of the
// purge never committed).
const fromSuffix = ".from"

// Purger deletes for good in two steps, so the slow part runs outside the
// database's write lock: PurgeLater only renames the item out of the way
// (one rename: fast, done inside the caller's SQL transaction), and
// FinishPurge removes it with what is inside, after the commit.
//
// A ManagedSpace answers ("", nil) and does nothing: its blobs already go
// through pending_blob_deletes.
type Purger interface {
	PurgeLater(ctx context.Context, rel string) (token string, err error)
	FinishPurge(ctx context.Context, token string) error
}

// PurgeCanceler puts back what PurgeLater set aside, when the transaction
// it was part of did not commit.
type PurgeCanceler interface {
	CancelPurge(ctx context.Context, token string) error
}

var (
	_ Purger        = (*MountedSpace)(nil)
	_ PurgeCanceler = (*MountedSpace)(nil)
	_ Purger        = ManagedSpace{}
)

// PurgeLater renames the item at rel (a live path or one in the trash) to
// .trash/.purge-<token>, without replacing anything. The item is then out
// of every listing and of the index's paths; FinishPurge(token) removes
// it. An item already gone answers ("", nil), and FinishPurge("") does
// nothing. If the caller's transaction fails, CancelPurge puts it back.
// The path it came from is first written, synced, to
// .trash/.purge-<token>.from: what a crash leaves behind, CleanPurges puts
// back when the index still keeps it (no commit), and removes otherwise.
func (m *MountedSpace) PurgeLater(_ context.Context, rel string) (string, error) {
	if err := m.writable(); err != nil {
		return "", err
	}
	if rel == "" {
		return "", ErrBadPath
	}
	name, err := relName(rel)
	if err != nil {
		return "", err
	}
	r, err := m.openRoot()
	if err != nil {
		return "", err
	}
	defer func() { _ = r.Close() }()
	parts := strings.Split(name, "/")
	d, err := m.openParent(r, parts, false)
	if errors.Is(err, fs.ErrNotExist) || errors.Is(err, ErrNotFound) {
		return "", nil
	}
	if err != nil {
		return "", mapErr(err, false)
	}
	defer func() { _ = d.Close() }()
	td, err := m.openPurgeDir(r)
	if err != nil {
		return "", mapErr(err, true)
	}
	defer func() { _ = td.Close() }()
	token := uuid.NewString()
	m.mu.Lock()
	m.purging[token] = name
	m.mu.Unlock()
	if err := writeFrom(td, token, name); err != nil {
		m.forget(token)
		m.removeFrom(r, token)
		return "", mapErr(err, true)
	}
	if err := renameNoReplace(d, parts[len(parts)-1], td, purgePrefix+token); err != nil {
		m.forget(token)
		m.removeFrom(r, token)
		if errors.Is(err, fs.ErrNotExist) {
			return "", nil
		}
		return "", mapErr(err, true)
	}
	if parts[0] == TrashDir {
		m.removeEmptyBatch(r, parts[1])
	}
	return token, nil
}

// FinishPurge removes for good what PurgeLater put aside under token. It
// runs outside any transaction; an error leaves the item for CleanPurges.
func (m *MountedSpace) FinishPurge(ctx context.Context, token string) error {
	if token == "" {
		return nil
	}
	if _, err := uuid.Parse(token); err != nil {
		return ErrBadPath
	}
	defer m.forget(token)
	if err := ctx.Err(); err != nil {
		return err
	}
	r, err := m.openRoot()
	if err != nil {
		return err
	}
	defer func() { _ = r.Close() }()
	if err := m.inTrash(r, func(td *os.File) error { return removeAllAt(td, purgePrefix+token) }); err != nil &&
		!errors.Is(err, fs.ErrNotExist) {
		return mapErr(err, true)
	}
	m.removeFrom(r, token) // left behind, CleanPurges removes it
	return nil
}

// CancelPurge puts back what PurgeLater put aside under token (the caller's
// transaction failed), at the path it came from and without replacing
// anything: ErrExists when that path was taken meanwhile, ErrNotFound when
// its folder is gone; the item then stays aside and CleanPurges removes it.
func (m *MountedSpace) CancelPurge(_ context.Context, token string) error {
	m.mu.RLock()
	name, ok := m.purging[token]
	m.mu.RUnlock()
	if !ok {
		return ErrNotFound
	}
	r, err := m.openRoot()
	if err != nil {
		return err
	}
	defer func() { _ = r.Close() }()
	if err := m.putBack(r, token, name); err != nil {
		return err
	}
	m.forget(token)
	return nil
}

// putBack renames .trash/.purge-<token> back to name (a live rel path or
// one in the trash) without replacing anything, then removes its .from.
func (m *MountedSpace) putBack(r *os.Root, token, name string) error {
	parts := strings.Split(name, "/")
	d, err := m.openParent(r, parts, true)
	if err != nil {
		return mapErr(err, false)
	}
	defer func() { _ = d.Close() }()
	td, err := m.openPurgeDir(r)
	if err != nil {
		return mapErr(err, false)
	}
	defer func() { _ = td.Close() }()
	if err := renameNoReplace(td, purgePrefix+token, d, parts[len(parts)-1]); err != nil {
		return mapErr(err, true)
	}
	m.removeFrom(r, token)
	return nil
}

// writeFrom writes, synced, the rel path an item put aside under token
// came from, next to it in .trash (td).
func writeFrom(td *os.File, token, name string) error {
	f, err := createAtMode(td, purgePrefix+token+fromSuffix, 0o600)
	if err != nil {
		return err
	}
	_, err = f.WriteString(name)
	if err == nil {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = td.Sync() // the name of the file too, before the rename
	}
	return err
}

// readFrom returns the rel path written by writeFrom; ok false when there
// is none (a purge put aside before .from files) or it is not a rel path.
func (m *MountedSpace) readFrom(r *os.Root, token string) (string, bool) {
	var b []byte
	err := m.inTrash(r, func(td *os.File) error {
		f, err := openAt(td, purgePrefix+token+fromSuffix, false)
		if err != nil {
			return err
		}
		defer func() { _ = f.Close() }()
		b, err = io.ReadAll(io.LimitReader(f, 4097))
		return err
	})
	if err != nil || len(b) == 0 || len(b) > 4096 {
		return "", false
	}
	name, err := relName(string(b))
	if err != nil || name != string(b) {
		return "", false
	}
	return name, true
}

func (m *MountedSpace) removeFrom(r *os.Root, token string) {
	_ = m.inTrash(r, func(td *os.File) error { return unlinkAt(td, purgePrefix+token+fromSuffix, false) })
}

// inTrash runs fn on the root's .trash folder, opened without following a
// link (never made here): os.Root would follow a .trash swapped for a link
// that stays in the root, and write or remove in that folder. A .trash
// Orrby did not make is refused (readTrash).
func (m *MountedSpace) inTrash(r *os.Root, fn func(td *os.File) error) error {
	rd, err := OpenIn(r, "")
	if err != nil {
		return err
	}
	td, err := m.readTrash(rd)
	_ = rd.Close()
	if err != nil {
		return err
	}
	defer func() { _ = td.Close() }()
	return fn(td)
}

// CleanPurges deals with the .trash/.purge-* items a crash left behind (put
// aside, never finished), except the ones this process is purging now. One
// whose .from names a path the index still keeps (keeps: the transaction of
// the purge never committed) is put back there, without replacing anything;
// when that path is taken or its folder gone, it stays aside (it holds what
// the index points to) and the next maintenance tries again. The others,
// and the ones without .from (put aside before them), are removed, with
// the .from files left alone. An item it cannot remove is logged and left
// for the next maintenance: the items after it are still dealt with. It
// returns how many items it removed.
func (m *MountedSpace) CleanPurges(ctx context.Context) (int, error) {
	r, err := m.openRoot()
	if err != nil {
		return 0, err
	}
	defer func() { _ = r.Close() }()
	rd, err := OpenIn(r, "")
	if err != nil {
		return 0, mapErr(err, false)
	}
	defer func() { _ = rd.Close() }()
	td, err := m.readTrash(rd)
	if errors.Is(err, fs.ErrNotExist) {
		return 0, nil
	}
	if errors.Is(err, ErrTrashTaken) {
		// Not Orrby's: none of its items are. Said once; the checkup
		// shows it to the administrator (Probe.TrashTaken).
		m.mu.Lock()
		warn := !m.trashWarned
		m.trashWarned = true
		m.mu.Unlock()
		if warn {
			m.logger().Warn("mounted space: the root holds a .trash Orrby did not make; nothing in it is removed", "error", err)
		}
		return 0, nil
	}
	if err != nil {
		return 0, mapErr(err, false)
	}
	names, err := td.Readdirnames(-1)
	_ = td.Close()
	if err != nil {
		return 0, mapErr(err, false)
	}
	slices.Sort(names) // the same order at each maintenance
	present := make(map[string]bool, len(names))
	for _, name := range names {
		present[name] = true
	}
	busy := func(token string) bool {
		m.mu.RLock()
		defer m.mu.RUnlock()
		_, ok := m.purging[token]
		return ok
	}
	n := 0
	for _, name := range names {
		token, ok := strings.CutPrefix(name, purgePrefix)
		if !ok {
			continue
		}
		if base, isFrom := strings.CutSuffix(token, fromSuffix); isFrom {
			if !present[purgePrefix+base] && !busy(base) {
				m.removeFrom(r, base) // its item was removed, or never put aside
			}
			continue
		}
		if busy(token) {
			continue
		}
		if err := ctx.Err(); err != nil {
			return n, err
		}
		if from, ok := m.readFrom(r, token); ok && m.keeps != nil {
			held, err := m.keeps(ctx, from)
			if err != nil {
				return n, err
			}
			if held {
				_ = m.putBack(r, token, from) // on failure it stays aside
				continue
			}
		}
		if err := m.inTrash(r, func(td *os.File) error { return removeAllAt(td, name) }); err != nil &&
			!errors.Is(err, fs.ErrNotExist) {
			// One item that never goes (a folder Orrby may not list) must
			// not keep the others on the disk.
			m.logger().Warn("mounted space: a purge left aside could not be removed, the next maintenance tries again",
				"item", path.Join(TrashDir, name), "error", err)
			continue
		}
		m.removeFrom(r, token)
		n++
	}
	return n, nil
}

// Maintain is what a mounted space needs at startup and at the start of
// each full scan: the data directory's identities read again
// (RefreshDataIDs), then the purges a crash left removed (CleanPurges).
func (m *MountedSpace) Maintain(ctx context.Context) error {
	m.RefreshDataIDs()
	if m.ReadOnly() {
		return nil // nothing was put aside by this Orrby; a write would be refused
	}
	_, err := m.CleanPurges(ctx)
	return err
}

func (m *MountedSpace) forget(token string) {
	m.mu.Lock()
	delete(m.purging, token)
	m.mu.Unlock()
}

// openParent opens the folder holding the item whose rel path is parts (a
// live one or one in the trash). With batch, a trash batch folder that is
// gone is made again (CancelPurge of a batch's last item).
func (m *MountedSpace) openParent(r *os.Root, parts []string, batch bool) (*os.File, error) {
	if parts[0] != TrashDir {
		return m.openDir(r, path.Join(parts[:len(parts)-1]...))
	}
	if len(parts) < 3 {
		return nil, ErrBadPath
	}
	if batch && len(parts) == 3 {
		return m.openTrash(r, parts[1], true)
	}
	return m.openTrashParent(r, parts)
}

// openPurgeDir opens .trash to put an item aside in it, made (mode 0700)
// when missing, refusing a link and a .trash Orrby did not make (trashDir).
func (m *MountedSpace) openPurgeDir(r *os.Root) (*os.File, error) {
	rd, err := OpenIn(r, "")
	if err != nil {
		return nil, err
	}
	defer func() { _ = rd.Close() }()
	td, err := m.trashDir(rd)
	if err != nil {
		return nil, fmt.Errorf("opening %s: %w", TrashDir, err)
	}
	return td, nil
}
