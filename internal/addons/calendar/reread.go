package calendar

import (
	"bytes"
	"context"
	"database/sql"
	"errors"

	"github.com/quelquun667/orrby/internal/addon"
	"github.com/quelquun667/orrby/internal/addon/calobj"
)

// rereadBatch is how many events one transaction of rereadUTC reads again
// (a variable for the tests).
var rereadBatch = 200

// rereadBatchDone runs after each transaction of rereadUTC is committed
// (the tests cut the pass there).
var rereadBatchDone = func() {}

// rereadUTC reads again, once, the events a device wrote as a series in
// UTC, which 1.13 read on the clock of their calendar (#135). An event
// whose exceptions Orrby wrote on the old reading has them moved (realign)
// and its text written again (writeItem): its revision, so its ETag,
// moves, and a device fetches the exceptions as they are now meant. The
// others have only their columns written (rewriteColumns): their text,
// revision and updated_at stay, a device has nothing to fetch. A row whose
// tz is already UTC, or whose revision moved since the list was taken, is
// left. The pass runs by transactions of rereadBatch events; the last one
// writes the row of a_calendar_utc_reread_done, so that a pass cut in the
// middle is finished by the next Start, and a pass done is never run
// again (one query). An event it cannot read is left as it is, with a
// Warn, once. It runs at Start, before the Host is kept: the web and
// CalDAV answer ErrStopped meanwhile, so nothing writes at the same time.
func rereadUTC(ctx context.Context, h addon.Host) error {
	db := h.DB()
	var done int
	if err := db.QueryRowContext(ctx, `SELECT count(*) FROM a_calendar_utc_reread_done`).Scan(&done); err != nil {
		return err
	}
	if done > 0 {
		return nil
	}
	type candidate struct{ id, revision int64 }
	var all []candidate
	rows, err := db.QueryContext(ctx, `SELECT id, revision FROM a_calendar_events
		WHERE ical IS NOT NULL AND all_day = 0 AND tz <> 'UTC' ORDER BY id`)
	if err != nil {
		return err
	}
	for rows.Next() {
		var c candidate
		if err := rows.Scan(&c.id, &c.revision); err != nil {
			_ = rows.Close()
			return err
		}
		all = append(all, c)
	}
	_ = rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	log := h.Logger()
	events, moved, left := 0, 0, 0
	for i := 0; i == 0 || i < len(all); i += rereadBatch {
		batch := all[i:min(i+rereadBatch, len(all))]
		last := i+rereadBatch >= len(all)
		err := inTx(ctx, h, func(tx *sql.Tx) error {
			for _, c := range batch {
				// A savepoint for each row: an error of its own undoes
				// it alone, and the pass goes on (owner's decision,
				// 2026-12-27).
				if _, err := tx.ExecContext(ctx, `SAVEPOINT reread_row`); err != nil {
					return err
				}
				r, err := rereadOne(ctx, tx, h, c.id, c.revision)
				switch {
				case err != nil && baseFailure(ctx, err):
					return err
				case err != nil:
					if _, rerr := tx.ExecContext(ctx, `ROLLBACK TO SAVEPOINT reread_row`); rerr != nil {
						return rerr
					}
					if errors.Is(err, errUnreadable) {
						log.Warn("calendar: a UTC series could not be read again", "event", c.id)
					} else {
						log.Warn("calendar: a UTC series could not be written again, left as stored; it will not be read again", "event", c.id, "error", err.Error())
						left++ // the row itself, counted as the reminders count it
					}
					r = reread{}
				}
				if _, err := tx.ExecContext(ctx, `RELEASE SAVEPOINT reread_row`); err != nil {
					return err
				}
				if r.read {
					events++
				}
				moved += r.moved
				for _, v := range r.left {
					log.Warn("calendar: an exception of a UTC series was left as written", "event", c.id, "value", v)
					left++
				}
			}
			if last {
				_, err := tx.ExecContext(ctx, `INSERT INTO a_calendar_utc_reread_done (done_at) VALUES (?)`, msOf(h.Now()))
				return err
			}
			return nil
		})
		if err != nil {
			return err
		}
		rereadBatchDone()
	}
	log.Info("calendar: UTC series read again", "events", events, "moved", moved, "left", left)
	return nil
}

