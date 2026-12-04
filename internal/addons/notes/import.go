package notes

import (
	"archive/zip"
	"context"
	"crypto/sha256"
	"database/sql"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/quelquun667/orrby/internal/addon"
)

// maxImportBody bounds the body of an import: the zip as it is sent.
const maxImportBody = 256 << 20

// maxReported bounds the entries of skipped and simplified together.
const maxReported = 100

// importResult is the answer of an import.
type importResult struct {
	Added      int              `json:"added"`
	Updated    int              `json:"updated"`
	Unchanged  int              `json:"unchanged"`
	Skipped    []skippedJSON    `json:"skipped"`
	Simplified []simplifiedJSON `json:"simplified"`
	More       int              `json:"more"`
}

type (
	skippedJSON struct {
		Name   string `json:"name"`
		Reason string `json:"reason"`
	}
	simplifiedJSON struct {
		Name string   `json:"name"`
		Lost []string `json:"lost"`
	}
)

// overLimit: the import would take the account over a ceiling; nothing
// was written.
type overLimit struct {
	Unit     string `json:"unit"` // "notes", "bytes", "notebooks" or "tags"
	Existing int64  `json:"existing"`
	Adding   int64  `json:"adding"`
	Limit    int64  `json:"limit"`
}

func (o *overLimit) Error() string { return "notes: over a ceiling of the account" }

// writeOverLimit answers 422 with the figures of ol beside code and message.
func writeOverLimit(w http.ResponseWriter, code, message string, ol *overLimit) {
	writeJSON(w, http.StatusUnprocessableEntity, struct {
		Error struct {
			errorDetail
			*overLimit
		} `json:"error"`
	}{struct {
		errorDetail
		*overLimit
	}{errorDetail{Code: code, Message: message}, ol}})
}

// labelLimits are the ceilings of the labels of one account, by kind.
var labelLimits = map[string]int64{"notebooks": MaxNotebooksPerAccount, "tags": MaxTagsPerAccount}

// beginImport marks owner's import as running, false when one already is.
func (a *Addon) beginImport(owner addon.UserID) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.imports[owner] {
		return false
	}
	if a.imports == nil {
		a.imports = map[addon.UserID]bool{}
	}
	a.imports[owner] = true
	return true
}

func (a *Addon) endImport(owner addon.UserID) {
	a.mu.Lock()
	defer a.mu.Unlock()
	delete(a.imports, owner)
}

// importNotes serves POST /import/merge and /import/replace: the body is a
// zip of Markdown files. The core asks a recent confirmation before a
// replace (internal/api/confirm.go). The caller imports into their own
// notes only: every query is filtered by their id. All or nothing, in one
// transaction.
func (a *Addon) importNotes(replace bool) func(http.ResponseWriter, *http.Request, addon.Host, addon.Account) {
	return func(w http.ResponseWriter, r *http.Request, h addon.Host, caller addon.Account) {
		if !a.beginImport(caller.ID) {
			writeError(w, http.StatusConflict, "import_running", "an import of your notes is already running")
			return
		}
		defer a.endImport(caller.ID)
		rc := http.NewResponseController(w)
		_ = rc.SetReadDeadline(time.Now().Add(exportDeadline))
		_ = rc.SetWriteDeadline(time.Now().Add(exportDeadline))
		if r.ContentLength > maxImportBody {
			writeError(w, http.StatusRequestEntityTooLarge, "import_too_large", "the file is over 256 MiB")
			return
		}
		room := r.ContentLength
		if room < 0 {
			room = maxImportBody
		}
		if err := h.RequireRoom(r.Context(), room); err != nil {
			fail(w, h, err)
			return
		}
		f, err := spoolFile(r.Context(), h)
		if err != nil {
			fail(w, h, err)
			return
		}
		defer func() { _ = f.Close() }()
		size, err := io.Copy(f, http.MaxBytesReader(w, r.Body, maxImportBody))
		if mbe := (*http.MaxBytesError)(nil); errors.As(err, &mbe) {
			writeError(w, http.StatusRequestEntityTooLarge, "import_too_large", "the file is over 256 MiB")
			return
		} else if err != nil {
			if r.Context().Err() != nil {
				connectionGone(h)
			}
			writeError(w, http.StatusBadRequest, "bad_request", "the file could not be read")
			return
		}
		zr, err := openZip(f, size)
		switch {
		case errors.Is(err, errZipTooLarge):
			writeError(w, http.StatusRequestEntityTooLarge, "import_too_large", "the zip holds more than 20,100 files or 256 MiB")
			return
		case err != nil:
			writeError(w, http.StatusBadRequest, "import_invalid", "the file is not a zip of notes")
			return
		}
		res, err := runImport(r.Context(), h, caller.ID, zr, replace)
		if ol := (*overLimit)(nil); errors.As(err, &ol) {
			writeOverLimit(w, "import_over_limit", "the import would go over the limits of your notes", ol)
			return
		}
		if err != nil && r.Context().Err() != nil {
			// The transaction was rolled back: nothing is written.
			connectionGone(h)
		}
		if err != nil {
			fail(w, h, err)
			return
		}
		a.kickIndexer()
		writeJSON(w, http.StatusOK, res)
	}
}

