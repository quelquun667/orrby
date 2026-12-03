package reminders

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/binary"
	"errors"
	"strconv"
	"strings"
	"time"

	"github.com/quelquun667/orrby/internal/addon"
)

// errNotFound: the reminder does not exist or the caller may not see it;
// the routes answer 404 not_found for both.
var errNotFound = errors.New("reminders: not found")

// querier is the part of *sql.DB and *sql.Tx the queries use.
type querier interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

// reminder is a row of a_reminders_reminders.
type reminder struct {
	id      int64
	owner   addon.UserID
	title   string
	note    string
	due     *Civil // nil: no date
	tz      string
	dueAt   sql.NullInt64
	repeat  Repeat
	aDay    int
	aMonth  int
	doneAt  sql.NullInt64
	created int64
	updated int64
}

// columns are the columns scan reads, in its order.
const columns = `id, owner_id, title, note, due_local, tz, due_at, repeat, anchor_day, anchor_month,
	done_at, created_at, updated_at`

// scanner is a *sql.Row or *sql.Rows.
type scanner interface{ Scan(dest ...any) error }

func scan(s scanner) (reminder, error) {
	var r reminder
	var owner int64
	var due sql.NullString
	var rep string
	if err := s.Scan(&r.id, &owner, &r.title, &r.note, &due, &r.tz, &r.dueAt, &rep, &r.aDay, &r.aMonth,
		&r.doneAt, &r.created, &r.updated); err != nil {
		return reminder{}, err
	}
	r.owner, r.repeat = addon.UserID(owner), Repeat(rep)
	if due.Valid {
		c, err := parseStored(due.String)
		if err != nil {
			return reminder{}, err
		}
		r.due = &c
	}
	return r, nil
}

