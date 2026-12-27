package calendar

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"io"
	"net/http"
	"strconv"
	"time"

	"github.com/quelquun667/orrby/internal/addon"
	"github.com/quelquun667/orrby/internal/addon/calobj"
	"github.com/quelquun667/orrby/internal/addon/dataport"
	"github.com/quelquun667/orrby/internal/addon/ical"
	"github.com/quelquun667/orrby/internal/addon/recur"
	"github.com/quelquun667/orrby/internal/addonshare"
)

// maxImport bounds the body of an import: far over the 32 MiB of text an
// account may hold, written to the core's spool, never held in memory.
const maxImport = 32 << 20

// Which events owned reads: every one of an owner, or those of a calendar.
const (
	byOwner    = "owner_id"
	byCalendar = "calendar_id"
)

// owned reads every event whose column by (byOwner, byCalendar) is id,
// with its uid and its exceptions, by start.
func owned(ctx context.Context, q querier, by string, id int64) ([]exported, error) {
	rows, err := q.QueryContext(ctx, `SELECT `+columns+`, coalesce(uid, '') FROM a_calendar_events
		WHERE `+by+` = ? ORDER BY start_at, uid, id`, id)
	if err != nil {
		return nil, err
	}
	var list []exported
	at := map[int64]int{}
	for rows.Next() {
		var x exported
		if x.e, err = scanEvent(rows, &x.uid); err != nil {
			_ = rows.Close()
			return nil, err
		}
		at[x.e.id] = len(list)
		list = append(list, x)
	}
	_ = rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	rows, err = q.QueryContext(ctx, `SELECT `+exceptionColumns+` FROM a_calendar_exceptions
		WHERE `+by+` = ? ORDER BY event_id, occurrence`, id)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		xc, err := scanException(rows)
		if err != nil {
			return nil, err
		}
		if i, ok := at[xc.eventID]; ok {
			list[i].xs = append(list[i].xs, xc)
		}
	}
	return list, rows.Err()
}

// exportRoute answers the events of all the caller's own calendars as one
// iCalendar file, and nothing of the calendars shared with them.
func (a *Addon) exportRoute(w http.ResponseWriter, r *http.Request, h addon.Host, caller addon.Account) {
	a.export(w, r, h, func(tx *sql.Tx) (string, int64, error) { return byOwner, int64(caller.ID), nil })
}

// calendarExportRoute serves GET /calendars/{cid}/export: one calendar, its
// owner's only (never with a token: the core refuses it first).
func (a *Addon) calendarExportRoute(w http.ResponseWriter, r *http.Request, h addon.Host, caller addon.Account) {
	if caller.ByToken {
		fail(w, h, errTokenRefused)
		return
	}
	a.export(w, r, h, func(tx *sql.Tx) (string, int64, error) {
		c, _, err := calendarFor(r.Context(), h, tx, caller.ID, r.PathValue("cid"), addonshare.Export)
		return byCalendar, c.id, err
	})
}

