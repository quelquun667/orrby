package reminders

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"io"
	"net/http"
	"time"

	"github.com/quelquun667/orrby/internal/addon"
	"github.com/quelquun667/orrby/internal/addon/calobj"
	"github.com/quelquun667/orrby/internal/addon/dataport"
	"github.com/quelquun667/orrby/internal/addon/ical"
)

// The export and import of reminders as iCalendar to-dos (VTODO). Since
// 1.6 (#68) both go through the text of each reminder: the export gives
// the text kept (a device's, an import's) or generated, and the import
// passes each to-do of the file through the path of a CalDAV PUT, so that
// what Orrby does not show (alarms, a priority, sub-tasks...) is kept and
// given back. Only a repeat rule outside the common set (shown by its
// first date) and a time zone guessed or unknown are listed as simplified.

// prodID names Orrby in the files it writes.
const prodID = "-//Orrby//Reminders//EN"

// maxImport bounds the body of an import, written to the core's spool.
const maxImport = 32 << 20

// dateOnlyClock is the clock a due date without a time (DUE;VALUE=DATE)
// is read at: the start of its day, so its dueAt sorts it first in its day.
// The reminder keeps dateOnly: no time is shown nor written.
var dateOnlyClock = [2]int{0, 0}

// zoneYears is how far past its due date the zone of a reminder is
// written when its series has no end.
const zoneYears = 10

func put(w *ical.Writer, name string, d ical.DateTime) { w.Line(name, d.Format(), d.Params()...) }

// stampOf is a DATE-TIME value of c in Unix ms (UTC, or the fallback zone
// for a floating one), 0 when absent or unreadable.
func stampOf(c *ical.Component, name string) int64 {
	p, ok := c.Get(name)
	if !ok {
		return 0
	}
	d, err := ical.ParseDateTime(p)
	if err != nil || d.DateOnly {
		return 0
	}
	return time.Date(d.Year, d.Month, d.Day, d.Hour, d.Minute, d.Second, 0, time.UTC).UnixMilli()
}

