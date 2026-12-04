package notes

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/quelquun667/orrby/internal/addon"
)

// The limits of the API (web/src/lib/addons/notes/types.ts).
const (
	maxTitle       = 300 // characters of a title
	maxNotebook    = 100 // characters of a notebook's name
	maxTag         = 50  // characters of a tag
	maxTagsPerNote = 100
	maxQuery       = 200 // characters of a search
	defaultLimit   = 50
	maxLimit       = 100
	searchLimit    = 20
	// maxRequest bounds a note's request: a 1 MiB body may take six times
	// more once escaped in JSON ("\u0001").
	maxRequest = 6*MaxBody + 64<<10
	// maxSmallRequest bounds the other requests.
	maxSmallRequest = 4 << 10
)

// Handler serves the Notes API under /api/v1/addons/notes/ (the routes and
// their answers are in web/src/lib/addons/notes/types.ts). Every route
// that names a note, notebook or tag of another account answers 404
// not_found, byte for byte as for one that does not exist.
func (a *Addon) Handler() http.Handler {
	mux := http.NewServeMux()
	route := func(pattern string, fn func(w http.ResponseWriter, r *http.Request, h addon.Host, caller addon.Account)) {
		mux.HandleFunc(pattern, func(w http.ResponseWriter, r *http.Request) {
			h, err := a.h()
			if err != nil {
				writeError(w, http.StatusServiceUnavailable, "addon_in_error", "the Notes addon is stopped")
				return
			}
			caller, ok := h.Caller(r.Context())
			if !ok {
				writeError(w, http.StatusUnauthorized, "unauthenticated", "no session")
				return
			}
			fn(w, r, h, caller)
		})
	}
	route("GET /notes", a.listNotes)
	route("POST /notes", a.createNote)
	route("GET /notes/{id}", a.getNote)
	route("PATCH /notes/{id}", a.updateNote)
	route("DELETE /notes/{id}", a.deleteNote)
	route("GET /notes/{id}/links", a.noteLinks)
	route("PUT /notes/{id}/links/{node}", a.linkNote)
	route("DELETE /notes/{id}/links/{link}", a.unlinkNote)
	route("GET /search", a.searchNotes)
	route("GET /export", a.exportNotes)
	route("POST /import/merge", a.importNotes(false))
	route("POST /import/replace", a.importNotes(true))
	for _, kind := range []string{"notebooks", "tags"} {
		route("GET /"+kind, a.listLabels(kind))
		route("POST /"+kind, a.createLabel(kind))
		route("PATCH /"+kind+"/{id}", a.renameLabel(kind))
		route("DELETE /"+kind+"/{id}", a.deleteLabel(kind))
	}
	mux.HandleFunc("/", func(w http.ResponseWriter, _ *http.Request) {
		writeError(w, http.StatusNotFound, "not_found", "no such route")
	})
	return mux
}

// The JSON of the API (types.ts).
type (
	noteJSON struct {
		ID         string  `json:"id"`
		Title      string  `json:"title"`
		Body       *string `json:"body,omitempty"`
		Excerpt    *string `json:"excerpt,omitempty"`
		NotebookID *int64  `json:"notebookId"`
		TagIDs     []int64 `json:"tagIds"`
		Pinned     bool    `json:"pinned"`
		Created    string  `json:"created"`
		Updated    string  `json:"updated"`
		// LinkedFolders is in the list only (not the single note): the
		// folders the note is linked to that are live or in the trash, as
		// the caller sees them, so the screen can group by folder without
		// reading the links of each note.
		LinkedFolders *[]folderJSON `json:"linkedFolders,omitempty"`
	}
	folderJSON struct {
		NodeID  string `json:"nodeId"`
		Name    string `json:"name"`
		Path    string `json:"path"`
		Trashed bool   `json:"trashed"`
	}
	labelJSON struct {
		ID      int64  `json:"id"`
		Name    string `json:"name"`
		Notes   int64  `json:"notes"`
		Created string `json:"created"`
	}
	linkJSON struct {
		LinkID int64           `json:"linkId"`
		State  addon.LinkState `json:"state"`
		NodeID *string         `json:"nodeId"`
		Name   *string         `json:"name"`
		Path   *string         `json:"path"`
		IsDir  *bool           `json:"isDir"`
	}
	hitJSON struct {
		ID         string `json:"id"`
		Title      string `json:"title"`
		Snippet    string `json:"snippet"`
		NotebookID *int64 `json:"notebookId"`
		Updated    string `json:"updated"`
	}
)