// export answers the events pick names as an iCalendar file.
func (a *Addon) export(w http.ResponseWriter, r *http.Request, h addon.Host, pick func(tx *sql.Tx) (string, int64, error)) {
	var texts [][]byte
	err := inTx(r.Context(), h, func(tx *sql.Tx) error {
		by, id, err := pick(tx)
		if err != nil {
			return err
		}
		list, err := owned(r.Context(), tx, by, id)
		if err != nil {
			return err
		}
		texts, err = exportTexts(r.Context(), tx, list)
		return err
	})
	if err != nil {
		fail(w, h, err)
		return
	}
	now := h.Now()
	w.Header().Set("Content-Type", "text/calendar; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="orrby-calendar-`+now.UTC().Format("2006-01-02")+`.ics"`)
	if err := writeExport(r.Context(), w, texts); err != nil {
		h.Logger().Warn("calendar export cut", "err", err)
	}
}

// exportTexts are the texts of list: kept, or generated from the columns.
func exportTexts(ctx context.Context, q querier, list []exported) ([][]byte, error) {
	out := make([][]byte, 0, len(list))
	for _, x := range list {
		if !x.e.kept {
			out = append(out, generate(x.e, x.xs))
			continue
		}
		text, err := textOf(ctx, q, x.e)
		if err != nil {
			return nil, err
		}
		out = append(out, text)
	}
	return out, nil
}

// writeExport writes the texts as one VCALENDAR: each one's components as
// written, one VTIMEZONE per TZID (the first met), first.
func writeExport(ctx context.Context, out io.Writer, texts [][]byte) error {
	cal := &ical.Component{Name: "VCALENDAR", Props: []ical.Prop{{Name: "VERSION", Value: "2.0"},
		{Name: "PRODID", Value: prodID}, {Name: "CALSCALE", Value: "GREGORIAN"}, {Name: "METHOD", Value: "PUBLISH"}}}
	seen := map[string]bool{}
	var zones, rest []*ical.Component
	for _, t := range texts {
		c, err := ical.Parse(ctx, bytes.NewReader(t))
		if err != nil {
			return err
		}
		for _, k := range c.Children {
			if k.Name != "VTIMEZONE" {
				rest = append(rest, k)
				continue
			}
			if id := k.Text("TZID"); !seen[id] {
				seen[id] = true
				zones = append(zones, k)
			}
		}
	}
	cal.Children = append(zones, rest...)
	return ical.Encode(out, cal)
}

// importRoute serves POST /import/merge and /import/replace: the file goes
// through the path of a PUT (calobj.Split, Parse, deriveEvent, writeItem),
// so that an event keeps its text, its alarms and guests with it.
// The routes of before 1.9.0 import into the default calendar ("replace"
// empties that one only).
func (a *Addon) importRoute(replace bool) func(http.ResponseWriter, *http.Request, addon.Host, addon.Account) {
	return func(w http.ResponseWriter, r *http.Request, h addon.Host, caller addon.Account) {
		a.importInto(w, r, h, caller, replace, func(tx *sql.Tx) (cal, error) {
			return ensureDefault(r.Context(), tx, caller.ID)
		})
	}
}

// calendarImportRoute serves POST /calendars/{cid}/import/merge and
// /import/replace: into one calendar, by its owner.
func (a *Addon) calendarImportRoute(replace bool) func(http.ResponseWriter, *http.Request, addon.Host, addon.Account) {
	return func(w http.ResponseWriter, r *http.Request, h addon.Host, caller addon.Account) {
		_, _, err := calendarFor(r.Context(), h, h.DB(), caller.ID, r.PathValue("cid"), addonshare.Manage)
		if err != nil {
			fail(w, h, err)
			return
		}
		a.importInto(w, r, h, caller, replace, func(tx *sql.Tx) (cal, error) {
			c, _, err := calendarFor(r.Context(), h, tx, caller.ID, r.PathValue("cid"), addonshare.Manage)
			return c, err
		})
	}
}

// importInto imports the file of the request into the calendar pick reads.
func (a *Addon) importInto(w http.ResponseWriter, r *http.Request, h addon.Host, caller addon.Account, replace bool,
	pick func(tx *sql.Tx) (cal, error)) {
	end, ok := a.imports.Begin(caller.ID)
	if !ok {
		dataport.WriteError(w, http.StatusConflict, "import_running", "an import of your calendar is already running")
		return
	}
	defer end()
	f := dataport.Spool(w, r, h, maxImport, fail)
	if f == nil {
		return
	}
	defer func() { _ = f.Close() }()
	file, err := splitICS(r.Context(), f, MaxEventsPerAccount+1)
	if r.Context().Err() != nil {
		return // the client is gone
	}
	if errors.Is(err, ical.ErrInvalid) {
		dataport.WriteError(w, http.StatusBadRequest, "import_invalid", "the file is not an iCalendar file")
		return
	}
	if err != nil {
		fail(w, h, err)
		return
	}
	var res *dataport.Result
	err = inTx(r.Context(), h, func(tx *sql.Tx) error {
		var err error
		c, err := pick(tx)
		if err != nil {
			return err
		}
		res, err = applyImport(r.Context(), tx, h, c, file, replace, dataport.Zone(r))
		return err
	})
	var over *dataport.OverLimit
	switch {
	case errors.As(err, &over):
		dataport.WriteOverLimit(w, over)
	case err != nil:
		fail(w, h, err)
	default:
		dataport.WriteResult(w, res)
	}
}

// totals are owner's count of events and bytes of text (exceptions
// included).
func totals(ctx context.Context, q querier, owner addon.UserID) (count, bytes int64, err error) {
	var more int64
	if err = q.QueryRowContext(ctx, `SELECT count(*), COALESCE(SUM(text_bytes), 0) FROM a_calendar_events
		WHERE owner_id = ?`, int64(owner)).Scan(&count, &bytes); err != nil {
		return 0, 0, err
	}
	err = q.QueryRowContext(ctx, `SELECT COALESCE(SUM(text_bytes), 0) FROM a_calendar_exceptions
		WHERE owner_id = ?`, int64(owner)).Scan(&more)
	return count, bytes + more, err
}

// importItem is one resource of an import file, as a PUT would take it.
type importItem struct {
	name string
	body []byte
	res  *calobj.Resource
	// noUID: the file gave the event no UID; it has one drawn from its
	// text (calobj.ImportUID) until byText finds it already there.
	noUID bool
}

// importFile is what splitICS found: the resources in the order of the
// file, those skipped, and the count of those past keep (total).
type importFile struct {
	items   []importItem
	skipped []dataport.Skipped
	more    int
	total   int
}

// skip lists an element not imported (counted past dataport.MaxListed).
func (f *importFile) skip(name, reason string) {
	if len(f.skipped) >= dataport.MaxListed {
		f.more++
		return
	}
	f.skipped = append(f.skipped, dataport.Skipped{Name: dataport.Name(name), Reason: reason})
}

// reasonOf is the reason an import skips a resource a PUT refuses.
func reasonOf(err error) string {
	var r *calobj.Refusal
	switch {
	case errors.Is(err, errTooManyExceptions):
		return dataport.TooLarge
	case !errors.As(err, &r):
		return dataport.Invalid
	case r.Status == http.StatusRequestEntityTooLarge:
		return dataport.TooLarge
	case r.Code == "caldav_date_out_of_range":
		return dataport.OutOfRange
	}
	return dataport.Invalid
}

// splitICS cuts an import file into resources (calobj.Split), each read
// again as a PUT reads its body; at most keep are kept.
func splitICS(ctx context.Context, r io.Reader, keep int) (*importFile, error) {
	file := &importFile{}
	err := calobj.Split(ctx, r, string(addon.SyncEvents), func(res *calobj.Resource) error {
		for _, c := range res.Duplicates {
			// A second event of a UID: the first one is kept.
			file.skip(c.Text("SUMMARY"), dataport.Duplicate)
		}
		name := ""
		if res.Master != nil {
			name = res.Master.Text("SUMMARY")
			if res.Master.TooLarge {
				file.skip(name, dataport.TooLarge)
				return nil
			}
		}
		noUID := res.UID == "" && res.Master != nil
		if noUID {
			res.SetUID(calobj.ImportUID(res.Encode()))
		}
		body := res.Encode()
		again, err := calobj.Parse(ctx, body, string(addon.SyncEvents))
		if err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			file.skip(name, reasonOf(err))
			return nil
		}
		file.total++
		if len(file.items) < keep {
			file.items = append(file.items, importItem{name: name, body: body, res: again, noUID: noUID})
		}
		return nil
	})
	return file, err
}