// connectionGone ends an import whose client went away, as the core ends a
// zip whose connection is gone: an information in the log, not a failure,
// and no answer (net/http drops the connection on http.ErrAbortHandler).
func connectionGone(h addon.Host) {
	h.Logger().Info("notes import stopped: the connection is gone")
	panic(http.ErrAbortHandler)
}

// spoolFile opens a new file next to the database, in the folder of the
// data (never in a temporary folder that may live in memory), removed at
// once: it is gone with its last handle, whatever happens. A database in
// memory (the tests) spools in the temporary folder.
func spoolFile(ctx context.Context, h addon.Host) (*os.File, error) {
	var path string
	if err := h.DB().QueryRowContext(ctx, `SELECT file FROM pragma_database_list WHERE name = 'main'`).Scan(&path); err != nil {
		return nil, err
	}
	dir := ""
	if path != "" {
		dir = filepath.Dir(path)
	}
	f, err := os.CreateTemp(dir, ".notes-import-*")
	if err != nil {
		return nil, err
	}
	if err := os.Remove(f.Name()); err != nil {
		_ = f.Close()
		return nil, err
	}
	return f, nil
}

// maxHeldText bounds the text of the notes an import keeps in memory between
// reading the zip and writing it: the rest is read again from the spooled
// zip, a second time, when it is written.
var maxHeldText int64 = 64 << 20

// incoming is a note of the zip, read and checked before the transaction.
type incoming struct {
	f                         *zip.File
	title, folder, shown, uid string
	nested, pinned            bool
	tags                      []string // names, cleaned, without duplicates
	created, updated, changed int64
	size                      int64
	sum                       [sha256.Size]byte // of the text
	body                      *string           // nil when not kept: read again when written
}

// item is one entry of the zip, in its order: a note, a folder of the first
// level (a notebook, even empty), an entry left out (skip, with its name),
// or nothing (an ignored entry).
type item struct {
	note   *incoming
	folder string
	skip   string
	name   string
}

// readItems reads and checks every entry of zr before the transaction opens,
// so that the write lock is held for the writes only. A second entry with
// the identity of an earlier one is left out as a duplicate. It keeps the
// texts up to maxHeldText; the others are read again when written.
func readItems(ctx context.Context, zr *zip.Reader, now int64) ([]item, error) {
	items := make([]item, 0, len(zr.File))
	seen := map[string]bool{}
	var held int64
	for _, f := range zr.File {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		it := readItem(f, now)
		if n := it.note; n != nil {
			if n.uid != "" && seen[n.uid] {
				items = append(items, item{skip: "duplicate", name: n.shown})
				continue
			}
			seen[n.uid] = n.uid != ""
			if held+n.size > maxHeldText {
				n.body = nil
			} else {
				held += n.size
			}
		}
		items = append(items, it)
	}
	return items, nil
}

