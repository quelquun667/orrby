package api

// The safe reading of an archive of GET /account/export brought back by
// POST /account/import (owner's decision, 2026-12-04): the central
// directory is checked before any entry is read, every name goes through
// Orrby's rules for names, and nothing is ever written on the disk under a
// name of the zip. All pure, on a *zip.Reader.

import (
	"archive/zip"
	"bufio"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"path"
	"slices"
	"strings"

	"golang.org/x/text/unicode/norm"

	"github.com/quelquun667/orrby/internal/files"
)

// importLimits bound an archive, checked on its central directory before
// anything is read.
type importLimits struct {
	// Entries bounds the entries of the whole archive.
	Entries int
	// Bytes bounds the declared uncompressed bytes of the whole archive.
	Bytes uint64
	// Ratio bounds, for an entry of RatioFrom bytes or more, its declared
	// uncompressed size over its compressed one.
	Ratio, RatioFrom uint64
	// Manifest bounds orrby-export.json.
	Manifest int64
}

// defaultImportLimits are the bounds of an archive. An export writes at most
// defaultZipLimits.Entries entries under files/ (a personal space past them
// cannot be exported in one archive: errExportTooLarge) and
// maxAddonExportEntries under notes/, plus the two calendars, the manifest
// and the README: an archive Orrby made never has more entries, nor more
// bytes than files/ and three addon parts of maxAddonExport each. Deflate
// cannot shrink data more than about 1032 times (RFC 1951: a run of 258
// bytes takes at least 2 bits): an entry that declares more lies about its
// size, as a zip bomb does.
var defaultImportLimits = importLimits{
	Entries:   defaultZipLimits.Entries + maxAddonExportEntries + 16 + 2*maxArchiveCollections,
	Bytes:     uint64(defaultZipLimits.Bytes) + 3*uint64(maxAddonExport),
	Ratio:     1100,
	RatioFrom: 1 << 20,
	Manifest:  1 << 20,
}

// Addon parts' bounds: the ceilings of the addons' own imports (their
// POST /import bodies), so that a part past them is told without calling.
const (
	maxNotesImport    = 256 << 20
	maxCalendarImport = 32 << 20
)

// importInvalid is an archive that cannot be imported at all; Reason says
// why: not_zip, too_many_entries, too_large, compression, no_manifest,
// manifest, format, encrypted_unsupported.
type importInvalid struct{ Reason string }

func (e *importInvalid) Error() string { return "import: invalid archive: " + e.Reason }

// importSkipJSON is an entry left out, with why (importReason*).
type importSkipJSON struct {
	Name   string `json:"name"`
	Reason string `json:"reason"`
}

// Reasons of an entry left out.
const (
	importReasonUnsafe    = "unsafe_name"     // "..", absolute, "\", a control character, not UTF-8
	importReasonName      = "invalid_name"    // refused by files.ValidateName
	importReasonDuplicate = "duplicate"       // the same path as an earlier entry, once in NFC
	importReasonDeep      = "too_deep"        // deeper than files.MaxFolderDepth folders
	importReasonMethod    = "invalid"         // neither stored nor deflated, or unreadable
	importReasonNotListed = "not_in_manifest" // a file of calendar/ or reminders/ the manifest does not name
	importReasonTaken     = "name_taken"      // a folder where a file is, or the other way round
	importReasonType      = "type_refused"    // a file type rule of the space refuses it
	importReasonFailed    = "failed"          // the storage or the database failed for it

	// Reasons of a part that stopped or was not done (importFilesJSON).
	importReasonCancelled   = "cancelled"   // a person cancelled the import
	importReasonInterrupted = "interrupted" // Orrby stopped
	importReasonAccessLost  = "access_lost" // the account, or its folder, is gone or may no longer write there
)

// importFile is one file of files/: its path in the personal space
// (relative, in NFC, "a/b/c.txt") and its entry.
type importFile struct {
	Path string
	File *zip.File
}

