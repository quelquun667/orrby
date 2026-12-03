package space

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"
	"unicode"
	"unicode/utf8"
)

// The path rules of mounted spaces (issue #33, PLAN §3.1). The pure
// functions decide on strings; the disk is only touched by OpenIn and StatIn,
// through an os.Root held on the mount root, which follow no symbolic link
// at all, inside the root or not, checked at the time of use (also one
// swapped in after a check), and by ResolveRoot, which checks a root before
// a space is created and each time it is opened.
//
// Paths inside a space ("rel paths") always use "/", are relative to the
// root, and "" is the root itself.

// TrashDir is the hidden folder at the root of a mounted space that holds
// its trash: .trash/<batch>/<name>. It is never indexed nor listed. Every
// spelling a disk may take for it is reserved too (IsReserved).
const TrashDir = ".trash"

// TempPrefix starts the names of Orrby's own temporary files in a mounted
// space (an upload being finished, a write test). Never indexed; a name
// with it, in any spelling a disk may take for it, is refused everywhere,
// so a person cannot reach or clobber one.
const TempPrefix = ".orrby-"

// The reserved names on a case-insensitive disk (#329). A mounted space may
// sit on a disk that takes another spelling of a name for the same item: a
// CIFS share of a Windows server, exFAT or vfat, ext4 or tmpfs with
// casefold. There, a folder ".Trash" made by a person IS what the name
// .trash opens: Orrby would put what everyone trashes in it, and the
// scanner, seeing a name other than .trash, would index it as an ordinary
// folder of the root, readable with the root's rights.
//
// What Linux's casefold takes for the same name (fs/unicode: NFD, full
// Unicode case folding, and the default-ignorable code points dropped),
// checked on a casefold tmpfs of kernel 7.0 on 2026-11-28: ".TRASH",
// ".tra\u017fh" (long s), ".tr\u200dash" (zero width joiner),
// ".trash\u200b", ".tr\u00adash" (soft hyphen) and ".tr\ufe0fash"
// (variation selector) all open ".trash"; ".trash\u0301" (combining acute)
// and ".\uff54rash" (fullwidth t) do not. Windows and exFAT only compare
// upper-cased names, a subset.
//
// So a reserved name is compared after dropping the default-ignorable code
// points (a superset: every format character, Other_Default_Ignorable and
// the variation selectors), with strings.EqualFold. EqualFold is simple
// case folding (it takes the long s for s and the Kelvin sign for k); for
// TrashDir and TempPrefix that is all the full folding does: the folds to
// several letters (ss, ff, fi, fl, st...) are no pair of letters found in
// them, and no character decomposes (NFD) to one of their letters.

// IsReserved reports whether Orrby keeps name for itself in the folder
// dirRel of a mounted space, whatever the disk makes of its case: TrashDir
// at the root, and any name starting with TempPrefix. Such a name is never
// written by a person, indexed, nor taken for an item of the space.
func IsReserved(dirRel, name string) bool {
	return hasTempPrefix(name) || (dirRel == "" && isTrashName(name))
}

// isTrashName: name is a spelling a disk may take for TrashDir.
func isTrashName(name string) bool {
	return strings.EqualFold(dropIgnorable(name), TrashDir)
}

// hasTempPrefix: name starts with a spelling a disk may take for
// TempPrefix. EqualFold maps one rune to one rune, so the prefix is
// compared rune by rune.
func hasTempPrefix(name string) bool {
	s := dropIgnorable(name)
	for _, p := range TempPrefix {
		r, size := utf8.DecodeRuneInString(s)
		if size == 0 || !strings.EqualFold(string(r), string(p)) {
			return false
		}
		s = s[size:]
	}
	return true
}

// dropIgnorable removes the code points a case-insensitive disk ignores in
// a name (see above).
func dropIgnorable(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.In(r, unicode.Cf, unicode.Other_Default_Ignorable_Code_Point, unicode.Variation_Selector) {
			return -1
		}
		return r
	}, s)
}

