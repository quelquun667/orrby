package reminders

import (
	"context"
	"database/sql"
	"errors"
	"io"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/quelquun667/orrby/internal/addon"
	"github.com/quelquun667/orrby/internal/addon/dataport"
	"github.com/quelquun667/orrby/internal/addon/ical"
	"github.com/quelquun667/orrby/internal/addon/recur"
)

// The export and import of reminders as iCalendar to-dos (VTODO): the
// title (SUMMARY), the note (DESCRIPTION), the due time (DUE, with
// DTSTART for a repeat), the repeat (RRULE) and whether it is done
// (STATUS:COMPLETED and COMPLETED). What Orrby does not keep of a to-do
// (a priority, sub-tasks, a list, alarms) is dropped and the reminder
// listed as simplified.

// prodID names Orrby in the files it writes.
const prodID = "-//Orrby//Reminders//EN"

// maxImport bounds the body of an import, written to the core's spool.
const maxImport = 32 << 20

// maxUID is the longest identifier kept, in bytes.
const maxUID = 255

// dateOnlyClock is the time of a due date without one (DUE;VALUE=DATE):
// Orrby's reminders always have a time.
var dateOnlyClock = [2]int{9, 0}

// zoneYears is how far past this year the zone of a repeating reminder is
// written.
const zoneYears = 10

// owned is a reminder with its identifier as kept ("" when none).
type owned struct {
	r   reminder
	uid string
}

func identity(r reminder, uid string) string {
	if uid != "" {
		return uid
	}
	return strconv.FormatInt(r.id, 10) + "@orrby"
}

func orrbyID(uid string) (int64, bool) {
	s, ok := strings.CutSuffix(uid, "@orrby")
	if !ok {
		return 0, false
	}
	id, err := strconv.ParseInt(s, 10, 64)
	return id, err == nil && id > 0 && strconv.FormatInt(id, 10) == s
}

func put(w *ical.Writer, name string, d ical.DateTime) { w.Line(name, d.Format(), d.Params()...) }

// writeICS writes list as a VCALENDAR of VTODOs, with a VTIMEZONE for every
// zone a due time uses.
func writeICS(out io.Writer, list []owned, now time.Time) error {
	w := ical.NewWriter(out)
	w.Begin("VCALENDAR")
	w.Line("VERSION", "2.0")
	w.Line("PRODID", prodID)
	w.Line("CALSCALE", "GREGORIAN")
	years := map[string][2]int{}
	for _, o := range list {
		if o.r.due == nil {
			continue
		}
		from, to := o.r.due.Year, o.r.due.Year
		if o.r.repeat != Once {
			to = max(to, now.Year()) + zoneYears
		}
		if y, ok := years[o.r.tz]; ok {
			from, to = min(from, y[0]), max(to, y[1])
		}
		years[o.r.tz] = [2]int{from, to}
	}
	names := make([]string, 0, len(years))
	for tz := range years {
		names = append(names, tz)
	}
	slices.Sort(names)
	for _, tz := range names {
		if loc, ok := loadZone(tz); ok {
			ical.WriteZone(w, loc, years[tz][0], min(years[tz][1], recur.MaxYear))
		}
	}
	for _, o := range list {
		r := o.r
		w.Begin("VTODO")
		w.Text("UID", identity(r, o.uid))
		put(w, "DTSTAMP", ical.UTC(now))
		put(w, "CREATED", ical.UTC(time.UnixMilli(r.created)))
		put(w, "LAST-MODIFIED", ical.UTC(time.UnixMilli(r.updated)))
		w.Text("SUMMARY", r.title)
		w.Text("DESCRIPTION", r.note)
		if r.due != nil {
			d := ical.Local(r.due.Year, r.due.Month, r.due.Day, r.due.Hour, r.due.Minute, r.tz)
			if r.repeat != Once {
				put(w, "DTSTART", d)
				w.Line("RRULE", ical.SimpleRule(strings.ToUpper(string(r.repeat)), r.due.Month, r.due.Day, nil))
			}
			put(w, "DUE", d)
		}
		if r.doneAt.Valid {
			w.Line("STATUS", "COMPLETED")
			put(w, "COMPLETED", ical.UTC(time.UnixMilli(r.doneAt.Int64)))
		} else {
			w.Line("STATUS", "NEEDS-ACTION")
		}
		w.End("VTODO")
	}
	w.End("VCALENDAR")
	return w.Flush()
}