// importPlan is what an archive holds, checked.
type importPlan struct {
	Manifest exportManifestJSON
	// Folders are the folders of files/, the entries' and the ones their
	// files imply, parents first.
	Folders []string
	Files   []importFile
	// Bytes is the files' declared size.
	Bytes   int64
	Skipped []importSkipJSON
	// Notes are the entries under notes/; NotesBytes their declared size.
	Notes      []*zip.File
	NotesBytes uint64
	// Calendar and Reminders are calendar.ics and reminders.ics of an
	// archive of format 1, or nil.
	Calendar, Reminders *zip.File
	// Calendars and ReminderLists are the files of calendar/ and
	// reminders/ a manifest of format 2 names, in its order.
	Calendars, ReminderLists []importCollection
}

// planImport checks zr, an archive of GET /account/export, and returns what
// it holds. The whole archive is refused (*importInvalid) when its central
// directory breaks lim, when an entry's sizes lie, or when its manifest is
// missing or of another format; a name that breaks the rules only leaves
// its entry out (Skipped). Reads the manifest only.
func planImport(zr *zip.Reader, lim importLimits) (importPlan, error) {
	var plan importPlan
	if len(zr.File) > lim.Entries {
		return plan, &importInvalid{Reason: "too_many_entries"}
	}
	var total uint64
	for _, f := range zr.File {
		if !entrySizesHonest(f, lim) {
			return plan, &importInvalid{Reason: "compression"}
		}
		total += f.UncompressedSize64
		if total > lim.Bytes {
			return plan, &importInvalid{Reason: "too_large"}
		}
	}
	var manifest *zip.File
	seen := map[string]bool{}
	folders := map[string]bool{}
	for _, f := range zr.File {
		switch {
		case f.Name == "orrby-export.json":
			manifest = f
		case f.Name == "calendar.ics":
			plan.Calendar = f
		case f.Name == "reminders.ics":
			plan.Reminders = f
		case strings.HasPrefix(f.Name, "notes/"):
			plan.Notes = append(plan.Notes, f)
			plan.NotesBytes += f.UncompressedSize64
		case strings.HasPrefix(f.Name, "files/"):
			plan.planFile(f, seen, folders)
		}
	}
	if manifest == nil {
		return plan, &importInvalid{Reason: "no_manifest"}
	}
	body, err := readEntry(manifest, lim.Manifest)
	if err != nil {
		return plan, &importInvalid{Reason: "manifest"}
	}
	if err := json.Unmarshal(body, &plan.Manifest); err != nil {
		return plan, &importInvalid{Reason: "manifest"}
	}
	if plan.Manifest.Format != 1 && plan.Manifest.Format != 2 {
		return plan, &importInvalid{Reason: "format"}
	}
	if plan.Manifest.Format == 1 {
		// calendar.ics and reminders.ics are read only for the archives
		// that have them: a later one holds a file per calendar.
	} else {
		plan.Calendar, plan.Reminders = nil, nil
		plan.planCollections(zr)
	}
	for dir := range folders {
		plan.Folders = append(plan.Folders, dir)
	}
	slices.SortFunc(plan.Folders, func(a, b string) int {
		if da, db := strings.Count(a, "/"), strings.Count(b, "/"); da != db {
			return da - db
		}
		return strings.Compare(a, b)
	})
	return plan, nil
}

// planFile adds one entry of files/ to the plan, or to its Skipped.
func (plan *importPlan) planFile(f *zip.File, seen, folders map[string]bool) {
	rel, dir, reason := importPath(f.Name)
	if rel == "" && reason == "" {
		return // files/ itself
	}
	switch {
	case reason != "":
	case seen[rel]:
		reason = importReasonDuplicate
	case !dir && f.Method != zip.Store && f.Method != zip.Deflate:
		reason = importReasonMethod
	case !dir && folders[rel]:
		// A file where an earlier file implied a folder.
		reason = importReasonTaken
	}
	if reason != "" {
		plan.Skipped = append(plan.Skipped, importSkipJSON{Name: shortName(f.Name), Reason: reason})
		return
	}
	seen[rel] = true
	parent := path.Dir(rel)
	for parent != "." {
		folders[parent] = true
		parent = path.Dir(parent)
	}
	if dir {
		folders[rel] = true
		return
	}
	plan.Files = append(plan.Files, importFile{Path: rel, File: f})
	plan.Bytes += int64(min(f.UncompressedSize64, uint64(1)<<62)) //nolint:gosec // bounded just before
}