// ownedAll reads every reminder of owner, oldest first.
func ownedAll(ctx context.Context, q querier, owner addon.UserID) ([]reminder, error) {
	rows, err := q.QueryContext(ctx, `SELECT `+columns+` FROM a_reminders_reminders
		WHERE owner_id = ? ORDER BY created_at, id`, int64(owner))
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []reminder
	for rows.Next() {
		r, err := scan(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// writeExport writes the reminders of list as one VCALENDAR: each one's
// text without its own VCALENDAR, and one VTIMEZONE per TZID (the first
// met). It reads the texts twice (the zones, then the to-dos), so that no
// more than one text is held at a time.
func writeExport(ctx context.Context, q querier, out io.Writer, list []reminder) error {
	each := func(fn func(c *ical.Component) error) error {
		for _, r := range list {
			text, err := textOf(ctx, q, r)
			if errors.Is(err, sql.ErrNoRows) {
				continue
			}
			if err != nil {
				return err
			}
			cal, err := ical.Parse(ctx, bytes.NewReader(text))
			if err != nil {
				return err
			}
			for _, c := range cal.Children {
				if err := fn(c); err != nil {
					return err
				}
			}
		}
		return nil
	}
	w := ical.NewWriter(out)
	w.Begin("VCALENDAR")
	w.Line("VERSION", "2.0")
	w.Line("PRODID", prodID)
	w.Line("CALSCALE", "GREGORIAN")
	if err := w.Flush(); err != nil {
		return err
	}
	seen := map[string]bool{}
	err := each(func(c *ical.Component) error {
		if id := c.Text("TZID"); c.Name == "VTIMEZONE" && !seen[id] {
			seen[id] = true
			return ical.Encode(out, c)
		}
		return nil
	})
	if err != nil {
		return err
	}
	if err := each(func(c *ical.Component) error {
		if c.Name == "VTIMEZONE" {
			return nil
		}
		return ical.Encode(out, c)
	}); err != nil {
		return err
	}
	w.End("VCALENDAR")
	return w.Flush()
}

func (a *Addon) exportRoute(w http.ResponseWriter, r *http.Request, h addon.Host, caller addon.Account) {
	list, err := ownedAll(r.Context(), h.DB(), caller.ID)
	if err != nil {
		fail(w, h, err)
		return
	}
	now := h.Now()
	w.Header().Set("Content-Type", "text/calendar; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="orrby-reminders-`+now.UTC().Format("2006-01-02")+`.ics"`)
	if err := writeExport(r.Context(), h.DB(), w, list); err != nil {
		h.Logger().Warn("reminders export cut", "err", err)
	}
}

// importRoute answers POST /import/merge and /import/replace (the core
// asks a recent confirmation for replace).
func (a *Addon) importRoute(replace bool) func(http.ResponseWriter, *http.Request, addon.Host, addon.Account) {
	return func(w http.ResponseWriter, r *http.Request, h addon.Host, caller addon.Account) {
		end, ok := a.imports.Begin(caller.ID)
		if !ok {
			dataport.WriteError(w, http.StatusConflict, "import_running", "an import of your reminders is already running")
			return
		}
		defer end()
		f := dataport.Spool(w, r, h, maxImport, fail)
		if f == nil {
			return
		}
		defer func() { _ = f.Close() }()
		var home *time.Location
		if loc, ok := loadZone(r.URL.Query().Get("tz")); ok {
			home = loc
		}
		var res *dataport.Result
		err := inTx(r.Context(), h, func(tx *sql.Tx) error {
			var err error
			res, err = applyImport(r.Context(), tx, h, caller.ID, f, home, replace)
			return err
		})
		if r.Context().Err() != nil {
			return // the client is gone
		}
		var over *dataport.OverLimit
		switch {
		case errors.As(err, &over):
			dataport.WriteOverLimit(w, over)
		case errors.Is(err, ical.ErrInvalid):
			dataport.WriteError(w, http.StatusBadRequest, "import_invalid", "the file is not an iCalendar file")
		case err != nil:
			fail(w, h, err)
		default:
			dataport.WriteResult(w, res)
		}
	}
}

func totals(ctx context.Context, q querier, owner addon.UserID) (count, bytes int64, err error) {
	err = q.QueryRowContext(ctx, `SELECT count(*), COALESCE(SUM(text_bytes), 0) FROM a_reminders_reminders
		WHERE owner_id = ?`, int64(owner)).Scan(&count, &bytes)
	return count, bytes, err
}

// skipReason is the reason an import gives for a to-do a PUT would refuse.
func skipReason(err error) string {
	var ref *calobj.Refusal
	switch {
	case !errors.As(err, &ref):
		return dataport.Invalid
	case ref.Status == http.StatusRequestEntityTooLarge:
		return dataport.TooLarge
	case ref.Code == "caldav_date_out_of_range":
		return dataport.OutOfRange
	}
	return dataport.Invalid
}

// sameColumns reports a row written in Orrby that an imported to-do leaves
// as it is (the same file imported again): its text stays generated.
func sameColumns(cur reminder, d derived) bool {
	if cur.title != d.title || cur.note != d.note || cur.repeat != d.repeat || cur.ruleForeign != d.ruleForeign ||
		cur.doneAt.Valid != d.doneAt.Valid || cur.doneAt.Int64/1000 != d.doneAt.Int64/1000 ||
		(cur.due == nil) != (d.due == nil) || len(d.shape.Kept) > 0 || d.shape.Untitled || d.shape.Zone != "" {
		return false
	}
	return cur.due == nil || *cur.due == *d.due && cur.tz == d.tz && sameRule(cur.effectiveRule(), d.rule, *d.due)
}

// applyImport writes the to-dos of the file f for owner in tx, each through
// the path of a PUT: replace deletes first; a UID that names one of
// owner's reminders replaces its text (identical: nothing written); any
// other is added under its default name. Past a ceiling, a
// *dataport.OverLimit, and nothing is written. home is the zone of the
// floating times and dates (?tz=, kept as the collection's), else the
// collection's.
func applyImport(ctx context.Context, tx *sql.Tx, h addon.Host, owner addon.UserID, f io.Reader, home *time.Location, replace bool) (*dataport.Result, error) {
	res := dataport.NewResult()
	countBefore, bytesBefore, err := totals(ctx, tx, owner)
	if err != nil {
		return nil, err
	}
	if home != nil {
		if err := setHome(ctx, tx, owner, home.String()); err != nil {
			return nil, err
		}
	}
	s, err := readSync(ctx, tx, owner)
	if err != nil {
		return nil, err
	}
	if replace {
		if err := deleteOwned(ctx, tx, h, owner); err != nil {
			return nil, err
		}
	}
	var room int64
	seen := 0
	err = calobj.Split(ctx, f, kind, func(part *calobj.Resource) error {
		for _, c := range part.Duplicates {
			// A second to-do of a UID: the first one is kept, as 1.5.0 did.
			res.Skip(dataport.Name(c.Text("SUMMARY")), dataport.Duplicate)
		}
		if part.Master == nil {
			// Only occurrences of a to-do the file does not hold: a PUT
			// refuses it too.
			name := ""
			if len(part.Overrides) > 0 {
				name = dataport.Name(part.Overrides[0].Text("SUMMARY"))
			}
			res.Skip(name, dataport.Invalid)
			return nil
		}
		name := dataport.Name(part.Master.Text("SUMMARY"))
		if part.Master.TooLarge {
			res.Skip(name, dataport.TooLarge)
			return nil
		}
		if seen++; seen > MaxRemindersPerAccount {
			return &dataport.OverLimit{Unit: dataport.UnitReminders, Existing: countBefore, Adding: int64(seen),
				Limit: MaxRemindersPerAccount}
		}
		noUID := part.UID == ""
		if noUID {
			// Drawn from its text, as the Calendar does; byText may give
			// it the UID of a reminder already there instead.
			part.SetUID(calobj.ImportUID(part.Encode()))
		}
		body := part.Encode()
		one, err := calobj.Parse(ctx, body, kind)
		if err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			res.Skip(name, skipReason(err))
			return nil
		}
		d, err := deriveTodo(one, s.home())
		if err != nil {
			res.Skip(name, skipReason(err))
			return nil
		}
		var lost []string
		if d.ruleForeign != "" {
			lost = append(lost, dataport.LostRepeat)
		}
		if d.shape.Zone != "" {
			lost = append(lost, dataport.LostTimezone)
		}
		res.Simplify(name, lost)
		if noUID {
			if body, one, d, err = byText(ctx, tx, owner, body, one, d, s.home()); err != nil {
				return err
			}
		}
		prev, err := scanOne(tx.QueryRowContext(ctx, `SELECT `+columns+` FROM a_reminders_reminders
			WHERE owner_id = ? AND uid = ?`, int64(owner), one.UID))
		if err != nil {
			return err
		}
		if prev != nil {
			if prev.hasText {
				kept, err := loadText(ctx, tx, prev.id)
				if err != nil {
					return err
				}
				if bytes.Equal(kept, body) {
					res.Unchanged++
					return nil
				}
			} else if sameColumns(*prev, d) {
				res.Unchanged++
				return nil
			}
			room += max(int64(len(body))-prev.size(), 0)
			if _, err := writeItem(ctx, tx, h, owner, prev, body, d.reminder); err != nil {
				return err
			}
			res.Updated++
			return nil
		}
		room += int64(len(body)) + rowOverhead
		if _, err := writeItem(ctx, tx, h, owner, nil, body, d.reminder); err != nil {
			return err
		}
		res.Added++
		return nil
	})
	if err != nil {
		return nil, err
	}
	if err := purgeGone(ctx, tx, owner, h.Now()); err != nil {
		return nil, err
	}
	count, bytes, err := totals(ctx, tx, owner)
	if err != nil {
		return nil, err
	}
	switch {
	case count > MaxRemindersPerAccount:
		return nil, &dataport.OverLimit{Unit: dataport.UnitReminders, Existing: countBefore, Adding: int64(res.Added),
			Limit: MaxRemindersPerAccount}
	case bytes > MaxBytesPerAccount:
		return nil, &dataport.OverLimit{Unit: dataport.UnitBytes, Existing: bytesBefore, Adding: bytes - bytesBefore,
			Limit: MaxBytesPerAccount}
	}
	if err := h.RequireRoom(ctx, room); err != nil {
		return nil, err
	}
	return res, nil
}

// byText gives a to-do the file wrote without a UID the UID of owner's
// reminder with its title and note, among those whose UID Orrby made
// (made in Orrby, or imported without one): the match of 1.5.0, so that a
// file without UIDs imported twice is already there the second time.
// None found: it keeps the UID drawn from its text.
func byText(ctx context.Context, tx *sql.Tx, owner addon.UserID, body []byte, one *calobj.Resource, d derived,
	home *time.Location) ([]byte, *calobj.Resource, derived, error) {
	var uid string
	err := tx.QueryRowContext(ctx, `SELECT uid FROM a_reminders_reminders
		WHERE owner_id = ? AND title = ? AND note = ? AND uid GLOB '*@orrby' ORDER BY id LIMIT 1`,
		int64(owner), d.title, d.note).Scan(&uid)
	if errors.Is(err, sql.ErrNoRows) || err == nil && uid == one.UID {
		return body, one, d, nil
	}
	if err != nil {
		return body, one, d, err
	}
	one.SetUID(uid)
	body = one.Encode()
	again, err := calobj.Parse(ctx, body, kind)
	if err != nil {
		return body, one, d, err
	}
	d, err = deriveTodo(again, home)
	return body, again, d, err
}

// scanOne scans one row; nil when there is none.
func scanOne(row *sql.Row) (*reminder, error) {
	r, err := scan(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &r, nil
}

// deleteOwned deletes every reminder of owner and their links, in tx,
// leaving a trace of each name for the devices.
func deleteOwned(ctx context.Context, tx *sql.Tx, h addon.Host, owner addon.UserID) error {
	list, err := ownedAll(ctx, tx, owner)
	if err != nil {
		return err
	}
	for _, r := range list {
		if err := deleteItem(ctx, tx, h, owner, r); err != nil {
			return err
		}
	}
	return nil
}