// readItem reads one entry of the zip. A file that is not a note is listed
// and left out.
func readItem(f *zip.File, now int64) item {
	p := splitZipPath(f.Name)
	if p.Ignore {
		// A folder of the first level is a notebook, even empty.
		if p = splitZipPath(strings.TrimSuffix(f.Name, "/") + "/x.md"); f.FileInfo().IsDir() && !p.Ignore && !p.Bad && !p.Nested {
			if name := cleanText(p.Folder, maxNotebook); name != "" {
				return item{folder: name}
			}
		}
		return item{}
	}
	stem, isMD := markdownStem(p.File)
	stemTitle := cleanText(stem, maxTitle)
	switch {
	case p.Bad:
		return item{skip: "invalid", name: p.File}
	case !isMD:
		return item{skip: "not_markdown", name: p.File}
	}
	data, err := readEntry(f, maxEntry)
	switch {
	case errors.Is(err, errEntryTooLarge):
		return item{skip: "too_large", name: stemTitle}
	case err != nil || !utf8.Valid(data):
		return item{skip: "invalid", name: stemTitle}
	}
	hdr, body := readMarkdown(string(data))
	n := &incoming{f: f, title: stemTitle, folder: cleanText(p.Folder, maxNotebook), nested: p.Nested,
		pinned: hdr.Pinned, created: now, updated: now, changed: now, size: int64(len(body))}
	if hdr.HasTitle {
		n.title = cleanText(hdr.Title, maxTitle)
	}
	n.shown = displayTitle(n.title, body)
	switch {
	case len(body) > MaxBody:
		return item{skip: "too_large", name: n.shown}
	case !hdr.Found && strings.TrimSpace(body) == "":
		return item{skip: "empty", name: n.shown}
	}
	// changed is when an updated note last changed: the header's date, or
	// now.
	if !hdr.Created.IsZero() {
		n.created, n.updated = hdr.Created.UnixMilli(), hdr.Created.UnixMilli()
	}
	if !hdr.Updated.IsZero() {
		n.updated, n.changed = hdr.Updated.UnixMilli(), hdr.Updated.UnixMilli()
	}
	seen := map[string]bool{}
	for _, t := range hdr.Tags {
		t = cleanText(strings.TrimPrefix(strings.TrimSpace(t), "#"), maxTag)
		if t != "" && !seen[sortKey(t)] {
			seen[sortKey(t)] = true
			n.tags = append(n.tags, t)
		}
	}
	if len(n.tags) > maxTagsPerNote {
		return item{skip: "invalid", name: n.shown}
	}
	n.uid = cleanUID(hdr.ID)
	n.sum = sha256.Sum256([]byte(body))
	n.body = &body
	return item{note: n}
}

// text returns the text of n: the one kept, or the one read again from the
// zip, which must be the one read first.
func (n *incoming) text() (string, error) {
	if n.body != nil {
		return *n.body, nil
	}
	data, err := readEntry(n.f, maxEntry)
	if err != nil {
		return "", err
	}
	_, body := readMarkdown(string(data))
	if sha256.Sum256([]byte(body)) != n.sum {
		return "", errors.New("notes: an entry of the zip read differently twice")
	}
	return body, nil
}

// owned is a note of the owner, as the plan of an import needs it.
type owned struct {
	title    string
	size     int64
	notebook sql.NullInt64
	pinned   bool
	sum      *[sha256.Size]byte // read when needed, with tags
	tags     []int64
}

// textKey is a title and the digest of a text: a note without an identity
// is the owner's note with the same key.
type textKey struct {
	title string
	sum   [sha256.Size]byte
}

// sizeKey is a title and the length of a text: the owner's notes with the
// sizeKey of a note of the zip without an identity are the only ones whose
// text is read to match it.
type sizeKey struct {
	title string
	size  int64
}

// write is a note to write: a new one (target 0) or target updated. A
// notebook or tag id under 0 is a label the import makes.
type write struct {
	n        *incoming
	target   int64
	notebook sql.NullInt64
	tags     []int64
}