// importPath reads the entry name of files/: its path in the personal space
// in NFC (rel, "" for files/ itself), whether it is a folder, or why it is
// left out. Pure.
func importPath(name string) (rel string, dir bool, reason string) {
	rel = strings.TrimPrefix(name, "files/")
	if rel == "" {
		return "", true, ""
	}
	if !zipPathSafe(name) {
		return "", false, importReasonUnsafe
	}
	dir = strings.HasSuffix(rel, "/")
	rel = norm.NFC.String(strings.TrimSuffix(rel, "/"))
	parts := strings.Split(rel, "/")
	for _, p := range parts {
		if files.ValidateName(p) != "" {
			return "", false, importReasonName
		}
	}
	folders := len(parts)
	if !dir {
		folders--
	}
	if folders > files.MaxFolderDepth {
		return "", false, importReasonDeep
	}
	return rel, dir, ""
}

// entrySizesHonest reports whether f's declared sizes can be true: a
// stored entry is as long as it is compressed, a deflated one of
// lim.RatioFrom bytes or more is at most lim.Ratio times its compressed
// size. Pure.
func entrySizesHonest(f *zip.File, lim importLimits) bool {
	switch f.Method {
	case zip.Store:
		return f.UncompressedSize64 == f.CompressedSize64
	case zip.Deflate:
		if f.UncompressedSize64 < lim.RatioFrom {
			return true
		}
		return f.CompressedSize64 > 0 && f.UncompressedSize64/f.CompressedSize64 <= lim.Ratio
	}
	return true // left out when read (importReasonMethod)
}

// errEntryTooLong: an entry gave more bytes than it declared, or than read
// allows.
var errEntryTooLong = errors.New("import: an entry is longer than declared")

// readEntry reads f whole, at most limit bytes and never more than it
// declared.
func readEntry(f *zip.File, limit int64) ([]byte, error) {
	if f.UncompressedSize64 > uint64(limit) { //nolint:gosec // limit > 0
		return nil, errEntryTooLong
	}
	rc, err := f.Open()
	if err != nil {
		return nil, err
	}
	defer func() { _ = rc.Close() }()
	b, err := io.ReadAll(io.LimitReader(rc, int64(f.UncompressedSize64)+1)) //nolint:gosec // bounded by limit
	if err != nil {
		return nil, err
	}
	if uint64(len(b)) != f.UncompressedSize64 {
		return nil, errEntryTooLong
	}
	return b, nil
}

// shortName is an entry's name as the summary shows it: at most 200 bytes,
// cut on a rune, valid UTF-8 or not.
func shortName(name string) string {
	name = strings.ToValidUTF8(name, "�")
	if len(name) <= 200 {
		return name
	}
	cut := 200
	for cut > 0 && !isRuneStart(name[cut]) {
		cut--
	}
	return name[:cut] + "…"
}

func isRuneStart(b byte) bool { return b&0xC0 != 0x80 }

// Signatures and lengths of the records of a zip archive (APPNOTE 4.3).
const (
	zipDirHeaderSig = 0x02014b50
	zipEndSig       = 0x06054b50
	zip64LocSig     = 0x07064b50
	zip64EndSig     = 0x06064b50
	zipDirHeaderLen = 46
	zipEndLen       = 22
	zip64LocLen     = 20
	zip64EndLen     = 56
)

// openImportZip opens the zip archive ra of size bytes once its central
// directory holds at most defaultImportLimits.Entries entries
// (zipEntriesOver): zip.NewReader keeps about 235 bytes for every entry
// before planImport could count them, so an archive of a million tiny
// entries would take hundreds of MiB first.
func openImportZip(ra io.ReaderAt, size int64) (*zip.Reader, error) {
	if zipEntriesOver(ra, size, defaultImportLimits.Entries) {
		return nil, &importInvalid{Reason: "too_many_entries"}
	}
	zr, err := zip.NewReader(ra, size)
	if err != nil {
		return nil, &importInvalid{Reason: "not_zip"}
	}
	return zr, nil
}

// zipEntriesOver reports whether the zip archive ra of size bytes holds more
// than most entries, in constant memory: the count its end record declares
// (its zip64 form too), then the headers of its central directory counted
// one by one from where zip.NewReader starts reading them, since it reads
// every header there and checks the declared count on its low 16 bits only:
// an end record may lie. At most most+1 headers are read. An archive whose
// end record cannot be read is left to zip.NewReader, which refuses it.
func zipEntriesOver(ra io.ReaderAt, size int64, most int) bool {
	records, starts, ok := zipDirectory(ra, size)
	if !ok {
		return false
	}
	if records > uint64(most) { //nolint:gosec // most >= 0
		return true
	}
	for _, start := range starts {
		if zipHeadersOver(ra, size, start, most) {
			return true
		}
	}
	return false
}