// liveExceptions are the exceptions of d that its series still has.
func liveExceptions(d derived) []exception {
	s := d.series()
	var out []exception
	for _, x := range d.xs {
		if key, err := recur.ParseStored(x.occurrence); err == nil && !s.ended(key) {
			out = append(out, x)
		}
	}
	return out
}

// applyImport writes the events of file into the calendar c in tx, each
// as a PUT without condition: the same UID replaces the event (its id and
// links kept), the same text changes nothing. Replace deletes every event
// of c first, leaving traces. The totals, those of c's owner, are checked
// at the end: all or nothing.
func applyImport(ctx context.Context, tx *sql.Tx, h addon.Host, c cal, file *importFile, replace bool,
	zone *time.Location) (*dataport.Result, error) {
	owner := c.owner
	res := dataport.NewResult()
	for _, s := range file.skipped {
		res.Skip(s.Name, s.Reason)
	}
	res.More += file.more
	countBefore, bytesBefore, err := totals(ctx, tx, owner)
	if err != nil {
		return nil, err
	}
	if file.total > MaxEventsPerAccount {
		return nil, &dataport.OverLimit{Unit: dataport.UnitEvents, Existing: countBefore, Adding: int64(file.total),
			Limit: MaxEventsPerAccount}
	}
	if replace {
		if err := deleteOwned(ctx, tx, h, c); err != nil {
			return nil, err
		}
	}
	s, err := readSync(ctx, tx, c.id)
	if err != nil {
		return nil, err
	}
	homeTZ, home := "", s.home()
	if s.homeTZ == "" {
		homeTZ, home = zone.String(), zone
	}
	var room int64
	for _, it := range file.items {
		// A file of 1.13 holds the exceptions Orrby wrote on its old
		// reading of a series in UTC: moved as the pass moves them
		// (#135), without a new LAST-MODIFIED, so that the same file
		// imported again changes nothing.
		if moved, _ := realign(it.res, home, time.Time{}); moved > 0 {
			it.body = it.res.Encode()
		}
		d, err := deriveEvent(it.res, home)
		if err != nil {
			var ref *calobj.Refusal
			if errors.As(err, &ref) || errors.Is(err, errTooManyExceptions) {
				res.Skip(it.name, reasonOf(err))
				continue
			}
			return nil, err
		}
		var lost []string
		if d.foreign != "" {
			lost = append(lost, dataport.LostRepeat)
		}
		if d.shape.Zone != "" {
			lost = append(lost, dataport.LostTimezone)
		}
		res.Simplify(it.name, lost)
		if it.noUID {
			if it, d, err = byText(ctx, tx, c.id, it, d, home); err != nil {
				return nil, err
			}
		}
		prev, text, err := itemByUID(ctx, tx, c.id, it.res.UID)
		if err != nil {
			return nil, err
		}
		if prev != nil {
			if text != nil && (bytes.Equal(text, it.body) || sameText(ctx, text, it.res)) {
				res.Unchanged++
				continue
			}
			if text == nil {
				xs, err := exceptionsOf(ctx, tx, prev.id)
				if err != nil {
					return nil, err
				}
				was := derivedOf(*prev, xs)
				if was.f == d.f && sameRepeat(was, d) && sameExceptions(liveExceptions(was), d.xs) {
					res.Unchanged++
					continue
				}
			}
			if _, err := writeItem(ctx, tx, h, s, prev, d, writeOpts{text: it.body, homeTZ: homeTZ}); err != nil {
				return nil, err
			}
			room += int64(len(it.body))
			res.Updated++
			continue
		}
		if _, err := writeItem(ctx, tx, h, s, nil, d, writeOpts{text: it.body, homeTZ: homeTZ}); err != nil {
			return nil, err
		}
		room += int64(len(it.body)) + rowOverhead
		res.Added++
	}
	count, total, err := totals(ctx, tx, owner)
	if err != nil {
		return nil, err
	}
	switch {
	case count > MaxEventsPerAccount:
		return nil, &dataport.OverLimit{Unit: dataport.UnitEvents, Existing: countBefore, Adding: int64(res.Added),
			Limit: MaxEventsPerAccount}
	case total > MaxBytesPerAccount:
		return nil, &dataport.OverLimit{Unit: dataport.UnitBytes, Existing: bytesBefore, Adding: total - bytesBefore,
			Limit: MaxBytesPerAccount}
	}
	if err := h.RequireRoom(ctx, room); err != nil {
		return nil, err
	}
	return res, nil
}

