package reminders

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/binary"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"time"

	"github.com/quelquun667/orrby/internal/addon"
	"github.com/quelquun667/orrby/internal/addon/calobj"
	"github.com/quelquun667/orrby/internal/addon/recur"
	"github.com/quelquun667/orrby/internal/addonshare"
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
	id    int64
	owner addon.UserID
	// list is the list it belongs to (1.9.0), owned by owner.
	list  int64
	title string
	note  string
	due   *Civil // nil: no date
	// dateOnly is a due date without a time (DUE;VALUE=DATE, or no time
	// set in the web): due is at the start of its day, stored as
	// "2006-01-02", overdue once its day is over.
	dateOnly bool
	tz       string
	dueAt    sql.NullInt64
	repeat   Repeat
	aDay     int
	aMonth   int
	doneAt   sql.NullInt64
	created  int64
	updated  int64
	// The calendar object resource (#68).
	uid      string
	href     string
	hasText  bool  // a text is kept (ical): read with loadText
	textSize int64 // its bytes
	revision int64
	// rule is the rule Orrby understands; nil with repeat Once, with a
	// device's rule (ruleForeign), or for a row written before 1.6 (its
	// repeat alone: effectiveRule).
	rule        *recur.Rule
	ruleForeign string
	shape       calobj.Shape
}

// columnList are the columns scan reads, in its order; {p} is the table's
// prefix.
const columnList = `{p}id, {p}owner_id, {p}title, {p}note, {p}due_local, {p}tz, {p}due_at, {p}repeat, {p}anchor_day,
	{p}anchor_month, {p}done_at, {p}created_at, {p}updated_at, coalesce({p}uid, ''), coalesce({p}href, ''),
	{p}ical IS NOT NULL, coalesce(length(CAST({p}ical AS BLOB)), 0), {p}revision, {p}rule, {p}rule_foreign, {p}shape, {p}list_id`

// columns are the columns scan reads, unprefixed.
var columns = strings.ReplaceAll(columnList, "{p}", "")

// scanner is a *sql.Row or *sql.Rows.
type scanner interface{ Scan(dest ...any) error }

func scan(s scanner) (reminder, error) {
	var r reminder
	var owner int64
	var due sql.NullString
	var rep, rule, shape string
	if err := s.Scan(&r.id, &owner, &r.title, &r.note, &due, &r.tz, &r.dueAt, &rep, &r.aDay, &r.aMonth,
		&r.doneAt, &r.created, &r.updated, &r.uid, &r.href, &r.hasText, &r.textSize, &r.revision, &rule,
		&r.ruleForeign, &shape, &r.list); err != nil {
		return reminder{}, err
	}
	r.owner, r.repeat = addon.UserID(owner), Repeat(rep)
	if due.Valid {
		var c Civil
		var err error
		if len(due.String) == 10 {
			c, err = ParseCivil(due.String, "00:00")
			r.dateOnly = true
		} else {
			c, err = parseStored(due.String)
		}
		if err != nil {
			return reminder{}, err
		}
		r.due = &c
	}
	var err error
	if r.rule, err = decodeRule(rule); err != nil {
		return reminder{}, err
	}
	if shape != "" {
		if err := json.Unmarshal([]byte(shape), &r.shape); err != nil {
			return reminder{}, err
		}
	}
	return r, nil
}

// ruleRow is a rule as the column rule keeps it: every field of
// recur.Rule, WeekStart and the yearly Clamp included (the JSON of the
// routes has neither).
type ruleRow struct {
	Freq      Repeat `json:"freq"`
	Interval  int    `json:"interval"`
	Days      []int  `json:"days,omitempty"`
	Nth       int    `json:"nth,omitempty"`
	NthDay    int    `json:"nthDay,omitempty"`
	MonthDay  int    `json:"monthDay,omitempty"`
	Clamp     bool   `json:"clamp,omitempty"`
	Count     int    `json:"count,omitempty"`
	Until     string `json:"until,omitempty"`
	WeekStart int    `json:"wkst"`
}

// encodeRule is the column of a rule, "" for none.
func encodeRule(r *recur.Rule) string {
	if r == nil {
		return ""
	}
	row := ruleRow{Freq: r.Freq, Interval: r.Interval, Nth: r.Nth, NthDay: int(r.NthDay), MonthDay: r.MonthDay,
		Clamp: r.Clamp, Count: r.Count, WeekStart: int(r.WeekStart)}
	for _, d := range r.Days {
		row.Days = append(row.Days, int(d))
	}
	if r.Until != (Civil{}) {
		row.Until = r.Until.Date()
	}
	b, _ := json.Marshal(row) // plain fields always marshal
	return string(b)
}

