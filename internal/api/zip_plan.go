package api

// What a zip of a selection holds (issue #230): which nodes, under which
// paths. Everything here is pure; zip.go reads the database, then streams
// what planZip returns.

import (
	"net/http"
	"path"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"golang.org/x/text/unicode/norm"

	"github.com/quelquun667/orrby/internal/access"
	"github.com/quelquun667/orrby/internal/db/store"
	"github.com/quelquun667/orrby/internal/files"
)

// zipLimits bound one zip; a selection over them is refused before the
// first byte is sent.
type zipLimits struct {
	// Entries counts files and folders; Bytes the files' sizes.
	Entries int
	Bytes   int64
}

// defaultZipLimits: 50,000 entries keep the plan (one store.Node each) and
// the central directory small; 100 GiB is a download of a day at 10 Mbit/s.
var defaultZipLimits = zipLimits{Entries: 50_000, Bytes: 100 << 30}

// maxZipIDs is the most items one selection may name.
const maxZipIDs = 1000

var (
	errZipTooLarge = &apiError{status: http.StatusUnprocessableEntity, code: "zip_too_large",
		message: "This selection is too large for one zip: at most " +
			strconv.Itoa(defaultZipLimits.Entries) + " items and " +
			strconv.FormatInt(defaultZipLimits.Bytes>>30, 10) + " GB. Download fewer items at once."}
	errZipIDs = &apiError{status: http.StatusUnprocessableEntity, code: "validation",
		message: "Choose between 1 and " + strconv.Itoa(maxZipIDs) + " items.",
		fields:  map[string]string{"ids": "invalid"}}
)

// zipRoot is one selected item, resolved for the caller (accessNode).
type zipRoot struct {
	// Judge is the caller and the item's space (see recentJudge).
	Judge recentJudge
	Node  store.Node
	// Chain is the item's access chain, its own node first.
	Chain access.Chain
	// Ancestors are the ids of the folders the item is in: an item inside
	// another selected one is already in the zip.
	Ancestors []string
	// Below holds the nodes under a folder, in any order, trashed ones
	// included (SubtreeNodes); empty for a file.
	Below []store.Node
	// ACL indexes the access entries of the item's space.
	ACL aclIndex
}

// zipEntry is one entry of the zip.
type zipEntry struct {
	// Path is the entry's name in the archive, "/" separated, relative; a
	// folder's ends with "/".
	Path string
	Node store.Node
	// Root is the index of the zipRoot it comes from (its space).
	Root int
}

// zipPlan is what a zip holds.
type zipPlan struct {
	Entries []zipEntry
	Files   int
	Bytes   int64
}

// planZip decides what the zip of roots holds for the caller, whose access
// each root carries:
//   - an item is in it only when the caller could open it by browsing: a
//     file needs read (View) on it, a folder read (List) to show what is in
//     it, and every node from the item down must be visible to them
//     (hidden_without_access); a folder they may not list, a hidden node or
//     anything trashed is left out with all it holds, never named;
//   - a mounted space that is offline gives nothing, and a name starting with
//     a dot is left out where the space does not show them;
//   - a file of a managed space without a blob (an upload not finished) is
//     left out;
//   - a selected item inside another selected folder, or selected twice,
//     appears once;
//   - two items with the same name in one folder of the zip (two selected
//     items from different folders, or names that differ only by case) get
//     "name (2).ext", as files.UniqueName numbers them;
//   - each name is made safe for an archive (zipSegment).
//
// It returns errZipTooLarge as soon as the plan goes over lim, and
// errNodeNotFound when nothing is left to put in the zip.
func planZip(roots []zipRoot, lim zipLimits) (zipPlan, error) {
	selected := map[string]bool{}
	for _, r := range roots {
		selected[r.Node.ID] = true
	}
	var plan zipPlan
	top := newZipFolder()
	seen := map[string]bool{}
	for i, r := range roots {
		if seen[r.Node.ID] || slices.ContainsFunc(r.Ancestors, func(id string) bool { return selected[id] }) {
			continue
		}
		seen[r.Node.ID] = true
		if !zipNodeOK(r.Judge, r.Node, r.Chain) || !visibleAlong(r.Judge.Person, r.Judge.Space, r.Chain) {
			continue
		}
		name := top.claim(r.Node.Name, r.Node.IsDir)
		if err := plan.add(i, name, r.Node, lim); err != nil {
			return zipPlan{}, err
		}
		if r.Node.IsDir {
			if err := plan.walk(r, i, name+"/", lim); err != nil {
				return zipPlan{}, err
			}
		}
	}
	if len(plan.Entries) == 0 {
		return zipPlan{}, errNodeNotFound
	}
	return plan, nil
}

