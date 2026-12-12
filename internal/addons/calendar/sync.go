package calendar

import (
	"bytes"
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"errors"
	"math"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/quelquun667/orrby/internal/addon"
	"github.com/quelquun667/orrby/internal/addon/calobj"
	"github.com/quelquun667/orrby/internal/addon/recur"
	"github.com/quelquun667/orrby/internal/addonshare"
)

// The Calendar as a sync source (#68): the caldav addon serves each
// account's events as one collection. Every write of an event, from the
// web, a device or an import, goes through writeItem: it takes the next
// seq of the account's collection as the event's revision, so that a sync
// token (the seq) names a state, and a deletion leaves a trace.

// syncState is an account's collection (a_calendar_sync).
type syncState struct {
	epoch                string
	seq, floor           int64
	homeTZ, name, colour string
	order                int
}

// newEpoch draws an epoch: 8 hexadecimal characters.
func newEpoch() string {
	var b [4]byte
	_, _ = rand.Read(b[:]) // crypto/rand.Read never fails (Go 1.24)
	return hex.EncodeToString(b[:])
}

// ensureSync creates owner's collection line when missing, with an epoch
// of its own: the Calendar erased then added back starts a new epoch, and
// the tokens of before are refused.
func ensureSync(ctx context.Context, q querier, owner addon.UserID) error {
	_, err := q.ExecContext(ctx, `INSERT INTO a_calendar_sync (owner_id, epoch) VALUES (?, ?)
		ON CONFLICT (owner_id) DO NOTHING`, int64(owner), newEpoch())
	return err
}

// readSync reads owner's collection, created when missing.
func readSync(ctx context.Context, q querier, owner addon.UserID) (syncState, error) {
	if err := ensureSync(ctx, q, owner); err != nil {
		return syncState{}, err
	}
	var s syncState
	err := q.QueryRowContext(ctx, `SELECT epoch, seq, floor, home_tz, name, colour, ordering FROM a_calendar_sync
		WHERE owner_id = ?`, int64(owner)).Scan(&s.epoch, &s.seq, &s.floor, &s.homeTZ, &s.name, &s.colour, &s.order)
	return s, err
}

// home is the zone of the floating times and whole days of s: that of the
// last change made in the web, UTC before any.
func (s syncState) home() *time.Location {
	if loc, ok := recur.LoadZone(s.homeTZ); ok {
		return loc
	}
	return time.UTC
}

// bump takes the next seq of owner's collection, the revision of a write,
// and purges the old traces (calobj.GonePurge): no task, no cost at rest.
func bump(ctx context.Context, tx *sql.Tx, owner addon.UserID, now time.Time) (int64, error) {
	if err := ensureSync(ctx, tx, owner); err != nil {
		return 0, err
	}
	var seq int64
	if err := tx.QueryRowContext(ctx, `UPDATE a_calendar_sync SET seq = seq + 1 WHERE owner_id = ? RETURNING seq`,
		int64(owner)).Scan(&seq); err != nil {
		return 0, err
	}
	return seq, purgeGone(ctx, tx, owner, now)
}

