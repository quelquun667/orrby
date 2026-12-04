package notes

import (
	"archive/zip"
	"context"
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
	Unit     string `json:"unit"` // "notes" or "bytes"
	Existing int64  `json:"existing"`
	Adding   int64  `json:"adding"`
	Limit    int64  `json:"limit"`
}

func (o *overLimit) Error() string { return "notes: the import is over a ceiling of the account" }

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
			writeJSON(w, http.StatusUnprocessableEntity, struct {
				Error struct {
					errorDetail
					*overLimit
				} `json:"error"`
			}{struct {
				errorDetail
				*overLimit
			}{errorDetail{Code: "import_over_limit", Message: "the import would go over the limits of your notes"}, ol}})
			return
		}
		if err != nil {
			fail(w, h, err)
			return
		}
		writeJSON(w, http.StatusOK, res)
	}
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

// importer is one import, inside its transaction.
type importer struct {
	ctx       context.Context
	tx        *sql.Tx
	owner     addon.UserID
	now       int64
	notebooks map[string]int64 // name key → id
	// renamed are the notebooks whose name an export cannot write as it
	// is ("a/b" is written "a_b"), by name.
	renamed []renamedNotebook
	tags    map[string]int64 // name key → id
	res     importResult
}

// runImport imports the notes of zr into owner's, in one transaction:
// replace deletes owner's notes, notebooks and tags first, with the links
// of the notes, as erasing the addon does. The ceilings of the account
// are checked at the end, on what the account would hold.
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
	im := &importer{ctx: ctx, owner: owner, now: h.Now().UnixMilli(),
		res: importResult{Skipped: []skippedJSON{}, Simplified: []simplifiedJSON{}}}
	err := inTx(ctx, h, func(tx *sql.Tx) error {
		im.tx = tx
		if replace {
			if err := wipeNotes(ctx, tx, h, owner); err != nil {
				return err
			}
		}
		count, bytes, err := totals(ctx, tx, owner)
		if err != nil {
			return err
		}
		if err := im.loadLabels(); err != nil {
			return err
		}
		for _, f := range zr.File {
			if err := im.entry(f); err != nil {
				return err
			}
		}
		after, afterBytes, err := totals(ctx, tx, owner)
		if err != nil {
			return err
		}
		if after > MaxNotesPerAccount {
			return &overLimit{Unit: "notes", Existing: count, Adding: after - count, Limit: MaxNotesPerAccount}
		}
		if afterBytes > MaxBytesPerAccount && afterBytes > bytes {
			return &overLimit{Unit: "bytes", Existing: bytes, Adding: afterBytes - bytes, Limit: MaxBytesPerAccount}
		}
		return nil
	})
	return im.res, err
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

// loadLabels reads owner's notebooks and tags by name key.
func (im *importer) loadLabels() error {
	im.notebooks, im.tags = map[string]int64{}, map[string]int64{}
	for _, l := range []struct {
		query     string
		m         map[string]int64
		notebooks bool
	}{
		{`SELECT id, name_key, name FROM a_notes_notebooks WHERE owner_id = ? ORDER BY name_key, id`, im.notebooks, true},
		{`SELECT id, name_key, name FROM a_notes_tags WHERE owner_id = ? ORDER BY name_key, id`, im.tags, false},
	} {
		rows, err := im.tx.QueryContext(im.ctx, l.query, int64(im.owner))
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
			l.m[key] = id
			if l.notebooks && safeFileName(name) != name {
				im.renamed = append(im.renamed, renamedNotebook{id, name})
			}
		}
		if err := cmpErr(rows.Err(), rows.Close()); err != nil {
			return err
		}
	}
	return nil
}