// Errors of the path rules.
var (
	// ErrBadPath: empty components, "." components, NUL, not UTF-8.
	ErrBadPath = errors.New("space: not a valid path in a space")
	// ErrOutside: an absolute path or a ".." component.
	ErrOutside = errors.New("space: path leaves the space root")
	// ErrReserved: .trash at the root, or a name starting with TempPrefix.
	ErrReserved = errors.New("space: path reserved by Orrby")
	// ErrBadName: a name that cannot be a file name on the disk.
	ErrBadName = errors.New("space: not a valid file name")
	// ErrTrashTaken: the root holds a folder the disk takes for .trash
	// (".Trash" on a case-insensitive disk) that Orrby did not make. Orrby
	// puts nothing in it (#329); renaming it on the disk frees the name.
	ErrTrashTaken = errors.New("space: the root holds a folder named like .trash that Orrby did not make; rename it on the disk")
)

// ValidName checks a single name about to be written to the disk of a
// mounted space: not empty, ".", "..", no "/" or NUL, valid UTF-8, and not
// Orrby's own (TempPrefix). Names a person types also go through
// files.ValidateName first; this is the last guard before the disk.
func ValidName(name string) error {
	switch {
	case name == "" || name == "." || name == "..":
		return ErrBadName
	case !utf8.ValidString(name) || strings.ContainsAny(name, "/\x00"):
		return ErrBadName
	case hasTempPrefix(name):
		return ErrReserved
	}
	return nil
}

// checkParts checks the components of a rel path. ".." is refused even when
// it would stay inside ("a/../b"): the index never stores one, so one in a
// request is an attack or a bug.
func checkParts(parts []string) error {
	for _, p := range parts {
		switch {
		case p == "..":
			return ErrOutside
		case p == "" || p == ".":
			return ErrBadPath
		case hasTempPrefix(p):
			return ErrReserved
		}
	}
	return nil
}

func checkString(rel string) error {
	if !utf8.ValidString(rel) || strings.IndexByte(rel, 0) >= 0 {
		return ErrBadPath
	}
	if strings.HasPrefix(rel, "/") {
		return ErrOutside
	}
	return nil
}

// CleanRel checks a path of a live item of a mounted space, as the index
// stores it: "" (the root) or names joined by "/", none of them "", ".",
// ".." or reserved, and not inside the trash. It returns rel unchanged: a
// path is either exactly right or refused, never fixed up.
func CleanRel(rel string) (string, error) {
	if rel == "" {
		return "", nil
	}
	if err := checkString(rel); err != nil {
		return "", err
	}
	parts := strings.Split(rel, "/")
	if err := checkParts(parts); err != nil {
		return "", err
	}
	if isTrashName(parts[0]) {
		return "", ErrReserved
	}
	return rel, nil
}

// Join returns the rel path of name inside the folder dir, both checked.
func Join(dir, name string) (string, error) {
	if _, err := CleanRel(dir); err != nil {
		return "", err
	}
	if err := ValidName(name); err != nil {
		return "", err
	}
	if dir == "" {
		if isTrashName(name) {
			return "", ErrReserved
		}
		return name, nil
	}
	return dir + "/" + name, nil
}

// TrashRel returns where an item trashed in batch goes: .trash/<batch>/<name>.
// Items trashed with it (the content of a folder) keep their place below it.
func TrashRel(batch, name string) (string, error) {
	if err := ValidName(batch); err != nil {
		return "", err
	}
	if err := ValidName(name); err != nil {
		return "", err
	}
	return TrashDir + "/" + batch + "/" + name, nil
}

// CleanTrashRel checks a path inside the trash: .trash/<batch>/<name>[/...].
func CleanTrashRel(rel string) (string, error) {
	if err := checkString(rel); err != nil {
		return "", err
	}
	parts := strings.Split(rel, "/")
	if len(parts) < 3 || parts[0] != TrashDir {
		return "", ErrBadPath
	}
	if err := checkParts(parts); err != nil {
		return "", err
	}
	return rel, nil
}

// SkipReason says why the scanner left an item of the disk out of the index.
// The counts per reason are shown in Administration > Storage and the
// checkup (mount.<n>.indexed).
type SkipReason string