// incoming is a reminder read from a file.
type incoming struct {
	uid, name   string
	title, note string
	due         *Civil
	tz          string
	repeat      Repeat
	doneAt      sql.NullInt64
	// created and updated are in Unix ms, 0 when the file does not say.
	created, updated int64
	lost             []string
}

func (in *incoming) lose(what string) {
	if !slices.Contains(in.lost, what) {
		in.lost = append(in.lost, what)
	}
}

// icsFile is what readICS found; total counts the distinct reminders past
// those kept.
type icsFile struct {
	items   []*incoming
	skipped []dataport.Skipped
	// more counts the skipped elements past dataport.MaxListed.
	more  int
	total int
}

// skip lists an element not imported: past dataport.MaxListed it is only
// counted, so a file of small broken to-dos costs no memory per to-do.
func (f *icsFile) skip(name, reason string) {
	if len(f.skipped) >= dataport.MaxListed {
		f.more++
		return
	}
	f.skipped = append(f.skipped, dataport.Skipped{Name: dataport.Name(name), Reason: reason})
}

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

// cleanTitle is a SUMMARY as Orrby keeps a title, and the reason to skip
// the to-do ("" when it is kept).
func cleanTitle(s string) (string, string) {
	if !utf8.ValidString(s) {
		return "", dataport.Invalid
	}
	s = strings.TrimSpace(strings.Map(func(r rune) rune {
		switch {
		case unicode.IsControl(r):
			return ' '
		case isHiddenFormat(r):
			return -1
		}
		return r
	}, s))
	switch {
	case s == "":
		return "", dataport.Empty
	case utf8.RuneCountInString(s) > maxTitle:
		return "", dataport.TooLarge
	}
	return s, ""
}