// purgeGone deletes the traces older than calobj.GoneKeep and those past
// calobj.GoneMax, then raises floor past the highest seq deleted: a token
// from before it no longer lists every deletion since, so it is refused.
func purgeGone(ctx context.Context, tx *sql.Tx, owner addon.UserID, now time.Time) error {
	var count int
	var oldest sql.NullInt64
	if err := tx.QueryRowContext(ctx, `SELECT count(*), min(gone_at) FROM a_calendar_gone WHERE owner_id = ?`,
		int64(owner)).Scan(&count, &oldest); err != nil || count == 0 {
		return err
	}
	before, keep := calobj.GonePurge(now, count, time.UnixMilli(oldest.Int64))
	var top sql.NullInt64
	if !before.IsZero() {
		if err := tx.QueryRowContext(ctx, `SELECT max(seq) FROM a_calendar_gone WHERE owner_id = ? AND gone_at < ?`,
			int64(owner), before.UnixMilli()).Scan(&top); err != nil {
			return err
		}
		res, err := tx.ExecContext(ctx, `DELETE FROM a_calendar_gone WHERE owner_id = ? AND gone_at < ?`,
			int64(owner), before.UnixMilli())
		if err != nil {
			return err
		}
		n, _ := res.RowsAffected()
		count -= int(n)
	}
	if count > keep {
		var more sql.NullInt64
		if err := tx.QueryRowContext(ctx, `SELECT max(seq) FROM (SELECT seq FROM a_calendar_gone WHERE owner_id = ?
			ORDER BY seq LIMIT ?)`, int64(owner), count-keep).Scan(&more); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM a_calendar_gone WHERE owner_id = ? AND seq <= ?`,
			int64(owner), more.Int64); err != nil {
			return err
		}
		if !top.Valid || more.Int64 > top.Int64 {
			top = more
		}
	}
	if !top.Valid {
		return nil
	}
	_, err := tx.ExecContext(ctx, `UPDATE a_calendar_sync SET floor = max(floor, ?) WHERE owner_id = ?`,
		top.Int64+1, int64(owner))
	return err
}

// writeOpts says how writeItem writes.
type writeOpts struct {
	// href names a new event; "" for DefaultHref (the web).
	href string
	// text is the text kept, byte for byte; nil for an event written in
	// Orrby, whose text is generated.
	text []byte
	// ceilings checks the account's ceilings and the disk (an import
	// checks its totals at the end instead).
	ceilings bool
	// homeTZ becomes the collection's zone: the browser's, sent apart by
	// the page (input.HomeTZ), or the zone of a first import. Never the
	// zone of the event written.
	homeTZ string
}

// rowOf is the row d makes, without its id, owner and revision.
func rowOf(d derived) event {
	e := event{fields: d.f, repeat: d.repeat(), uid: d.uid, rule: d.rule, hasRule: d.hasRule, foreign: d.foreign,
		lastEnd: d.lastEnd(), shape: d.shape, created: d.created, updated: d.updated,
		aDay: d.f.start.Day, aMonth: int(d.f.start.Month), readTZ: d.home}
	e.until = d.series().until
	start, end := d.f.moments()
	e.startAt, e.endAt = msOf(start), msOf(end)
	return e
}

// storedBytes is what an event and its exceptions count against the
// ceiling of text: its whole text when kept (its exceptions are in it),
// else the bytes of the fields.
func storedBytes(e event, text []byte, xs []exception) (int64, int64) {
	if text != nil {
		return int64(len(text)), 0
	}
	var more int64
	for _, x := range xs {
		more += x.textBytes()
	}
	return e.textBytes(), more
}

// writeItem is the one write of the columns of an event (title ... shape),
// its exceptions and its revision: a new event when prev is nil, else
// prev. d is what the columns hold: drawn from the text kept (o.text) or
// from the web's change of an event without text. It answers the event as
// written.
func writeItem(ctx context.Context, tx *sql.Tx, h addon.Host, owner addon.UserID, prev *event, d derived,
	o writeOpts) (event, error) {
	now := h.Now()
	e := rowOf(d)
	e.owner, e.kept = owner, o.text != nil
	if prev != nil {
		e.id, e.href = prev.id, prev.href
		if e.uid == "" {
			e.uid = prev.uid
		}
		if e.created == 0 {
			e.created = prev.created
		}
	}
	if e.created == 0 {
		e.created = msOf(now)
	}
	if e.updated == 0 {
		e.updated = msOf(now)
	}
	if !d.sameXs && len(d.xs) > MaxExceptionsPerEvent {
		return event{}, errTooManyExceptions
	}
	size, more := storedBytes(e, o.text, d.xs)
	rows := int64(len(d.xs))
	if d.sameXs {
		more, rows = 0, int64(len(d.up))
		for _, x := range d.up {
			more += x.textBytes()
		}
	}
	if o.ceilings {
		var old, oldRows int64
		add := 1
		if prev != nil {
			add = 0
			q := `SELECT text_bytes + COALESCE((SELECT SUM(text_bytes) FROM a_calendar_exceptions WHERE event_id = ?), 0),
				(SELECT count(*) FROM a_calendar_exceptions WHERE event_id = ?) FROM a_calendar_events WHERE id = ?`
			if d.sameXs {
				// Only the exceptions of d.up are written: each one counts
				// as new, the event's own bytes as they were.
				q = `SELECT text_bytes + 0 * ?, 0 * ? FROM a_calendar_events WHERE id = ?`
			}
			if err := tx.QueryRowContext(ctx, q, prev.id, prev.id, prev.id).Scan(&old, &oldRows); err != nil {
				return event{}, err
			}
		}
		grow := size + more - old
		if err := checkCeilings(ctx, tx, owner, add, grow); err != nil {
			return event{}, err
		}
		if room := max(grow, 0) + rowOverhead*(int64(add)+max(rows-oldRows, 0)); room > 0 {
			if err := h.RequireRoom(ctx, room); err != nil {
				return event{}, err
			}
		}
	}
	seq, err := bump(ctx, tx, owner, now)
	if err != nil {
		return event{}, err
	}
	e.revision = seq
	if o.homeTZ != "" {
		if _, err := tx.ExecContext(ctx, `UPDATE a_calendar_sync SET home_tz = ? WHERE owner_id = ?`, o.homeTZ,
			int64(owner)); err != nil {
			return event{}, err
		}
	}
	var text, lastEnd any
	if o.text != nil {
		text = string(o.text)
	}
	if e.lastEnd != nil {
		lastEnd = *e.lastEnd
	}
	cols := []any{e.title, sortKey(e.title), e.place, e.description, e.colour, size, e.allDay, e.start.String(),
		e.end.String(), e.tz, e.startAt, e.endAt, string(e.repeat), e.aDay, e.aMonth, e.created, e.updated,
		untilText(e), e.revision, ruleColumn(e.rule, e.hasRule), e.foreign, lastEnd, shapeColumn(e.shape), e.readTZ, text}
	if prev == nil {
		if e.id, err = insertRow(ctx, tx, &e, o.href, cols); err != nil {
			return event{}, err
		}
	} else if _, err := tx.ExecContext(ctx, `UPDATE a_calendar_events SET title = ?, title_key = ?, place = ?,
		description = ?, colour = ?, text_bytes = ?, all_day = ?, start_local = ?, end_local = ?, tz = ?,
		start_at = ?, end_at = ?, repeat = ?, anchor_day = ?, anchor_month = ?, created_at = ?, updated_at = ?,
		repeat_until = ?, revision = ?, rule = ?, rule_foreign = ?, last_end_at = ?, shape = ?, read_tz = ?, ical = ?,
		uid = ?
		WHERE id = ? AND owner_id = ?`, append(cols, e.uid, e.id, int64(owner))...); err != nil {
		return event{}, uniqueRefusal(err)
	}
	list := d.xs
	if d.sameXs {
		list = d.up
	} else if prev != nil {
		if err := deleteExceptions(ctx, tx, e.id); err != nil {
			return event{}, err
		}
	}
	for _, x := range list {
		x.eventID, x.owner = e.id, owner
		if x.updated == 0 {
			x.updated = e.updated
		}
		if !x.cancelled {
			start, end := x.moments()
			x.startAt, x.endAt = msOf(start), msOf(end)
		}
		if err := putException(ctx, tx, x, e.kept); err != nil {
			return event{}, err
		}
	}
	return e, nil
}

// insertRow inserts a new event with a random id, drawn again on the rare
// collision: its uid is "<id>@orrby" when it has none, its href href or
// DefaultHref. A trace of a deletion at that href goes.
func insertRow(ctx context.Context, tx *sql.Tx, e *event, href string, cols []any) (int64, error) {
	for range 8 {
		id := newEventID()
		uid := e.uid
		if uid == "" {
			uid = strconv.FormatInt(id, 10) + "@orrby"
		}
		name := href
		if name == "" {
			// Orrby's choice: its UID's name, unless a device took it for
			// another event; then a name of its id.
			name = calobj.DefaultHref(uid, id)
			var taken bool
			if err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM a_calendar_events
				WHERE owner_id = ? AND href = ?)`, int64(e.owner), name).Scan(&taken); err != nil {
				return 0, err
			}
			if taken {
				name = "orrby-" + strconv.FormatInt(id, 10) + ".ics"
			}
		}
		res, err := tx.ExecContext(ctx, `INSERT INTO a_calendar_events (title, title_key, place, description,
			colour, text_bytes, all_day, start_local, end_local, tz, start_at, end_at, repeat, anchor_day,
			anchor_month, created_at, updated_at, repeat_until, revision, rule, rule_foreign, last_end_at, shape,
			read_tz, ical, uid, id, owner_id, href)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
			ON CONFLICT (id) DO NOTHING`, append(cols, uid, id, int64(e.owner), name)...)
		if err != nil {
			return 0, uniqueRefusal(err)
		}
		if k, err := res.RowsAffected(); err != nil {
			return 0, err
		} else if k == 1 {
			e.uid, e.href = uid, name
			_, err := tx.ExecContext(ctx, `DELETE FROM a_calendar_gone WHERE owner_id = ? AND href = ?`,
				int64(e.owner), name)
			return id, err
		}
	}
	return 0, errors.New("calendar: no free id")
}

