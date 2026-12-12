package space

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"
)

// CopyStagePrefix starts the name of a folder being copied into a mounted
// space: <target folder>/.orrby-copy-<id>. Reserved (TempPrefix): the
// scanner skips it (SkipReserved), and a rescan removes one older than a
// day that no copy of this process is writing (staleTemp).
const CopyStagePrefix = TempPrefix + "copy-"

// copyStageID is what an id may be: it ends up in a name on the disk.
var copyStageID = regexp.MustCompile(`^[0-9A-Za-z_-]{1,64}$`)

// Stage is a folder being copied into a mounted space. Everything is
// written inside a hidden folder of the target folder,
// <target>/.orrby-copy-<id>, which is the copied folder itself; Commit then
// renames it to its final name in one rename that never replaces anything
// (RENAME_NOREPLACE), so the copy appears whole or not at all. Every access
// goes through the space's root and opens each folder of the way without
// following a link (openDirAt), and the stage folder must still be the one
// CopyStage made (same identity).
//
// One Stage per copied folder: a copy of several folders uses one id for
// each (the copy's own id and the folder's index, say). A file copied alone
// goes through MountedSpace.Write.
type Stage interface {
	// Mkdir creates the folder rel inside the copy ("a/b": "a" must exist).
	// rel "" is the copied folder itself, which exists: only its time is
	// noted. modTime, unless zero, becomes the folder's modification time at
	// Commit (adding entries to a folder changes it until then).
	Mkdir(ctx context.Context, rel string, modTime time.Time) (Entry, error)
	// Write writes r to the new file rel inside the copy (its folder must
	// exist), syncs it and, unless modTime is zero, sets its modification
	// time. A name that exists fails with ErrExists. A failed Write leaves
	// no file.
	Write(ctx context.Context, rel string, r io.Reader, modTime time.Time) (Entry, error)
	// Commit renames the copy to name in the target folder, never replacing
	// what is there: ErrExists if name is taken, and the copy stays staged,
	// so Commit can be called again with another name.
	Commit(name string) error
	// Abort removes the copy and all it holds, and nothing else. It does
	// nothing after Commit, and is safe to call again.
	Abort() error
}

// CopyStage makes the hidden folder <dir>/.orrby-copy-<id> a copy is written
// into (see Stage). A folder of that name that no copy of this process is
// writing is what a stopped copy left: it is removed first, so a copy that
// starts again (after a restart) begins from an empty folder. One that a
// copy of this process is writing answers ErrExists.
func (m *MountedSpace) CopyStage(_ context.Context, dir string, id string) (Stage, error) {
	if err := m.writable(); err != nil {
		return nil, err
	}
	if !copyStageID.MatchString(id) {
		return nil, fmt.Errorf("%w: copy id %q", ErrBadName, id)
	}
	if _, err := CleanRel(dir); err != nil {
		return nil, err
	}
	name := CopyStagePrefix + id
	m.mu.Lock()
	if m.writing[name] {
		m.mu.Unlock()
		return nil, fmt.Errorf("%w: a copy is already being written in %s", ErrExists, name)
	}
	// Taken before the disk is touched: a rescan never removes it from now.
	m.writing[name] = true
	m.mu.Unlock()
	s := &stage{m: m, dir: dir, name: name, times: map[string]time.Time{}}
	if err := s.create(); err != nil {
		m.setWriting(name, false)
		return nil, err
	}
	return s, nil
}

type stage struct {
	m    *MountedSpace
	dir  string // the target folder (rel)
	name string // CopyStagePrefix + id
	mu   sync.Mutex
	id   FileID // the stage folder's identity
	// times are the folders' modification times, set at Commit.
	times map[string]time.Time
	done  bool // committed or aborted
}

// create removes what a stopped copy left at s.name, then makes the folder.
func (s *stage) create() error {
	r, err := s.m.openRoot()
	if err != nil {
		return err
	}
	defer func() { _ = r.Close() }()
	d, err := s.m.openDir(r, s.dir)
	if err != nil {
		return mapErr(err, false)
	}
	defer func() { _ = d.Close() }()
	if _, _, err := lstatAt(d, s.name); err == nil {
		if err := removeAllAt(d, s.name); err != nil {
			return mapErr(err, true)
		}
	}
	if err := mkdirAt(d, s.name, 0o750); err != nil {
		return mapErr(err, true)
	}
	e, _, err := lstatAt(d, s.name)
	if err != nil {
		return mapErr(err, false)
	}
	s.id = e.ID
	return nil
}

// open opens the target folder and the stage folder in it, checking the
// stage is still the folder create made. The caller closes the three.
func (s *stage) open() (*os.Root, *os.File, *os.File, error) {
	if s.done {
		return nil, nil, nil, fmt.Errorf("%w: the copy is already committed or aborted", ErrNotFound)
	}
	r, err := s.m.openRoot()
	if err != nil {
		return nil, nil, nil, err
	}
	d, err := s.m.openDir(r, s.dir)
	if err != nil {
		_ = r.Close()
		return nil, nil, nil, mapErr(err, false)
	}
	sd, err := openDirAt(d, s.name)
	if err == nil {
		if fi, serr := sd.Stat(); serr != nil {
			err = serr
		} else if id, _ := FileIDOf(fi); id != s.id {
			err = fmt.Errorf("%w: %s is no longer the folder of this copy", ErrNotFound, s.name)
		}
		if err != nil {
			_ = sd.Close()
		}
	}
	if err != nil {
		_ = d.Close()
		_ = r.Close()
		return nil, nil, nil, mapErr(err, false)
	}
	return r, d, sd, nil
}