// sqliteConstraint is the primary code of SQLite for a constraint refused
// (a unique index, a CHECK, a trigger's RAISE).
const sqliteConstraint = 19

// baseFailure reports an error of the database itself, which stops the
// pass and fails Start without the row done: the context done, the
// connection or the transaction gone, an SQLite error other than a
// constraint refused (disk full, I/O, a base closed). Any other error is
// the row's own: the row is left as it is, with a Warn.
func baseFailure(ctx context.Context, err error) bool {
	if ctx.Err() != nil || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) ||
		errors.Is(err, sql.ErrConnDone) || errors.Is(err, sql.ErrTxDone) {
		return true
	}
	var coded interface{ Code() int }
	return errors.As(err, &coded) && coded.Code()&0xff != sqliteConstraint
}

// errUnreadable is a text rereadOne cannot read: left as it is.
var errUnreadable = errors.New("calendar: text not read")

// reread is what rereadOne did: read the event again, moved exceptions,
// and left those named.
type reread struct {
	read  bool
	moved int
	left  []string
}

// rereadOne reads again the event id, in tx, when it is still at revision
// and a series written in UTC.
func rereadOne(ctx context.Context, tx *sql.Tx, h addon.Host, id, revision int64) (reread, error) {
	e, err := scanEvent(tx.QueryRowContext(ctx, `SELECT `+columns+` FROM a_calendar_events
		WHERE id = ? AND revision = ? AND tz <> 'UTC' AND ical IS NOT NULL AND all_day = 0`, id, revision))
	if errors.Is(err, sql.ErrNoRows) {
		return reread{}, nil
	}
	if err != nil {
		return reread{}, err
	}
	text, err := textOf(ctx, tx, e)
	if err != nil {
		return reread{}, err
	}
	if !bytes.Contains(text, []byte("RRULE")) && !bytes.Contains(text, []byte("RDATE")) &&
		!bytes.Contains(text, []byte("EXRULE")) {
		return reread{}, nil
	}
	res, err := calobj.Parse(ctx, text, string(addon.SyncEvents))
	if err != nil {
		return reread{}, errUnreadable
	}
	if !startsUTC(res.Master) || !repeatsText(res.Master) {
		return reread{}, nil
	}
	home := e.readZone()
	moved, left := realign(res, home, h.Now())
	d, err := deriveEvent(res, home)
	if err != nil {
		return reread{}, errUnreadable
	}
	r := reread{read: true, moved: moved, left: left}
	if moved > 0 {
		c, err := calendarByID(ctx, tx, e.calendar)
		if err != nil {
			return reread{}, err
		}
		_, err = writeItem(ctx, tx, h, c, &e, d, writeOpts{text: res.Encode()})
		return r, err
	}
	return r, rewriteColumns(ctx, tx, e, d)
}

// rewriteColumns writes the columns of e that the clock of its series
// gives (d), and its exceptions, and only them: not its text, its revision
// nor updated_at, so that its ETag stays.
func rewriteColumns(ctx context.Context, tx *sql.Tx, e event, d derived) error {
	n := rowOf(d)
	var lastEnd any
	if n.lastEnd != nil {
		lastEnd = *n.lastEnd
	}
	if _, err := tx.ExecContext(ctx, `UPDATE a_calendar_events SET all_day = ?, start_local = ?, end_local = ?, tz = ?,
		start_at = ?, end_at = ?, repeat = ?, anchor_day = ?, anchor_month = ?, repeat_until = ?, rule = ?,
		rule_foreign = ?, last_end_at = ?, shape = ?, read_tz = ? WHERE id = ?`,
		n.allDay, n.start.String(), n.end.String(), n.tz, n.startAt, n.endAt, string(n.repeat), n.aDay, n.aMonth,
		untilText(n), ruleColumn(n.rule, n.hasRule), n.foreign, lastEnd, shapeColumn(n.shape), n.readTZ,
		e.id); err != nil {
		return err
	}
	if err := deleteExceptions(ctx, tx, e.id); err != nil {
		return err
	}
	for _, x := range d.xs {
		x.eventID, x.owner = e.id, e.owner
		if x.updated == 0 {
			x.updated = e.updated
		}
		if !x.cancelled {
			start, end := x.moments()
			x.startAt, x.endAt = msOf(start), msOf(end)
		}
		if err := putException(ctx, tx, x, true); err != nil {
			return err
		}
	}
	return nil
}
