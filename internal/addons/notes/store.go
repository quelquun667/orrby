package notes

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/quelquun667/orrby/internal/addon"
)

// errNotFound: the object does not exist or the caller may not see it; the
// routes answer 404 not_found for both.
var errNotFound = errors.New("notes: not found")

// errNameTaken: a notebook or tag of the caller already has this name.
var errNameTaken = errors.New("notes: name taken")

// querier is the part of *sql.DB and *sql.Tx the queries use.
type querier interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

// note is a row of a_notes_notes with its tags.
type note struct {
	id       int64
	owner    addon.UserID
	notebook sql.NullInt64
	title    string
	body     string // the whole text, or its start in a listing
	pinned   bool
	created  int64
	updated  int64
	tags     []int64
}

// loadNote reads a note by id, whoever owns it: the caller applies May.
func loadNote(ctx context.Context, q querier, id int64) (note, error) {
	var n note
	var owner int64
	err := q.QueryRowContext(ctx, `SELECT id, owner_id, notebook_id, title, body, pinned, created_at, updated_at
		FROM a_notes_notes WHERE id = ?`, id).
		Scan(&n.id, &owner, &n.notebook, &n.title, &n.body, &n.pinned, &n.created, &n.updated)
	if errors.Is(err, sql.ErrNoRows) {
		return note{}, errNotFound
	}
	if err != nil {
		return note{}, err
	}
	n.owner = addon.UserID(owner)
	tags, err := tagsOf(ctx, q, []int64{n.id})
	n.tags = tags[n.id]
	return n, err
}

// ownedNote reads the note {id} and answers errNotFound unless caller may
// do action on it, exactly as when it does not exist. The owner is checked
// before the note is read: a note of another account then costs the one
// query a missing note costs, and its text (up to 1 MiB) and tags are never
// read, so the time of the 404 tells neither that it exists nor its size.
func ownedNote(ctx context.Context, q querier, caller addon.Account, rawID string, action Action) (note, error) {
	id, err := strconv.ParseInt(rawID, 10, 64)
	if err != nil || id <= 0 {
		return note{}, errNotFound
	}
	if err := ownedObject(ctx, q, "a_notes_notes", caller, id, action); err != nil {
		return note{}, err
	}
	n, err := loadNote(ctx, q, id)
	if err != nil {
		return note{}, err
	}
	if !May(caller, n.owner, action) {
		return note{}, errNotFound
	}
	return n, nil
}

// tagsOf returns the tag ids of each note, in one query.
func tagsOf(ctx context.Context, q querier, ids []int64) (map[int64][]int64, error) {
	out := map[int64][]int64{}
	if len(ids) == 0 {
		return out, nil
	}
	b, _ := json.Marshal(ids) // a slice of int64 always marshals
	rows, err := q.QueryContext(ctx, `SELECT note_id, tag_id FROM a_notes_note_tags
		WHERE note_id IN (SELECT value FROM json_each(?)) ORDER BY note_id, tag_id`, string(b))
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var n, t int64
		if err := rows.Scan(&n, &t); err != nil {
			return nil, err
		}
		out[n] = append(out[n], t)
	}
	return out, rows.Err()
}

// ownedObject reads the owner of a notebook or tag and answers errNotFound
// unless caller may do action on it.
func ownedObject(ctx context.Context, q querier, table string, caller addon.Account, id int64, action Action) error {
	var owner int64
	err := q.QueryRowContext(ctx, `SELECT owner_id FROM `+table+` WHERE id = ?`, id).Scan(&owner)
	if errors.Is(err, sql.ErrNoRows) {
		return errNotFound
	}
	if err != nil {
		return err
	}
	if !May(caller, addon.UserID(owner), action) {
		return errNotFound
	}
	return nil
}

