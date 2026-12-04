package calendar

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"strconv"
	"strings"

	"github.com/quelquun667/orrby/internal/addon"
	"github.com/quelquun667/orrby/internal/addon/dataport"
	"github.com/quelquun667/orrby/internal/addon/ical"
	"github.com/quelquun667/orrby/internal/addon/recur"
)

// maxImport bounds the body of an import: far over the 32 MiB of text an
// account may hold, written to the core's spool, never held in memory.
const maxImport = 32 << 20

// owned reads every event of owner, with its uid and its exceptions, by
// start.
func owned(ctx context.Context, q querier, owner addon.UserID) ([]exported, error) {
	rows, err := q.QueryContext(ctx, `SELECT `+columns+`, coalesce(uid, '') FROM a_calendar_events
		WHERE owner_id = ? ORDER BY start_at, id`, int64(owner))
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
		WHERE owner_id = ? ORDER BY event_id, occurrence`, int64(owner))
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

// exportRoute answers the caller's own events as an iCalendar file, and
// nothing of anyone else's (May: an event is private to its author, the
// administrator included).
func (a *Addon) exportRoute(w http.ResponseWriter, r *http.Request, h addon.Host, caller addon.Account) {
	var list []exported
	err := inTx(r.Context(), h, func(tx *sql.Tx) error {
		var err error
		list, err = owned(r.Context(), tx, caller.ID)
		return err
	})
	if err != nil {
		fail(w, h, err)
		return
	}
	now := h.Now()
	w.Header().Set("Content-Type", "text/calendar; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="orrby-calendar-`+now.UTC().Format("2006-01-02")+`.ics"`)
	if err := writeICS(w, list, now); err != nil {
		h.Logger().Warn("calendar export cut", "err", err)
	}
}

