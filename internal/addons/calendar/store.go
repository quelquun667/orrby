package calendar

import (
	"cmp"
	"container/heap"
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/binary"
	"encoding/json"
	"errors"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/quelquun667/orrby/internal/addon"
	"github.com/quelquun667/orrby/internal/addon/calobj"
	"github.com/quelquun667/orrby/internal/addon/recur"
)

// errNotFound: the event or the occurrence does not exist or the caller may
// not see it; the routes answer 404 not_found for both.
var errNotFound = errors.New("calendar: not found")

// querier is the part of *sql.DB and *sql.Tx the queries use.
type querier interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

// fields are what a person writes in an event, and an occurrence changed
// on its own holds again.
type fields struct {
	title, place, description, colour string
	times
}

// event is a row of a_calendar_events.
type event struct {
	id    int64
	owner addon.UserID
	// calendar is the id of its calendar (1.9.0), whose owner is owner.
	calendar int64
	fields
	repeat           recur.Repeat
	until            recur.Civil // the last day of a repeating event, or zero
	aDay, aMonth     int
	startAt, endAt   int64
	created, updated int64
	// uid and href name it in its collection (#68); revision is the seq of
	// the collection at its last write.
	uid, href string
	revision  int64
	// rule is its repeat (hasRule; a row written before 1.6 has none and
	// repeats as recur.LegacyRule), foreign the RRULE of a device outside
	// the subset, lastEnd the end of its last occurrence (nil: no known
	// end), shape what Orrby does not show of its text, kept whether its
	// text is kept (ical not NULL).
	rule    recur.Rule
	hasRule bool
	foreign string
	lastEnd *int64
	shape   calobj.Shape
	kept    bool
	// readTZ is the zone its columns were drawn in from its text (deriveEvent's
	// home), "" for UTC: the same text is always read there again.
	readTZ string
}

// readZone is the zone e's text is read in (readTZ).
func (e event) readZone() *time.Location {
	if loc, ok := recur.LoadZone(e.readTZ); ok {
		return loc
	}
	return time.UTC
}

// series is the event's repeat on its times.
func (e event) series() series {
	return series{times: e.times, repeat: e.repeat, anchorDay: e.aDay, anchorMonth: time.Month(e.aMonth),
		until: e.until, rule: e.rule, hasRule: e.hasRule}
}

// storedRule is a recur.Rule as the column rule keeps it: every field,
// WeekStart and a yearly Clamp included (the JSON of the API has neither).
type storedRule recur.Rule

// ruleColumn is the rule column of a rule: "" when none.
func ruleColumn(r recur.Rule, on bool) string {
	if !on {
		return ""
	}
	b, _ := json.Marshal(storedRule(r)) // plain fields always marshal
	return string(b)
}

// shapeColumn is the shape column: "" for nothing to say.
func shapeColumn(s calobj.Shape) string {
	b, _ := json.Marshal(s) // plain fields always marshal
	if string(b) == "{}" {
		return ""
	}
	return string(b)
}

// exception is a row of a_calendar_exceptions: one occurrence of a series
// deleted (cancelled) or changed on its own.
type exception struct {
	eventID    int64
	owner      addon.UserID
	occurrence string
	cancelled  bool
	fields
	startAt, endAt int64
	updated        int64
}

// columns are the columns scanEvent reads, in its order.
const columns = `id, owner_id, title, place, description, colour, all_day, start_local, end_local, tz,
	start_at, end_at, repeat, anchor_day, anchor_month, created_at, updated_at, repeat_until, uid, href, revision,
	rule, rule_foreign, last_end_at, shape, read_tz, ical IS NOT NULL, calendar_id`

// scanner is a *sql.Row or *sql.Rows.
type scanner interface{ Scan(dest ...any) error }