// walk adds what is under the folder root r, depth first, by name.
func (p *zipPlan) walk(r zipRoot, at int, prefix string, lim zipLimits) error {
	byParent := map[string][]store.Node{}
	for _, n := range r.Below {
		byParent[n.ParentID.String] = append(byParent[n.ParentID.String], n)
	}
	// Folders are 64 deep at most (files.MaxFolderDepth): recursion is fine.
	var walk func(id, prefix string, chain access.Chain) error
	walk = func(id, prefix string, chain access.Chain) error {
		children := byParent[id]
		slices.SortFunc(children, func(a, b store.Node) int { return strings.Compare(a.Name, b.Name) })
		names := newZipFolder()
		for _, c := range children {
			own := append(access.Chain{r.ACL.node(c)}, chain...)
			if !zipNodeOK(r.Judge, c, own) {
				continue
			}
			name := prefix + names.claim(c.Name, c.IsDir)
			if err := p.add(at, name, c, lim); err != nil {
				return err
			}
			if c.IsDir {
				if err := walk(c.ID, name+"/", own); err != nil {
					return err
				}
			}
		}
		return nil
	}
	return walk(r.Node.ID, prefix, r.Chain)
}

// add appends one entry, or returns errZipTooLarge past lim.
func (p *zipPlan) add(at int, name string, n store.Node, lim zipLimits) error {
	if n.IsDir {
		name += "/"
	} else {
		p.Files++
		p.Bytes += max(n.Size, 0)
	}
	p.Entries = append(p.Entries, zipEntry{Path: name, Node: n, Root: at})
	if len(p.Entries) > lim.Entries || p.Bytes > lim.Bytes {
		return errZipTooLarge
	}
	return nil
}

// zipNodeOK reports whether one node, reached through folders already in the
// zip, goes in it: live, its name shown, visible to the caller, and read on
// it (List for a folder, View for a file, both being read); a file of a
// managed space needs its blob.
func zipNodeOK(j recentJudge, n store.Node, chain access.Chain) bool {
	if n.DeletedAt.Valid || (j.Mounted && !j.Available) || !nameShown(j, n.Name) {
		return false
	}
	// No access.CanSee here: it refuses a hidden node only at the level
	// None, which the read asked for below refuses already.
	level := access.Effective(j.Person, j.Space, chain)
	if n.IsDir {
		return access.Allows(level, access.List)
	}
	return access.Allows(level, access.View) && (j.Mounted || n.ObjectKey.Valid)
}

// zipFolder hands out the names of one folder of the zip, each once,
// whatever the case or the Unicode form (NFC and NFD spell "é" two ways;
// macOS and Windows take them for one name).
type zipFolder struct{ taken map[string]bool }

func newZipFolder() zipFolder { return zipFolder{taken: map[string]bool{}} }

// claim returns the safe name for name in the folder, numbered when it is
// taken already, and marks it taken.
func (f zipFolder) claim(name string, isDir bool) string {
	got := files.UniqueName(zipSegment(name), isDir, func(s string) bool { return f.taken[zipFold(s)] })
	f.taken[zipFold(got)] = true
	return got
}

// zipFold is the key two names of a zip folder clash on.
func zipFold(name string) string { return strings.ToLower(norm.NFC.String(name)) }