func stamp(ms int64) string { return time.UnixMilli(ms).UTC().Format("2006-01-02T15:04:05.000Z07:00") }

func nullID(v sql.NullInt64) *int64 {
	if !v.Valid {
		return nil
	}
	return &v.Int64
}

func toJSON(n note, full bool) noteJSON {
	j := noteJSON{ID: strconv.FormatInt(n.id, 10), Title: n.title, NotebookID: nullID(n.notebook),
		TagIDs: n.tags, Pinned: n.pinned, Created: stamp(n.created), Updated: stamp(n.updated)}
	if j.TagIDs == nil {
		j.TagIDs = []int64{}
	}
	if full {
		j.Body = &n.body
	} else {
		ex := oneLine(n.body, 160)
		j.Excerpt = &ex
	}
	return j
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

type errorDetail struct {
	Code    string            `json:"code"`
	Message string            `json:"message"`
	Fields  map[string]string `json:"fields,omitempty"`
}

func writeError(w http.ResponseWriter, status int, code, message string) {
	writeJSON(w, status, struct {
		Error errorDetail `json:"error"`
	}{errorDetail{Code: code, Message: message}})
}

func writeFields(w http.ResponseWriter, fields map[string]string) {
	writeJSON(w, http.StatusUnprocessableEntity, struct {
		Error errorDetail `json:"error"`
	}{errorDetail{Code: "validation", Message: "invalid fields", Fields: fields}})
}

// fail answers the error of a store call: 404 for errNotFound (another
// account's object included), 500 otherwise, logged.
func fail(w http.ResponseWriter, h addon.Host, err error) {
	switch {
	case errors.Is(err, errNotFound), errors.Is(err, addon.ErrNotFound):
		writeError(w, http.StatusNotFound, "not_found", "not found")
	case errors.Is(err, errNameTaken):
		writeError(w, http.StatusConflict, "notes_name_taken", "the name is taken")
	case errors.Is(err, addon.ErrTooManyLinks):
		writeError(w, http.StatusConflict, "notes_too_many_links", "the note has too many links")
	case errors.Is(err, errTooManyNotes):
		writeError(w, http.StatusConflict, "notes_too_many_notes", "you have reached the limit of 20,000 notes")
	case errors.Is(err, errTooMuchText):
		writeError(w, http.StatusConflict, "notes_too_much_text", "your notes have reached the limit of 256 MiB of text")
	case errors.Is(err, addon.ErrDiskFull):
		// 507, with no figure: the free room of the disk is not for everyone.
		writeError(w, http.StatusInsufficientStorage, "notes_disk_full", "the server does not have enough free space")
	case errors.Is(err, addon.ErrStopped):
		writeError(w, http.StatusServiceUnavailable, "addon_in_error", "the Notes addon is stopped")
	default:
		h.Logger().Error("notes request failed", "err", err)
		writeError(w, http.StatusInternalServerError, "internal", "internal error")
	}
}

// decode reads one JSON object of at most limit bytes into v, unknown
// fields refused. A body over the limit is 413 notes_body_too_large.
func decode(w http.ResponseWriter, r *http.Request, limit int64, v any) bool {
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, limit))
	dec.DisallowUnknownFields()
	err := dec.Decode(v)
	if err == nil && !errors.Is(dec.Decode(&struct{}{}), io.EOF) {
		err = errors.New("trailing data")
	}
	if err == nil {
		return true
	}
	if mbe := (*http.MaxBytesError)(nil); errors.As(err, &mbe) {
		writeError(w, http.StatusRequestEntityTooLarge, "notes_body_too_large", "request too large")
		return false
	}
	writeError(w, http.StatusBadRequest, "bad_request", "invalid JSON body")
	return false
}

// optID is a JSON field that may be absent, null or a number.
type optID struct {
	set, null bool
	v         int64
}