// importer is one import: its plan, read in the transaction, then its
// writes.
type importer struct {
	ctx   context.Context
	tx    *sql.Tx
	owner addon.UserID
	now   int64
	// labels maps a kind ("notebooks", "tags") to its labels by name key;
	// counted are the labels the account holds.
	labels  map[string]map[string]int64
	counted map[string]int64
	nbNames map[int64]string
	// renamed are the notebooks whose name an export cannot write as it
	// is ("a/b" is written "a_b"), by name.
	renamed []renamedNotebook
	// made are the labels to make, by kind: the label -(i+1) is made[i].
	made  map[string][]string
	owned map[int64]*owned
	byUID map[string]int64
	// texts counts the notes by textKey, for the sizeKeys in wanted.
	texts   map[textKey]int
	wanted  map[sizeKey]bool
	touched map[int64]bool
	writes  []write
	// addNotes and addBytes are what the writes add to the account.
	addNotes, addBytes int64
	readText, readTags *sql.Stmt
	res                importResult
}

// runImport imports the notes of zr into owner's. Every entry is read and
// checked first; then, in one transaction, the plan is read, the ceilings
// of the account are checked on what it would hold, and only then are the
// notes written: replace deletes owner's notes, notebooks and tags first,
// with the links of the notes, as erasing the addon does.
func runImport(ctx context.Context, h addon.Host, owner addon.UserID, zr *zip.Reader, replace bool) (importResult, error) {
	var unpacked int64
	for _, f := range zr.File {
		n, err := zipFigure(f.UncompressedSize64)
		if err != nil {
			return importResult{}, err
		}
		unpacked += n + rowOverhead
	}
	if err := h.RequireRoom(ctx, unpacked); err != nil {
		return importResult{}, err
	}
	now := h.Now().UnixMilli()
	items, err := readItems(ctx, zr, now)
	if err != nil {
		return importResult{}, err
	}
	im := &importer{ctx: ctx, owner: owner, now: now,
		res: importResult{Skipped: []skippedJSON{}, Simplified: []simplifiedJSON{}}}
	err = inImportTx(ctx, h, func(tx *sql.Tx) error {
		im.tx = tx
		defer im.closeStatements()
		var count, bytes int64
		if !replace {
			var err error
			if count, bytes, err = totals(ctx, tx, owner); err != nil {
				return err
			}
		}
		if err := im.load(items, replace); err != nil {
			return err
		}
		if err := im.plan(items); err != nil {
			return err
		}
		if err := im.check(count, bytes); err != nil {
			return err
		}
		// The notes are indexed after the commit, in small batches
		// (indexer.go): the text index no longer holds the write lock.
		if err := deferIndex(ctx, tx); err != nil {
			return err
		}
		if replace {
			if err := wipeNotes(ctx, tx, h, owner); err != nil {
				return err
			}
		}
		if err := im.write(); err != nil {
			return err
		}
		return indexNow(ctx, tx)
	})
	if err == nil {
		// The import is committed: its WAL goes into the database now,
		// not in the next write of someone else (indexer.go, checkpoint).
		if cerr := checkpoint(ctx, h.DB()); cerr != nil {
			h.Logger().Warn("notes import: the checkpoint failed", "error", cerr.Error())
		}
	}
	return im.res, err
}

// importCache is the page cache, in KiB, of the connection of an import while
// it writes: with the default one (2 MiB), SQLite writes the pages of the
// transaction out again and again before its end, under the write lock.
const importCache = 64 << 10

// inImportTx runs fn in a transaction of a connection of its own, whose page
// cache is importCache while it runs, then as it was.
func inImportTx(ctx context.Context, h addon.Host, fn func(tx *sql.Tx) error) error {
	conn, err := h.DB().Conn(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = conn.Close() }()
	var cache int64
	if err := conn.QueryRowContext(ctx, `PRAGMA cache_size`).Scan(&cache); err != nil {
		return err
	}
	if _, err := conn.ExecContext(ctx, `PRAGMA cache_size = -`+strconv.Itoa(importCache)); err != nil {
		return err
	}
	// Set back even when the request is gone: the connection goes back to
	// the pool. A pragma only, no write.
	defer func() {
		_, _ = conn.ExecContext(context.WithoutCancel(ctx), `PRAGMA cache_size = `+strconv.FormatInt(cache, 10))
	}()
	return inTx(ctx, conn, fn)
}