// ownedReminder reads the reminder {id} and answers errNotFound unless
// caller may do action on it, exactly as when it does not exist. The owner
// is checked before the reminder is read, so the 404 of another account's
// reminder costs what a missing one costs.
func ownedReminder(ctx context.Context, q querier, caller addon.Account, rawID string, action Action) (reminder, error) {
	id, err := strconv.ParseInt(rawID, 10, 64)
	if err != nil || id <= 0 {
		return reminder{}, errNotFound
	}
	var owner int64
	err = q.QueryRowContext(ctx, `SELECT owner_id FROM a_reminders_reminders WHERE id = ?`, id).Scan(&owner)
	if errors.Is(err, sql.ErrNoRows) {
		return reminder{}, errNotFound
	}
	if err != nil {
		return reminder{}, err
	}
	if !May(caller, addon.UserID(owner), action) {
		return reminder{}, errNotFound
	}
	r, err := scan(q.QueryRowContext(ctx, `SELECT `+columns+` FROM a_reminders_reminders WHERE id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return reminder{}, errNotFound
	}
	return r, err
}

// maxReminderID bounds the random ids, so that JavaScript reads them
// exactly (2^53 - 1).
const maxReminderID = 1<<53 - 1

// newReminderID draws a random id in [1, 2^53 - 1].
func newReminderID() int64 {
	for {
		var b [8]byte
		_, _ = rand.Read(b[:]) // crypto/rand.Read never fails (Go 1.24)
		if id := int64(binary.BigEndian.Uint64(b[:]) & maxReminderID); id > 0 {
			return id
		}
	}
}

// The ceilings of one account. The core's quota counts files only, so
// without them one account could fill the disk with reminders: 10 000
// reminders and 32 MiB of text (titles and notes) are far over what a
// person keeps.
const (
	MaxRemindersPerAccount = 10000
	MaxBytesPerAccount     = 32 << 20
	// MaxNote is the largest note of a reminder, in bytes of UTF-8.
	MaxNote = 10000
	// rowOverhead is what a new reminder takes on disk besides its text:
	// the row, its indexes and its entry in the search index.
	rowOverhead = 2 << 10
	// linkOverhead is what a new link to a file takes on disk, rounded up.
	linkOverhead = 512
)

// errTooMany: the account has MaxRemindersPerAccount reminders.
var errTooMany = errors.New("reminders: too many reminders")

// errTooMuchText: the account's reminders hold MaxBytesPerAccount bytes.
var errTooMuchText = errors.New("reminders: too much text")

// textBytes is what a reminder's text counts against the ceiling.
func textBytes(title, note string) int64 { return int64(len(title) + len(note)) }

// checkCeilings refuses a write that would take the account over its
// ceilings: addCount more reminders (0 or 1) and addBytes more bytes of
// text (negative when one shrinks). A write that adds no reminder and does
// not grow the text always passes, so a person at the ceiling can still cut
// down and tick things off.
func checkCeilings(ctx context.Context, q querier, owner addon.UserID, addCount int, addBytes int64) error {
	if addCount <= 0 && addBytes <= 0 {
		return nil
	}
	var count, total int64
	if err := q.QueryRowContext(ctx, `SELECT count(*), COALESCE(SUM(text_bytes), 0) FROM a_reminders_reminders
		WHERE owner_id = ?`, int64(owner)).Scan(&count, &total); err != nil {
		return err
	}
	if addCount > 0 && count+int64(addCount) > MaxRemindersPerAccount {
		return errTooMany
	}
	if addBytes > 0 && total+addBytes > MaxBytesPerAccount {
		return errTooMuchText
	}
	return nil
}

// sortKey is the key a title is sorted by.
func sortKey(s string) string { return strings.ToLower(strings.TrimSpace(s)) }

// dueLocal is the stored form of a due date, or NULL.
func (r reminder) dueLocal() sql.NullString {
	if r.due == nil {
		return sql.NullString{}
	}
	return sql.NullString{String: r.due.String(), Valid: true}
}

// insertReminder inserts r with a new random id, drawn again on the rare
// collision, and returns the id.
func insertReminder(ctx context.Context, q querier, r reminder) (int64, error) {
	for range 8 {
		id := newReminderID()
		res, err := q.ExecContext(ctx, `INSERT INTO a_reminders_reminders
			(id, owner_id, title, title_key, note, text_bytes, due_local, tz, due_at, repeat, anchor_day, anchor_month,
			 done_at, created_at, updated_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?) ON CONFLICT (id) DO NOTHING`,
			id, int64(r.owner), r.title, sortKey(r.title), r.note, textBytes(r.title, r.note), r.dueLocal(), r.tz,
			r.dueAt, string(r.repeat), r.aDay, r.aMonth, r.doneAt, r.created, r.updated)
		if err != nil {
			return 0, err
		}
		if k, err := res.RowsAffected(); err != nil {
			return 0, err
		} else if k == 1 {
			return id, nil
		}
	}
	return 0, errors.New("reminders: no free id")
}

// saveReminder writes every field of r back.
func saveReminder(ctx context.Context, q querier, r reminder) error {
	_, err := q.ExecContext(ctx, `UPDATE a_reminders_reminders SET title = ?, title_key = ?, note = ?, text_bytes = ?,
		due_local = ?, tz = ?, due_at = ?, repeat = ?, anchor_day = ?, anchor_month = ?, done_at = ?, updated_at = ?
		WHERE id = ? AND owner_id = ?`,
		r.title, sortKey(r.title), r.note, textBytes(r.title, r.note), r.dueLocal(), r.tz, r.dueAt,
		string(r.repeat), r.aDay, r.aMonth, r.doneAt, r.updated, r.id, int64(r.owner))
	return err
}

// The lists of the screens.
const (
	listTodo      = "todo"      // not done
	listToday     = "today"     // not done, due before the end of the caller's day
	listScheduled = "scheduled" // not done, with a date
	listDone      = "done"      // done
)

// sorts maps the sort of a listing to its ORDER BY. A reminder without a
// date comes after those with one.
var sorts = map[string]string{
	"due":     "due_at IS NULL, due_at %s, id",
	"created": "created_at %s, id",
	"title":   "title_key %s, id",
	"done":    "done_at %s, id",
}

// listQuery is a listing of the caller's reminders.
type listQuery struct {
	owner addon.UserID
	list  string
	until int64 // the end of the caller's day (listToday), Unix ms
	sort  string
	desc  bool
	// linked, when set, is a JSON array of the reminder ids linked to a node.
	linked *string
	limit  int
}

// listReminders returns at most l.limit reminders and whether there are
// more.
func listReminders(ctx context.Context, q querier, l listQuery) ([]reminder, bool, error) {
	where := []string{"owner_id = ?"}
	args := []any{int64(l.owner)}
	switch l.list {
	case listTodo:
		where = append(where, "done_at IS NULL")
	case listToday:
		where = append(where, "done_at IS NULL", "due_at IS NOT NULL", "due_at < ?")
		args = append(args, l.until)
	case listScheduled:
		where = append(where, "done_at IS NULL", "due_at IS NOT NULL")
	case listDone:
		where = append(where, "done_at IS NOT NULL")
	}
	if l.linked != nil {
		where = append(where, "id IN (SELECT value FROM json_each(?))")
		args = append(args, *l.linked)
	}
	dir := "ASC"
	if l.desc {
		dir = "DESC"
	}
	order := strings.ReplaceAll(sorts[l.sort], "%s", dir)
	args = append(args, l.limit+1)
	rows, err := q.QueryContext(ctx, `SELECT `+columns+` FROM a_reminders_reminders WHERE `+
		strings.Join(where, " AND ")+` ORDER BY `+order+` LIMIT ?`, args...)
	if err != nil {
		return nil, false, err
	}
	defer func() { _ = rows.Close() }()
	out := []reminder{}
	for rows.Next() {
		r, err := scan(rows)
		if err != nil {
			return nil, false, err
		}
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		return nil, false, err
	}
	if len(out) > l.limit {
		return out[:l.limit], true, nil
	}
	return out, false, nil
}

// summary is how many reminders each list holds.
type summary struct {
	Overdue   int64 `json:"overdue"`
	Today     int64 `json:"today"`
	Todo      int64 `json:"todo"`
	Scheduled int64 `json:"scheduled"`
	Done      int64 `json:"done"`
}

// summarize counts the caller's reminders: overdue (due at now or before,
// not done), and the lists, with until the end of the caller's day.
func summarize(ctx context.Context, q querier, owner addon.UserID, now, until int64) (summary, error) {
	var s summary
	err := q.QueryRowContext(ctx, `SELECT
		COALESCE(SUM(done_at IS NULL AND due_at <= ?), 0),
		COALESCE(SUM(done_at IS NULL AND due_at < ?), 0),
		COALESCE(SUM(done_at IS NULL), 0),
		COALESCE(SUM(done_at IS NULL AND due_at IS NOT NULL), 0),
		COALESCE(SUM(done_at IS NOT NULL), 0)
		FROM a_reminders_reminders WHERE owner_id = ?`, now, until, int64(owner)).
		Scan(&s.Overdue, &s.Today, &s.Todo, &s.Scheduled, &s.Done)
	return s, err
}

// ownerMatch restricts an FTS5 query to the reminders of one account and to
// the title and the note: the owner is a word of the index (the column
// owner_id), so the ranking never meets the reminders of the others, and
// the words a person types are never looked for in that column.
func ownerMatch(owner addon.UserID, match string) string {
	return `{owner_id} : "` + strconv.FormatInt(int64(owner), 10) + `" AND {title note} : (` + match + `)`
}

// hit is one reminder found by search.
type hit struct {
	r       reminder
	snippet string
}

// search runs the text search for viewer, at most limit reminders, those
// to do first.
func search(ctx context.Context, db querier, viewer addon.UserID, query string, limit int) ([]hit, error) {
	match := matchQuery(query)
	if match == "" || limit <= 0 {
		return []hit{}, nil
	}
	rows, err := db.QueryContext(ctx, `
		SELECT r.id, r.owner_id, r.title, r.note, r.due_local, r.tz, r.due_at, r.repeat, r.anchor_day,
		       r.anchor_month, r.done_at, r.created_at, r.updated_at,
		       snippet(a_reminders_search, 1, '', '', '…', 16)
		FROM a_reminders_search JOIN a_reminders_reminders r ON r.id = a_reminders_search.rowid
		WHERE a_reminders_search MATCH ? AND r.owner_id = ?
		ORDER BY r.done_at IS NOT NULL, bm25(a_reminders_search, 10.0, 1.0, 0.0), r.id LIMIT ?`,
		ownerMatch(viewer, match), int64(viewer), limit)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := []hit{}
	for rows.Next() {
		var x hit
		var owner int64
		var due sql.NullString
		var rep string
		if err := rows.Scan(&x.r.id, &owner, &x.r.title, &x.r.note, &due, &x.r.tz, &x.r.dueAt, &rep,
			&x.r.aDay, &x.r.aMonth, &x.r.doneAt, &x.r.created, &x.r.updated, &x.snippet); err != nil {
			return nil, err
		}
		x.r.owner, x.r.repeat = addon.UserID(owner), Repeat(rep)
		if due.Valid {
			if c, err := parseStored(due.String); err == nil {
				x.r.due = &c
			}
		}
		x.snippet = oneLine(x.snippet, 200)
		out = append(out, x)
	}
	return out, rows.Err()
}

// msOf is a moment in Unix milliseconds.
func msOf(t time.Time) int64 { return t.UnixMilli() }