// deleteItem deletes e as the web does (its exceptions, its links, in tx)
// and leaves the trace of its href for sync-collection.
func deleteItem(ctx context.Context, tx *sql.Tx, h addon.Host, e event) error {
	if err := deleteExceptions(ctx, tx, e.id); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM a_calendar_events WHERE id = ? AND owner_id = ?`, e.id,
		int64(e.owner)); err != nil {
		return err
	}
	if err := h.Links().UnlinkObjectIn(ctx, tx, strconv.FormatInt(e.id, 10)); err != nil {
		return err
	}
	seq, err := bump(ctx, tx, e.owner, h.Now())
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO a_calendar_gone (owner_id, href, seq, gone_at) VALUES (?, ?, ?, ?)
		ON CONFLICT (owner_id, href) DO UPDATE SET seq = excluded.seq, gone_at = excluded.gone_at`,
		int64(e.owner), e.href, seq, msOf(h.Now()))
	return err
}

// exceptionsOf reads the exceptions of an event, in order of key.
func exceptionsOf(ctx context.Context, q querier, id int64) ([]exception, error) {
	rows, err := q.QueryContext(ctx, `SELECT `+exceptionColumns+` FROM a_calendar_exceptions WHERE event_id = ?
		ORDER BY occurrence`, id)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []exception
	for rows.Next() {
		x, err := scanException(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, x)
	}
	return out, rows.Err()
}