// totals reads the number of owner's notes and the bytes of their text.
func totals(ctx context.Context, q querier, owner addon.UserID) (count, bytes int64, err error) {
	err = q.QueryRowContext(ctx, `SELECT count(*), COALESCE(SUM(body_bytes), 0) FROM a_notes_notes WHERE owner_id = ?`,
		int64(owner)).Scan(&count, &bytes)
	return count, bytes, err
}

// wipeNotes deletes owner's notes, their links, notebooks and tags.
func wipeNotes(ctx context.Context, tx *sql.Tx, h addon.Host, owner addon.UserID) error {
	rows, err := tx.QueryContext(ctx, `SELECT id FROM a_notes_notes WHERE owner_id = ?`, int64(owner))
	if err != nil {
		return err
	}
	var ids []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			_ = rows.Close()
			return err
		}
		ids = append(ids, id)
	}
	if err := cmpErr(rows.Err(), rows.Close()); err != nil {
		return err
	}
	for _, id := range ids {
		if err := h.Links().UnlinkObjectIn(ctx, tx, strconv.FormatInt(id, 10)); err != nil {
			return err
		}
	}
	for _, q := range []string{
		`DELETE FROM a_notes_note_tags WHERE note_id IN (SELECT id FROM a_notes_notes WHERE owner_id = ?)`,
		`DELETE FROM a_notes_notes WHERE owner_id = ?`,
		`DELETE FROM a_notes_notebooks WHERE owner_id = ?`,
		`DELETE FROM a_notes_tags WHERE owner_id = ?`,
	} {
		if _, err := tx.ExecContext(ctx, q, int64(owner)); err != nil {
			return err
		}
	}
	return nil
}

// renamedNotebook is a notebook whose folder in an export has another name.
type renamedNotebook struct {
	id   int64
	name string
}

// load reads what the plan needs of owner's notes, notebooks and tags, in a
// few queries: nothing for a replace, which starts from none. The text of a
// note is read only when a note of the zip without an identity has its
// title and length, or when a note of the zip names it.
func (im *importer) load(items []item, replace bool) error {
	im.labels = map[string]map[string]int64{"notebooks": {}, "tags": {}}
	im.counted, im.made = map[string]int64{}, map[string][]string{}
	im.nbNames, im.owned, im.byUID = map[int64]string{}, map[int64]*owned{}, map[string]int64{}
	im.texts, im.wanted, im.touched = map[textKey]int{}, map[sizeKey]bool{}, map[int64]bool{}
	for _, it := range items {
		if it.note != nil && it.note.uid == "" {
			im.wanted[sizeKey{it.note.title, it.note.size}] = true
		}
	}
	if replace {
		return nil
	}
	if err := im.loadLabels(); err != nil {
		return err
	}
	rows, err := im.tx.QueryContext(im.ctx, `SELECT id, uid, title, body_bytes, notebook_id, pinned
		FROM a_notes_notes WHERE owner_id = ?`, int64(im.owner))
	if err != nil {
		return err
	}
	for rows.Next() {
		var id int64
		var uid sql.NullString
		o := &owned{}
		if err := rows.Scan(&id, &uid, &o.title, &o.size, &o.notebook, &o.pinned); err != nil {
			_ = rows.Close()
			return err
		}
		im.owned[id] = o
		if uid.Valid {
			im.byUID[uid.String] = id
		}
	}
	if err := cmpErr(rows.Err(), rows.Close()); err != nil {
		return err
	}
	if im.readText, err = im.tx.PrepareContext(im.ctx, `SELECT body FROM a_notes_notes WHERE id = ?`); err != nil {
		return err
	}
	if im.readTags, err = im.tx.PrepareContext(im.ctx, `SELECT tag_id FROM a_notes_note_tags WHERE note_id = ?`); err != nil {
		return err
	}
	for id, o := range im.owned {
		if im.wanted[sizeKey{o.title, o.size}] {
			if err := im.read(id, o); err != nil {
				return err
			}
			im.texts[textKey{o.title, *o.sum}]++
		}
	}
	return nil
}