// Skip reasons. The scanner adds the ones that need the disk (symlink,
// special, unreadable, data_dir).
const (
	SkipNone     SkipReason = ""
	SkipBadName  SkipReason = "bad_name" // not UTF-8: JSON cannot carry it
	SkipReserved SkipReason = "reserved" // .trash at the root, .orrby-*
	SkipHidden   SkipReason = "hidden"   // starts with "." while hidden files are not shown
	SkipSymlink  SkipReason = "symlink"  // leaves the root, dangles, or names a folder
	SkipSpecial  SkipReason = "special"  // socket, device, pipe
	SkipDenied   SkipReason = "denied"   // the server may not read it
	SkipDataDir  SkipReason = "data_dir" // Orrby's own data folder, reached through an alias
	SkipTooDeep  SkipReason = "too_deep" // more than MaxDepth folders deep
)

// MaxDepth is how deep the scanner goes, the root's children being 1. It is
// the managed spaces' 64 levels (files.go): deeper trees exist on a disk, but
// SQLite's cascades and the explorer are built for that limit.
const MaxDepth = 64

// Indexable decides, from its name only, whether the scanner indexes an item
// found in the folder dirRel. showHidden is the space's choice for names
// starting with "." (off by default: .git or .cache folders hold thousands of
// files nobody browses).
func Indexable(dirRel, name string, showHidden bool) SkipReason {
	switch {
	case !utf8.ValidString(name) || name == "" || strings.ContainsAny(name, "/\x00"):
		return SkipBadName
	case IsReserved(dirRel, name):
		return SkipReserved
	case strings.HasPrefix(name, ".") && !showHidden:
		return SkipHidden
	}
	return SkipNone
}

// Contains reports whether child is parent or below it. Both must be
// absolute and clean (filepath.Clean); "/srv/orrby2" is not below "/srv/orrby".
func Contains(parent, child string) bool {
	if parent == child {
		return true
	}
	if parent == "/" {
		return strings.HasPrefix(child, "/")
	}
	return strings.HasPrefix(child, parent+"/")
}

// LinkTarget decides, on strings only, where a symbolic link found at linkRel
// in a mount rooted at rootAbs leads in one hop: the rel path of its target
// and true when it stays inside, false when it leaves. An absolute target is
// always refused, as os.Root does: it was written for the host's paths, which
// mean something else inside a container. Chains of links are os.Root's job.
func LinkTarget(rootAbs, linkRel, target string) (string, bool) {
	if target == "" || path.IsAbs(target) || strings.IndexByte(target, 0) >= 0 {
		return "", false
	}
	abs := path.Join(rootAbs, path.Dir(linkRel), target)
	if !Contains(rootAbs, abs) {
		return "", false
	}
	if abs == rootAbs {
		return "", true
	}
	return strings.TrimPrefix(strings.TrimPrefix(abs, rootAbs), "/"), true
}

// RootReason says why a folder cannot be (or is no longer) a mount root. The
// API sends it as is (field error, Mount.problem, checkup reason).
type RootReason string

// Root reasons.
const (
	RootBadPath        RootReason = "bad_path"         // not absolute or not clean
	RootMissing        RootReason = "missing"          // does not exist
	RootNotDir         RootReason = "not_dir"          // not a directory
	RootNotUnderMounts RootReason = "not_under_mounts" // not below ORRBY_MOUNTS_DIR
	RootIsData         RootReason = "is_data"          // is ORRBY_DATA_DIR
	RootContainsData   RootReason = "contains_data"    // has ORRBY_DATA_DIR below it
	RootInsideData     RootReason = "inside_data"      // is below ORRBY_DATA_DIR
	// RootUnverified: the data directory has too many folders to look
	// through them all, and the mount table cannot say either whether the
	// root is one of them under another name. Refused rather than guessed.
	RootUnverified RootReason = "unverified"
)

// RootError is a refused mount root.
type RootError struct {
	Path   string
	Reason RootReason
}

func (e *RootError) Error() string {
	return "space: " + e.Path + " cannot be mounted: " + string(e.Reason)
}