func (o *optID) UnmarshalJSON(b []byte) error {
	o.set = true
	if string(b) == "null" {
		o.null = true
		return nil
	}
	return json.Unmarshal(b, &o.v)
}

// noteInput is the body of POST and PATCH /notes: every field optional.
type noteInput struct {
	Title      *string  `json:"title"`
	Body       *string  `json:"body"`
	NotebookID optID    `json:"notebookId"`
	TagIDs     *[]int64 `json:"tagIds"`
	Pinned     *bool    `json:"pinned"`
}

// textField checks a title or name: at most max characters, no control
// character and no invisible format character. It returns the field code
// of the problem, or "".
func textField(s string, max int, required bool) string {
	switch {
	case required && strings.TrimSpace(s) == "":
		return "required"
	case utf8.RuneCountInString(s) > max:
		return "too_long"
	case strings.ContainsFunc(s, func(r rune) bool { return unicode.IsControl(r) || isHiddenFormat(r) }):
		return "invalid"
	}
	return ""
}

// isHiddenFormat reports an invisible format character (Unicode Cf), as
// the core refuses them in file names: bidi controls such as U+202E make a
// title or a notebook read otherwise than it is written, and zero-width
// characters make two names that look the same ("Travail" twice). The two
// joiners U+200C and U+200D are allowed: emoji and scripts such as Persian
// need them. The text of a note may hold any of them.
func isHiddenFormat(r rune) bool {
	return r != '\u200C' && r != '\u200D' && unicode.Is(unicode.Cf, r)
}

// check validates the input; it writes the answer and returns false on a
// problem.
func (in *noteInput) check(w http.ResponseWriter) bool {
	if in.Body != nil && len(*in.Body) > MaxBody {
		writeError(w, http.StatusRequestEntityTooLarge, "notes_body_too_large", "the text is over 1 MiB")
		return false
	}
	fields := map[string]string{}
	if in.Title != nil {
		*in.Title = strings.TrimSpace(*in.Title)
		if c := textField(*in.Title, maxTitle, false); c != "" {
			fields["title"] = c
		}
	}
	if in.NotebookID.set && !in.NotebookID.null && in.NotebookID.v <= 0 {
		fields["notebookId"] = "invalid"
	}
	if in.TagIDs != nil {
		*in.TagIDs = uniqueIDs(*in.TagIDs)
		if len(*in.TagIDs) > maxTagsPerNote {
			fields["tagIds"] = "too_long"
		} else if len(*in.TagIDs) > 0 && (*in.TagIDs)[0] <= 0 {
			fields["tagIds"] = "invalid"
		}
	}
	if len(fields) > 0 {
		writeFields(w, fields)
		return false
	}
	return true
}

// txBeginner opens a transaction: the addon's database, or one connection
// of it (an import, with a page cache of its own).
type txBeginner interface {
	BeginTx(ctx context.Context, opts *sql.TxOptions) (*sql.Tx, error)
}

// inTx runs fn in a transaction of db, on ctx: always the request's own
// context, which a change of the account cancels (BeginTx then fails).
func inTx(ctx context.Context, db txBeginner, fn func(tx *sql.Tx) error) error {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	if err := fn(tx); err != nil {
		_ = tx.Rollback()
		return err
	}
	return tx.Commit()
}

// applyRefs checks that the notebook and tags of in are the caller's.
func applyRefs(ctx context.Context, tx *sql.Tx, caller addon.Account, in noteInput) error {
	if in.NotebookID.set && !in.NotebookID.null {
		if err := ownedObject(ctx, tx, "a_notes_notebooks", caller, in.NotebookID.v, Edit); err != nil {
			return err
		}
	}
	if in.TagIDs != nil {
		return checkTags(ctx, tx, caller, *in.TagIDs)
	}
	return nil
}