// textOf is the text of e: kept, or generated from its columns.
func textOf(ctx context.Context, q querier, e event) ([]byte, error) {
	if e.kept {
		var s string
		err := q.QueryRowContext(ctx, `SELECT ical FROM a_calendar_events WHERE id = ?`, e.id).Scan(&s)
		return []byte(s), err
	}
	xs, err := exceptionsOf(ctx, q, e.id)
	if err != nil {
		return nil, err
	}
	return generate(e, xs), nil
}

// itemByHref reads owner's event named href, nil when none.
func itemByHref(ctx context.Context, q querier, owner addon.UserID, href string) (*event, []byte, error) {
	var text sql.NullString
	e, err := scanEvent(q.QueryRowContext(ctx, `SELECT `+columns+`, ical FROM a_calendar_events
		WHERE owner_id = ? AND href = ?`, int64(owner), href), &text)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil, nil
	}
	if err != nil {
		return nil, nil, err
	}
	if !text.Valid {
		return &e, nil, nil
	}
	return &e, []byte(text.String), nil
}

// sqliteConstraintUnique is the extended code of SQLite for a unique index
// refused (SQLITE_CONSTRAINT_UNIQUE).
const sqliteConstraintUnique = 2067

// uniqueRefusal is the refusal of a unique index met by two writes at once
// (the second read before the first wrote), answered as the check before
// it would have: another event's UID (403), or a name just taken (412).
// Never a 500. It is known by its extended code, then by its column.
func uniqueRefusal(err error) error {
	var coded interface{ Code() int }
	if !errors.As(err, &coded) || coded.Code() != sqliteConstraintUnique {
		return err
	}
	msg := err.Error()
	switch {
	case strings.Contains(msg, "a_calendar_events.uid"):
		return &addon.SyncError{Status: http.StatusForbidden, Code: "caldav_uid_conflict",
			Element: nsCalDAV + "no-uid-conflict"}
	case strings.Contains(msg, "a_calendar_events.href"):
		return &addon.SyncError{Status: http.StatusPreconditionFailed, Code: "caldav_precondition_failed"}
	}
	return err
}

// syncError is err as the caldav addon answers it: a refusal with its
// precondition, a ceiling as 507.
func syncError(err error) error {
	var r *calobj.Refusal
	quota := func(code string) error {
		return &addon.SyncError{Status: http.StatusInsufficientStorage, Code: code, Element: "{DAV:}quota-not-exceeded"}
	}
	switch {
	case errors.As(err, &r):
		return (*addon.SyncError)(r)
	case errors.Is(err, errTooMany):
		return quota("calendar_too_many")
	case errors.Is(err, errTooMuchText):
		return quota("calendar_too_much_text")
	case errors.Is(err, errTooManyExceptions):
		return quota("calendar_too_many_exceptions")
	case errors.Is(err, addon.ErrDiskFull):
		return &addon.SyncError{Status: http.StatusInsufficientStorage, Code: "calendar_disk_full",
			Element: "{DAV:}sufficient-disk-space"}
	}
	return err
}

// SyncKind is the events collection (VEVENT).
func (a *Addon) SyncKind() addon.SyncKind { return addon.SyncEvents }

// head reads what every answer needs: the Host, the generation and owner's
// collection.
func (a *Addon) head(ctx context.Context, owner addon.UserID) (addon.Host, string, syncState, error) {
	h, err := a.h()
	if err != nil {
		return nil, "", syncState{}, err
	}
	gen, err := h.SyncGeneration(ctx)
	if err != nil {
		return nil, "", syncState{}, err
	}
	var s syncState
	err = inTx(ctx, h, func(tx *sql.Tx) error {
		var err error
		s, err = readSync(ctx, tx, owner)
		return err
	})
	return h, gen, s, err
}

// syncCollection is owner's collection: its token and what a device set.
func (a *Addon) syncCollection(ctx context.Context, owner addon.UserID) (addon.SyncCollection, error) {
	_, gen, s, err := a.head(ctx, owner)
	if err != nil {
		return addon.SyncCollection{}, err
	}
	return addon.SyncCollection{Token: calobj.Token(string(addon.SyncEvents), gen, s.epoch, s.seq), Name: s.name,
		Colour: s.colour, Order: s.order, HomeZone: s.home().String()}, nil
}

// ref is an event as a list names it, before its text is read.
type ref struct {
	id, revision, updated, size int64
	href, uid                   string
	kept                        bool
}

// refColumns are the columns scanRef reads.
const refColumns = `id, revision, updated_at, coalesce(length(CAST(ical AS BLOB)), 0), coalesce(href, ''),
	coalesce(uid, ''), ical IS NOT NULL`