// decodeRule reads the column rule; nil for "".
func decodeRule(s string) (*recur.Rule, error) {
	if s == "" {
		return nil, nil
	}
	var row ruleRow
	if err := json.Unmarshal([]byte(s), &row); err != nil {
		return nil, err
	}
	r := recur.Rule{Freq: row.Freq, Interval: row.Interval, Nth: row.Nth, NthDay: time.Weekday(row.NthDay),
		MonthDay: row.MonthDay, Clamp: row.Clamp, Count: row.Count, WeekStart: time.Weekday(row.WeekStart)}
	for _, d := range row.Days {
		r.Days = append(r.Days, time.Weekday(d))
	}
	if row.Until != "" {
		u, err := ParseCivil(row.Until, "00:00")
		if err != nil {
			return nil, err
		}
		r.Until = u
	}
	return &r, nil
}

// encodeShape is the column shape, "" for nothing to say.
func encodeShape(s calobj.Shape) string {
	b, _ := json.Marshal(s) // plain fields always marshal
	if string(b) == "{}" {
		return ""
	}
	return string(b)
}

// loadText reads the kept text of a reminder.
func loadText(ctx context.Context, q querier, id int64) ([]byte, error) {
	var text []byte
	err := q.QueryRowContext(ctx, `SELECT ical FROM a_reminders_reminders WHERE id = ?`, id).Scan(&text)
	return text, err
}

// textOf is the text of r: kept, or generated from its columns.
func textOf(ctx context.Context, q querier, r reminder) ([]byte, error) {
	if !r.hasText {
		return generate(r), nil
	}
	return loadText(ctx, q, r.id)
}