// todoOf reads a VTODO; why is the reason to skip it.
func todoOf(c *ical.Component, zones *ical.Zones, fallback *time.Location, now time.Time) (*incoming, string) {
	in := &incoming{uid: strings.TrimSpace(c.Text("UID")), name: c.Text("SUMMARY"), repeat: Once}
	if len(in.uid) > maxUID || !utf8.ValidString(in.uid) || strings.ContainsFunc(in.uid, unicode.IsControl) {
		return in, dataport.Invalid
	}
	var why string
	if in.title, why = cleanTitle(c.Text("SUMMARY")); why != "" {
		return in, why
	}
	in.note = c.Text("DESCRIPTION")
	switch {
	case !utf8.ValidString(in.note):
		return in, dataport.Invalid
	case len(in.note) > MaxNote:
		return in, dataport.TooLarge
	}
	if p, ok := c.Get("DUE"); ok {
		d, err := ical.ParseDateTime(p)
		if err != nil {
			return in, dataport.Invalid
		}
		due := Civil{Year: d.Year, Month: d.Month, Day: d.Day, Hour: d.Hour, Minute: d.Minute}
		loc := fallback
		switch {
		case d.DateOnly:
			due.Hour, due.Minute = dateOnlyClock[0], dateOnlyClock[1]
		case d.UTC:
			t := time.Date(d.Year, d.Month, d.Day, d.Hour, d.Minute, 0, 0, time.UTC).In(loc)
			due = Civil{Year: t.Year(), Month: t.Month(), Day: t.Day(), Hour: t.Hour(), Minute: t.Minute()}
		case d.TZID != "":
			if z, ok := zones.Resolve(d.TZID); ok {
				loc = z
			} else {
				in.lose(dataport.LostTimezone)
			}
		}
		if due.Year < recur.MinYear || due.Year > recur.MaxYear {
			return in, dataport.Invalid
		}
		in.due, in.tz = &due, loc.String()
	}
	if rules := c.All("RRULE"); len(rules) > 0 {
		r, err := ical.ParseRule(rules[0].Value)
		freq, start := "", time.Time{}
		if err == nil && in.due != nil {
			start = time.Date(in.due.Year, in.due.Month, in.due.Day, 0, 0, 0, 0, time.UTC)
			freq = r.Simple(start)
		}
		if freq == "" || len(rules) > 1 || r.Until != nil || r.Count > 0 || r.SkipsShortMonths(start) {
			in.lose(dataport.LostRepeat)
		}
		if freq != "" && !ended(c, r, freq, start, now) {
			in.repeat = Repeat(strings.ToLower(freq))
		}
	}
	status := strings.ToUpper(strings.TrimSpace(c.Text("STATUS")))
	if status == "COMPLETED" || c.Has("COMPLETED") {
		// When it was done: COMPLETED, else the last change of the to-do,
		// else the stamp of the file, so that importing the same file
		// twice finds it unchanged; the time of the import only when the
		// file says none.
		in.doneAt = sql.NullInt64{Int64: now.UnixMilli(), Valid: true}
		for _, name := range []string{"COMPLETED", "LAST-MODIFIED", "DTSTAMP"} {
			if at := stampOf(c, name); at != 0 {
				in.doneAt.Int64 = at
				break
			}
		}
	}
	if p := strings.TrimSpace(c.Text("PRIORITY")); p != "" && p != "0" {
		in.lose(dataport.LostPriority)
	}
	if c.Has("RELATED-TO") {
		in.lose(dataport.LostSubtasks)
	}
	if c.Has("CATEGORIES") {
		in.lose(dataport.LostList)
	}
	if c.HasChild("VALARM") {
		in.lose(dataport.LostAlarm)
	}
	if c.Has("ATTENDEE") || c.Has("ORGANIZER") {
		in.lose(dataport.LostAttendees)
	}
	if c.Has("ATTACH") {
		in.lose(dataport.LostAttachment)
	}
	in.created, in.updated = stampOf(c, "CREATED"), stampOf(c, "LAST-MODIFIED")
	return in, ""
}

// ended reports whether the series of r (read as freq, from the due date
// start) is over by its due date or by now: its UNTIL, or the last of its
// COUNT occurrences counted from DTSTART (else from the due date), falls
// before either. Orrby keeps no end to a reminder's repeat, so such a
// to-do comes back once rather than every day since long ago.
func ended(c *ical.Component, r ical.Rule, freq string, start, now time.Time) bool {
	var last time.Time
	switch {
	case r.Until != nil:
		last = time.Date(r.Until.Year, r.Until.Month, r.Until.Day, 0, 0, 0, 0, time.UTC)
	case r.Count > 0:
		from := start
		if p, ok := c.Get("DTSTART"); ok {
			if d, err := ical.ParseDateTime(p); err == nil {
				from = time.Date(d.Year, d.Month, d.Day, 0, 0, 0, 0, time.UTC)
			}
		}
		n := r.Count - 1
		switch freq {
		case "DAILY":
			last = from.AddDate(0, 0, n)
		case "WEEKLY":
			last = from.AddDate(0, 0, 7*n)
		case "MONTHLY":
			last = from.AddDate(0, n, 0)
		default:
			last = from.AddDate(n, 0, 0)
		}
	default:
		return false
	}
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC)
	return last.Before(start) || last.Before(today)
}

// readICS reads the to-dos of an iCalendar file, keeping at most keep of
// them; ical.ErrInvalid when it is not one. fallback is the zone of the
// times without one (a due date, a floating time) when the file has no
// X-WR-TIMEZONE.
func readICS(r io.Reader, keep int, now time.Time, fallback *time.Location) (*icsFile, error) {
	return readICSIn(context.Background(), r, keep, now, fallback)
}