func scanRefs(rows *sql.Rows) ([]ref, error) {
	defer func() { _ = rows.Close() }()
	var out []ref
	for rows.Next() {
		var r ref
		if err := rows.Scan(&r.id, &r.revision, &r.updated, &r.size, &r.href, &r.uid, &r.kept); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// syncBatch is how many texts a list reads at once, each batch in a short
// transaction of its own: a long list never holds the database.
const syncBatch = 100

// emit sends the items refs name to fn, reading their texts by batches:
// the kept ones when withData, the generated ones always (their size).
func emit(ctx context.Context, h addon.Host, gen, epoch string, refs []ref, withData bool,
	fn func(addon.SyncItem) error) error {
	for i := 0; i < len(refs); i += syncBatch {
		batch := refs[i:min(i+syncBatch, len(refs))]
		texts := map[int64][]byte{}
		err := inTx(ctx, h, func(tx *sql.Tx) error {
			for _, r := range batch {
				if r.kept && !withData {
					continue
				}
				e, err := scanEvent(tx.QueryRowContext(ctx, `SELECT `+columns+` FROM a_calendar_events WHERE id = ?`, r.id))
				if errors.Is(err, sql.ErrNoRows) {
					continue // deleted since: a trace says so next time
				}
				if err != nil {
					return err
				}
				if texts[r.id], err = textOf(ctx, tx, e); err != nil {
					return err
				}
			}
			return nil
		})
		if err != nil {
			return err
		}
		for _, r := range batch {
			it := addon.SyncItem{Href: r.href, UID: r.uid, ETag: calobj.ETag(gen, epoch, r.revision),
				Modified: time.UnixMilli(r.updated).UTC(), Size: r.size}
			if t, ok := texts[r.id]; ok {
				it.Size = int64(len(t))
				if withData {
					it.Data = t
				}
			} else if !r.kept {
				continue
			}
			if err := fn(it); err != nil {
				return err
			}
		}
	}
	return nil
}

// list reads the refs of a query.
func list(ctx context.Context, q querier, where string, args ...any) ([]ref, error) {
	rows, err := q.QueryContext(ctx, `SELECT `+refColumns+` FROM a_calendar_events WHERE `+where, args...)
	if err != nil {
		return nil, err
	}
	return scanRefs(rows)
}

// syncItems lists every event of owner.
func (a *Addon) syncItems(ctx context.Context, owner addon.UserID, withData bool, fn func(addon.SyncItem) error) error {
	h, gen, s, err := a.head(ctx, owner)
	if err != nil {
		return err
	}
	refs, err := list(ctx, h.DB(), `owner_id = ? ORDER BY id`, int64(owner))
	if err != nil {
		return err
	}
	return emit(ctx, h, gen, s.epoch, refs, withData, fn)
}

// syncGet sends the events of hrefs that exist, in the order asked; the others
// are left out.
func (a *Addon) syncGet(ctx context.Context, owner addon.UserID, hrefs []string, withData bool,
	fn func(addon.SyncItem) error) error {
	h, gen, s, err := a.head(ctx, owner)
	if err != nil {
		return err
	}
	var refs []ref
	for _, href := range hrefs {
		got, err := list(ctx, h.DB(), `owner_id = ? AND href = ?`, int64(owner), href)
		if err != nil {
			return err
		}
		refs = append(refs, got...)
	}
	return emit(ctx, h, gen, s.epoch, refs, withData, fn)
}

// rangeSteps bounds the walk of one series for a time-range: past it, the
// series is answered by excess (a device drops an event it does not need,
// it loses one that is missing).
const rangeSteps = 64

// syncQuery sends the events that may meet q: by the index of the UID, and by
// a time-range, on the occurrences of each series (calobj.EventMeets),
// cancelled ones left out, a device's rule answered by excess.
func (a *Addon) syncQuery(ctx context.Context, owner addon.UserID, q addon.SyncQuery, withData bool,
	fn func(addon.SyncItem) error) error {
	h, gen, s, err := a.head(ctx, owner)
	if err != nil {
		return err
	}
	if q.Range == nil {
		// Neither a time-range nor a UID: every event (vdirsyncer lists a
		// collection this way, and takes an empty answer for deletions).
		where, args := `owner_id = ? ORDER BY id`, []any{int64(owner)}
		if q.UID != "" {
			where, args = `owner_id = ? AND uid = ? ORDER BY id`, []any{int64(owner), q.UID}
		}
		refs, err := list(ctx, h.DB(), where, args...)
		if err != nil {
			return err
		}
		return emit(ctx, h, gen, s.epoch, refs, withData, fn)
	}
	refs, err := inRange(ctx, h.DB(), owner, q, s.home())
	if err != nil {
		return err
	}
	return emit(ctx, h, gen, s.epoch, refs, withData, fn)
}

// inRange lists the refs of owner's events that may meet q.Range (and have
// q.UID when set).
func inRange(ctx context.Context, db querier, owner addon.UserID, q addon.SyncQuery, _ *time.Location) ([]ref, error) {
	r := calobj.SyncRange{Start: q.Range.Start, End: q.Range.End}
	lo, hi := int64(math.MinInt64), int64(math.MaxInt64)
	if !r.Start.IsZero() {
		lo = msOf(r.Start)
	}
	if !r.End.IsZero() {
		hi = msOf(r.End)
	}
	where := `owner_id = ? AND (? = '' OR uid = ?) AND ((start_at < ? AND (last_end_at IS NULL OR last_end_at >= ?))
		OR id IN (SELECT event_id FROM a_calendar_exceptions WHERE owner_id = ? AND start_at < ? AND end_at >= ?))`
	args := []any{int64(owner), q.UID, q.UID, hi, lo, int64(owner), hi, lo}
	rows, err := db.QueryContext(ctx, `SELECT `+windowColumns+`, `+refColumns+` FROM a_calendar_events WHERE `+
		where+` ORDER BY id`, args...)
	if err != nil {
		return nil, err
	}
	type cand struct {
		e event
		r ref
	}
	var cands []cand
	var series []int64
	longest := time.Duration(0)
	for rows.Next() {
		var c cand
		e, err := scanEvent(rows, &c.r.id, &c.r.revision, &c.r.updated, &c.r.size, &c.r.href, &c.r.uid, &c.r.kept)
		if err != nil {
			_ = rows.Close()
			return nil, err
		}
		c.e = e
		cands = append(cands, c)
		if e.series().repeats() {
			series = append(series, e.id)
			longest = max(longest, e.span())
		}
	}
	_ = rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	moved, err := movedIDs(ctx, db, owner, lo, hi)
	if err != nil {
		return nil, err
	}
	var skip map[int64][]int64
	if len(series) > 0 && !r.Start.IsZero() {
		far := time.Date(recur.MaxYear+1, 1, 1, 0, 0, 0, 0, time.UTC)
		if !r.End.IsZero() {
			far = r.End.Add(keyMargin)
		}
		if skip, err = windowKeys(ctx, db, series, r.Start.Add(-longest-keyMargin), far); err != nil {
			return nil, err
		}
	}
	var out []ref
	for i, c := range cands {
		if i%256 == 0 {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
		}
		if moved[c.e.id] || seriesMeets(c.e, r, skip[c.e.id]) {
			out = append(out, c.r)
		}
	}
	return out, nil
}

// movedIDs are the events with an occurrence changed on its own that meets
// [lo, hi] in Unix ms.
func movedIDs(ctx context.Context, db querier, owner addon.UserID, lo, hi int64) (map[int64]bool, error) {
	rows, err := db.QueryContext(ctx, `SELECT DISTINCT event_id FROM a_calendar_exceptions
		WHERE owner_id = ? AND start_at < ? AND end_at >= ?`, int64(owner), hi, lo)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := map[int64]bool{}
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out[id] = true
	}
	return out, rows.Err()
}

// seriesMeets reports whether an occurrence of e (skip: the minute keys
// left out) meets r, after at most rangeSteps steps from the first that
// may: past them, true by excess. An event alone meets r by its moments; a
// device's rule always does (the SQL bounded it by its last end).
func seriesMeets(e event, r calobj.SyncRange, skip []int64) bool {
	s := e.series()
	switch {
	case e.foreign != "":
		return true
	case !s.repeats():
		return calobj.EventMeets(time.UnixMilli(e.startAt), time.UnixMilli(e.endAt), r)
	case r.Start.IsZero():
		return true
	}
	rs, loc := s.rs(), s.zone()
	lo := r.Start.In(loc).Add(-s.span())
	k := &cursor{skip: skip}
	c := rs.SkipTo(recur.Civil{Year: lo.Year(), Month: lo.Month(), Day: lo.Day()}.AddDays(-1))
	for range rangeSteps {
		if c.Year > recur.MaxYear || s.ended(c) {
			return false
		}
		start, end := s.at(c).momentsIn(loc)
		if !r.End.IsZero() && !start.Before(r.End) {
			return false
		}
		if calobj.EventMeets(start, end, r) && !k.skipped(c) {
			return true
		}
		c = stepOf(rs, c)
	}
	return true
}

// syncChanges sends what changed since token: the events of a revision above
// its seq, and the names deleted since (Gone). The empty token lists every
// event. A token of another collection, epoch or generation, from before
// the floor or from the future is addon.ErrSyncTokenInvalid.
func (a *Addon) syncChanges(ctx context.Context, owner addon.UserID, token string, withData bool,
	fn func(addon.SyncChange) error) (string, error) {
	h, err := a.h()
	if err != nil {
		return "", err
	}
	gen, err := h.SyncGeneration(ctx)
	if err != nil {
		return "", err
	}
	var s syncState
	var refs []ref
	var gone []string
	err = inTx(ctx, h, func(tx *sql.Tx) error {
		var err error
		if s, err = readSync(ctx, tx, owner); err != nil {
			return err
		}
		var from int64
		if token != "" {
			var ok bool
			if from, ok = calobj.TokenValid(token, string(addon.SyncEvents), gen, s.epoch, s.floor, s.seq); !ok {
				return addon.ErrSyncTokenInvalid
			}
		}
		where := `owner_id = ? AND revision > ? ORDER BY revision`
		if token == "" {
			where, from = `owner_id = ? AND ? = ? ORDER BY revision`, 0
		}
		args := []any{int64(owner), from}
		if token == "" {
			args = append(args, 0)
		}
		if refs, err = list(ctx, tx, where, args...); err != nil || token == "" {
			return err
		}
		rows, err := tx.QueryContext(ctx, `SELECT href FROM a_calendar_gone WHERE owner_id = ? AND seq > ? ORDER BY seq`,
			int64(owner), from)
		if err != nil {
			return err
		}
		defer func() { _ = rows.Close() }()
		for rows.Next() {
			var href string
			if err := rows.Scan(&href); err != nil {
				return err
			}
			gone = append(gone, href)
		}
		return rows.Err()
	})
	if err != nil {
		return "", err
	}
	for _, href := range gone {
		if err := fn(addon.SyncChange{Href: href, Gone: true}); err != nil {
			return "", err
		}
	}
	err = emit(ctx, h, gen, s.epoch, refs, withData, func(it addon.SyncItem) error {
		return fn(addon.SyncChange{Href: it.Href, Item: it})
	})
	return calobj.Token(string(addon.SyncEvents), gen, s.epoch, s.seq), err
}

// syncPut writes the text of p, kept byte for byte, its columns drawn from it:
// its conditions and its UID are read in the transaction of the write.
func (a *Addon) syncPut(ctx context.Context, owner addon.UserID, p addon.SyncPut) (addon.SyncPutResult, error) {
	h, err := a.h()
	if err != nil {
		return addon.SyncPutResult{}, err
	}
	if !calobj.ValidHref(p.Href) {
		return addon.SyncPutResult{}, syncError(invalidObject())
	}
	res, err := calobj.Parse(ctx, p.Body, string(addon.SyncEvents))
	if err != nil {
		return addon.SyncPutResult{}, syncError(err)
	}
	gen, err := h.SyncGeneration(ctx)
	if err != nil {
		return addon.SyncPutResult{}, err
	}
	var out addon.SyncPutResult
	err = inTx(ctx, h, func(tx *sql.Tx) error {
		s, err := readSync(ctx, tx, owner)
		if err != nil {
			return err
		}
		prev, text, err := itemByHref(ctx, tx, owner, p.Href)
		if err != nil {
			return err
		}
		current := ""
		if prev != nil {
			current = calobj.ETag(gen, s.epoch, prev.revision)
		}
		if !calobj.Conditions(current, p.IfMatch, p.IfNoneMatch) {
			return &addon.SyncError{Status: http.StatusPreconditionFailed, Code: "caldav_precondition_failed"}
		}
		if err := uidFree(ctx, tx, owner, res.UID, p.Href); err != nil {
			return err
		}
		if prev != nil && prev.uid != res.UID {
			return &addon.SyncError{Status: http.StatusForbidden, Code: "caldav_uid_changed",
				Element: nsCalDAV + "valid-calendar-object-resource"}
		}
		if prev != nil && text != nil && bytes.Equal(text, p.Body) {
			out = addon.SyncPutResult{ETag: current}
			return nil
		}
		d, err := deriveEvent(res, s.home())
		if err != nil {
			return err
		}
		e, err := writeItem(ctx, tx, h, owner, prev, d, writeOpts{href: p.Href, text: p.Body, ceilings: true})
		if err != nil {
			return err
		}
		out = addon.SyncPutResult{ETag: calobj.ETag(gen, s.epoch, e.revision), Created: prev == nil}
		return nil
	})
	return out, syncError(err)
}

// uidFree refuses a UID another event of owner bears under another name.
func uidFree(ctx context.Context, q querier, owner addon.UserID, uid, href string) error {
	var other string
	err := q.QueryRowContext(ctx, `SELECT coalesce(href, '') FROM a_calendar_events WHERE owner_id = ? AND uid = ?
		AND coalesce(href, '') <> ?`, int64(owner), uid, href).Scan(&other)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return nil
	case err != nil:
		return err
	}
	return &addon.SyncError{Status: http.StatusForbidden, Code: "caldav_uid_conflict",
		Element: nsCalDAV + "no-uid-conflict", Href: other}
}

