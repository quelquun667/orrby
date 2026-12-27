package reminders

import (
	"bytes"
	"context"
	"database/sql"
	"errors"

	"github.com/quelquun667/orrby/internal/addon"
	"github.com/quelquun667/orrby/internal/addon/calobj"
)

// rereadBatch is how many reminders one transaction of rereadUTC reads
// again (a variable for the tests).
var rereadBatch = 200

// rereadBatchDone runs after each transaction of rereadUTC is committed
// (the tests cut the pass there).
var rereadBatchDone = func() {}

// rereadUTC reads again, once, the columns of the reminders a device wrote
// as a series in UTC, which 1.13 read on the clock of their list (#135):
// due_local, tz ("UTC"), due_at, the anchors and the rule. Only the
// columns: the text, its revision (its ETag) and updated_at stay, since
// Orrby never wrote an exception into such a series (it only removes
// them), so a device has nothing to fetch again. A row whose tz is already
// UTC, or whose revision moved since the list was taken, is left. The pass
// runs by transactions of rereadBatch reminders; the last one writes the
// row of a_reminders_utc_reread_done, so that a pass cut in the middle is
// finished by the next Start, and a pass done is never run again (one
// query). A reminder it cannot read is left as it is, with a Warn, once.
// It runs at Start, before the Host is kept: the web and CalDAV answer
// ErrStopped meanwhile, so nothing writes at the same time.
func rereadUTC(ctx context.Context, h addon.Host) error {
	db := h.DB()
	var done int
	if err := db.QueryRowContext(ctx, `SELECT count(*) FROM a_reminders_utc_reread_done`).Scan(&done); err != nil {
		return err
	}
	if done > 0 {
		return nil
	}
	type candidate struct{ id, revision int64 }
	var all []candidate
	rows, err := db.QueryContext(ctx, `SELECT id, revision FROM a_reminders_reminders
		WHERE ical IS NOT NULL AND length(due_local) = 16 AND tz <> 'UTC' ORDER BY id`)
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
	read, left := 0, 0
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
				ok, err := rereadOne(ctx, tx, c.id, c.revision)
				switch {
				case err != nil && baseFailure(ctx, err):
					return err
				case err != nil:
					if _, rerr := tx.ExecContext(ctx, `ROLLBACK TO SAVEPOINT reread_row`); rerr != nil {
						return rerr
					}
					if errors.Is(err, errUnreadable) {
						log.Warn("reminders: a UTC series could not be read again", "reminder", c.id)
					} else {
						log.Warn("reminders: a UTC series could not be written again, left as stored; it will not be read again", "reminder", c.id, "error", err.Error())
					}
					left++
				case ok:
					read++
				}
				if _, err := tx.ExecContext(ctx, `RELEASE SAVEPOINT reread_row`); err != nil {
					return err
				}
			}
			if last {
				_, err := tx.ExecContext(ctx, `INSERT INTO a_reminders_utc_reread_done (done_at) VALUES (?)`, msOf(h.Now()))
				return err
			}
			return nil
		})
		if err != nil {
			return err
		}
		rereadBatchDone()
	}
	log.Info("reminders: UTC series read again", "reminders", read, "left", left)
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
var errUnreadable = errors.New("reminders: text not read")

// rereadOne reads again the reminder id, in tx, when it is still at
// revision and a series written in UTC: ok reports its columns written.
func rereadOne(ctx context.Context, tx *sql.Tx, id, revision int64) (ok bool, err error) {
	var text []byte
	var homeTZ string
	err = tx.QueryRowContext(ctx, `SELECT CAST(r.ical AS BLOB), l.home_tz FROM a_reminders_reminders r
		JOIN a_reminders_lists l ON l.id = r.list_id
		WHERE r.id = ? AND r.revision = ? AND r.tz <> 'UTC' AND r.ical IS NOT NULL`, id, revision).Scan(&text, &homeTZ)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if !bytes.Contains(text, []byte("RRULE")) && !bytes.Contains(text, []byte("RDATE")) &&
		!bytes.Contains(text, []byte("EXRULE")) {
		return false, nil
	}
	res, err := calobj.Parse(ctx, text, kind)
	if err != nil {
		return false, errUnreadable
	}
	if !dueUTC(res.Master) || !repeatsText(res.Master) {
		return false, nil
	}
	d, err := deriveTodo(res, list{homeTZ: homeTZ}.home())
	if err != nil {
		return false, errUnreadable
	}
	return true, rewriteColumns(ctx, tx, id, d.reminder)
}

// rewriteColumns writes the columns of r that the clock of its series
// gives, and only them: not its text, its revision nor updated_at.
func rewriteColumns(ctx context.Context, tx *sql.Tx, id int64, r reminder) error {
	_, err := tx.ExecContext(ctx, `UPDATE a_reminders_reminders SET due_local = ?, tz = ?, due_at = ?, repeat = ?,
		anchor_day = ?, anchor_month = ?, rule = ? WHERE id = ?`,
		r.dueLocal(), r.tz, r.dueAt, string(r.repeat), r.aDay, r.aMonth, encodeRule(r.rule), id)
	return err
}