func (a *Addon) createNote(w http.ResponseWriter, r *http.Request, h addon.Host, caller addon.Account) {
	var in noteInput
	if !decode(w, r, maxRequest, &in) || !in.check(w) {
		return
	}
	now := h.Now().UnixMilli()
	n := note{owner: caller.ID, created: now, updated: now}
	if in.Title != nil {
		n.title = *in.Title
	}
	if in.Body != nil {
		n.body = *in.Body
	}
	if in.Pinned != nil {
		n.pinned = *in.Pinned
	}
	if in.NotebookID.set && !in.NotebookID.null {
		n.notebook = sql.NullInt64{Int64: in.NotebookID.v, Valid: true}
	}
	if in.TagIDs != nil {
		n.tags = *in.TagIDs
	}
	err := inTx(r.Context(), h.DB(), func(tx *sql.Tx) error {
		if err := applyRefs(r.Context(), tx, caller, in); err != nil {
			return err
		}
		if err := checkCeilings(r.Context(), tx, caller.ID, 1, int64(len(n.body))); err != nil {
			return err
		}
		if err := h.RequireRoom(r.Context(), int64(len(n.body)+len(n.title)+rowOverhead)); err != nil {
			return err
		}
		id, err := insertNote(r.Context(), tx, n)
		if err != nil {
			return err
		}
		n.id = id
		return setTags(r.Context(), tx, id, n.tags)
	})
	if err != nil {
		fail(w, h, err)
		return
	}
	writeJSON(w, http.StatusCreated, toJSON(n, true))
}

func (a *Addon) getNote(w http.ResponseWriter, r *http.Request, h addon.Host, caller addon.Account) {
	n, err := ownedNote(r.Context(), h.DB(), caller, r.PathValue("id"), View)
	if err != nil {
		fail(w, h, err)
		return
	}
	writeJSON(w, http.StatusOK, toJSON(n, true))
}

func (a *Addon) updateNote(w http.ResponseWriter, r *http.Request, h addon.Host, caller addon.Account) {
	var in noteInput
	if !decode(w, r, maxRequest, &in) || !in.check(w) {
		return
	}
	var n note
	err := inTx(r.Context(), h.DB(), func(tx *sql.Tx) error {
		var err error
		if n, err = ownedNote(r.Context(), tx, caller, r.PathValue("id"), Edit); err != nil {
			return err
		}
		if err := applyRefs(r.Context(), tx, caller, in); err != nil {
			return err
		}
		edited := false
		if in.Title != nil && *in.Title != n.title {
			n.title, edited = *in.Title, true
		}
		if in.Body != nil && *in.Body != n.body {
			// Only a text that grows counts against the ceilings and the
			// disk: cutting a note down always works.
			if grow := int64(len(*in.Body) - len(n.body)); grow > 0 {
				if err := checkCeilings(r.Context(), tx, caller.ID, 0, grow); err != nil {
					return err
				}
				if err := h.RequireRoom(r.Context(), grow); err != nil {
					return err
				}
			}
			n.body, edited = *in.Body, true
		}
		if in.NotebookID.set {
			nb := sql.NullInt64{Int64: in.NotebookID.v, Valid: !in.NotebookID.null}
			edited = edited || nb != n.notebook
			n.notebook = nb
		}
		if in.TagIDs != nil {
			edited = edited || !equalIDs(*in.TagIDs, n.tags)
			n.tags = *in.TagIDs
			if err := setTags(r.Context(), tx, n.id, n.tags); err != nil {
				return err
			}
		}
		if in.Pinned != nil {
			n.pinned = *in.Pinned // pinning is not an edit: the date stays
		}
		if edited {
			n.updated = h.Now().UnixMilli()
		}
		_, err = tx.ExecContext(r.Context(), `UPDATE a_notes_notes SET title = ?, title_key = ?, body = ?,
			body_bytes = ?, notebook_id = ?, pinned = ?, updated_at = ? WHERE id = ? AND owner_id = ?`,
			n.title, sortKey(n.title), n.body, len(n.body), n.notebook, n.pinned, n.updated, n.id, int64(caller.ID))
		return err
	})
	if err != nil {
		fail(w, h, err)
		return
	}
	writeJSON(w, http.StatusOK, toJSON(n, true))
}