// CheckRoot decides on strings whether root can be a mount root: absolute,
// clean, strictly below mountsDir, and apart from dataDir (not it, not above
// it, not below it: secret.key and orrby.db would become downloadable, #33).
// The three paths must already be resolved (ResolveRoot does it). The data
// checks come first: they are the dangerous ones.
func CheckRoot(root, mountsDir, dataDir string) error {
	for _, p := range []string{root, mountsDir, dataDir} {
		if !filepath.IsAbs(p) || filepath.Clean(p) != p {
			return &RootError{Path: root, Reason: RootBadPath}
		}
	}
	switch {
	case root == dataDir:
		return &RootError{Path: root, Reason: RootIsData}
	case Contains(root, dataDir):
		return &RootError{Path: root, Reason: RootContainsData}
	case Contains(dataDir, root):
		return &RootError{Path: root, Reason: RootInsideData}
	case root == mountsDir || !Contains(mountsDir, root):
		return &RootError{Path: root, Reason: RootNotUnderMounts}
	}
	return nil
}

// dataWalkLimit bounds the folders of the data directory ResolveRoot looks
// at: the data dir holds a few hundred (files/<2 chars>/, uploads, backups).
const dataWalkLimit = 10000

// ResolveRoot checks a mount root on the disk and returns it with its
// symbolic links resolved. On top of CheckRoot on the resolved paths, it
// compares file identities, because one folder can have two paths (a bind
// mount, a Docker volume): in Docker, "/srv/orrby:/data" and
// "/srv/orrby/files:/mnt/x" make /mnt/x a folder of the data directory
// without any string showing it. What it cannot see from here, the data
// directory reached below the root through an alias, the scanner skips
// (SkipDataDir) and the checkup reports (mount.<n>.data_dir).
//
// The mount table (/proc/self/mountinfo) answers the same question for bind
// mounts without walking: it says which folder of which file system each
// mount shows. When it says the root and the data directory overlap, the
// root is refused; when the walk of the data directory is cut
// (dataWalkLimit) and the table cannot say, RootUnverified.
func ResolveRoot(root, mountsDir, dataDir string) (string, error) {
	return resolveRoot(root, mountsDir, dataDir, idOfPath)
}

func resolveRoot(root, mountsDir, dataDir string, idOf func(string) (FileID, bool)) (string, error) {
	return resolveRootWith(root, mountsDir, dataDir, idOf, readMountTable, dataWalkLimit)
}

func idOfPath(p string) (FileID, bool) {
	fi, err := os.Stat(p)
	if err != nil {
		return FileID{}, false
	}
	return FileIDOf(fi)
}

func resolveRootWith(root, mountsDir, dataDir string, idOf func(string) (FileID, bool),
	mounts func() []mountEntry, walkLimit int,
) (string, error) {
	if !filepath.IsAbs(root) || filepath.Clean(root) != root {
		return "", &RootError{Path: root, Reason: RootBadPath}
	}
	rr, err := filepath.EvalSymlinks(root)
	if err != nil {
		return "", &RootError{Path: root, Reason: RootMissing}
	}
	if fi, err := os.Stat(rr); err != nil || !fi.IsDir() {
		return "", &RootError{Path: root, Reason: RootNotDir}
	}
	md, err := filepath.EvalSymlinks(mountsDir)
	if err != nil {
		return "", &RootError{Path: root, Reason: RootNotUnderMounts}
	}
	dd, err := filepath.EvalSymlinks(dataDir)
	if err != nil {
		dd = filepath.Clean(dataDir) // no data dir yet: only the strings
	}
	if err := CheckRoot(rr, md, dd); err != nil {
		var re *RootError
		if errors.As(err, &re) {
			re.Path = root
		}
		return "", err
	}

	rootID, ok1 := idOf(rr)
	dataID, ok2 := idOf(dd)
	if !ok1 || !ok2 {
		return rr, nil
	}
	if rootID == dataID {
		return "", &RootError{Path: root, Reason: RootIsData}
	}
	// The data directory is one of the root's parents.
	for a := filepath.Dir(rr); ; a = filepath.Dir(a) {
		if id, ok := idOf(a); ok && id == dataID {
			return "", &RootError{Path: root, Reason: RootInsideData}
		}
		if a == filepath.Dir(a) {
			break
		}
	}
	// The root is one of the data directory's parents.
	for a := filepath.Dir(dd); ; a = filepath.Dir(a) {
		if id, ok := idOf(a); ok && id == rootID {
			return "", &RootError{Path: root, Reason: RootContainsData}
		}
		if a == filepath.Dir(a) {
			break
		}
	}
	// The mount table: a bind mount of the data directory, of one of its
	// folders or of one of its parents.
	why, sure := mountRelation(mounts(), rr, dd)
	if why != "" {
		return "", &RootError{Path: root, Reason: why}
	}
	// The root is a folder of the data directory under another name.
	seen, cut := 0, false
	errInside := errors.New("inside")
	walkErr := filepath.WalkDir(dd, func(p string, d fs.DirEntry, err error) error {
		if err != nil || !d.IsDir() {
			return nil //nolint:nilerr // an unreadable folder of the data dir cannot be the root
		}
		if seen++; seen > walkLimit {
			cut = true
			return filepath.SkipAll
		}
		if id, ok := idOf(p); ok && id == rootID {
			return errInside
		}
		return nil
	})
	if errors.Is(walkErr, errInside) {
		return "", &RootError{Path: root, Reason: RootInsideData}
	}
	if cut && !sure {
		return "", &RootError{Path: root, Reason: RootUnverified}
	}
	return rr, nil
}