// read reads the digest of the text and the tags of owner's note id, once.
func (im *importer) read(id int64, o *owned) error {
	if o.sum != nil {
		return nil
	}
	var body string
	if err := im.readText.QueryRowContext(im.ctx, id).Scan(&body); err != nil {
		return err
	}
	sum := sha256.Sum256([]byte(body))
	rows, err := im.readTags.QueryContext(im.ctx, id)
	if err != nil {
		return err
	}
	var tags []int64
	for rows.Next() {
		var t int64
		if err := rows.Scan(&t); err != nil {
			_ = rows.Close()
			return err
		}
		tags = append(tags, t)
	}
	if err := cmpErr(rows.Err(), rows.Close()); err != nil {
		return err
	}
	o.sum, o.tags = &sum, uniqueIDs(tags)
	return nil
}

func (im *importer) closeStatements() {
	for _, s := range []*sql.Stmt{im.readText, im.readTags} {
		if s != nil {
			_ = s.Close()
		}
	}
}

// labelQueries read owner's notebooks or tags.
var labelQueries = map[string]string{
	"notebooks": `SELECT id, name_key, name FROM a_notes_notebooks WHERE owner_id = ? ORDER BY name_key, id`,
	"tags":      `SELECT id, name_key, name FROM a_notes_tags WHERE owner_id = ? ORDER BY name_key, id`,
}

// loadLabels reads owner's notebooks and tags by name key.
func (im *importer) loadLabels() error {
	for _, kind := range []string{"notebooks", "tags"} {
		rows, err := im.tx.QueryContext(im.ctx, labelQueries[kind], int64(im.owner))
		if err != nil {
			return err
		}
		for rows.Next() {
			var id int64
			var key, name string
			if err := rows.Scan(&id, &key, &name); err != nil {
				_ = rows.Close()
				return err
			}
			im.labels[kind][key] = id
			im.counted[kind]++
			if kind == "notebooks" {
				im.nbNames[id] = name
				if safeFileName(name) != name {
					im.renamed = append(im.renamed, renamedNotebook{id, name})
				}
			}
		}
		if err := cmpErr(rows.Err(), rows.Close()); err != nil {
			return err
		}
	}
	return nil
}

// label returns the id of owner's notebook or tag called name, or plans to
// make it (an id under 0) when there is none: the same name, case aside, is
// the same label. A folder named as an export names a notebook whose name
// no file can hold is that notebook.
func (im *importer) label(kind, name string) int64 {
	m := im.labels[kind]
	if id, ok := m[sortKey(name)]; ok {
		return id
	}
	if kind == "notebooks" {
		for _, nb := range im.renamed {
			if folderOf(name, nb.name) {
				return nb.id
			}
		}
	}
	im.made[kind] = append(im.made[kind], name)
	id := -int64(len(im.made[kind]))
	m[sortKey(name)] = id
	return id
}

func (im *importer) skip(name, reason string) {
	if len(im.res.Skipped)+len(im.res.Simplified) >= maxReported {
		im.res.More++
		return
	}
	im.res.Skipped = append(im.res.Skipped, skippedJSON{Name: oneLine(name, maxReportedName), Reason: reason})
}

func (im *importer) simplified(name string, lost ...string) {
	if len(im.res.Skipped)+len(im.res.Simplified) >= maxReported {
		im.res.More++
		return
	}
	im.res.Simplified = append(im.res.Simplified, simplifiedJSON{Name: oneLine(name, maxReportedName), Lost: lost})
}

// maxReportedName bounds a name in the answer, in characters.
const maxReportedName = 100

// plan decides, entry by entry and in the zip's order, what each becomes:
// added, updated, unchanged, or left out; it writes nothing.
func (im *importer) plan(items []item) error {
	for _, it := range items {
		switch {
		case it.skip != "":
			im.skip(it.name, it.skip)
		case it.folder != "":
			im.label("notebooks", it.folder)
		case it.note != nil:
			if err := im.planNote(it.note); err != nil {
				return err
			}
		}
	}
	return nil
}