func equalIDs(a, b []int64) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func (a *Addon) deleteNote(w http.ResponseWriter, r *http.Request, h addon.Host, caller addon.Account) {
	var n note
	err := inTx(r.Context(), h.DB(), func(tx *sql.Tx) error {
		var err error
		if n, err = ownedNote(r.Context(), tx, caller, r.PathValue("id"), Delete); err != nil {
			return err
		}
		if _, err = tx.ExecContext(r.Context(), `DELETE FROM a_notes_notes WHERE id = ? AND owner_id = ?`, n.id, int64(caller.ID)); err != nil {
			return err
		}
		// The links go with the note, in the same transaction: either both
		// are gone or neither, so no link outlives its note.
		return h.Links().UnlinkObjectIn(r.Context(), tx, strconv.FormatInt(n.id, 10))
	})
	if err != nil {
		fail(w, h, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// listNotes serves GET /notes?sort=&order=&notebook=&tag=&node=&cursor=&limit=.
func (a *Addon) listNotes(w http.ResponseWriter, r *http.Request, h addon.Host, caller addon.Account) {
	qv := r.URL.Query()
	l := listQuery{owner: caller.ID, sort: qv.Get("sort"), limit: defaultLimit}
	if l.sort == "" {
		l.sort = "updated"
	}
	bad := func() { writeError(w, http.StatusBadRequest, "bad_request", "invalid query") }
	if _, ok := sorts[l.sort]; !ok {
		bad()
		return
	}
	switch qv.Get("order") {
	case "":
		l.desc = l.sort != "title"
	case "asc":
	case "desc":
		l.desc = true
	default:
		bad()
		return
	}
	if s := qv.Get("limit"); s != "" {
		n, err := strconv.Atoi(s)
		if err != nil || n < 1 || n > maxLimit {
			bad()
			return
		}
		l.limit = n
	}
	if s := qv.Get("notebook"); s == "none" {
		l.notebook = -1
	} else if s != "" {
		n, err := strconv.ParseInt(s, 10, 64)
		if err != nil || n <= 0 {
			bad()
			return
		}
		l.notebook = n
	}
	if s := qv.Get("tag"); s != "" {
		n, err := strconv.ParseInt(s, 10, 64)
		if err != nil || n <= 0 {
			bad()
			return
		}
		l.tag = n
	}
	if s := qv.Get("cursor"); s != "" {
		c, err := decodeCursor(s)
		if err != nil || c.Sort != l.sort || c.Desc != l.desc {
			bad()
			return
		}
		l.after = &c
	}
	if node := qv.Get("node"); node != "" {
		// The notes linked to a node the caller may read (404 otherwise);
		// the owner filter of the listing keeps the caller's own.
		ids, err := h.Links().OfNode(r.Context(), caller.ID, node)
		if err != nil {
			fail(w, h, err)
			return
		}
		s := idsJSON(ids)
		l.linked = &s
	}
	notes, next, err := listNotes(r.Context(), h.DB(), l)
	if err != nil {
		fail(w, h, err)
		return
	}
	out := struct {
		Notes      []noteJSON `json:"notes"`
		NextCursor *string    `json:"nextCursor"`
	}{Notes: make([]noteJSON, len(notes))}
	ids := make([]string, len(notes))
	for i, n := range notes {
		ids[i] = strconv.FormatInt(n.id, 10)
	}
	linked, err := h.Links().OfObjects(r.Context(), caller.ID, ids)
	if err != nil {
		fail(w, h, err)
		return
	}
	for i, n := range notes {
		out.Notes[i] = toJSON(n, false)
		folders := linkedFolders(linked[ids[i]])
		out.Notes[i].LinkedFolders = &folders
	}
	if next != nil {
		c := next.encode()
		out.NextCursor = &c
	}
	writeJSON(w, http.StatusOK, out)
}

// linkedFolders keeps the folders among a note's links: the ones that are
// still there, live or in the trash, in link order. A file, a link to a node
// gone for good and one the caller may not see are left out.
func linkedFolders(nodes []addon.LinkedNode) []folderJSON {
	out := []folderJSON{}
	for _, ln := range nodes {
		if !ln.IsDir || (ln.State != addon.LinkLive && ln.State != addon.LinkTrashed) {
			continue
		}
		out = append(out, folderJSON{NodeID: ln.NodeID, Name: ln.Name, Path: ln.Path, Trashed: ln.State == addon.LinkTrashed})
	}
	return out
}

func (a *Addon) noteLinks(w http.ResponseWriter, r *http.Request, h addon.Host, caller addon.Account) {
	n, err := ownedNote(r.Context(), h.DB(), caller, r.PathValue("id"), View)
	if err != nil {
		fail(w, h, err)
		return
	}
	nodes, err := h.Links().OfObject(r.Context(), caller.ID, strconv.FormatInt(n.id, 10))
	if err != nil {
		fail(w, h, err)
		return
	}
	out := struct {
		Links []linkJSON `json:"links"`
	}{Links: make([]linkJSON, len(nodes))}
	for i, ln := range nodes {
		j := linkJSON{LinkID: ln.LinkID, State: ln.State}
		if ln.State == addon.LinkLive || ln.State == addon.LinkTrashed {
			j.NodeID, j.Name, j.Path, j.IsDir = &ln.NodeID, &ln.Name, &ln.Path, &ln.IsDir
		}
		out.Links[i] = j
	}
	writeJSON(w, http.StatusOK, out)
}

func (a *Addon) linkNote(w http.ResponseWriter, r *http.Request, h addon.Host, caller addon.Account) {
	n, err := ownedNote(r.Context(), h.DB(), caller, r.PathValue("id"), Link)
	if err != nil {
		fail(w, h, err)
		return
	}
	// The core checks that the caller may read the node (404 otherwise).
	if err := h.Links().Link(r.Context(), caller.ID, strconv.FormatInt(n.id, 10), r.PathValue("node")); err != nil {
		fail(w, h, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (a *Addon) unlinkNote(w http.ResponseWriter, r *http.Request, h addon.Host, caller addon.Account) {
	n, err := ownedNote(r.Context(), h.DB(), caller, r.PathValue("id"), Link)
	if err != nil {
		fail(w, h, err)
		return
	}
	linkID, err := strconv.ParseInt(r.PathValue("link"), 10, 64)
	if err != nil || linkID <= 0 {
		fail(w, h, errNotFound)
		return
	}
	// Unlink takes the link only when it belongs to this note, which the
	// caller owns: a link id of another note is left alone.
	if err := h.Links().Unlink(r.Context(), strconv.FormatInt(n.id, 10), linkID); err != nil {
		fail(w, h, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// searchNotes serves GET /search?q=&limit=.
func (a *Addon) searchNotes(w http.ResponseWriter, r *http.Request, h addon.Host, caller addon.Account) {
	qv := r.URL.Query()
	q, limit := qv.Get("q"), searchLimit
	if utf8.RuneCountInString(q) > maxQuery {
		writeError(w, http.StatusBadRequest, "bad_request", "query too long")
		return
	}
	if s := qv.Get("limit"); s != "" {
		n, err := strconv.Atoi(s)
		if err != nil || n < 1 || n > maxLimit {
			writeError(w, http.StatusBadRequest, "bad_request", "invalid limit")
			return
		}
		limit = n
	}
	hits, err := search(r.Context(), h.DB(), caller.ID, q, limit)
	if err != nil {
		fail(w, h, err)
		return
	}
	out := struct {
		Notes []hitJSON `json:"notes"`
	}{Notes: make([]hitJSON, len(hits))}
	for i, x := range hits {
		out.Notes[i] = hitJSON{ID: strconv.FormatInt(x.id, 10), Title: x.title, Snippet: x.snippet,
			NotebookID: nullID(x.notebook), Updated: stamp(x.updated)}
	}
	writeJSON(w, http.StatusOK, out)
}

func labelOut(l label) labelJSON {
	return labelJSON{ID: l.id, Name: l.name, Notes: l.notes, Created: stamp(l.created)}
}

func (a *Addon) listLabels(kind string) func(http.ResponseWriter, *http.Request, addon.Host, addon.Account) {
	return func(w http.ResponseWriter, r *http.Request, h addon.Host, caller addon.Account) {
		labels, err := listLabels(r.Context(), h.DB(), kind, caller.ID)
		if err != nil {
			fail(w, h, err)
			return
		}
		out := make([]labelJSON, len(labels))
		for i, l := range labels {
			out[i] = labelOut(l)
		}
		writeJSON(w, http.StatusOK, map[string][]labelJSON{kind: out})
	}
}

// labelName reads {"name": "..."} and checks it.
func labelName(w http.ResponseWriter, r *http.Request, kind string) (string, bool) {
	var in struct {
		Name string `json:"name"`
	}
	if !decode(w, r, maxSmallRequest, &in) {
		return "", false
	}
	in.Name = strings.TrimSpace(in.Name)
	limit := maxNotebook
	if kind == "tags" {
		limit = maxTag
	}
	if c := textField(in.Name, limit, true); c != "" {
		writeFields(w, map[string]string{"name": c})
		return "", false
	}
	return in.Name, true
}

func (a *Addon) createLabel(kind string) func(http.ResponseWriter, *http.Request, addon.Host, addon.Account) {
	return func(w http.ResponseWriter, r *http.Request, h addon.Host, caller addon.Account) {
		name, ok := labelName(w, r, kind)
		if !ok {
			return
		}
		l := label{name: name, created: h.Now().UnixMilli()}
		err := inTx(r.Context(), h.DB(), func(tx *sql.Tx) error {
			if taken, err := nameTaken(r.Context(), tx, kind, caller.ID, name, 0); err != nil || taken {
				return cmpErr(err, errNameTaken)
			}
			var count int64
			if err := tx.QueryRowContext(r.Context(), `SELECT count(*) FROM `+labelTables[kind].table+` WHERE owner_id = ?`,
				int64(caller.ID)).Scan(&count); err != nil {
				return err
			}
			if limit := labelLimits[kind]; count >= limit {
				return &overLimit{Unit: kind, Existing: count, Adding: 1, Limit: limit}
			}
			res, err := tx.ExecContext(r.Context(), labelTables[kind].insert, int64(caller.ID), name, sortKey(name), l.created)
			if err != nil {
				return err
			}
			l.id, err = res.LastInsertId()
			return err
		})
		if ol := (*overLimit)(nil); errors.As(err, &ol) {
			writeOverLimit(w, "notes_over_limit", "you have reached the limit of your "+kind, ol)
			return
		}
		if err != nil {
			fail(w, h, err)
			return
		}
		writeJSON(w, http.StatusCreated, labelOut(l))
	}
}

// cmpErr returns err when set, otherwise fallback.
func cmpErr(err, fallback error) error {
	if err != nil {
		return err
	}
	return fallback
}

func labelID(r *http.Request) (int64, error) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		return 0, errNotFound
	}
	return id, nil
}

func (a *Addon) renameLabel(kind string) func(http.ResponseWriter, *http.Request, addon.Host, addon.Account) {
	return func(w http.ResponseWriter, r *http.Request, h addon.Host, caller addon.Account) {
		id, err := labelID(r)
		if err != nil {
			fail(w, h, err)
			return
		}
		name, ok := labelName(w, r, kind)
		if !ok {
			return
		}
		var l label
		err = inTx(r.Context(), h.DB(), func(tx *sql.Tx) error {
			if err := ownedObject(r.Context(), tx, labelTables[kind].table, caller, id, Edit); err != nil {
				return err
			}
			if taken, err := nameTaken(r.Context(), tx, kind, caller.ID, name, id); err != nil || taken {
				return cmpErr(err, errNameTaken)
			}
			if _, err := tx.ExecContext(r.Context(), labelTables[kind].rename, name, sortKey(name), id, int64(caller.ID)); err != nil {
				return err
			}
			var err error
			l, err = loadLabel(r.Context(), tx, kind, id)
			return err
		})
		if err != nil {
			fail(w, h, err)
			return
		}
		writeJSON(w, http.StatusOK, labelOut(l))
	}
}

// deleteLabel deletes a notebook (its notes stay, without a notebook) or a
// tag (taken off its notes).
func (a *Addon) deleteLabel(kind string) func(http.ResponseWriter, *http.Request, addon.Host, addon.Account) {
	return func(w http.ResponseWriter, r *http.Request, h addon.Host, caller addon.Account) {
		id, err := labelID(r)
		if err == nil {
			err = inTx(r.Context(), h.DB(), func(tx *sql.Tx) error {
				if err := ownedObject(r.Context(), tx, labelTables[kind].table, caller, id, Delete); err != nil {
					return err
				}
				_, err := tx.ExecContext(r.Context(), labelTables[kind].remove, id, int64(caller.ID))
				return err
			})
		}
		if err != nil {
			fail(w, h, err)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}
}