// syncDelete deletes the event href as the web does, its links with it.
func (a *Addon) syncDelete(ctx context.Context, owner addon.UserID, href string, ifMatch []string) error {
	h, err := a.h()
	if err != nil {
		return err
	}
	gen, err := h.SyncGeneration(ctx)
	if err != nil {
		return err
	}
	return inTx(ctx, h, func(tx *sql.Tx) error {
		s, err := readSync(ctx, tx, owner)
		if err != nil {
			return err
		}
		prev, _, err := itemByHref(ctx, tx, owner, href)
		if err != nil {
			return err
		}
		if prev == nil {
			return addon.ErrSyncNotFound
		}
		if !calobj.Conditions(calobj.ETag(gen, s.epoch, prev.revision), ifMatch, false) {
			return &addon.SyncError{Status: http.StatusPreconditionFailed, Code: "caldav_precondition_failed"}
		}
		return deleteItem(ctx, tx, h, *prev)
	})
}

// syncSetProps keeps the name, colour and order a device set: they do not
// move the token.
func (a *Addon) syncSetProps(ctx context.Context, owner addon.UserID, p addon.SyncProps) error {
	h, err := a.h()
	if err != nil {
		return err
	}
	return inTx(ctx, h, func(tx *sql.Tx) error {
		if err := ensureSync(ctx, tx, owner); err != nil {
			return err
		}
		set := func(col string, v any) error {
			q := map[string]string{
				"name":     `UPDATE a_calendar_sync SET name = ? WHERE owner_id = ?`,
				"colour":   `UPDATE a_calendar_sync SET colour = ? WHERE owner_id = ?`,
				"ordering": `UPDATE a_calendar_sync SET ordering = ? WHERE owner_id = ?`,
			}[col]
			_, err := tx.ExecContext(ctx, q, v, int64(owner))
			return err
		}
		if p.Name != nil {
			if err := set("name", *p.Name); err != nil {
				return err
			}
		}
		if p.Colour != nil {
			if err := set("colour", *p.Colour); err != nil {
				return err
			}
		}
		if p.Order != nil {
			return set("ordering", *p.Order)
		}
		return nil
	})
}

