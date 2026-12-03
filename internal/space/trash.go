package space

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"io"
	"io/fs"
	"os"
	"syscall"
)

// trashMarkName is the file of .trash that holds the space's trash mark
// (MountConfig.TrashMark, mounts.trash_mark): a .trash without it is not
// Orrby's, whatever its name (#329).
const trashMarkName = TempPrefix + "trash-mark"

// trashMarkLen is the length of a trash mark: 32 random bytes in hex.
const trashMarkLen = 64

// errTrashUnmarked: the space has no saved trash mark yet, so nothing is
// put in its trash (trashDir). The manager gives the mark outside any
// request (adoptTrash), when the space opens and at each check while it has
// none: a save that failed, or a space made writable since, waits for the
// next check, answering a 500 "try again" meanwhile.
var errTrashUnmarked = errors.New("space: the trash has no saved mark yet; the next check gives it one")

// markStore reads and saves the space's trash mark (mounts.trash_mark;
// mountRow is the real one).
type markStore interface {
	// trashMark is the saved mark, "" when none is.
	trashMark(ctx context.Context) (string, error)
	// setTrashMark saves mark where none is saved, and returns the mark
	// saved after it: mark, or the one saved first.
	setTrashMark(ctx context.Context, mark string) (string, error)
}

// trashDir opens the root's .trash to put an item in it (rd is the root
// folder), making it when missing (makeTrash), without following a link.
//
// A .trash already there must be Orrby's (openTrashDir): named exactly
// TrashDir on the disk, never another spelling the disk takes for it
// (".Trash" on a case-insensitive disk), nor a link or a file; and holding
// the space's mark. Otherwise putting what people trash in it would hand
// it to whoever made that folder, so it answers ErrTrashTaken. The mark is
// what tells Orrby's own .trash from one made again on the disk, named
// exactly so, by someone who removed Orrby's (an empty one, once the trash
// was emptied).
//
// It never makes nor saves a mark: it runs inside a request's write
// transaction, where saving one would wait for that transaction until the
// busy timeout. Without a saved mark it answers errTrashUnmarked.
func (m *MountedSpace) trashDir(rd *os.File) (*os.File, error) {
	mark := m.trashMark()
	if mark == "" {
		return nil, errTrashUnmarked
	}
	td, marked, err := m.openTrashDir(rd, true)
	if errors.Is(err, fs.ErrNotExist) {
		// Made here, or by another trash at the same moment (fs.ErrExist):
		// either way it is checked as any .trash found.
		if err = makeTrash(rd, mark); err == nil || errors.Is(err, fs.ErrExist) {
			td, marked, err = m.openTrashDir(rd, true)
		}
	}
	if err != nil {
		return nil, err
	}
	if !marked {
		_ = td.Close()
		return nil, ErrTrashTaken
	}
	return td, nil
}

// makeTrash makes the root's .trash (rd is the root folder) with mark in
// it, as one step: a folder made under a reserved temporary name, never
// shown (IsReserved), gets the mark, synced, and is then renamed to .trash
// without replacing anything (fs.ErrExist when one is there). A crash in
// between leaves that hidden folder, never a .trash without its mark,
// which every trash would refuse until an administrator removed it.
func makeTrash(rd *os.File, mark string) error {
	tmp, err := tempName("trash-new-")
	if err != nil {
		return err
	}
	if err := mkdirAt(rd, tmp, 0o700); err != nil {
		return err
	}
	td, err := openDirAt(rd, tmp)
	if err == nil {
		err = writeTrashMark(td, mark)
		_ = td.Close()
	}
	if err == nil {
		if err = renameNoReplace(rd, tmp, rd, TrashDir); err == nil {
			return rd.Sync()
		}
	}
	_ = removeAllAt(rd, tmp) // only the mark is in it
	return err
}