func scanEvent(s scanner, extra ...any) (event, error) {
	var e event
	var owner int64
	var start, end, rep, until, rule, shape string
	var uid, href sql.NullString
	var lastEnd sql.NullInt64
	dest := append([]any{&e.id, &owner, &e.title, &e.place, &e.description, &e.colour, &e.allDay, &start, &end,
		&e.tz, &e.startAt, &e.endAt, &rep, &e.aDay, &e.aMonth, &e.created, &e.updated, &until, &uid, &href,
		&e.revision, &rule, &e.foreign, &lastEnd, &shape, &e.readTZ, &e.kept, &e.calendar}, extra...)
	if err := s.Scan(dest...); err != nil {
		return event{}, err
	}
	e.owner, e.repeat = addon.UserID(owner), recur.Repeat(rep)
	e.uid, e.href = uid.String, href.String
	if lastEnd.Valid {
		e.lastEnd = &lastEnd.Int64
	}
	var err error
	if rule != "" {
		if err = json.Unmarshal([]byte(rule), (*storedRule)(&e.rule)); err != nil {
			return event{}, err
		}
		e.hasRule = true
	}
	if shape != "" {
		if err = json.Unmarshal([]byte(shape), &e.shape); err != nil {
			return event{}, err
		}
	}
	if e.start, err = recur.ParseStored(start); err != nil {
		return event{}, err
	}
	if e.end, err = recur.ParseStored(end); err != nil {
		return event{}, err
	}
	if until != "" {
		if e.until, err = recur.ParseCivil(until, "00:00"); err != nil {
			return event{}, err
		}
	}
	return e, nil
}

// untilText is the last day of e as kept in repeat_until: "2026-06-30", or
// "" when it repeats without end.
func untilText(e event) string {
	if e.until == (recur.Civil{}) {
		return ""
	}
	return e.until.Date()
}

// exceptionColumns are the columns scanException reads, in its order.
const exceptionColumns = `event_id, owner_id, occurrence, cancelled, title, place, description, colour, all_day,
	start_local, end_local, tz, coalesce(start_at, 0), coalesce(end_at, 0), updated_at`

func scanException(s scanner) (exception, error) {
	var x exception
	var owner int64
	var start, end string
	if err := s.Scan(&x.eventID, &owner, &x.occurrence, &x.cancelled, &x.title, &x.place, &x.description,
		&x.colour, &x.allDay, &start, &end, &x.tz, &x.startAt, &x.endAt, &x.updated); err != nil {
		return exception{}, err
	}
	x.owner = addon.UserID(owner)
	if x.cancelled {
		return x, nil
	}
	var err error
	if x.start, err = recur.ParseStored(start); err != nil {
		return exception{}, err
	}
	if x.end, err = recur.ParseStored(end); err != nil {
		return exception{}, err
	}
	return x, nil
}