// readICSIn is readICS that stops with ctx's error once ctx is done: a
// client gone stops the reading, and the import lock with it.
func readICSIn(ctx context.Context, r io.Reader, keep int, now time.Time, fallback *time.Location) (*icsFile, error) {
	file := &icsFile{}
	zones := &ical.Zones{}
	byUID := map[string]int{}
	_, err := ical.Decode(r, func(cal, c *ical.Component) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if loc, ok := loadZone(cal.Text("X-WR-TIMEZONE")); ok {
			fallback = loc
		}
		switch {
		case c.TooLarge:
			if c.Name == "VTODO" {
				file.skip(c.Text("SUMMARY"), dataport.TooLarge)
			}
		case c.Name == "VTIMEZONE":
			zones.Add(c)
		case c.Name == "VTODO":
			in, why := todoOf(c, zones, fallback, now)
			if why != "" {
				file.skip(in.name, why)
				return nil
			}
			if _, ok := byUID[in.uid]; ok && in.uid != "" {
				file.skip(in.name, dataport.Duplicate) // the first one of an identifier is kept
				return nil
			}
			file.total++
			if len(file.items) >= keep {
				return nil
			}
			if in.uid != "" {
				byUID[in.uid] = len(file.items)
			}
			file.items = append(file.items, in)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return file, nil
}

// sameReminder reports whether in holds what cur holds: title, note, due
// time and zone, repeat, and whether and when (to the second) it was done.
func sameReminder(cur reminder, in *incoming) bool {
	if cur.title != in.title || cur.note != in.note || cur.repeat != in.repeat || cur.doneAt.Valid != in.doneAt.Valid ||
		cur.doneAt.Int64/1000 != in.doneAt.Int64/1000 || (cur.due == nil) != (in.due == nil) {
		return false
	}
	return cur.due == nil || *cur.due == *in.due && cur.tz == in.tz
}

// fill puts in on r: the anchors of a series are the day and month of its
// due date.
func fill(r *reminder, in *incoming) {
	r.title, r.note, r.repeat, r.doneAt = in.title, in.note, in.repeat, in.doneAt
	r.due, r.tz, r.dueAt, r.aDay, r.aMonth = nil, "", sql.NullInt64{}, 0, 0
	if in.due != nil {
		loc, _ := loadZone(in.tz)
		due := *in.due
		r.due, r.tz = &due, in.tz
		r.dueAt = sql.NullInt64{Int64: msOf(Instant(due, loc)), Valid: true}
		r.aDay, r.aMonth = due.Day, int(due.Month)
	}
	if r.due == nil {
		r.repeat = Once
	}
}

// ownedAll reads every reminder of owner with its uid.
func ownedAll(ctx context.Context, q querier, owner addon.UserID) ([]owned, error) {
	rows, err := q.QueryContext(ctx, `SELECT `+columns+`, coalesce(uid, '') FROM a_reminders_reminders
		WHERE owner_id = ? ORDER BY created_at, id`, int64(owner))
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []owned
	for rows.Next() {
		var o owned
		var uid string
		if o.r, err = scan(withExtra{rows, &uid}); err != nil {
			return nil, err
		}
		o.uid = uid
		out = append(out, o)
	}
	return out, rows.Err()
}

// withExtra scans the columns of scan, then extra.
type withExtra struct {
	s     scanner
	extra any
}

func (w withExtra) Scan(dest ...any) error { return w.s.Scan(append(dest, w.extra)...) }

func (a *Addon) exportRoute(w http.ResponseWriter, r *http.Request, h addon.Host, caller addon.Account) {
	list, err := ownedAll(r.Context(), h.DB(), caller.ID)
	if err != nil {
		fail(w, h, err)
		return
	}
	now := h.Now()
	w.Header().Set("Content-Type", "text/calendar; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="orrby-reminders-`+now.UTC().Format("2006-01-02")+`.ics"`)
	if err := writeICS(w, list, now); err != nil {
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
		file, err := readICSIn(r.Context(), f, MaxRemindersPerAccount+1, h.Now(), dataport.Zone(r))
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
			res, err = applyImport(r.Context(), tx, h, caller.ID, file, replace)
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
}

func totals(ctx context.Context, q querier, owner addon.UserID) (count, bytes int64, err error) {
	err = q.QueryRowContext(ctx, `SELECT count(*), COALESCE(SUM(text_bytes), 0) FROM a_reminders_reminders
		WHERE owner_id = ?`, int64(owner)).Scan(&count, &bytes)
	return count, bytes, err
}

// applyImport writes the reminders of file for owner in tx, as the
// Calendar's does: replace deletes first, an identifier that names one of
// owner's reminders ("<id>@orrby" or its uid) updates it, any other is
// added with its uid; past a ceiling, a *dataport.OverLimit.
func applyImport(ctx context.Context, tx *sql.Tx, h addon.Host, owner addon.UserID, file *icsFile, replace bool) (*dataport.Result, error) {
	res := dataport.NewResult()
	for _, s := range file.skipped {
		res.Skip(s.Name, s.Reason)
	}
	res.More += file.more
	countBefore, bytesBefore, err := totals(ctx, tx, owner)
	if err != nil {
		return nil, err
	}
	if file.total > MaxRemindersPerAccount {
		return nil, &dataport.OverLimit{Unit: dataport.UnitReminders, Existing: countBefore, Adding: int64(file.total),
			Limit: MaxRemindersPerAccount}
	}
	if replace {
		if err := deleteOwned(ctx, tx, h, owner); err != nil {
			return nil, err
		}
	}
	list, err := ownedAll(ctx, tx, owner)
	if err != nil {
		return nil, err
	}
	byID, byUID, byTitle := map[int64]int{}, map[string]int{}, map[string]int{}
	for i, o := range list {
		byID[o.r.id] = i
		if o.uid != "" {
			byUID[o.uid] = i
		} else {
			byTitle[o.r.title+"\x00"+o.r.note] = i
		}
	}
	now := msOf(h.Now())
	var room int64
	for _, in := range file.items {
		i, found := -1, false
		if id, ok := orrbyID(in.uid); ok {
			i, found = byID[id]
		}
		if !found && in.uid != "" {
			i, found = byUID[in.uid]
		}
		if !found && in.uid == "" {
			i, found = byTitle[in.title+"\x00"+in.note]
		}
		res.Simplify(in.name, in.lost)
		if found {
			cur := list[i].r
			if sameReminder(cur, in) {
				res.Unchanged++
				continue
			}
			before := textBytes(cur.title, cur.note)
			fill(&cur, in)
			cur.updated = now
			room += max(textBytes(cur.title, cur.note)-before, 0) // a longer text
			if err := saveReminder(ctx, tx, cur); err != nil {
				return nil, err
			}
			res.Updated++
			continue
		}
		r := reminder{owner: owner, created: cmpOr(in.created, now), updated: cmpOr(in.updated, now)}
		fill(&r, in)
		id, err := insertReminder(ctx, tx, r)
		if err != nil {
			return nil, err
		}
		if in.uid != "" {
			if _, err := tx.ExecContext(ctx, `UPDATE a_reminders_reminders SET uid = ? WHERE id = ?`, in.uid, id); err != nil {
				return nil, err
			}
		}
		room += textBytes(r.title, r.note) + rowOverhead
		res.Added++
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

func cmpOr(v, or int64) int64 {
	if v == 0 {
		return or
	}
	return v
}

// deleteOwned deletes every reminder of owner and their links, in tx.
func deleteOwned(ctx context.Context, tx *sql.Tx, h addon.Host, owner addon.UserID) error {
	rows, err := tx.QueryContext(ctx, `SELECT id FROM a_reminders_reminders WHERE owner_id = ?`, int64(owner))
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
	for _, id := range ids {
		if err := h.Links().UnlinkObjectIn(ctx, tx, strconv.FormatInt(id, 10)); err != nil {
			return err
		}
	}
	_, err = tx.ExecContext(ctx, `DELETE FROM a_reminders_reminders WHERE owner_id = ?`, int64(owner))
	return err
}