// adoptTrash gives the space its trash mark. The manager calls it outside
// any request, once the space is open and at each check while it has none
// (Manager.giveMark); a read-only space gets none, Orrby writes nothing on
// its disk.
//
// A mark saved already (an open with an older config) is taken as is.
// Otherwise a new one is written in the .trash there when Orrby may take it
// (openTrashDir: the exact name, a folder; the rule of a mount made before
// marks, whose trash may hold items people restore), and only then saved;
// one whose mark's name holds something else than a file is not written
// in, and stays refused (writeTrashMark).
// The orders of failure:
//   - written, not saved (the database fails, Orrby stops first): the space
//     keeps no mark, trashing waits (errTrashUnmarked), and the next try
//     writes another over it; nothing is refused for good;
//   - saved, not written: never, the write comes first; with no .trash on
//     the disk, the first trash makes it with the mark (makeTrash);
//   - two adoptions: the manager runs them on the space's loop only, one at
//     a time, and the save keeps the first mark (setTrashMark); one saved
//     after it writes the mark file again with the first, so the disk and
//     the database never keep two.
func (m *MountedSpace) adoptTrash(ctx context.Context, st markStore) error {
	if m.ReadOnly() || m.trashMark() != "" {
		return nil
	}
	m.trashMu.Lock()
	defer m.trashMu.Unlock()
	if m.trashMark() != "" {
		return nil
	}
	mark, err := st.trashMark(ctx)
	if err != nil {
		return err
	}
	if mark == "" {
		if mark, err = m.writeNewMark(ctx, st); err != nil {
			return err
		}
	}
	m.mu.Lock()
	m.cfg.TrashMark = mark
	m.mu.Unlock()
	return nil
}

// writeNewMark writes a new mark in the root's .trash when Orrby may take
// it, then saves it (adoptTrash); it returns the mark saved.
func (m *MountedSpace) writeNewMark(ctx context.Context, st markStore) (string, error) {
	mark, err := newTrashMark()
	if err != nil {
		return "", err
	}
	r, err := m.openRoot()
	if err != nil {
		return "", err
	}
	defer func() { _ = r.Close() }()
	rd, err := OpenIn(r, "")
	if err != nil {
		return "", err
	}
	defer func() { _ = rd.Close() }()
	td, _, err := m.openTrashDir(rd, true)
	switch {
	case errors.Is(err, fs.ErrNotExist), errors.Is(err, ErrTrashTaken):
		// None to adopt: the first trash makes Orrby's; one Orrby may not
		// take stays refused, the mark saved or not.
		td = nil
	case err != nil:
		return "", err
	default:
		defer func(d *os.File) { _ = d.Close() }(td)
		switch err := writeTrashMark(td, mark); {
		case errors.Is(err, ErrTrashTaken):
			td = nil // not as Orrby left it: refused, as above
		case err != nil:
			return "", err
		}
	}
	kept, err := st.setTrashMark(ctx, mark)
	if err != nil {
		return "", err
	}
	if kept != mark && td != nil {
		if err := writeTrashMark(td, kept); err != nil {
			return "", err
		}
	}
	return kept, nil
}

// readTrash opens the root's .trash to list it or take items out of it,
// never making it: fs.ErrNotExist when there is none, ErrTrashTaken when it
// is not Orrby's (openTrashDir; once the space has a mark, a .trash without
// it). Every reader of .trash goes through it, so nothing is listed, put
// back nor removed in a folder Orrby did not make.
func (m *MountedSpace) readTrash(rd *os.File) (*os.File, error) {
	td, marked, err := m.openTrashDir(rd, true)
	if err != nil {
		return nil, err
	}
	if !marked && m.trashMark() != "" {
		_ = td.Close()
		return nil, ErrTrashTaken
	}
	return td, nil
}

// openTrashDir opens the root's .trash (rd is the root folder) without
// following a link. A link or a file in its place is ErrTrashTaken, not a
// missing item: the person trashing a file would read that the file does
// not exist. existed (not made by the caller just now) requires the root
// to hold an item named exactly TrashDir (exactTrash), unless .trash is the
// folder found so the last time: its identity is kept, so the root is
// listed once, not at each trash. marked tells whether .trash holds the
// space's mark; it is read every time, the identity never stands for it (a
// .trash made again may get the number of the one removed).
func (m *MountedSpace) openTrashDir(rd *os.File, existed bool) (*os.File, bool, error) {
	td, err := openDirAt(rd, TrashDir)
	if errors.Is(err, syscall.ENOTDIR) || errors.Is(err, syscall.ELOOP) {
		return nil, false, ErrTrashTaken
	}
	if err != nil {
		return nil, false, err
	}
	fi, err := td.Stat()
	if err != nil {
		_ = td.Close()
		return nil, false, err
	}
	id, known := FileIDOf(fi)
	m.mu.RLock()
	trusted := known && id != (FileID{}) && id == m.trashID
	mark := m.cfg.TrashMark
	m.mu.RUnlock()
	if existed && !trusted {
		if err := exactTrash(rd); err != nil {
			_ = td.Close()
			return nil, false, err
		}
	}
	if known {
		m.mu.Lock()
		m.trashID = id
		m.mu.Unlock()
	}
	return td, mark != "" && hasTrashMark(td, mark), nil
}