// The source by collection (1.9.0). A person has one collection here, of
// before 1.9.0, under the key of its kind, at the level Owner: any other
// key is not found. The collections of 1.9.0 come with their own tables.

// legacyOwner is the owner of the collection key for person: person, for
// the key of the kind.
func legacyOwner(person addon.UserID, key string) (addon.UserID, error) {
	if key != string(addon.SyncEvents) {
		return 0, addon.ErrSyncNotFound
	}
	return person, nil
}

// Collections lists the collections person sees: their own.
func (a *Addon) Collections(_ context.Context, person addon.UserID) ([]addon.SyncCollectionRef, error) {
	return []addon.SyncCollectionRef{{Key: string(addon.SyncEvents), Level: addonshare.Owner, Owner: person}}, nil
}

// Collection is person's collection key: its token and what a device set.
func (a *Addon) Collection(ctx context.Context, person addon.UserID, key string) (addon.SyncCollection, error) {
	owner, err := legacyOwner(person, key)
	if err != nil {
		return addon.SyncCollection{}, err
	}
	c, err := a.syncCollection(ctx, owner)
	c.Level = addonshare.Owner
	return c, err
}

// Items lists the items of the collection key.
func (a *Addon) Items(ctx context.Context, person addon.UserID, key string, withData bool, fn func(addon.SyncItem) error) error {
	owner, err := legacyOwner(person, key)
	if err != nil {
		return err
	}
	return a.syncItems(ctx, owner, withData, fn)
}