// checkTags answers errNotFound unless every tag id is one of caller's
// tags. ids holds no duplicate.
func checkTags(ctx context.Context, q querier, caller addon.Account, ids []int64) error {
	if len(ids) == 0 {
		return nil
	}
	b, _ := json.Marshal(ids) // a slice of int64 always marshals
	var n int
	if err := q.QueryRowContext(ctx, `SELECT count(*) FROM a_notes_tags
		WHERE owner_id = ? AND id IN (SELECT value FROM json_each(?))`, int64(caller.ID), string(b)).Scan(&n); err != nil {
		return err
	}
	if n != len(ids) {
		return errNotFound
	}
	return nil
}

// setTags replaces the tags of a note.
func setTags(ctx context.Context, q querier, noteID int64, ids []int64) error {
	if _, err := q.ExecContext(ctx, `DELETE FROM a_notes_note_tags WHERE note_id = ?`, noteID); err != nil {
		return err
	}
	for _, t := range ids {
		if _, err := q.ExecContext(ctx, `INSERT INTO a_notes_note_tags (note_id, tag_id) VALUES (?, ?)`, noteID, t); err != nil {
			return err
		}
	}
	return nil
}

// maxNoteID bounds the random note ids, so that JavaScript reads them
// exactly (2^53 - 1).
const maxNoteID = 1<<53 - 1

// newNoteID draws a random note id in [1, 2^53 - 1].
func newNoteID() int64 {
	for {
		var b [8]byte
		_, _ = rand.Read(b[:]) // crypto/rand.Read never fails (Go 1.24)
		if id := int64(binary.BigEndian.Uint64(b[:]) & maxNoteID); id > 0 {
			return id
		}
	}
}

// The ceilings of one account. The core's quota counts files only, so
// without them one account could fill the disk with notes: 20 000 notes and
// 256 MiB of text (the sum of the bodies) are far over what a person writes.
const (
	MaxNotesPerAccount = 20000
	MaxBytesPerAccount = 256 << 20
	// MaxNotebooksPerAccount and MaxTagsPerAccount bound the labels of
	// one account, made by hand or by an import.
	MaxNotebooksPerAccount = 1000
	MaxTagsPerAccount      = 10000
	// rowOverhead is what a new note takes on disk besides its text: the
	// row, its indexes and its entry in the search index.
	rowOverhead = 4 << 10
)

// errTooManyNotes: the account has MaxNotesPerAccount notes.
var errTooManyNotes = errors.New("notes: too many notes")

// errTooMuchText: the account's notes hold MaxBytesPerAccount bytes of
// text.
var errTooMuchText = errors.New("notes: too much text")

// checkCeilings refuses a note that would take the account over its
// ceilings: addNotes more notes (0 or 1) and addBytes more bytes of text
// (negative when a note shrinks). A write that shrinks a note, and adds no
// note, always passes, so that a person at the ceiling can still cut down.
// It reads the account's totals from the index of body_bytes, in the
// transaction of the write.
func checkCeilings(ctx context.Context, q querier, owner addon.UserID, addNotes int, addBytes int64) error {
	if addNotes <= 0 && addBytes <= 0 {
		return nil
	}
	var count, total int64
	if err := q.QueryRowContext(ctx, `SELECT count(*), COALESCE(SUM(body_bytes), 0) FROM a_notes_notes
		WHERE owner_id = ?`, int64(owner)).Scan(&count, &total); err != nil {
		return err
	}
	if addNotes > 0 && count+int64(addNotes) > MaxNotesPerAccount {
		return errTooManyNotes
	}
	if addBytes > 0 && total+addBytes > MaxBytesPerAccount {
		return errTooMuchText
	}
	return nil
}