// label returns the id of owner's notebook or tag called name, made when
// there is none: the same name, case aside, is the same label. A folder
// named as an export names a notebook whose name no file can hold is that
// notebook.
func (im *importer) label(kind, name string) (int64, error) {
	m := im.notebooks
	if kind == "tags" {
		m = im.tags
	}
	if id, ok := m[sortKey(name)]; ok {
		return id, nil
	}
	if kind == "notebooks" {
		for _, nb := range im.renamed {
			if folderOf(name, nb.name) {
				return nb.id, nil
			}
		}
	}
	res, err := im.tx.ExecContext(im.ctx, labelTables[kind].insert, int64(im.owner), name, sortKey(name), im.now)
	if err != nil {
		return 0, err
	}
	id, err := res.LastInsertId()
	if err == nil {
		m[sortKey(name)] = id
	}
	return id, err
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

// entry imports one entry of the zip. Only a database error stops the
// import; a file that is not a note is listed and left out.
func (im *importer) entry(f *zip.File) error {
	p := splitZipPath(f.Name)
	if p.Ignore {
		// A folder of the first level is a notebook, even empty.
		if p = splitZipPath(strings.TrimSuffix(f.Name, "/") + "/x.md"); f.FileInfo().IsDir() && !p.Ignore && !p.Bad && !p.Nested {
			if name := cleanText(p.Folder, maxNotebook); name != "" {
				_, err := im.label("notebooks", name)
				return err
			}
		}
		return nil
	}
	stem, isMD := markdownStem(p.File)
	stemTitle := cleanText(stem, maxTitle)
	switch {
	case p.Bad:
		im.skip(p.File, "invalid")
		return nil
	case !isMD:
		im.skip(p.File, "not_markdown")
		return nil
	}
	data, err := readEntry(f, maxEntry)
	switch {
	case errors.Is(err, errEntryTooLarge):
		im.skip(stemTitle, "too_large")
		return nil
	case err != nil || !utf8.Valid(data):
		im.skip(stemTitle, "invalid")
		return nil
	}
	hdr, body := readMarkdown(string(data))
	n := note{owner: im.owner, title: stemTitle, body: body, pinned: hdr.Pinned, created: im.now, updated: im.now}
	if hdr.HasTitle {
		n.title = cleanText(hdr.Title, maxTitle)
	}
	shown := displayTitle(n.title, body)
	switch {
	case len(body) > MaxBody:
		im.skip(shown, "too_large")
		return nil
	case !hdr.Found && strings.TrimSpace(body) == "":
		im.skip(shown, "empty")
		return nil
	}
	// changed is when an updated note last changed: the header's date,
	// or now.
	changed := im.now
	if !hdr.Created.IsZero() {
		n.created, n.updated = hdr.Created.UnixMilli(), hdr.Created.UnixMilli()
	}
	if !hdr.Updated.IsZero() {
		n.updated, changed = hdr.Updated.UnixMilli(), hdr.Updated.UnixMilli()
	}
	var tagNames []string
	seen := map[string]bool{}
	for _, t := range hdr.Tags {
		t = cleanText(strings.TrimPrefix(strings.TrimSpace(t), "#"), maxTag)
		if t != "" && !seen[sortKey(t)] {
			seen[sortKey(t)] = true
			tagNames = append(tagNames, t)
		}
	}
	if len(tagNames) > maxTagsPerNote {
		im.skip(shown, "invalid")
		return nil
	}
	uid := cleanUID(hdr.ID)
	old, found, err := im.match(uid, n)
	if err != nil {
		return err
	}
	if found && uid == "" {
		// The same title and text, without an identity: already there,
		// and nothing is made for it (no notebook).
		im.res.Unchanged++
		return nil
	}
	folder := cleanText(p.Folder, maxNotebook)
	if found {
		var nb sql.NullString
		if old.notebook.Valid {
			if err := im.tx.QueryRowContext(im.ctx, `SELECT name FROM a_notes_notebooks WHERE id = ?`, old.notebook.Int64).Scan(&nb); err != nil {
				return err
			}
		}
		if nb.Valid && folderOf(folder, nb.String) {
			// The folder an export gave this notebook: the note stays in it,
			// even when its name had characters a file name cannot hold.
			n.notebook = old.notebook
			folder = ""
		}
	}
	if folder != "" {
		id, err := im.label("notebooks", folder)
		if err != nil {
			return err
		}
		n.notebook = sql.NullInt64{Int64: id, Valid: true}
	}
	for _, t := range tagNames {
		id, err := im.label("tags", t)
		if err != nil {
			return err
		}
		n.tags = append(n.tags, id)
	}
	n.tags = uniqueIDs(n.tags)
	if found {
		err = im.update(old, n, changed)
	} else {
		err = im.add(n, uid)
	}
	if err != nil {
		return err
	}
	if p.Nested {
		im.simplified(shown, "nested_folder")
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
// owner's, or "<id>@orrby" of one of owner's notes), or, without one, by
// the same title and text.
func (im *importer) match(uid string, n note) (note, bool, error) {
	var id int64
	var err error
	if uid != "" {
		err = im.tx.QueryRowContext(im.ctx, `SELECT id FROM a_notes_notes WHERE owner_id = ? AND uid = ?`, int64(im.owner), uid).Scan(&id)
		if errors.Is(err, sql.ErrNoRows) {
			if local, ok := parseOrrbyUID(uid); ok {
				err = im.tx.QueryRowContext(im.ctx, `SELECT id FROM a_notes_notes WHERE owner_id = ? AND id = ?`, int64(im.owner), local).Scan(&id)
			}
		}
	} else {
		err = im.tx.QueryRowContext(im.ctx, `SELECT id FROM a_notes_notes WHERE owner_id = ? AND title = ?
			AND body_bytes = ? AND body = ? ORDER BY id LIMIT 1`, int64(im.owner), n.title, len(n.body), n.body).Scan(&id)
	}
	if errors.Is(err, sql.ErrNoRows) {
		return note{}, false, nil
	}
	if err != nil {
		return note{}, false, err
	}
	old, err := loadNote(im.ctx, im.tx, id)
	return old, err == nil, err
}

// update writes n over old when they differ: updated, otherwise unchanged.
// The text search follows, by the triggers of a_notes_notes.
// changed is the note's new date of change; its date of creation stays.
func (im *importer) update(old, n note, changed int64) error {
	if old.title == n.title && old.body == n.body && old.notebook == n.notebook && old.pinned == n.pinned &&
		slices.Equal(uniqueIDs(old.tags), n.tags) {
		im.res.Unchanged++
		return nil
	}
	n.updated = changed
	if _, err := im.tx.ExecContext(im.ctx, `UPDATE a_notes_notes SET title = ?, title_key = ?, body = ?, body_bytes = ?,
		notebook_id = ?, pinned = ?, updated_at = ? WHERE id = ? AND owner_id = ?`,
		n.title, sortKey(n.title), n.body, len(n.body), n.notebook, n.pinned, n.updated, old.id, int64(im.owner)); err != nil {
		return err
	}
	if err := setTags(im.ctx, im.tx, old.id, n.tags); err != nil {
		return err
	}
	im.res.Updated++
	return nil
}

// add inserts n with its identity uid ("" for none).
func (im *importer) add(n note, uid string) error {
	id, err := insertNote(im.ctx, im.tx, n)
	if err != nil {
		return err
	}
	if uid != "" {
		if _, err := im.tx.ExecContext(im.ctx, `UPDATE a_notes_notes SET uid = ? WHERE id = ?`, uid, id); err != nil {
			return err
		}
	}
	if err := setTags(im.ctx, im.tx, id, n.tags); err != nil {
		return err
	}
	im.res.Added++
	return nil
}