// zipDirectory reads the end record of the zip archive ra of size bytes as
// zip.NewReader does: the declared count of entries and where the central
// directory may start (zip.NewReader takes the second when the first holds
// no header).
func zipDirectory(ra io.ReaderAt, size int64) (records uint64, starts []int64, ok bool) {
	le := binary.LittleEndian
	var (
		buf    []byte
		endOff int64 = -1
	)
	for _, n := range []int64{1024, 65 * 1024} {
		n = min(n, size)
		buf = make([]byte, n)
		if _, err := ra.ReadAt(buf, size-n); err != nil && !errors.Is(err, io.EOF) {
			return 0, nil, false
		}
		if p := zipEndIn(buf); p >= 0 {
			buf, endOff = buf[p:], size-n+int64(p)
			break
		}
		if n == size {
			break
		}
	}
	if endOff < 0 {
		return 0, nil, false
	}
	records = uint64(le.Uint16(buf[10:]))
	dirSize, dirOff := uint64(le.Uint32(buf[12:])), uint64(le.Uint32(buf[16:]))
	if records == 0xffff || dirSize == 0xffffffff || dirOff == 0xffffffff {
		if loc := endOff - zip64LocLen; loc >= 0 {
			b := make([]byte, zip64LocLen)
			if _, err := ra.ReadAt(b, loc); err != nil {
				return 0, nil, false
			}
			if le.Uint32(b) == zip64LocSig && le.Uint32(b[4:]) == 0 && le.Uint32(b[16:]) == 1 {
				p := le.Uint64(b[8:])
				if p > uint64(size) { //nolint:gosec // size >= 0
					return 0, nil, false
				}
				e := make([]byte, zip64EndLen)
				if _, err := ra.ReadAt(e, int64(p)); err != nil || le.Uint32(e) != zip64EndSig { //nolint:gosec // p <= size
					return 0, nil, false
				}
				endOff = int64(p) //nolint:gosec // p <= size
				records, dirSize, dirOff = le.Uint64(e[32:]), le.Uint64(e[40:]), le.Uint64(e[48:])
			}
		}
	}
	if dirSize > uint64(size) || dirOff > uint64(size) { //nolint:gosec // size >= 0
		return records, nil, true
	}
	if start := endOff - int64(dirSize); start >= 0 && start < size { //nolint:gosec // dirSize <= size
		starts = append(starts, start)
	}
	if o := int64(dirOff); len(starts) == 0 || o != starts[0] { //nolint:gosec // dirOff <= size
		starts = append(starts, o)
	}
	return records, starts, true
}

// zipEndIn returns where the end record starts in b, the end of an
// archive, or -1 (zip.NewReader's findSignatureInBlock).
func zipEndIn(b []byte) int {
	for i := len(b) - zipEndLen; i >= 0; i-- {
		if binary.LittleEndian.Uint32(b[i:]) == zipEndSig {
			if n := int(binary.LittleEndian.Uint16(b[i+zipEndLen-2:])); n+zipEndLen+i > len(b) {
				return -1
			}
			return i
		}
	}
	return -1
}

// zipHeadersOver reports whether more than most headers of a central
// directory follow one another from start, read through a small buffer.
func zipHeadersOver(ra io.ReaderAt, size, start int64, most int) bool {
	r := bufio.NewReaderSize(io.NewSectionReader(ra, start, size-start), 32<<10)
	var h [zipDirHeaderLen]byte
	for n := 0; n <= most; n++ {
		if _, err := io.ReadFull(r, h[:]); err != nil || binary.LittleEndian.Uint32(h[:]) != zipDirHeaderSig {
			return false
		}
		skip := int(binary.LittleEndian.Uint16(h[28:])) + int(binary.LittleEndian.Uint16(h[30:])) + int(binary.LittleEndian.Uint16(h[32:]))
		if _, err := r.Discard(skip); err != nil {
			return false
		}
	}
	return true
}