// Get reads the items of the collection key named by hrefs.
func (a *Addon) Get(ctx context.Context, person addon.UserID, key string, hrefs []string, withData bool,
	fn func(addon.SyncItem) error) error {
	owner, err := legacyOwner(person, key)
	if err != nil {
		return err
	}
	return a.syncGet(ctx, owner, hrefs, withData, fn)
}

// Query lists the items of the collection key that meet q.
func (a *Addon) Query(ctx context.Context, person addon.UserID, key string, q addon.SyncQuery, withData bool,
	fn func(addon.SyncItem) error) error {
	owner, err := legacyOwner(person, key)
	if err != nil {
		return err
	}
	return a.syncQuery(ctx, owner, q, withData, fn)
}

// Changes lists what changed in the collection key since token.
func (a *Addon) Changes(ctx context.Context, person addon.UserID, key, token string, withData bool,
	fn func(addon.SyncChange) error) (string, error) {
	owner, err := legacyOwner(person, key)
	if err != nil {
		return "", err
	}
	return a.syncChanges(ctx, owner, token, withData, fn)
}

// Put writes one resource of the collection key.
func (a *Addon) Put(ctx context.Context, person addon.UserID, key string, p addon.SyncPut) (addon.SyncPutResult, error) {
	owner, err := legacyOwner(person, key)
	if err != nil {
		return addon.SyncPutResult{}, err
	}
	return a.syncPut(ctx, owner, p)
}

// Delete removes one resource of the collection key.
func (a *Addon) Delete(ctx context.Context, person addon.UserID, key, href string, ifMatch []string) error {
	owner, err := legacyOwner(person, key)
	if err != nil {
		return err
	}
	return a.syncDelete(ctx, owner, href, ifMatch)
}

// SetProps keeps what a device sets on the collection key.
func (a *Addon) SetProps(ctx context.Context, person addon.UserID, key string, p addon.SyncProps) error {
	owner, err := legacyOwner(person, key)
	if err != nil {
		return err
	}
	return a.syncSetProps(ctx, owner, p)
}
