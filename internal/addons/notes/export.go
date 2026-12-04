package notes

import (
	"archive/zip"
	"context"
	"database/sql"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/quelquun667/orrby/internal/addon"
)

// exportDeadline is how long an export or an import may take on the wire:
// the server's 60 s would cut a large zip short.
const exportDeadline = 30 * time.Minute

// orrbyUID is the identity an export gives a note that has no uid of its
// own: its id on this server.
func orrbyUID(id int64) string { return strconv.FormatInt(id, 10) + "@orrby" }

// parseOrrbyUID returns the id of an identity "<id>@orrby", and false for
// any other.
func parseOrrbyUID(uid string) (int64, bool) {
	num, ok := strings.CutSuffix(uid, "@orrby")
	if !ok {
		return 0, false
	}
	id, err := strconv.ParseInt(num, 10, 64)
	return id, err == nil && id > 0 && strconv.FormatInt(id, 10) == num
}

// exportRow is a note of an export, without its text.
type exportRow struct {
	id       int64
	uid      sql.NullString
	notebook sql.NullInt64
	title    string
	start    string
	pinned   bool
	created  int64
	updated  int64
}

// exportNotes serves GET /export: a zip of every note of the caller, and
// nothing of anyone else's (the owner filter of each query, which is May
// for the caller's own notes). One folder per notebook, the notes without
// one at the root. It is written as it is read: the notes are listed
// without their text, then each text is read and written alone, all in one
// read transaction, so that the zip is one image of the notes (a note
// changed or deleted meanwhile is exported as it was at the start).
// Reading writes nothing, so a note without a uid is named "<id>@orrby".
func (a *Addon) exportNotes(w http.ResponseWriter, r *http.Request, h addon.Host, caller addon.Account) {
	ctx := r.Context()
	// ReadOnly: a deferred BEGIN, which takes no write lock even with the
	// database's _txlock=immediate.
	db, err := h.DB().BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		fail(w, h, err)
		return
	}
	defer func() { _ = db.Rollback() }()
	folders, err := exportFolders(ctx, db, caller.ID)
	if err != nil {
		fail(w, h, err)
		return
	}
	tags, err := exportTags(ctx, db, caller.ID)
	if err != nil {
		fail(w, h, err)
		return
	}
	rows, err := exportRows(ctx, db, caller.ID)
	if err != nil {
		fail(w, h, err)
		return
	}
	_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(exportDeadline))
	hd := w.Header()
	hd.Set("Content-Type", "application/zip")
	hd.Set("Content-Disposition", `attachment; filename="orrby-notes-`+h.Now().UTC().Format("2006-01-02")+`.zip"`)
	hd.Set("Cache-Control", "no-store")
	hd.Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(http.StatusOK)
	if err := writeExport(ctx, w, db, caller.ID, folders, tags, rows); err != nil {
		// The answer has begun with a 200: it is cut, not ended, so that
		// the browser sees the download fail instead of keeping a zip
		// without its central directory as if it were whole.
		h.Logger().Error("notes export failed", "err", err)
		panic(http.ErrAbortHandler)
	}
}

// exportFolder is a notebook of an export and the names of its files.
type exportFolder struct {
	name  string
	files nameSet
}

// exportFolders names a folder for each of owner's notebooks.
func exportFolders(ctx context.Context, q querier, owner addon.UserID) (map[int64]*exportFolder, error) {
	rows, err := q.QueryContext(ctx, `SELECT id, name FROM a_notes_notebooks WHERE owner_id = ? ORDER BY name_key, id`, int64(owner))
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	root := nameSet{}
	out := map[int64]*exportFolder{}
	for rows.Next() {
		var id int64
		var name string
		if err := rows.Scan(&id, &name); err != nil {
			return nil, err
		}
		out[id] = &exportFolder{name: root.unique(safeFileName(name), ""), files: nameSet{}}
	}
	return out, rows.Err()
}

// exportTags returns the tag names of each of owner's notes, by name.
func exportTags(ctx context.Context, q querier, owner addon.UserID) (map[int64][]string, error) {
	rows, err := q.QueryContext(ctx, `SELECT nt.note_id, t.name FROM a_notes_note_tags nt
		JOIN a_notes_tags t ON t.id = nt.tag_id WHERE t.owner_id = ? ORDER BY nt.note_id, t.name_key, t.id`, int64(owner))
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := map[int64][]string{}
	for rows.Next() {
		var id int64
		var name string
		if err := rows.Scan(&id, &name); err != nil {
			return nil, err
		}
		out[id] = append(out[id], name)
	}
	return out, rows.Err()
}

// exportRows lists owner's notes without their text (its first 400
// characters name an untitled note's file).
func exportRows(ctx context.Context, q querier, owner addon.UserID) ([]exportRow, error) {
	rows, err := q.QueryContext(ctx, `SELECT id, uid, notebook_id, title, substr(body, 1, 400), pinned, created_at, updated_at
		FROM a_notes_notes WHERE owner_id = ? ORDER BY notebook_id, title_key, id`, int64(owner))
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []exportRow
	for rows.Next() {
		var x exportRow
		if err := rows.Scan(&x.id, &x.uid, &x.notebook, &x.title, &x.start, &x.pinned, &x.created, &x.updated); err != nil {
			return nil, err
		}
		out = append(out, x)
	}
	return out, rows.Err()
}

// writeExport writes the zip: a folder entry per notebook (an empty one
// comes back too), then each note.
func writeExport(ctx context.Context, w http.ResponseWriter, q querier, owner addon.UserID,
	folders map[int64]*exportFolder, tags map[int64][]string, rows []exportRow) error {
	zw := zip.NewWriter(w)
	for _, f := range sortedFolders(folders) {
		if _, err := zw.CreateHeader(&zip.FileHeader{Name: f.name + "/", Method: zip.Store}); err != nil {
			return err
		}
	}
	root := nameSet{}
	for _, x := range rows {
		var body string
		// The listing and this read are in one transaction: the note is
		// still there.
		if err := q.QueryRowContext(ctx, `SELECT body FROM a_notes_notes WHERE id = ? AND owner_id = ?`,
			x.id, int64(owner)).Scan(&body); err != nil {
			return err
		}
		names, dir := root, ""
		if f := folders[x.notebook.Int64]; x.notebook.Valid && f != nil {
			names, dir = f.files, f.name+"/"
		}
		stem := safeFileName(displayTitle(x.title, x.start))
		name := dir + names.unique(stem, ".md") + ".md"
		uid := orrbyUID(x.id)
		if x.uid.Valid && x.uid.String != "" {
			uid = x.uid.String
		}
		fw, err := zw.CreateHeader(&zip.FileHeader{Name: name, Method: zip.Deflate, Modified: time.UnixMilli(x.updated).UTC()})
		if err != nil {
			return err
		}
		if err := writeMarkdown(fw, mdNote{ID: uid, Title: x.title, Tags: tags[x.id], Pinned: x.pinned,
			Created: time.UnixMilli(x.created), Updated: time.UnixMilli(x.updated), Body: body}); err != nil {
			return err
		}
	}
	return zw.Close()
}

// sortedFolders returns the folders by name, so that an export is the same
// zip each time.
func sortedFolders(folders map[int64]*exportFolder) []*exportFolder {
	out := make([]*exportFolder, 0, len(folders))
	for _, f := range folders {
		out = append(out, f)
	}
	slices.SortFunc(out, func(a, b *exportFolder) int { return strings.Compare(a.name, b.name) })
	return out
}