// importRoute answers POST /import/merge and /import/replace: the body is
// an iCalendar file, read from the spool, then written in one transaction
// (all or nothing). The core asks a recent confirmation for replace
// (confirmedAddonWrites).
func (a *Addon) importRoute(replace bool) func(http.ResponseWriter, *http.Request, addon.Host, addon.Account) {
	return func(w http.ResponseWriter, r *http.Request, h addon.Host, caller addon.Account) {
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
		file, err := readICSIn(r.Context(), f, MaxEventsPerAccount+1, dataport.Zone(r))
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

// totals are the count of owner's events and the bytes of their text,
// those of the changed occurrences included.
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

// sameEvent reports whether in holds what cur holds: fields, repeat, last
// day, and the occurrences changed or deleted on their own that still
// belong to the series (those past its last day are not written out).
func sameEvent(cur exported, in *incoming) bool {
	e := cur.e
	if e.fields != in.f || e.repeat != in.repeat || untilText(e) != untilText(event{until: in.until}) {
		return false
	}
	s := e.series()
	n := 0
	for _, xc := range cur.xs {
		key, err := recur.ParseStored(xc.occurrence)
		if err != nil || !s.repeats() || s.ended(key) {
			continue
		}
		n++
		got, ok := in.xs[xc.occurrence]
		if !ok || got.cancelled != xc.cancelled || !xc.cancelled && got.fields != xc.fields {
			return false
		}
	}
	return n == len(in.xs)
}

// fill sets on e what follows from in: fields, repeat, anchors, moments.
func fill(e *event, in *incoming) {
	e.fields, e.repeat, e.until = in.f, in.repeat, in.until
	if !e.series().repeats() {
		e.until = recur.Civil{}
	}
	e.aDay, e.aMonth = e.start.Day, int(e.start.Month)
	start, end := e.moments()
	e.startAt, e.endAt = msOf(start), msOf(end)
}

// putExceptions writes the exceptions of in on the event id.
func putExceptions(ctx context.Context, tx *sql.Tx, id int64, owner addon.UserID, in *incoming, now int64) error {
	for _, x := range in.xs {
		x.eventID, x.owner = id, owner
		if x.updated == 0 {
			x.updated = now
		}
		if !x.cancelled {
			start, end := x.moments()
			x.startAt, x.endAt = msOf(start), msOf(end)
		}
		if err := putException(ctx, tx, x); err != nil {
			return err
		}
	}
	return nil
}

// applyImport writes the events of file for owner in tx: replace first
// deletes every event of owner and their links. An event whose identifier
// is the uid of one of owner's events, or "<id>@orrby" of one, updates it
// when it differs; any other is added with its uid. Past a ceiling of the
// account, it returns a *dataport.OverLimit and the caller rolls back.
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
	if file.total > MaxEventsPerAccount {
		return nil, &dataport.OverLimit{Unit: dataport.UnitEvents, Existing: countBefore, Adding: int64(file.total),
			Limit: MaxEventsPerAccount}
	}
	if replace {
		if err := deleteOwned(ctx, tx, h, owner); err != nil {
			return nil, err
		}
	}
	list, err := owned(ctx, tx, owner)
	if err != nil {
		return nil, err
	}
	byID, byUID, byText := map[int64]int{}, map[string]int{}, map[string]int{}
	for i, x := range list {
		byID[x.e.id] = i
		if x.uid != "" {
			byUID[x.uid] = i
		} else {
			byText[textKey(x.e.fields)] = i
		}
	}
	now := msOf(h.Now())
	var room int64
	for _, in := range file.items {
		if len(in.xs) > MaxExceptionsPerEvent {
			// A ceiling of one event, not of the account: the event is
			// skipped, the rest imported.
			res.Skip(in.name, dataport.TooLarge)
			continue
		}
		i, found := -1, false
		if id, ok := orrbyID(in.uid); ok {
			i, found = byID[id]
		}
		if !found && in.uid != "" {
			i, found = byUID[in.uid]
		}
		if !found && in.uid == "" {
			i, found = byText[textKey(in.f)]
		}
		res.Simplify(in.name, in.lost)
		if found {
			cur := list[i]
			if sameEvent(cur, in) {
				res.Unchanged++
				continue
			}
			e := cur.e
			fill(&e, in)
			e.updated = now
			if err := saveEvent(ctx, tx, e); err != nil {
				return nil, err
			}
			if err := deleteExceptions(ctx, tx, e.id); err != nil {
				return nil, err
			}
			if err := putExceptions(ctx, tx, e.id, owner, in, now); err != nil {
				return nil, err
			}
			// What the update adds on the disk: a longer text, more
			// changed occurrences.
			room += max(e.textBytes()-cur.e.textBytes(), 0) + rowOverhead*int64(max(len(in.xs)-len(cur.xs), 0))
			res.Updated++
			continue
		}
		e := event{owner: owner, created: cmpOr(in.created, now), updated: cmpOr(in.updated, now)}
		fill(&e, in)
		id, err := insertEvent(ctx, tx, e)
		if err != nil {
			return nil, err
		}
		if in.uid != "" {
			if _, err := tx.ExecContext(ctx, `UPDATE a_calendar_events SET uid = ? WHERE id = ?`, in.uid, id); err != nil {
				return nil, err
			}
		}
		if err := putExceptions(ctx, tx, id, owner, in, now); err != nil {
			return nil, err
		}
		room += e.textBytes() + rowOverhead*int64(1+len(in.xs))
		res.Added++
	}
	count, bytes, err := totals(ctx, tx, owner)
	if err != nil {
		return nil, err
	}
	switch {
	case count > MaxEventsPerAccount:
		return nil, &dataport.OverLimit{Unit: dataport.UnitEvents, Existing: countBefore, Adding: int64(res.Added),
			Limit: MaxEventsPerAccount}
	case bytes > MaxBytesPerAccount:
		return nil, &dataport.OverLimit{Unit: dataport.UnitBytes, Existing: bytesBefore, Adding: bytes - bytesBefore,
			Limit: MaxBytesPerAccount}
	}
	if err := h.RequireRoom(ctx, room); err != nil {
		return nil, err
	}
	return res, nil
}

// cmpOr is v, or or when v is 0.
func cmpOr(v, or int64) int64 {
	if v == 0 {
		return or
	}
	return v
}

// textKey is what tells apart an event without identifier: its title and
// its times.
func textKey(f fields) string {
	return strings.Join([]string{f.title, f.start.String(), f.end.String(), f.tz,
		strconv.FormatBool(f.allDay)}, "\x00")
}

// deleteOwned deletes every event of owner, their exceptions and their
// links, in tx.
func deleteOwned(ctx context.Context, tx *sql.Tx, h addon.Host, owner addon.UserID) error {
	rows, err := tx.QueryContext(ctx, `SELECT id FROM a_calendar_events WHERE owner_id = ?`, int64(owner))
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
	if _, err := tx.ExecContext(ctx, `DELETE FROM a_calendar_exceptions WHERE owner_id = ?`, int64(owner)); err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `DELETE FROM a_calendar_events WHERE owner_id = ?`, int64(owner))
	return err
}