// planNote plans one note of the zip.
func (im *importer) planNote(n *incoming) error {
	target, found := im.match(n)
	if found && n.uid == "" {
		// The same title and text, without an identity: already there,
		// and nothing is made for it (no notebook).
		im.res.Unchanged++
		return nil
	}
	if found && im.touched[target] {
		// Another identity of a note this zip already names.
		im.skip(n.shown, "duplicate")
		return nil
	}
	var o *owned
	var nb sql.NullInt64
	folder := n.folder
	if found {
		o = im.owned[target]
		if name, ok := im.nbNames[o.notebook.Int64]; o.notebook.Valid && ok && folderOf(folder, name) {
			// The folder an export gave this notebook: the note stays in it,
			// even when its name had characters a file name cannot hold.
			nb, folder = o.notebook, ""
		}
	}
	if folder != "" {
		nb = sql.NullInt64{Int64: im.label("notebooks", folder), Valid: true}
	}
	tags := make([]int64, 0, len(n.tags))
	for _, t := range n.tags {
		tags = append(tags, im.label("tags", t))
	}
	tags = uniqueIDs(tags)
	key := textKey{n.title, n.sum}
	if !found {
		im.writes = append(im.writes, write{n: n, notebook: nb, tags: tags})
		im.addNotes++
		im.addBytes += n.size
		im.texts[key]++
		im.res.Added++
	} else {
		im.touched[target] = true
		if err := im.read(target, o); err != nil {
			return err
		}
		if o.title == n.title && *o.sum == n.sum && o.notebook == nb && o.pinned == n.pinned && slices.Equal(o.tags, tags) {
			im.res.Unchanged++
		} else {
			im.writes = append(im.writes, write{n: n, target: target, notebook: nb, tags: tags})
			im.addBytes += n.size - o.size
			if im.wanted[sizeKey{o.title, o.size}] {
				im.texts[textKey{o.title, *o.sum}]--
			}
			im.texts[key]++
			im.res.Updated++
		}
	}
	if n.nested {
		im.simplified(n.shown, "nested_folder")
	}
	return nil
}

// cleanUID keeps an identity of a header that is short and printable, ""
// otherwise (the note is then matched as one without an identity).
func cleanUID(s string) string {
	s = strings.TrimSpace(s)
	if s == "" || len(s) > 255 || cleanText(s, 255) != s {
		return ""
	}
	return s
}

// match finds owner's note the imported one is: by its identity (a uid of
// owner's, or "<id>@orrby" of one of owner's notes), or, without one, by the
// same title and text, in memory, where the notes this import writes count
// too.
func (im *importer) match(n *incoming) (int64, bool) {
	if n.uid == "" {
		return 0, im.texts[textKey{n.title, n.sum}] > 0
	}
	if id, ok := im.byUID[n.uid]; ok {
		return id, true
	}
	if local, ok := parseOrrbyUID(n.uid); ok && im.owned[local] != nil {
		return local, true
	}
	return 0, false
}

// check refuses an import that would take the account over a ceiling,
// before anything is written. In a replace, the account starts from none.
func (im *importer) check(count, bytes int64) error {
	if after := count + im.addNotes; after > MaxNotesPerAccount {
		return &overLimit{Unit: "notes", Existing: count, Adding: im.addNotes, Limit: MaxNotesPerAccount}
	}
	if after := bytes + im.addBytes; after > MaxBytesPerAccount && after > bytes {
		return &overLimit{Unit: "bytes", Existing: bytes, Adding: im.addBytes, Limit: MaxBytesPerAccount}
	}
	for _, kind := range []string{"notebooks", "tags"} {
		existing, adding, limit := im.counted[kind], int64(len(im.made[kind])), labelLimits[kind]
		if adding > 0 && existing+adding > limit {
			return &overLimit{Unit: kind, Existing: existing, Adding: adding, Limit: limit}
		}
	}
	return nil
}