// eventByID reads the event {id}, whoever owns it: the caller then reads
// the level of its calendar (eventFor). errNotFound when there is none.
func eventByID(ctx context.Context, q querier, rawID string) (event, error) {
	id, err := strconv.ParseInt(rawID, 10, 64)
	if err != nil || id <= 0 {
		return event{}, errNotFound
	}
	e, err := scanEvent(q.QueryRowContext(ctx, `SELECT `+columns+` FROM a_calendar_events WHERE id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return event{}, errNotFound
	}
	return e, err
}

// maxEventID bounds the random ids, so that JavaScript reads them exactly
// (2^53 - 1).
const maxEventID = 1<<53 - 1

// newEventID draws a random id in [1, 2^53 - 1].
func newEventID() int64 {
	for {
		var b [8]byte
		_, _ = rand.Read(b[:]) // crypto/rand.Read never fails (Go 1.24)
		if id := int64(binary.BigEndian.Uint64(b[:]) & maxEventID); id > 0 {
			return id
		}
	}
}

// The ceilings of one account. The core's quota counts files only, so
// without them one account could fill the disk with events: 10 000 events,
// 1 000 occurrences changed or deleted on their own in one series, and
// 32 MiB of text (titles, places and descriptions, those of the changed
// occurrences included) are far over what a person keeps.
const (
	MaxEventsPerAccount   = 10000
	MaxExceptionsPerEvent = 1000
	MaxBytesPerAccount    = 32 << 20
	// MaxDescription is the largest description, in bytes of UTF-8.
	MaxDescription = 10000
	// rowOverhead is what a new event or exception takes on disk besides
	// its text: the row, its indexes and its entry in the search index.
	rowOverhead = 2 << 10
	// linkOverhead is what a new link to a file takes on disk, rounded up.
	linkOverhead = 512
)

var (
	// errTooMany: the account has MaxEventsPerAccount events.
	errTooMany = errors.New("calendar: too many events")
	// errTooManyExceptions: the series has MaxExceptionsPerEvent exceptions.
	errTooManyExceptions = errors.New("calendar: too many changed occurrences")
	// errTooMuchText: the account's events hold MaxBytesPerAccount bytes.
	errTooMuchText = errors.New("calendar: too much text")
)

// textBytes is what the text of an event counts against the ceiling.
func (f fields) textBytes() int64 { return int64(len(f.title) + len(f.place) + len(f.description)) }

// checkCeilings refuses a write that would take the account over its
// ceilings: addCount more events (0 or 1) and addBytes more bytes of text.
// A write that adds no event and does not grow the text always passes, so a
// person at the ceiling can still cut down.
func checkCeilings(ctx context.Context, q querier, owner addon.UserID, addCount int, addBytes int64) error {
	if addCount <= 0 && addBytes <= 0 {
		return nil
	}
	var count, total, more int64
	if err := q.QueryRowContext(ctx, `SELECT count(*), COALESCE(SUM(text_bytes), 0) FROM a_calendar_events
		WHERE owner_id = ?`, int64(owner)).Scan(&count, &total); err != nil {
		return err
	}
	if err := q.QueryRowContext(ctx, `SELECT COALESCE(SUM(text_bytes), 0) FROM a_calendar_exceptions
		WHERE owner_id = ?`, int64(owner)).Scan(&more); err != nil {
		return err
	}
	if addCount > 0 && count+int64(addCount) > MaxEventsPerAccount {
		return errTooMany
	}
	if addBytes > 0 && total+more+addBytes > MaxBytesPerAccount {
		return errTooMuchText
	}
	return nil
}

// sortKey is the key a title is sorted by.
func sortKey(s string) string { return strings.ToLower(strings.TrimSpace(s)) }

// exceptionOf reads the exception of one occurrence (ok false when there is
// none).
func exceptionOf(ctx context.Context, q querier, eventID int64, key string) (exception, bool, error) {
	x, err := scanException(q.QueryRowContext(ctx, `SELECT `+exceptionColumns+` FROM a_calendar_exceptions
		WHERE event_id = ? AND occurrence = ?`, eventID, key))
	if errors.Is(err, sql.ErrNoRows) {
		return exception{}, false, nil
	}
	return x, err == nil, err
}

// putException writes the exception of one occurrence, refusing the
// MaxExceptionsPerEvent+1-th of a series.
// An exception of an event whose text is kept counts no bytes: they are in
// the text.
func putException(ctx context.Context, q querier, x exception, kept bool) error {
	var n int64
	if err := q.QueryRowContext(ctx, `SELECT count(*) FROM a_calendar_exceptions WHERE event_id = ? AND occurrence <> ?`,
		x.eventID, x.occurrence).Scan(&n); err != nil {
		return err
	}
	if n >= MaxExceptionsPerEvent {
		return errTooManyExceptions
	}
	var startAt, endAt sql.NullInt64
	start, end := "", ""
	if !x.cancelled {
		startAt, endAt = sql.NullInt64{Int64: x.startAt, Valid: true}, sql.NullInt64{Int64: x.endAt, Valid: true}
		start, end = x.start.String(), x.end.String()
	}
	_, err := q.ExecContext(ctx, `INSERT INTO a_calendar_exceptions (event_id, owner_id, occurrence, cancelled, title,
		place, description, colour, text_bytes, all_day, start_local, end_local, tz, start_at, end_at, updated_at,
		calendar_id)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?,
		(SELECT calendar_id FROM a_calendar_events WHERE id = ?))
		ON CONFLICT (event_id, occurrence) DO UPDATE SET cancelled = excluded.cancelled, title = excluded.title,
		place = excluded.place, description = excluded.description, colour = excluded.colour,
		text_bytes = excluded.text_bytes, all_day = excluded.all_day, start_local = excluded.start_local,
		end_local = excluded.end_local, tz = excluded.tz, start_at = excluded.start_at, end_at = excluded.end_at,
		updated_at = excluded.updated_at`,
		x.eventID, int64(x.owner), x.occurrence, x.cancelled, x.title, x.place, x.description, x.colour,
		bytesOf(x, kept), x.allDay, start, end, x.tz, startAt, endAt, x.updated, x.eventID)
	return err
}

// bytesOf is what x counts against the ceiling of text.
func bytesOf(x exception, kept bool) int64 {
	if kept {
		return 0
	}
	return x.textBytes()
}

// deleteExceptions deletes every exception of a series.
func deleteExceptions(ctx context.Context, q querier, eventID int64) error {
	_, err := q.ExecContext(ctx, `DELETE FROM a_calendar_exceptions WHERE event_id = ?`, eventID)
	return err
}

// shown is one occurrence in a window, with its event.
type shown struct {
	e     event
	o     occurrence
	moved bool   // changed on its own
	key   string // sortKey of its title, worked out once
}

// windowColumns are columns without the description: a view does not show
// it, and 10 000 events of 10 000 bytes would take 100 MB to read.
var windowColumns = strings.Replace(columns, "description", "'' AS description", 1)

// windowExceptionColumns are exceptionColumns without the description.
var windowExceptionColumns = strings.Replace(exceptionColumns, "description", "'' AS description", 1)

// keyMargin widens the dates of the keys read for a window: a wall clock
// is at most 14 hours from UTC, and the walk of a series starts a day early.
const keyMargin = 3 * 24 * time.Hour

// window lists the occurrences of the events of the calendars cals (at
// most maxShown) that show in [from, to),
// in order, at most limit, and whether there are more. A changed
// occurrence shows where it was moved to; a deleted one does not show.
//
// Its work and its memory are bounded by limit, not by what the window
// holds: 10 000 daily series over 120 days make 1.2 million occurrences, of
// which a view shows 2 000 at most. Each series is walked by a cursor, the
// cursors are merged by a heap on the order of the answer, and the merge
// stops at the limit+1-th occurrence; the changed occurrences are read in
// order of start and no further than needed.
func window(ctx context.Context, q querier, cals []int64, from, to time.Time, limit int) ([]shown, bool, error) {
	// The single events that meet the window, and every series that starts
	// before its end (an index range each), in one query for every
	// calendar (ten queries cost more).
	in := idsJSON(cals)
	rows, err := q.QueryContext(ctx, `SELECT `+windowColumns+` FROM a_calendar_events
		WHERE calendar_id IN (SELECT value FROM json_each(?)) AND repeat = 'none' AND start_at < ? AND end_at >= ?
		UNION ALL SELECT `+windowColumns+` FROM a_calendar_events
		WHERE calendar_id IN (SELECT value FROM json_each(?)) AND repeat <> 'none' AND start_at < ?`,
		in, msOf(to), msOf(from), in, msOf(to))
	if err != nil {
		return nil, false, err
	}
	events := map[int64]*event{}
	var order []int64
	longest := time.Duration(0)
	for rows.Next() {
		e, err := scanEvent(rows)
		if err != nil {
			_ = rows.Close()
			return nil, false, err
		}
		events[e.id] = &e
		order = append(order, e.id)
		longest = max(longest, e.span())
	}
	_ = rows.Close()
	if err := rows.Err(); err != nil {
		return nil, false, err
	}
	skip, err := windowKeys(ctx, q, order, from.Add(-longest-keyMargin), to.Add(keyMargin))
	if err != nil {
		return nil, false, err
	}
	moved, err := movedInto(ctx, q, in, from, to, limit)
	if err != nil {
		return nil, false, err
	}
	for i := range moved {
		e, ok := events[moved[i].e.id]
		if !ok {
			// A series that starts after the window, with an occurrence
			// moved into it.
			got, err := scanEvent(q.QueryRowContext(ctx, `SELECT `+windowColumns+` FROM a_calendar_events
				WHERE id = ? AND calendar_id IN (SELECT value FROM json_each(?))`, moved[i].e.id, in))
			if err != nil {
				return nil, false, err
			}
			e = &got
			events[got.id] = e
		}
		f := moved[i].e.fields
		moved[i].e = *e
		moved[i].e.fields = f
	}
	h := mergeHeap{}
	for _, id := range order {
		e := events[id]
		if k := e.series().walk(from, to, skip[id]); !k.done {
			h = append(h, &source{e: e, key: sortKey(e.title), cursor: k})
		}
	}
	if len(moved) > 0 {
		h = append(h, &source{moved: moved})
	}
	heap.Init(&h)
	out := []shown{}
	for len(h) > 0 && len(out) <= limit {
		src := h[0]
		out = append(out, src.peek())
		if src.advance() {
			heap.Fix(&h, 0)
		} else {
			heap.Pop(&h)
		}
	}
	if len(out) > limit {
		return out[:limit], true, nil
	}
	return out, false, nil
}

// windowKeys reads the keys of the exceptions of the events ids whose
// occurrence falls between the days of lo and hi, as sorted minute keys by
// event: those are the only ones a walk of [lo, hi) may meet, whatever the
// exceptions left elsewhere in the series.
func windowKeys(ctx context.Context, q querier, ids []int64, lo, hi time.Time) (map[int64][]int64, error) {
	skip := map[int64][]int64{}
	rows, err := q.QueryContext(ctx, `SELECT event_id, occurrence FROM a_calendar_exceptions
		WHERE event_id IN (SELECT value FROM json_each(?)) AND occurrence >= ? AND occurrence < ?
		ORDER BY event_id, occurrence`,
		idsJSON(ids), lo.UTC().Format("2006-01-02"), hi.UTC().Format("2006-01-02"))
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var id int64
		var key string
		if err := rows.Scan(&id, &key); err != nil {
			return nil, err
		}
		if c, err := recur.ParseStored(key); err == nil {
			// In order of occurrence: the minute keys come sorted.
			skip[id] = append(skip[id], minuteKey(c))
		}
	}
	return skip, rows.Err()
}

// movedInto reads the occurrences of the series of the calendars in (a
// JSON array of ids) changed on their own
// that meet [from, to), in the order of the answer, at most limit+1: it
// reads them by start and stops past the start of the limit+1-th, keeping
// no more than twice that many while a crowd starts at the same moment.
// The event of each is only its id: window fills it in. One changed, then
// left past the last day of its series, does not show.
func movedInto(ctx context.Context, q querier, in string, from, to time.Time, limit int) ([]shown, error) {
	rows, err := q.QueryContext(ctx, `SELECT `+windowExceptionColumns+` FROM a_calendar_exceptions x
		WHERE calendar_id IN (SELECT value FROM json_each(?)) AND start_at < ? AND end_at >= ? AND NOT EXISTS (SELECT 1 FROM a_calendar_events ev
			WHERE ev.id = x.event_id AND ev.repeat <> 'none' AND ev.repeat_until <> ''
			AND substr(x.occurrence, 1, 10) > ev.repeat_until)
		ORDER BY start_at`, in, msOf(to), msOf(from))
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	keep := limit + 1
	out := []shown{}
	for rows.Next() {
		x, err := scanException(rows)
		if err != nil {
			return nil, err
		}
		start, end := time.UnixMilli(x.startAt), time.UnixMilli(x.endAt)
		if !meets(start, end, from, to) {
			continue
		}
		if len(out) >= keep && start.After(out[keep-1].o.start) {
			break
		}
		out = append(out, shown{e: event{id: x.eventID, owner: x.owner, fields: x.fields}, moved: true,
			key: sortKey(x.title), o: occurrence{key: x.occurrence, t: x.times, start: start, end: end}})
		if len(out) >= 2*keep {
			sortShown(out)
			out = out[:keep]
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	sortShown(out)
	if len(out) > keep {
		out = out[:keep]
	}
	return out, nil
}

// source is what the merge of a window takes occurrences from: the cursor
// of one series, or the changed occurrences, already in order.
type source struct {
	e      *event
	key    string
	cursor *cursor
	moved  []shown
}

// peek is the occurrence the source stands on.
func (s *source) peek() shown {
	if s.cursor == nil {
		return s.moved[0]
	}
	return shown{e: *s.e, o: s.cursor.current(), key: s.key}
}

// rank is what the order of a window reads of the occurrence the source
// stands on: the merge compares sources without copying their event.
func (s *source) rank() rank {
	if s.cursor == nil {
		return rankOf(&s.moved[0])
	}
	return rank{start: s.cursor.cur.start, allDay: s.cursor.cur.t.allDay, key: s.key, id: s.e.id}
}

// advance moves the source on, and reports whether it has more.
func (s *source) advance() bool {
	if s.cursor == nil {
		s.moved = s.moved[1:]
		return len(s.moved) > 0
	}
	s.cursor.next()
	return !s.cursor.done
}

// mergeHeap orders the sources by the occurrence each stands on.
type mergeHeap []*source

func (h mergeHeap) Len() int           { return len(h) }
func (h mergeHeap) Less(i, j int) bool { return compareRank(h[i].rank(), h[j].rank()) < 0 }
func (h mergeHeap) Swap(i, j int)      { h[i], h[j] = h[j], h[i] }
func (h *mergeHeap) Push(x any)        { *h = append(*h, x.(*source)) }
func (h *mergeHeap) Pop() any {
	old := *h
	x := old[len(old)-1]
	*h = old[:len(old)-1]
	return x
}

// compareShown is the order of a window: by start, those over whole days
// first on a day, then by title and event, an occurrence changed on its own
// after one of its series that starts with it.
func compareShown(a, b shown) int { return compareRank(rankOf(&a), rankOf(&b)) }

// rank is what compareShown reads of an occurrence shown.
type rank struct {
	start  time.Time
	allDay bool
	key    string
	id     int64
	moved  bool
}

// rankOf is the rank of s.
func rankOf(s *shown) rank {
	return rank{start: s.o.start, allDay: s.o.t.allDay, key: s.key, id: s.e.id, moved: s.moved}
}

// compareRank is compareShown on ranks.
func compareRank(a, b rank) int {
	if c := a.start.Compare(b.start); c != 0 {
		return c
	}
	if a.allDay != b.allDay {
		if a.allDay {
			return -1
		}
		return 1
	}
	if c := strings.Compare(a.key, b.key); c != 0 {
		return c
	}
	if c := cmp.Compare(a.id, b.id); c != 0 {
		return c
	}
	switch {
	case a.moved == b.moved:
		return 0
	case b.moved:
		return -1
	}
	return 1
}

// sortShown sorts occurrences in the order of a window.
func sortShown(list []shown) { slices.SortStableFunc(list, compareShown) }

// linkedEvents lists the events of the calendars cals among the ids of a
// JSON array, by start.
func linkedEvents(ctx context.Context, q querier, cals []int64, ids string, limit int) ([]event, error) {
	rows, err := q.QueryContext(ctx, `SELECT `+columns+` FROM a_calendar_events
		WHERE calendar_id IN (SELECT value FROM json_each(?)) AND id IN (SELECT value FROM json_each(?))
		ORDER BY start_at, id LIMIT ?`, idsJSON(cals), ids, limit)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := []event{}
	for rows.Next() {
		e, err := scanEvent(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

// ownerMatch restricts an FTS5 query to the events of the owners of the
// calendars a person sees (one of them, or more, as an OR of words) and to
// the title, the place and the description: the owner is a word of the
// index (the column owner_id), so the ranking never meets the events of
// the others, and the words a person types are never looked for in that
// column.
func ownerMatch(owners []addon.UserID, match string) string {
	words := make([]string, len(owners))
	for i, o := range owners {
		words[i] = `"` + strconv.FormatInt(int64(o), 10) + `"`
	}
	return `{owner_id} : (` + strings.Join(words, " OR ") + `) AND {title place description} : (` + match + `)`
}

// hit is one event found by search.
type hit struct {
	e       event
	snippet string
}

// search runs the text search in the calendars cals, whose owners are
// owners, at most limit events.
func search(ctx context.Context, db querier, owners []addon.UserID, cals []int64, query string, limit int) ([]hit, error) {
	match := matchQuery(query)
	if match == "" || limit <= 0 || len(cals) == 0 {
		return []hit{}, nil
	}
	parts := strings.Split(columns, ",")
	for i, c := range parts {
		parts[i] = "e." + strings.TrimSpace(c)
	}
	cols := strings.Join(parts, ", ")
	rows, err := db.QueryContext(ctx, `
		SELECT `+cols+`, snippet(a_calendar_search, 2, '', '', '…', 16)
		FROM a_calendar_search JOIN a_calendar_events e ON e.id = a_calendar_search.rowid
		WHERE a_calendar_search MATCH ? AND e.calendar_id IN (SELECT value FROM json_each(?))
		ORDER BY bm25(a_calendar_search, 10.0, 3.0, 1.0, 0.0), e.id LIMIT ?`,
		ownerMatch(owners, match), idsJSON(cals), limit)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := []hit{}
	for rows.Next() {
		var x hit
		var err error
		if x.e, err = scanEvent(rows, &x.snippet); err != nil {
			return nil, err
		}
		x.snippet = oneLine(x.snippet, 200)
		out = append(out, x)
	}
	return out, rows.Err()
}

// msOf is a moment in Unix milliseconds.
func msOf(t time.Time) int64 { return t.UnixMilli() }