// sameText reports a VEVENT of an import that is the one the kept text
// holds (#80): the same VEVENTs (the main one and the occurrences changed),
// line for line. Only what lies around them may differ: the calendar's own
// lines (an export writes Orrby's PRODID, not the device's) and the
// VTIMEZONEs an export writes once for the whole file. The kept text then
// stays as the device wrote it, and its ETag with it: the export of "All
// my data" merged again writes nothing, and loses nothing. A VTIMEZONE
// changed alone is no change either, on purpose: the export writes one
// VTIMEZONE per TZID for the whole file, so of two events whose devices name
// the same zone (Outlook's "Customized Time Zone") with two definitions,
// one would be rewritten with the other's; the kept text keeps the
// definition its device sent.
func sameText(ctx context.Context, kept []byte, in *calobj.Resource) bool {
	was, err := calobj.Parse(ctx, kept, string(addon.SyncEvents))
	if err != nil {
		return false
	}
	a := componentsOf(was)
	return a != nil && bytes.Equal(a, componentsOf(in))
}

// componentsOf is the VEVENT of res and its occurrences changed, encoded in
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

// byText gives an event the file wrote without a UID the UID of owner's
// event with its title, times and zone, among those whose UID Orrby made
// (made in Orrby, or imported without one): the match of 1.5.0, so that a
// file without UIDs imported twice is already there the second time.
// None found: it keeps the UID drawn from its text.
func byText(ctx context.Context, q querier, calID int64, it importItem, d derived,
	home *time.Location) (importItem, derived, error) {
	rows, err := q.QueryContext(ctx, `SELECT `+columns+`, coalesce(uid, '') FROM a_calendar_events
		WHERE calendar_id = ? AND title = ? AND uid GLOB '*@orrby' ORDER BY id`, calID, d.f.title)
	if err != nil {
		return it, d, err
	}
	uid := ""
	for rows.Next() {
		var other string
		e, err := scanEvent(rows, &other)
		if err != nil {
			_ = rows.Close()
			return it, d, err
		}
		if e.times == d.f.times {
			uid = other
			break
		}
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return it, d, err
	}
	if uid == "" || uid == it.res.UID {
		return it, d, nil
	}
	it.res.SetUID(uid)
	it.body = it.res.Encode()
	again, err := calobj.Parse(ctx, it.body, string(addon.SyncEvents))
	if err != nil {
		return it, d, err
	}
	it.res = again
	d, err = deriveEvent(again, home)
	return it, d, err
}