// insertNote inserts n with a new random id, drawn again on the rare
// collision, and returns the id.
func insertNote(ctx context.Context, q querier, n note) (int64, error) {
	for range 8 {
		id := newNoteID()
		res, err := q.ExecContext(ctx, `INSERT INTO a_notes_notes
			(id, owner_id, notebook_id, title, title_key, body, body_bytes, pinned, created_at, updated_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?) ON CONFLICT (id) DO NOTHING`,
			id, int64(n.owner), n.notebook, n.title, sortKey(n.title), n.body, len(n.body), n.pinned, n.created, n.updated)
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

// sortKey is the key a title or name is sorted and compared by.
func sortKey(s string) string { return strings.ToLower(strings.TrimSpace(s)) }

// sorts maps the sort of a listing to its column.
var sorts = map[string]string{"updated": "updated_at", "created": "created_at", "title": "title_key"}

// listQuery is a listing of the caller's notes.
type listQuery struct {
	owner addon.UserID
	sort  string // a key of sorts
	desc  bool
	// notebook: 0 for any, -1 for the notes without a notebook.
	notebook int64
	tag      int64
	// linked, when set, is a JSON array of the note ids linked to a node.
	linked *string
	after  *cursor
	limit  int
}

// cursor is where a page of a listing ends.
type cursor struct {
	Sort   string `json:"s"`
	Desc   bool   `json:"d"`
	Pinned bool   `json:"p"`
	Num    int64  `json:"n,omitempty"`
	Text   string `json:"t,omitempty"`
	ID     int64  `json:"i"`
}

func (c cursor) encode() string {
	b, _ := json.Marshal(c) // plain fields always marshal
	return base64.RawURLEncoding.EncodeToString(b)
}

func decodeCursor(s string) (cursor, error) {
	b, err := base64.RawURLEncoding.DecodeString(s)
	if err != nil {
		return cursor{}, err
	}
	var c cursor
	if err := json.Unmarshal(b, &c); err != nil {
		return cursor{}, err
	}
	if _, ok := sorts[c.Sort]; !ok || c.ID <= 0 {
		return cursor{}, errors.New("notes: bad cursor")
	}
	return c, nil
}

// listNotes returns a page of the owner's notes, pinned first, and the
// cursor of the next page (nil at the end).
func listNotes(ctx context.Context, q querier, l listQuery) ([]note, *cursor, error) {
	col := sorts[l.sort]
	dir, cmp := "ASC", ">"
	if l.desc {
		dir, cmp = "DESC", "<"
	}
	where := []string{"owner_id = ?"}
	args := []any{int64(l.owner)}
	switch {
	case l.notebook > 0:
		where, args = append(where, "notebook_id = ?"), append(args, l.notebook)
	case l.notebook < 0:
		where = append(where, "notebook_id IS NULL")
	}
	if l.tag > 0 {
		where, args = append(where, "id IN (SELECT note_id FROM a_notes_note_tags WHERE tag_id = ?)"), append(args, l.tag)
	}
	if l.linked != nil {
		where, args = append(where, "id IN (SELECT value FROM json_each(?))"), append(args, *l.linked)
	}
	if c := l.after; c != nil {
		var key any = c.Num
		if l.sort == "title" {
			key = c.Text
		}
		where = append(where, fmt.Sprintf("(pinned < ? OR (pinned = ? AND (%[1]s %[2]s ? OR (%[1]s = ? AND id %[2]s ?))))", col, cmp))
		args = append(args, c.Pinned, c.Pinned, key, key, c.ID)
	}
	args = append(args, l.limit+1)
	rows, err := q.QueryContext(ctx, `SELECT id, notebook_id, title, title_key, substr(body, 1, 400), pinned, created_at, updated_at
		FROM a_notes_notes WHERE `+strings.Join(where, " AND ")+
		fmt.Sprintf(" ORDER BY pinned DESC, %[1]s %[2]s, id %[2]s LIMIT ?", col, dir), args...)
	if err != nil {
		return nil, nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []note
	var keys []string
	for rows.Next() {
		var n note
		var key string
		if err := rows.Scan(&n.id, &n.notebook, &n.title, &key, &n.body, &n.pinned, &n.created, &n.updated); err != nil {
			return nil, nil, err
		}
		n.owner = l.owner
		out, keys = append(out, n), append(keys, key)
	}
	if err := rows.Err(); err != nil {
		return nil, nil, err
	}
	var next *cursor
	if len(out) > l.limit {
		out = out[:l.limit]
		last := out[l.limit-1]
		next = &cursor{Sort: l.sort, Desc: l.desc, Pinned: last.pinned, ID: last.id}
		switch l.sort {
		case "title":
			next.Text = keys[l.limit-1]
		case "created":
			next.Num = last.created
		default:
			next.Num = last.updated
		}
	}
	ids := make([]int64, len(out))
	for i, n := range out {
		ids[i] = n.id
	}
	tags, err := tagsOf(ctx, q, ids)
	if err != nil {
		return nil, nil, err
	}
	for i := range out {
		out[i].tags = tags[out[i].id]
	}
	return out, next, nil
}

// label is a notebook or a tag, with the number of notes it holds.
type label struct {
	id      int64
	name    string
	created int64
	notes   int64
}

// labelTables names the table of each kind of label, the query that
// counts its notes, and its writes.
var labelTables = map[string]struct{ table, count, insert, rename, remove string }{
	"notebooks": {
		table:  "a_notes_notebooks",
		count:  `(SELECT count(*) FROM a_notes_notes n WHERE n.notebook_id = x.id)`,
		insert: `INSERT INTO a_notes_notebooks (owner_id, name, name_key, created_at) VALUES (?, ?, ?, ?)`,
		rename: `UPDATE a_notes_notebooks SET name = ?, name_key = ? WHERE id = ? AND owner_id = ?`,
		remove: `DELETE FROM a_notes_notebooks WHERE id = ? AND owner_id = ?`,
	},
	"tags": {
		table:  "a_notes_tags",
		count:  `(SELECT count(*) FROM a_notes_note_tags n WHERE n.tag_id = x.id)`,
		insert: `INSERT INTO a_notes_tags (owner_id, name, name_key, created_at) VALUES (?, ?, ?, ?)`,
		rename: `UPDATE a_notes_tags SET name = ?, name_key = ? WHERE id = ? AND owner_id = ?`,
		remove: `DELETE FROM a_notes_tags WHERE id = ? AND owner_id = ?`,
	},
}

// listLabels returns the owner's notebooks or tags, by name.
func listLabels(ctx context.Context, q querier, kind string, owner addon.UserID) ([]label, error) {
	t := labelTables[kind]
	rows, err := q.QueryContext(ctx, `SELECT x.id, x.name, x.created_at, `+t.count+` FROM `+t.table+
		` x WHERE x.owner_id = ? ORDER BY x.name_key, x.id`, int64(owner))
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := []label{}
	for rows.Next() {
		var l label
		if err := rows.Scan(&l.id, &l.name, &l.created, &l.notes); err != nil {
			return nil, err
		}
		out = append(out, l)
	}
	return out, rows.Err()
}

// loadLabel reads one notebook or tag with its count.
func loadLabel(ctx context.Context, q querier, kind string, id int64) (label, error) {
	t := labelTables[kind]
	var l label
	err := q.QueryRowContext(ctx, `SELECT x.id, x.name, x.created_at, `+t.count+` FROM `+t.table+` x WHERE x.id = ?`, id).
		Scan(&l.id, &l.name, &l.created, &l.notes)
	return l, err
}

// nameTaken reports whether the owner has another notebook or tag (not
// except) with this name.
func nameTaken(ctx context.Context, q querier, kind string, owner addon.UserID, name string, except int64) (bool, error) {
	var n int
	err := q.QueryRowContext(ctx, `SELECT count(*) FROM `+labelTables[kind].table+
		` WHERE owner_id = ? AND name_key = ? AND id <> ?`, int64(owner), sortKey(name), except).Scan(&n)
	return n > 0, err
}

// uniqueIDs returns ids sorted, without duplicates.
func uniqueIDs(ids []int64) []int64 {
	out := slices.Clone(ids)
	slices.Sort(out)
	return slices.Compact(out)
}