// trashMark is the space's trash mark, "" when it has none yet.
func (m *MountedSpace) trashMark() string {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.cfg.TrashMark
}

func newTrashMark() (string, error) {
	b := make([]byte, trashMarkLen/2)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}

// hasTrashMark tells whether the folder td holds the mark file with mark,
// opened without following a link.
func hasTrashMark(td *os.File, mark string) bool {
	f, err := openAt(td, trashMarkName, false)
	if err != nil {
		return false
	}
	defer func() { _ = f.Close() }()
	b, err := io.ReadAll(io.LimitReader(f, trashMarkLen+1))
	return err == nil && subtle.ConstantTimeCompare(b, []byte(mark)) == 1
}

// writeTrashMark writes mark in the mark file of td, replacing the one
// there (a mark adopted again, or the rest of a cut write), in one step:
// the mark goes, synced, into a file of a reserved temporary name, never
// shown (IsReserved), which is then renamed over the mark file. A crash
// leaves the mark file as it was or holding the whole new mark, never a
// .trash without one nor a mark cut short; at most that hidden file.
//
// Something else than a file at the mark's name (a folder, a link, a FIFO),
// which Orrby never makes, is not removed: the .trash is not as Orrby left
// it, so it answers ErrTrashTaken, and the trash stays refused with the
// checkup's line saying what to do, instead of an error tried again at each
// check for good (a folder there cannot be renamed over).
func writeTrashMark(td *os.File, mark string) error {
	switch _, mode, err := lstatAt(td, trashMarkName); {
	case err == nil && !mode.IsRegular():
		return ErrTrashTaken
	case err != nil && !errors.Is(err, fs.ErrNotExist):
		return err
	}
	tmp, err := tempName("trash-mark-new-")
	if err != nil {
		return err
	}
	f, err := createAtMode(td, tmp, 0o600)
	if err != nil {
		return err
	}
	_, err = f.WriteString(mark)
	if err == nil {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil && testHookBeforeMarkRename != nil {
		testHookBeforeMarkRename(td, tmp)
	}
	if err == nil {
		err = renameAt(td, tmp, trashMarkName)
		if errors.Is(err, syscall.EISDIR) {
			err = ErrTrashTaken // a folder made there since the check
		}
	}
	if err != nil {
		_ = unlinkAt(td, tmp, false)
		return err
	}
	return td.Sync()
}

// testHookBeforeMarkRename, set by tests only and nil in production, runs
// in writeTrashMark once the new mark is written under its temporary name,
// before the rename: where a crash would cut the write.
var testHookBeforeMarkRename func(td *os.File, tmp string)

// tempName is a reserved temporary name (TempPrefix, IsReserved): prefix
// then 16 random hex digits.
func tempName(prefix string) (string, error) {
	b := make([]byte, 8)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return TempPrefix + prefix + hex.EncodeToString(b), nil
}

// exactTrash checks that the root folder rd holds an item named exactly
// TrashDir. A disk holds one item at most for the spellings it takes as
// one name, and a case-sensitive disk opens the exact name: with one, it
// is the folder the name TrashDir opens.
func exactTrash(rd *os.File) error {
	for {
		names, err := rd.Readdirnames(readDirBatch)
		for _, n := range names {
			if n == TrashDir {
				return nil
			}
		}
		if errors.Is(err, io.EOF) {
			return ErrTrashTaken
		}
		if err != nil {
			return err
		}
	}
}