// write makes the planned labels, then writes the planned notes, with
// statements prepared once. The triggers of a_notes_notes queue the notes
// for the text index (deferIndex).
func (im *importer) write() error {
	var stmts []*sql.Stmt
	defer func() {
		for _, s := range stmts {
			_ = s.Close()
		}
	}()
	prepare := func(q string) (*sql.Stmt, error) {
		s, err := im.tx.PrepareContext(im.ctx, q)
		if err == nil {
			stmts = append(stmts, s)
		}
		return s, err
	}
	made := map[string][]int64{}
	for _, kind := range []string{"notebooks", "tags"} {
		if len(im.made[kind]) == 0 {
			continue
		}
		ins, err := prepare(labelTables[kind].insert)
		if err != nil {
			return err
		}
		for _, name := range im.made[kind] {
			res, err := ins.ExecContext(im.ctx, int64(im.owner), name, sortKey(name), im.now)
			if err != nil {
				return err
			}
			id, err := res.LastInsertId()
			if err != nil {
				return err
			}
			made[kind] = append(made[kind], id)
		}
	}
	if len(im.writes) == 0 {
		return nil
	}
	resolve := func(kind string, id int64) int64 {
		if id < 0 {
			return made[kind][-id-1]
		}
		return id
	}
	insert, err := prepare(`INSERT INTO a_notes_notes
		(id, owner_id, notebook_id, title, title_key, body, body_bytes, pinned, created_at, updated_at, uid)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?) ON CONFLICT (id) DO NOTHING`)
	if err != nil {
		return err
	}
	update, err := prepare(`UPDATE a_notes_notes SET title = ?, title_key = ?, body = ?, body_bytes = ?,
		notebook_id = ?, pinned = ?, updated_at = ? WHERE id = ? AND owner_id = ?`)
	if err != nil {
		return err
	}
	untag, err := prepare(`DELETE FROM a_notes_note_tags WHERE note_id = ?`)
	if err != nil {
		return err
	}
	tag, err := prepare(`INSERT INTO a_notes_note_tags (note_id, tag_id) VALUES (?, ?)`)
	if err != nil {
		return err
	}
	for _, w := range im.writes {
		if err := im.ctx.Err(); err != nil {
			return err
		}
		n := w.n
		body, err := n.text()
		if err != nil {
			return err
		}
		if w.notebook.Valid {
			w.notebook.Int64 = resolve("notebooks", w.notebook.Int64)
		}
		id := w.target
		if id == 0 {
			if id, err = insertWith(im.ctx, insert, im.owner, n, body, w.notebook); err != nil {
				return err
			}
		} else {
			if _, err := update.ExecContext(im.ctx, n.title, sortKey(n.title), body, len(body), w.notebook, n.pinned,
				n.changed, id, int64(im.owner)); err != nil {
				return err
			}
			if _, err := untag.ExecContext(im.ctx, id); err != nil {
				return err
			}
		}
		tags := make([]int64, len(w.tags))
		for i, t := range w.tags {
			tags[i] = resolve("tags", t)
		}
		for _, t := range uniqueIDs(tags) {
			if _, err := tag.ExecContext(im.ctx, id, t); err != nil {
				return err
			}
		}
	}
	return nil
}

// insertWith inserts the new note n with its identity and a new random id,
// drawn again on the rare collision, and returns the id.
func insertWith(ctx context.Context, insert *sql.Stmt, owner addon.UserID, n *incoming, body string, notebook sql.NullInt64) (int64, error) {
	uid := sql.NullString{String: n.uid, Valid: n.uid != ""}
	for range 8 {
		id := newNoteID()
		res, err := insert.ExecContext(ctx, id, int64(owner), notebook, n.title, sortKey(n.title), body, len(body),
			n.pinned, n.created, n.updated, uid)
		if err != nil {
			return 0, err
		}
		if k, err := res.RowsAffected(); err != nil {
			return 0, err
		} else if k == 1 {
			return id, nil
		}
	}
	return 0, errors.New("notes: no free note id")
}