// itemByUID reads the event of the calendar calID of this UID, nil when
// none.
func itemByUID(ctx context.Context, q querier, calID int64, uid string) (*event, []byte, error) {
	var href string
	err := q.QueryRowContext(ctx, `SELECT coalesce(href, '') FROM a_calendar_events WHERE calendar_id = ? AND uid = ?`,
		calID, uid).Scan(&href)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil, nil
	}
	if err != nil {
		return nil, nil, err
	}
	return itemByHref(ctx, q, calID, href)
}

// deleteOwned empties the calendar c: its events, their exceptions and
// their links, in tx (an import that replaces), and leaves the trace of
// each for the devices, under one revision.
func deleteOwned(ctx context.Context, tx *sql.Tx, h addon.Host, c cal) error {
	rows, err := tx.QueryContext(ctx, `SELECT id FROM a_calendar_events WHERE calendar_id = ?`, c.id)
	if err != nil {
		return err
	}
	var ids []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			_ = rows.Close()
			return err
		}
		ids = append(ids, id)
	}
	_ = rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	if len(ids) == 0 {
		return nil
	}
	for _, id := range ids {
		if err := h.Links().UnlinkObjectIn(ctx, tx, strconv.FormatInt(id, 10)); err != nil {
			return err
		}
	}
	seq, err := bump(ctx, tx, c.id, h.Now())
	if err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO a_calendar_removed (calendar_id, href, seq, gone_at)
		SELECT calendar_id, href, ?, ? FROM a_calendar_events WHERE calendar_id = ? AND href IS NOT NULL
		ON CONFLICT (calendar_id, href) DO UPDATE SET seq = excluded.seq, gone_at = excluded.gone_at`,
		seq, msOf(h.Now()), c.id); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM a_calendar_exceptions WHERE calendar_id = ?`, c.id); err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `DELETE FROM a_calendar_events WHERE calendar_id = ?`, c.id)
	return err
}