// zipSegment makes one name safe as a part of an archive path, for every
// unzip tool, Windows' included: valid UTF-8; no "/" or "\" (some tools take
// a backslash for a separator), control character or hidden format
// character (files.IsHiddenFormat: a bidi control would make "a<U+202E>txt.exe"
// read "aexe.txt"); never "", "." or ".."; no space or dot at the end
// (Windows drops them, so "a." and "a" would be one file); no drive letter
// ("C:x"); no name Windows reserves for a device ("CON", "nul.txt", "COM1");
// no full-width "／", "＼", "．" or "：" (zipFullWidth).
// Each character changed becomes "_"; a reserved name gets "_" before it. The
// names Orrby keeps pass unchanged but for these; a mounted space's names
// come from the disk and may hold anything.
func zipSegment(name string) string {
	name = strings.ToValidUTF8(name, "_")
	name = strings.Map(func(r rune) rune {
		if r == '/' || r == '\\' || unicode.IsControl(r) || files.IsHiddenFormat(r) || zipFullWidth(r) {
			return '_'
		}
		return r
	}, name)
	if name == "" || name == "." || name == ".." {
		return "_"
	}
	if t := strings.TrimRight(name, " ."); t != name {
		name = t + strings.Repeat("_", len(name)-len(t))
	}
	if len(name) >= 2 && name[1] == ':' && ('a' <= name[0]|0x20 && name[0]|0x20 <= 'z') {
		name = name[:1] + "_" + name[2:]
	}
	if windowsReserved(name) {
		name = "_" + name
	}
	return name
}

// zipFullWidth reports the full-width forms of "/", "\", "." and ":"
// (U+FF0F, U+FF3C, U+FF0E, U+FF1A): an unzip tool that writes names
// through an ANSI code page maps each to its ASCII form (Windows'
// best-fit), so "a／b" would make a folder and "．．" climb out. Pure.
func zipFullWidth(r rune) bool {
	return r == '／' || r == '＼' || r == '．' || r == '：'
}

// windowsReserved reports a name Windows keeps for a device, whatever its
// case or extension: CON, PRN, AUX, NUL, COM0 to COM9, LPT0 to LPT9 (and the
// ¹²³ forms), before the first dot, spaces at the end ignored.
func windowsReserved(name string) bool {
	stem, _, _ := strings.Cut(name, ".")
	switch strings.ToUpper(strings.TrimRight(stem, " ")) {
	case "CON", "PRN", "AUX", "NUL", "CONIN$", "CONOUT$":
		return true
	}
	stem = strings.ToUpper(strings.TrimRight(stem, " "))
	if len(stem) < 4 || (stem[:3] != "COM" && stem[:3] != "LPT") {
		return false
	}
	switch stem[3:] {
	case "0", "1", "2", "3", "4", "5", "6", "7", "8", "9", "¹", "²", "³":
		return true
	}
	return false
}

// zipPathSafe reports whether an archive path stays inside the folder it is
// extracted to: relative, UTF-8, no "\", no "." or ".." part, nothing empty
// but the "/" that ends a folder.
func zipPathSafe(p string) bool {
	if p == "" || !utf8.ValidString(p) || strings.HasPrefix(p, "/") || strings.Contains(p, "\\") {
		return false
	}
	parts := strings.Split(strings.TrimSuffix(p, "/"), "/")
	for _, s := range parts {
		if s == "" || s == "." || s == ".." || strings.ContainsFunc(s, unicode.IsControl) {
			return false
		}
	}
	return path.Clean(strings.TrimSuffix(p, "/")) == strings.TrimSuffix(p, "/")
}

// zipName is the archive's file name: a folder's name when the zip holds
// that one folder, else "Orrby-<date>.zip" (date as YYYY-MM-DD).
func zipName(plan zipPlan, date string) string {
	var top []zipEntry
	for _, e := range plan.Entries {
		if !strings.Contains(strings.TrimSuffix(e.Path, "/"), "/") {
			top = append(top, e)
		}
	}
	if len(top) == 1 && top[0].Node.IsDir {
		return strings.TrimSuffix(top[0].Path, "/") + ".zip"
	}
	return "Orrby-" + date + ".zip"
}

// zipStored reports whether a file is sent as it is ("stored"): its type is
// compressed already (images, video, audio, archives, office files),
// deflating it again would cost time for nothing.
func zipStored(name string) bool {
	i := strings.LastIndexByte(name, '.')
	if i < 0 {
		return false
	}
	switch strings.ToLower(name[i+1:]) {
	case "jpg", "jpeg", "png", "gif", "webp", "avif", "heic", "heif", "jxl",
		"mp4", "m4v", "mkv", "mov", "avi", "webm", "wmv", "flv", "3gp",
		"mp3", "m4a", "aac", "ogg", "oga", "opus", "flac", "wma",
		"zip", "gz", "tgz", "bz2", "xz", "zst", "7z", "rar", "lz4", "br",
		"docx", "xlsx", "pptx", "odt", "ods", "odp", "epub", "jar", "apk":
		return true
	}
	return false
}
