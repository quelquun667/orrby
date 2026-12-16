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
	"github.com/quelquun667/orrby/internal/addonshare"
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

// ownedIn reads every reminder of the list listID, oldest first.
func ownedIn(ctx context.Context, q querier, listID int64) ([]reminder, error) {
	rows, err := q.QueryContext(ctx, `SELECT `+columns+` FROM a_reminders_reminders
		WHERE list_id = ? ORDER BY created_at, id`, listID)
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

// exportRoute serves GET /export: the reminders of all the caller's own
// lists, in one file (the export of before 1.9.0, and the archive's).
func (a *Addon) exportRoute(w http.ResponseWriter, r *http.Request, h addon.Host, caller addon.Account) {
	list, err := ownedAll(r.Context(), h.DB(), caller.ID)
	if err != nil {
		fail(w, h, err)
		return
	}
	sendExport(w, r, h, list)
}

// exportListRoute serves GET /lists/{lid}/export: one list, its owner only.
func (a *Addon) exportListRoute(w http.ResponseWriter, r *http.Request, h addon.Host, caller addon.Account) {
	l, _, err := listFor(r.Context(), h.DB(), h, caller.ID, r.PathValue("lid"), addonshare.Export)
	if err != nil {
		fail(w, h, err)
		return
	}
	list, err := ownedIn(r.Context(), h.DB(), l.id)
	if err != nil {
		fail(w, h, err)
		return
	}
	sendExport(w, r, h, list)
}

// sendExport answers the reminders of list as one iCalendar file.
func sendExport(w http.ResponseWriter, r *http.Request, h addon.Host, list []reminder) {
	now := h.Now()
	w.Header().Set("Content-Type", "text/calendar; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="orrby-reminders-`+now.UTC().Format("2006-01-02")+`.ics"`)
	if err := writeExport(r.Context(), h.DB(), w, list); err != nil {
		h.Logger().Warn("reminders export cut", "err", err)
	}
}

// importRoute answers POST /import/merge and /import/replace (the core
// asks a recent confirmation for replace): into the caller's default list,
// whose reminders alone replace empties.
func (a *Addon) importRoute(replace bool) func(http.ResponseWriter, *http.Request, addon.Host, addon.Account) {
	return a.importInto(replace, func(ctx context.Context, tx *sql.Tx, _ addon.Host, caller addon.Account) (list, error) {
		return ensureDefault(ctx, tx, caller.ID)
	})
}

// importListRoute answers POST /lists/{lid}/import/merge and
// /import/replace: into one list, its owner only, refused before the file
// is read.
func (a *Addon) importListRoute(replace bool) func(http.ResponseWriter, *http.Request, addon.Host, addon.Account) {
	inner := func(id int64) func(ctx context.Context, tx *sql.Tx, _ addon.Host, _ addon.Account) (list, error) {
		return func(ctx context.Context, tx *sql.Tx, _ addon.Host, _ addon.Account) (list, error) {
			return listByID(ctx, tx, id)
		}
	}
	return func(w http.ResponseWriter, r *http.Request, h addon.Host, caller addon.Account) {
		l, _, err := listFor(r.Context(), h.DB(), h, caller.ID, r.PathValue("lid"), addonshare.Export)
		if err != nil {
			fail(w, h, err)
			return
		}
		a.importInto(replace, inner(l.id))(w, r, h, caller)
	}
}

// importInto answers an import into the list target gives, read in the
// import's transaction.
func (a *Addon) importInto(replace bool, target func(context.Context, *sql.Tx, addon.Host, addon.Account) (list, error)) func(http.ResponseWriter, *http.Request, addon.Host, addon.Account) {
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
			l, err := target(r.Context(), tx, h, caller)
			if err != nil {
				return err
			}
			res, err = applyImport(r.Context(), tx, h, l, f, home, replace)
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
// as it is (the same file imported again): its text stays generated. A
// date without a time (DUE;VALUE=DATE) names no zone: the file's is the
// import's guess (?tz=, else the list's), so the row keeps its own (#80).
func sameColumns(cur reminder, d derived) bool {
	if cur.title != d.title || cur.note != d.note || cur.repeat != d.repeat || cur.ruleForeign != d.ruleForeign ||
		cur.doneAt.Valid != d.doneAt.Valid || cur.doneAt.Int64/1000 != d.doneAt.Int64/1000 ||
		(cur.due == nil) != (d.due == nil) || len(d.shape.Kept) > 0 || d.shape.Untitled || d.shape.Zone != "" {
		return false
	}
	return cur.due == nil || *cur.due == *d.due && cur.dateOnly == d.dateOnly && (cur.tz == d.tz || d.dateOnly) &&
		sameRule(cur.effectiveRule(), d.rule, *d.due)
}

// sameText reports a to-do of an import that is the one the kept text
// holds (#80): the same to-dos (the main one and the occurrences changed),
// line for line. Only what lies around them may differ: the calendar's own
// lines (an export writes Orrby's PRODID, not the device's) and the
// VTIMEZONEs an export writes once for the whole file. The kept text then
// stays as the device wrote it, and its ETag with it: the export of "All
// my data" merged again writes nothing, and loses nothing. A VTIMEZONE
// changed alone is no change either, on purpose: the export writes one
// VTIMEZONE per TZID for the whole file, so of two to-dos whose devices name
// the same zone (Outlook's "Customized Time Zone") with two definitions,
// one would be rewritten with the other's; the kept text keeps the
// definition its device sent.
func sameText(ctx context.Context, kept []byte, in *calobj.Resource) bool {
	was, err := calobj.Parse(ctx, kept, kind)
	if err != nil {
		return false
	}
	a := componentsOf(was)
	return a != nil && bytes.Equal(a, componentsOf(in))
}

// componentsOf is the to-do of res and its occurrences changed, encoded in
// their order; nil when one does not encode.
func componentsOf(res *calobj.Resource) []byte {
	if res.Master == nil {
		return nil
	}
	var b bytes.Buffer
	for _, c := range append([]*ical.Component{res.Master}, res.Overrides...) {
		if err := ical.Encode(&b, c); err != nil {
			return nil
		}
	}
	return b.Bytes()
}

// applyImport writes the to-dos of the file f into the list l in tx, each
// through the path of a PUT: replace empties l first; a UID that names a
// reminder of l replaces its text (identical: nothing written); any
// other is added under its default name. Past a ceiling, a
// *dataport.OverLimit, and nothing is written. home is the zone of the
// floating times and dates (?tz=, kept as the list's), else the list's. The
// ceilings are those of l's owner.
func applyImport(ctx context.Context, tx *sql.Tx, h addon.Host, l list, f io.Reader, home *time.Location, replace bool) (*dataport.Result, error) {
	owner := l.owner
	res := dataport.NewResult()
	countBefore, bytesBefore, err := totals(ctx, tx, owner)
	if err != nil {
		return nil, err
	}
	if home != nil {
		if err := setHome(ctx, tx, l.id, home.String()); err != nil {
			return nil, err
		}
	}
	s, err := readSync(ctx, tx, l.id)
	if err != nil {
		return nil, err
	}
	if replace {
		if err := deleteOwned(ctx, tx, h, s); err != nil {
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
			if body, one, d, err = byText(ctx, tx, s.id, body, one, d, s.home()); err != nil {
				return err
			}
		}
		prev, err := scanOne(tx.QueryRowContext(ctx, `SELECT `+columns+` FROM a_reminders_reminders
			WHERE list_id = ? AND uid = ?`, s.id, one.UID))
		if err != nil {
			return err
		}
		if prev != nil {
			if prev.hasText {
				kept, err := loadText(ctx, tx, prev.id)
				if err != nil {
					return err
				}
				if bytes.Equal(kept, body) || sameText(ctx, kept, one) {
					res.Unchanged++
					return nil
				}
			} else if sameColumns(*prev, d) {
				res.Unchanged++
				return nil
			}
			room += max(int64(len(body))-prev.size(), 0)
			if _, err := writeItem(ctx, tx, h, s, prev, body, d.reminder); err != nil {
				return err
			}
			res.Updated++
			return nil
		}
		room += int64(len(body)) + rowOverhead
		if _, err := writeItem(ctx, tx, h, s, nil, body, d.reminder); err != nil {
			return err
		}
		res.Added++
		return nil
	})
	if err != nil {
		return nil, err
	}
	if err := purgeGone(ctx, tx, s.id, h.Now()); err != nil {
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

// byText gives a to-do the file wrote without a UID the UID of the
// reminder of the list listID with its title and note, among those whose UID Orrby made
// (made in Orrby, or imported without one): the match of 1.5.0, so that a
// file without UIDs imported twice is already there the second time.
// None found: it keeps the UID drawn from its text.
func byText(ctx context.Context, tx *sql.Tx, listID int64, body []byte, one *calobj.Resource, d derived,
	home *time.Location) ([]byte, *calobj.Resource, derived, error) {
	var uid string
	err := tx.QueryRowContext(ctx, `SELECT uid FROM a_reminders_reminders
		WHERE list_id = ? AND title = ? AND note = ? AND uid GLOB '*@orrby' ORDER BY id LIMIT 1`,
		listID, d.title, d.note).Scan(&uid)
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

// deleteOwned empties the list l: every reminder and its links, in tx,
// leaving a trace of each name for the devices.
func deleteOwned(ctx context.Context, tx *sql.Tx, h addon.Host, l list) error {
	all, err := ownedIn(ctx, tx, l.id)
	if err != nil {
		return err
	}
	for _, r := range all {
		if err := deleteItem(ctx, tx, h, l, r); err != nil {
			return err
		}
	}
	return nil
}