// splitStageRel checks rel (a path inside the copy) and splits it into the
// names of its folders and its last name.
func splitStageRel(rel string) ([]string, string, error) {
	parts := strings.Split(rel, "/")
	for _, p := range parts {
		if err := ValidName(p); err != nil {
			return nil, "", fmt.Errorf("%w: %q in the copy", err, rel)
		}
	}
	return parts[:len(parts)-1], parts[len(parts)-1], nil
}

// parentOf opens the folder holding rel inside the stage folder sd, one
// name at a time, following no link. The caller closes it.
func parentOf(sd *os.File, folders []string) (*os.File, error) {
	d, err := openDirAt(sd, ".")
	if err != nil {
		return nil, err
	}
	for _, p := range folders {
		next, err := openDirAt(d, p)
		_ = d.Close()
		if err != nil {
			return nil, err
		}
		d = next
	}
	return d, nil
}

func (s *stage) Mkdir(_ context.Context, rel string, modTime time.Time) (Entry, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	r, d, sd, err := s.open()
	if err != nil {
		return Entry{}, err
	}
	defer func() { _ = sd.Close(); _ = d.Close(); _ = r.Close() }()
	if rel == "" {
		if !modTime.IsZero() {
			s.times[""] = modTime
		}
		e, _, err := lstatAt(d, s.name)
		return e, mapErr(err, false)
	}
	folders, name, err := splitStageRel(rel)
	if err != nil {
		return Entry{}, err
	}
	p, err := parentOf(sd, folders)
	if err != nil {
		return Entry{}, mapErr(err, false)
	}
	defer func() { _ = p.Close() }()
	if err := mkdirAt(p, name, 0o750); err != nil {
		return Entry{}, mapErr(err, true)
	}
	if !modTime.IsZero() {
		s.times[rel] = modTime
	}
	e, _, err := lstatAt(p, name)
	return e, mapErr(err, false)
}

func (s *stage) Write(ctx context.Context, rel string, src io.Reader, modTime time.Time) (Entry, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	folders, name, err := splitStageRel(rel)
	if err != nil {
		return Entry{}, err
	}
	r, d, sd, err := s.open()
	if err != nil {
		return Entry{}, err
	}
	defer func() { _ = sd.Close(); _ = d.Close(); _ = r.Close() }()
	p, err := parentOf(sd, folders)
	if err != nil {
		return Entry{}, mapErr(err, false)
	}
	defer func() { _ = p.Close() }()
	f, err := createAt(p, name)
	if err != nil {
		return Entry{}, mapErr(err, true)
	}
	_, err = io.Copy(f, ctxReader{ctx: ctx, r: src})
	if err == nil {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil && !modTime.IsZero() {
		err = setTimesAt(p, name, modTime)
	}
	if err != nil {
		_ = unlinkAt(p, name, false)
		return Entry{}, mapErr(err, true)
	}
	e, _, err := lstatAt(p, name)
	return e, mapErr(err, false)
}

func (s *stage) Commit(name string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := ValidName(name); err != nil {
		return err
	}
	r, d, sd, err := s.open()
	if err != nil {
		return err
	}
	defer func() { _ = d.Close(); _ = r.Close() }()
	err = s.setFolderTimes(d, sd)
	_ = sd.Close()
	if err != nil {
		return mapErr(err, true)
	}
	if err := renameNoReplace(d, s.name, d, name); err != nil {
		return mapErr(err, true)
	}
	_ = d.Sync() // the rename itself survives a power cut
	s.done = true
	s.m.setWriting(s.name, false)
	return nil
}

// setFolderTimes sets the noted folder times, deepest first: setting a
// folder's time never changes its parent's.
func (s *stage) setFolderTimes(d, sd *os.File) error {
	rels := make([]string, 0, len(s.times))
	for rel := range s.times {
		rels = append(rels, rel)
	}
	depth := func(rel string) int {
		if rel == "" {
			return -1 // the copied folder itself, last
		}
		return strings.Count(rel, "/")
	}
	sort.Slice(rels, func(i, j int) bool { return depth(rels[i]) > depth(rels[j]) })
	for _, rel := range rels {
		if rel == "" {
			if err := setTimesAt(d, s.name, s.times[rel]); err != nil {
				return err
			}
			continue
		}
		folders, name, err := splitStageRel(rel)
		if err != nil {
			return err
		}
		p, err := parentOf(sd, folders)
		if err != nil {
			return err
		}
		err = setTimesAt(p, name, s.times[rel])
		_ = p.Close()
		if err != nil {
			return err
		}
	}
	return nil
}

func (s *stage) Abort() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.done {
		return nil
	}
	r, err := s.m.openRoot()
	if err != nil {
		return err
	}
	defer func() { _ = r.Close() }()
	d, err := s.m.openDir(r, s.dir)
	if err != nil {
		return mapErr(err, false)
	}
	defer func() { _ = d.Close() }()
	e, _, err := lstatAt(d, s.name)
	switch {
	case errors.Is(err, os.ErrNotExist):
	case err != nil:
		return mapErr(err, false)
	case e.ID != s.id:
		// Not the folder this copy made: never removed by it.
	default:
		if err := removeAllAt(d, s.name); err != nil {
			return mapErr(err, true)
		}
	}
	s.done = true
	s.m.setWriting(s.name, false)
	return nil
}