// OpenIn opens the item at rel (CleanRel or CleanTrashRel rules) through
// root without following a symbolic link at any level, not even one that
// stays inside the root: each folder of the way is opened with
// O_NOFOLLOW|O_DIRECTORY (a link there fails, ENOTDIR), the last name with
// O_NOFOLLOW (a link there is ErrNotFound). Each name is resolved by the
// kernel at the time of the call, so a link swapped in after a scan or a
// check is refused too. The reason (#329): Orrby's rights on a node are
// those of the folders above it, never those of the file a link names, so a
// link would give, with the rights of its own folder, a file of a folder
// its reader may not open. The root itself is root's own folder, whose
// identity the caller checks (MountedSpace.openRoot).
func OpenIn(root *os.Root, rel string) (*os.File, error) {
	return openIn(root, rel, false)
}

// StatIn describes the item at rel through root, following no link at any
// level (OpenIn): a link at rel is ErrNotFound.
func StatIn(root *os.Root, rel string) (os.FileInfo, error) {
	fi, err := LstatIn(root, rel)
	if err == nil && fi.Mode()&fs.ModeSymlink != 0 {
		return nil, fmt.Errorf("%w: %s is a symbolic link, never followed", ErrNotFound, rel)
	}
	return fi, err
}

// LstatIn describes the item at rel through root, a link itself, following
// no link on the way to it.
func LstatIn(root *os.Root, rel string) (os.FileInfo, error) {
	f, err := openIn(root, rel, true)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	return f.Stat()
}

// openIn walks rel one name at a time from root's folder (see OpenIn);
// pathOnly opens the last name as an O_PATH descriptor, a link itself.
func openIn(root *os.Root, rel string, pathOnly bool) (*os.File, error) {
	name, err := relName(rel)
	if err != nil {
		return nil, err
	}
	d, err := root.Open(".")
	if err != nil || name == "." {
		return d, err
	}
	parts := strings.Split(name, "/")
	for _, p := range parts[:len(parts)-1] {
		next, err := openDirAt(d, p)
		_ = d.Close()
		if err != nil {
			return nil, &fs.PathError{Op: "open", Path: rel, Err: err}
		}
		d = next
	}
	f, err := openAt(d, parts[len(parts)-1], pathOnly)
	_ = d.Close()
	if linkRefused(err) {
		return nil, fmt.Errorf("%w: %s is a symbolic link, never followed", ErrNotFound, rel)
	}
	if err != nil {
		return nil, &fs.PathError{Op: "open", Path: rel, Err: err}
	}
	return f, nil
}

func relName(rel string) (string, error) {
	if rel == "" {
		return ".", nil
	}
	if strings.HasPrefix(rel, TrashDir+"/") {
		return CleanTrashRel(rel)
	}
	return CleanRel(rel)
}