// reminderFor reads the reminder {id}, its list and person's level on it,
// and refuses action as permit does: errNotFound below Read, exactly as
// when it does not exist. The list is read before the reminder, so the
// 404 of a reminder person does not see costs what a missing one costs.
func reminderFor(ctx context.Context, q querier, h addon.Host, person addon.UserID, rawID string,
	action addonshare.Action) (reminder, list, addonshare.Level, error) {
	id, err := strconv.ParseInt(rawID, 10, 64)
	if err != nil || id <= 0 {
		return reminder{}, list{}, addonshare.None, errNotFound
	}
	var listID int64
	err = q.QueryRowContext(ctx, `SELECT list_id FROM a_reminders_reminders WHERE id = ?`, id).Scan(&listID)
	if errors.Is(err, sql.ErrNoRows) {
		return reminder{}, list{}, addonshare.None, errNotFound
	}
	if err != nil {
		return reminder{}, list{}, addonshare.None, err
	}
	l, err := listByID(ctx, q, listID)
	if err != nil {
		return reminder{}, list{}, addonshare.None, err
	}
	lv, err := levelOf(ctx, h, person, l)
	if err != nil {
		return reminder{}, list{}, addonshare.None, err
	}
	if err := permit(lv, action); err != nil {
		return reminder{}, list{}, lv, err
	}
	r, err := scan(q.QueryRowContext(ctx, `SELECT `+columns+` FROM a_reminders_reminders WHERE id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return reminder{}, list{}, addonshare.None, errNotFound
	}
	return r, l, lv, err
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

// textBytes is what a reminder's text counts against the ceiling: its kept
// text, else its title and note.
func textBytes(title, note string) int64 { return int64(len(title) + len(note)) }

// size is what r counts against the ceiling.
func (r reminder) size() int64 {
	if r.hasText {
		return r.textSize
	}
	return textBytes(r.title, r.note)
}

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
	if r.dateOnly {
		return sql.NullString{String: r.due.Date(), Valid: true}
	}
	return sql.NullString{String: r.due.String(), Valid: true}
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

// listQuery is a listing of the reminders of some lists.
type listQuery struct {
	// lists is a JSON array of the ids of the lists read.
	lists string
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
	where := []string{"list_id IN (SELECT value FROM json_each(?))"}
	args := []any{l.lists}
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

// summarize counts the reminders of lists (a JSON array of list ids: the
// lists the caller sees and does not hide): overdue (due at now or before,
// not done; a date without a time once its day is over in its zone), and
// the lists, with until the end of the caller's day.
func summarize(ctx context.Context, q querier, lists string, now, until int64) (summary, error) {
	var s summary
	days, err := todayStarts(ctx, q, lists, now)
	if err != nil {
		return s, err
	}
	err = q.QueryRowContext(ctx, `SELECT
		COALESCE(SUM(done_at IS NULL AND CASE WHEN length(due_local) = 10
			THEN due_at < (SELECT value FROM json_each(?) WHERE key = tz) ELSE due_at <= ? END), 0),
		COALESCE(SUM(done_at IS NULL AND due_at < ?), 0),
		COALESCE(SUM(done_at IS NULL), 0),
		COALESCE(SUM(done_at IS NULL AND due_at IS NOT NULL), 0),
		COALESCE(SUM(done_at IS NOT NULL), 0)
		FROM a_reminders_reminders WHERE list_id IN (SELECT value FROM json_each(?))`, days, now, until, lists).
		Scan(&s.Overdue, &s.Today, &s.Todo, &s.Scheduled, &s.Done)
	return s, err
}

// todayStarts is, as a JSON object, the start of today (Unix ms) in each
// zone of the open reminders without a time of lists: one is overdue when its
// day (its start, due_at) began before today in its zone.
func todayStarts(ctx context.Context, q querier, lists string, now int64) (string, error) {
	rows, err := q.QueryContext(ctx, `SELECT DISTINCT tz FROM a_reminders_reminders
		WHERE list_id IN (SELECT value FROM json_each(?)) AND done_at IS NULL AND length(due_local) = 10`, lists)
	if err != nil {
		return "", err
	}
	defer func() { _ = rows.Close() }()
	days := map[string]int64{}
	for rows.Next() {
		var tz string
		if err := rows.Scan(&tz); err != nil {
			return "", err
		}
		loc, ok := loadZone(tz)
		if !ok {
			loc = time.UTC
		}
		t := time.UnixMilli(now).In(loc)
		days[tz] = msOf(Instant(Civil{Year: t.Year(), Month: t.Month(), Day: t.Day()}, loc))
	}
	if err := rows.Err(); err != nil {
		return "", err
	}
	b, err := json.Marshal(days)
	return string(b), err
}

// ownerMatch restricts an FTS5 query to the reminders of one account and to
// the title and the note: the owner is a word of the index (the column
// owner_id), so the ranking never meets the reminders of the others, and
// the words a person types are never looked for in that column.
func ownerMatch(owner addon.UserID, match string) string {
	return ownersMatch([]addon.UserID{owner}, match)
}

// ownersMatch is ownerMatch for the owners of the lists a person sees
// (51 at most): one word of the column owner_id per owner, joined by OR.
func ownersMatch(owners []addon.UserID, match string) string {
	words := make([]string, len(owners))
	for i, o := range owners {
		words[i] = `"` + strconv.FormatInt(int64(o), 10) + `"`
	}
	return `{owner_id} : (` + strings.Join(words, " OR ") + `) AND {title note} : (` + match + `)`
}

// hit is one reminder found by search.
type hit struct {
	r       reminder
	snippet string
}

// search runs the text search on viewer's own lists they do not hide, at
// most limit reminders, those to do first.
func search(ctx context.Context, db querier, viewer addon.UserID, query string, limit int) ([]hit, error) {
	own, err := listsOf(ctx, db, viewer)
	if err != nil {
		return nil, err
	}
	vs, err := views(ctx, db, viewer)
	if err != nil {
		return nil, err
	}
	mine := make([]seen, 0, len(own))
	for _, l := range own {
		mine = append(mine, seen{list: l, level: addonshare.Owner, view: vs[l.id]})
	}
	return searchIn(ctx, db, scopeOf(shown(mine)), query, limit)
}

// searchIn runs the text search on the lists of sc, at most limit
// reminders, those to do first: the index is asked for the reminders of
// the owners of those lists, then the join keeps those of the lists.
func searchIn(ctx context.Context, db querier, sc scope, query string, limit int) ([]hit, error) {
	match := matchQuery(query)
	if match == "" || limit <= 0 || len(sc.owners) == 0 {
		return []hit{}, nil
	}
	rows, err := db.QueryContext(ctx, `
		SELECT `+strings.ReplaceAll(columnList, "{p}", "r.")+`, snippet(a_reminders_search, 1, '', '', '…', 16)
		FROM a_reminders_search JOIN a_reminders_reminders r ON r.id = a_reminders_search.rowid
		WHERE a_reminders_search MATCH ? AND r.list_id IN (SELECT value FROM json_each(?))
		ORDER BY r.done_at IS NOT NULL, bm25(a_reminders_search, 10.0, 1.0, 0.0), r.id LIMIT ?`,
		ownersMatch(sc.owners, match), sc.ids, limit)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := []hit{}
	for rows.Next() {
		var x hit
		var err error
		if x.r, err = scan(withExtra{rows, &x.snippet}); err != nil {
			return nil, err
		}
		x.snippet = oneLine(x.snippet, 200)
		out = append(out, x)
	}
	return out, rows.Err()
}

// msOf is a moment in Unix milliseconds.
func msOf(t time.Time) int64 { return t.UnixMilli() }
