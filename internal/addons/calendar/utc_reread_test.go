package calendar

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"net/url"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/pressly/goose/v3"

	"github.com/quelquun667/orrby/internal/addon"
	"github.com/quelquun667/orrby/internal/addon/calobj"
)

// TestMigration00006 (#135): 00006 creates the table of the pass done,
// empty, so that a database of 1.13 comes to the pass; Down drops it, Up
// creates it empty again.
func TestMigration00006(t *testing.T) {
	db := open(t)
	ctx := t.Context()
	count := func() int {
		t.Helper()
		var n int
		if err := db.QueryRowContext(ctx, `SELECT count(*) FROM a_calendar_utc_reread_done`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	if n := count(); n != 0 {
		t.Fatalf("%d rows after the migration, want 0", n)
	}
	p, err := goose.NewProvider(goose.DialectSQLite3, db, New().Migrations(),
		goose.WithTableName(addon.VersionTable(ID)), goose.WithDisableGlobalRegistry(true))
	if err != nil {
		t.Fatal(err)
	}
	if v, err := p.GetDBVersion(ctx); err != nil || v != 6 {
		t.Fatalf("version = %d %v, want 6", v, err)
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO a_calendar_utc_reread_done (done_at) VALUES (1)`); err != nil {
		t.Fatal(err)
	}
	if _, err := p.DownTo(ctx, 5); err != nil {
		t.Fatal(err)
	}
	var tables int
	if err := db.QueryRowContext(ctx, `SELECT count(*) FROM sqlite_master WHERE name = 'a_calendar_utc_reread_done'`).
		Scan(&tables); err != nil || tables != 0 {
		t.Fatalf("table after Down: %d %v", tables, err)
	}
	if _, err := p.Up(ctx); err != nil {
		t.Fatal(err)
	}
	if n := count(); n != 0 {
		t.Fatalf("%d rows after Down and Up, want 0", n)
	}
}

// Texts of the seed of 1.13.1 (v1140 seed, a67e2d58): an event alone in
// UTC, a series in TZID, and a series in UTC with no exception of Orrby
// (plain.ics, added to the seed with the columns 1.13.1 writes for the
// same DTSTART).
const (
	seedOnce = "BEGIN:VCALENDAR\r\nVERSION:2.0\r\nPRODID:-//Example//Calendar//EN\r\nBEGIN:VEVENT\r\n" +
		"UID:once@example.com\r\nDTSTAMP:20261101T080000Z\r\nSUMMARY:Arrosage\r\nDTSTART:20270704T233000Z\r\n" +
		"DTEND:20270705T003000Z\r\nEND:VEVENT\r\nEND:VCALENDAR\r\n"
	seedZone = "BEGIN:VCALENDAR\r\nVERSION:2.0\r\nPRODID:-//Example//Calendar//EN\r\nBEGIN:VEVENT\r\n" +
		"UID:tzid@example.com\r\nDTSTAMP:20261101T080000Z\r\nSUMMARY:Arrosage\r\n" +
		"DTSTART;TZID=Europe/Paris:20270105T003000\r\nDTEND;TZID=Europe/Paris:20270105T013000\r\n" +
		"RRULE:FREQ=DAILY;COUNT=200\r\nEND:VEVENT\r\nEND:VCALENDAR\r\n"
	seedPlain = "BEGIN:VCALENDAR\r\nVERSION:2.0\r\nPRODID:-//Example//Calendar//EN\r\nBEGIN:VEVENT\r\n" +
		"UID:plain@example.com\r\nDTSTAMP:20261101T080000Z\r\nSUMMARY:Pluie\r\n" + utcDaily +
		"END:VEVENT\r\nEND:VCALENDAR\r\n"
	seedCal = 4254623886776420
)

// seed1131 writes, in e's database, the rows 1.13.1 wrote (v1140 seed,
// relevé on a67e2d58 by its PUT, DELETE and PATCH), as a database of 1.13
// migrated to version 6 holds them: no row of the pass done.
func seed1131(t *testing.T, e *env) {
	t.Helper()
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := e.db.ExecContext(t.Context(), q, args...); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	exec(`DELETE FROM a_calendar_utc_reread_done`)
	exec(`DELETE FROM a_calendar_calendars`)
	exec(`INSERT INTO a_calendar_calendars (id, owner_id, legacy, epoch, seq, floor, home_tz, created_at)
		VALUES (?, 1, 1, 'bbcd6515', 7, 0, 'Europe/Paris', 1794906000000)`, seedCal)
	const rule = `{"Freq":"daily","Interval":1,"Days":null,"Nth":0,"NthDay":0,"MonthDay":0,"Clamp":false,` +
		`"Count":200,"Until":{"Year":0,"Month":0,"Day":0,"Hour":0,"Minute":0},"WeekStart":1}`
	insert := `INSERT INTO a_calendar_events (id, owner_id, calendar_id, title, title_key, place, description, colour,
		text_bytes, all_day, start_local, end_local, tz, start_at, end_at, repeat, anchor_day, anchor_month, created_at,
		updated_at, repeat_until, uid, href, revision, rule, rule_foreign, last_end_at, shape, read_tz, ical)
		VALUES (?, 1, ?, ?, 'arrosage', '', '', '', ?, 0, ?, ?, 'Europe/Paris', ?, ?, ?, ?, ?, 1794906000000, ?, ?, ?, ?, ?,
		?, '', ?, '', 'Europe/Paris', ?)`
	exec(insert, 1364555909117805, seedCal, "Arrosage", 220, "2027-07-05T01:30", "2027-07-05T02:30", 1814743800000,
		1814747400000, "none", 5, 7, 1794906000000, "", "once@example.com", "once.ics", 5, "", 1814747400000, seedOnce)
	exec(insert, 2686179770189334, seedCal, "Arrosage", 558, "2027-01-05T00:30", "2027-01-05T01:30", 1799105400000,
		1799109000000, "daily", 5, 1, 1794906001000, "2027-07-23", "utc-season@example.com", "arrosage.ics", 7, rule,
		1816299000000, seed1131Series)
	exec(insert, 8695211077107555, seedCal, "Arrosage", 282, "2027-01-05T00:30", "2027-01-05T01:30", 1799105400000,
		1799109000000, "daily", 5, 1, 1794906000000, "2027-07-23", "tzid@example.com", "zone.ics", 4, rule,
		1816299000000, seedZone)
	exec(insert, 5000000000000001, seedCal, "Pluie", len(seedPlain), "2027-01-05T00:30", "2027-01-05T01:30",
		1799105400000, 1799109000000, "daily", 5, 1, 1794906000000, "2027-07-23", "plain@example.com", "plain.ics", 6,
		rule, 1816299000000, seedPlain)
	exec(`UPDATE a_calendar_events SET title_key = 'pluie' WHERE href = 'plain.ics'`)
	xs := `INSERT INTO a_calendar_exceptions (event_id, owner_id, calendar_id, occurrence, cancelled, title, place,
		description, colour, text_bytes, all_day, start_local, end_local, tz, start_at, end_at, updated_at)
		VALUES (2686179770189334, 1, ?, ?, ?, ?, '', '', ?, 0, 0, ?, ?, ?, ?, ?, ?)`
	exec(xs, seedCal, "2027-07-03T00:30", 1, "", "teal", "", "", "", nil, nil, 1794906001000)
	exec(xs, seedCal, "2027-07-10T00:30", 0, "Arrosage déplacé", "", "2027-07-10T08:00", "2027-07-10T09:00",
		"Europe/Paris", 1815199200000, 1815202800000, 1794906002000)
}

// restart stops e's addon and starts it again, with ctx; it answers the
// queries Start ran and what it wrote in the journal.
func (e *env) restart(ctx context.Context) (int64, string, error) {
	e.t.Helper()
	var log bytes.Buffer
	e.h.Log = &log
	defer func() { e.h.Log = nil }()
	if err := e.a.Stop(ctx); err != nil {
		e.t.Fatal(err)
	}
	before := queryCount.Load()
	err := e.a.Start(ctx, e.h)
	return queryCount.Load() - before, log.String(), err
}

// state is every row of the events and exceptions of e.
func (e *env) state() []map[string]any {
	e.t.Helper()
	return append(rowsOf(e.t, e.db, `SELECT * FROM a_calendar_events ORDER BY id`),
		rowsOf(e.t, e.db, `SELECT * FROM a_calendar_exceptions ORDER BY event_id, occurrence`)...)
}

// TestUTCSeriesReread (#135, T8 and T10): on the rows of 1.13.1, Start
// moves the exceptions Orrby keyed on the old reading, writes the text
// again with a revision one higher, which comes out in sync-collection;
// a series in UTC without an exception of Orrby has only its columns read
// again (same ETag, not in sync-collection); a series in TZID and an event
// alone in UTC do not move; a second Start reads no event.
func TestUTCSeriesReread(t *testing.T) {
	e := newImportEnv(t)
	seed1131(t, e)
	_, token, err := e.changes("")
	if err != nil {
		t.Fatal(err)
	}
	before := map[string][]map[string]any{}
	for _, href := range []string{"once.ics", "zone.ics"} {
		before[href] = rowsOf(t, e.db, `SELECT * FROM a_calendar_events WHERE href = '`+href+`'`)
	}
	plainETag := calobj.ETag("00000000", "bbcd6515", 6)
	_, log, err := e.restart(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(log, `level=INFO msg="calendar: UTC series read again" addon=calendar events=2 moved=2 left=0`) ||
		strings.Contains(log, "WARN") {
		t.Errorf("journal:\n%s", log)
	}
	if n := e.countRows(`SELECT count(*) FROM a_calendar_utc_reread_done`); n != 1 {
		t.Errorf("%d rows done, want 1", n)
	}
	text := e.textAt("arrosage.ics")
	for _, w := range []string{"EXDATE:20270630T233000Z\r\n", "EXDATE:20270702T233000Z\r\n",
		"RECURRENCE-ID:20270709T233000Z\r\nDTSTART:20270710T060000Z\r\nDTEND:20270710T070000Z\r\n"} {
		if !strings.Contains(text, w) {
			t.Errorf("no %q in\n%s", w, text)
		}
	}
	if strings.Contains(text, "T223000Z") || strings.Contains(text, "SEQUENCE") {
		t.Errorf("text:\n%s", text)
	}
	wantColumns(t, e.columns("arrosage.ics", "tz", "start_local", "end_local", "start_at", "end_at", "anchor_day",
		"anchor_month", "repeat_until", "revision", "read_tz"), map[string]string{"tz": "UTC",
		"start_local": "2027-01-04T23:30", "end_local": "2027-01-05T00:30", "start_at": "1799105400000",
		"end_at": "1799109000000", "anchor_day": "4", "anchor_month": "1", "repeat_until": "2027-07-22", "revision": "8",
		"read_tz": "Europe/Paris"})
	if got := e.keys("arrosage.ics"); !slices.Equal(got, []string{"2027-06-30T23:30 1", "2027-07-02T23:30 1",
		"2027-07-09T23:30 0"}) {
		t.Errorf("exceptions %q", got)
	}
	// T10: plain.ics, read again in its columns only.
	wantColumns(t, e.columns("plain.ics", "tz", "start_local", "revision", "updated_at", "ical"), map[string]string{
		"tz": "UTC", "start_local": "2027-01-04T23:30", "revision": "6", "updated_at": "1794906000000", "ical": seedPlain})
	// Every column of plain.ics after the pass, written out (a column the
	// UPDATE of rewriteColumns forgets keeps its 1.13.1 value), and no
	// exception of its own.
	wantPlain := map[string]string{
		"all_day": "0", "anchor_day": "4", "anchor_month": "1", "calendar_id": "4254623886776420", "colour": "",
		"created_at": "1794906000000", "description": "", "end_at": "1799109000000", "end_local": "2027-01-05T00:30",
		"href": "plain.ics", "id": "5000000000000001", "last_end_at": "1816302600000", "owner_id": "1", "place": "",
		"read_tz": "Europe/Paris", "repeat": "daily", "repeat_until": "2027-07-22",
		"revision": "6", "rule": `{"Freq":"daily","Interval":1,"Days":null,"Nth":0,"NthDay":0,"MonthDay":0,"Clamp":false,` +
			`"Count":200,"Until":{"Year":0,"Month":0,"Day":0,"Hour":0,"Minute":0},"WeekStart":1}`,
		"rule_foreign": "", "shape": "", "start_at": "1799105400000", "start_local": "2027-01-04T23:30", "text_bytes": "246",
		"title": "Pluie", "title_key": "pluie", "tz": "UTC", "uid": "plain@example.com", "updated_at": "1794906000000"}
	if got := sprintRow(rowsOf(t, e.db, `SELECT * FROM a_calendar_events WHERE href = 'plain.ics'`, "ical")[0]); !reflect.DeepEqual(got, wantPlain) {
		t.Errorf("plain.ics columns:\n%#v", got)
	}
	if n := e.countRows(`SELECT count(*) FROM a_calendar_exceptions WHERE event_id = 5000000000000001`); n != 0 {
		t.Errorf("plain.ics: %d exceptions, want none", n)
	}
	etags := map[string]string{}
	if err := e.a.Items(t.Context(), alex, "events", false, func(it addon.SyncItem) error {
		etags[it.Href] = it.ETag
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if etags["plain.ics"] != plainETag || etags["arrosage.ics"] != calobj.ETag("00000000", "bbcd6515", 8) {
		t.Errorf("ETags %v", etags)
	}
	changed, _, err := e.changes(token)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(changed, map[string]bool{"arrosage.ics": false}) {
		t.Errorf("sync-collection after the pass: %v", changed)
	}
	for href, rows := range before {
		if got := rowsOf(t, e.db, `SELECT * FROM a_calendar_events WHERE href = '`+href+`'`); !reflect.DeepEqual(got, rows) {
			t.Errorf("%s moved:\n%v\nwas\n%v", href, got, rows)
		}
	}
	// A second Start reads no event: one query, the row done.
	state := e.state()
	if n, _, err := e.restart(t.Context()); err != nil || n != 1 {
		t.Errorf("second Start: %d queries, %v", n, err)
	}
	if !reflect.DeepEqual(e.state(), state) {
		t.Error("the second Start changed the rows")
	}
}

// TestUTCSeriesRereadCut (#135, T9): a pass cut after its first
// transaction (rereadBatch 1) leaves no row done; the next Start reaches
// the state of a pass without a cut.
func TestUTCSeriesRereadCut(t *testing.T) {
	whole := newImportEnv(t)
	seed1131(t, whole)
	if _, _, err := whole.restart(t.Context()); err != nil {
		t.Fatal(err)
	}
	e := newImportEnv(t)
	seed1131(t, e)
	defer func(n int, f func()) { rereadBatch, rereadBatchDone = n, f }(rereadBatch, rereadBatchDone)
	ctx, cancel := context.WithCancel(t.Context())
	rereadBatch, rereadBatchDone = 1, cancel
	if _, _, err := e.restart(ctx); err == nil {
		t.Fatal("Start cut, no error")
	}
	if n := e.countRows(`SELECT count(*) FROM a_calendar_utc_reread_done`); n != 0 {
		t.Errorf("%d rows done after a cut, want 0", n)
	}
	if got := e.columns("arrosage.ics", "tz")["tz"]; got != "Europe/Paris" {
		t.Errorf("arrosage.ics read again before its turn: %s", got)
	}
	rereadBatchDone = func() {}
	if _, _, err := e.restart(t.Context()); err != nil {
		t.Fatal(err)
	}
	if n := e.countRows(`SELECT count(*) FROM a_calendar_utc_reread_done`); n != 1 {
		t.Errorf("%d rows done, want 1", n)
	}
	got, want := e.state(), whole.state()
	for _, rows := range [][]map[string]any{got, want} {
		for _, r := range rows {
			delete(r, "updated_at") // the clock of each environment
		}
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("after a cut:\n%v\nwithout:\n%v", got, want)
	}
}

// TestUTCRereadThroughTheRoutes (#135): the rows of 1.13.1, Start, the
// grid of the summer, an occurrence deleted in the web, a second Start:
// the series shows at 01:30 in Paris, 1 and 3 July (Paris) gone, and the
// second Start moves nothing.
func TestUTCRereadThroughTheRoutes(t *testing.T) {
	e := newImportEnv(t)
	seed1131(t, e)
	if _, _, err := e.restart(t.Context()); err != nil {
		t.Fatal(err)
	}
	grid := func(from, to string) []string {
		var out []string
		for _, o := range e.window(alex, from, to) {
			if o.Title == "Arrosage" && o.Repeat == "daily" && o.TZ == "UTC" {
				at, err := time.Parse(time.RFC3339, o.StartAt)
				if err != nil {
					t.Fatal(err)
				}
				out = append(out, at.In(paris).Format("01-02 15:04"))
			}
		}
		return out
	}
	if got, want := grid("2027-06-29T00:00:00Z", "2027-07-06T00:00:00Z"), []string{"06-29 01:30", "06-30 01:30",
		"07-02 01:30", "07-04 01:30", "07-05 01:30", "07-06 01:30"}; !slices.Equal(got, want) {
		t.Errorf("summer: %q, want %q", got, want)
	}
	e.must(alex, http.MethodDelete, "/events/"+e.idOf("arrosage.ics")+"?occurrence="+url.QueryEscape("2027-07-04T23:30"),
		"", http.StatusNoContent, nil)
	if text := e.textAt("arrosage.ics"); !strings.Contains(text, "EXDATE:20270704T233000Z\r\n") {
		t.Errorf("no EXDATE of 5 July in\n%s", text)
	}
	state := e.state()
	if n, _, err := e.restart(t.Context()); err != nil || n != 1 {
		t.Errorf("second Start: %d queries, %v", n, err)
	}
	if !reflect.DeepEqual(e.state(), state) {
		t.Error("the second Start changed the rows")
	}
	if got, want := grid("2027-06-29T00:00:00Z", "2027-07-06T00:00:00Z"), []string{"06-29 01:30", "06-30 01:30",
		"07-02 01:30", "07-04 01:30", "07-06 01:30"}; !slices.Equal(got, want) {
		t.Errorf("summer after the deletion: %q, want %q", got, want)
	}
}

// TestUTCSeriesRereadWarns (#135): an exception the pass cannot move, and
// a text it cannot read, are left as written with a Warn, once: the row
// done is written all the same, the next Start reads nothing.
func TestUTCSeriesRereadWarns(t *testing.T) {
	e := newImportEnv(t)
	seed1131(t, e)
	if _, err := e.db.ExecContext(t.Context(), `UPDATE a_calendar_events SET ical = replace(ical, 'RRULE:FREQ=DAILY;COUNT=200',
		'RRULE:FREQ=DAILY;COUNT=200'||char(13)||char(10)||'EXDATE:20270702T120000Z') WHERE href = 'plain.ics';
		UPDATE a_calendar_events SET ical = 'BEGIN:VCALENDAR'||char(13)||char(10)||'RRULE:FREQ=DAILY' WHERE href = 'zone.ics'`); err != nil {
		t.Fatal(err)
	}
	_, log, err := e.restart(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	for _, w := range []string{
		`level=WARN msg="calendar: an exception of a UTC series was left as written" addon=calendar event=5000000000000001 value=EXDATE:20270702T120000Z`,
		`level=WARN msg="calendar: a UTC series could not be read again" addon=calendar event=8695211077107555`,
		`level=INFO msg="calendar: UTC series read again" addon=calendar events=2 moved=2 left=1`,
	} {
		if !strings.Contains(log, w) {
			t.Errorf("no %s in\n%s", w, log)
		}
	}
	if strings.Count(log, "WARN") != 2 {
		t.Errorf("journal:\n%s", log)
	}
	wantColumns(t, e.columns("plain.ics", "tz", "revision"), map[string]string{"tz": "UTC", "revision": "6"})
	wantColumns(t, e.columns("zone.ics", "tz", "revision"), map[string]string{"tz": "Europe/Paris", "revision": "4"})
	if n, log, err := e.restart(t.Context()); err != nil || n != 1 || log != "" {
		t.Errorf("second Start: %d queries, %v\n%s", n, err, log)
	}
}

// TestUTCSeriesImportOf113 (#135, T11): the export of a calendar of 1.13
// imported, Replace or Merge, has the exceptions Orrby keyed on the old
// reading moved, as the pass moves them; the same file imported again
// changes nothing.
func TestUTCSeriesImportOf113(t *testing.T) {
	old := newImportEnv(t)
	seed1131(t, old)
	file := old.export(alex) // the export does not read the columns: 1.13's
	if !strings.Contains(file, "EXDATE:20270702T223000Z") {
		t.Fatalf("export of 1.13:\n%s", file)
	}
	for _, mode := range []string{"replace", "merge"} {
		e := parisEnv(t)
		if res := e.importFile(alex, mode, file, http.StatusOK); res.Added != 4 {
			t.Fatalf("%s: %+v", mode, res)
		}
		rows := rowsOf(t, e.db, `SELECT href FROM a_calendar_events WHERE uid = 'utc-season@example.com'`)
		if len(rows) != 1 {
			t.Fatalf("%s: %v", mode, rows)
		}
		href := rows[0]["href"].(string)
		text := e.textAt(href)
		for _, w := range []string{"EXDATE:20270630T233000Z\r\n", "EXDATE:20270702T233000Z\r\n",
			"RECURRENCE-ID:20270709T233000Z\r\nDTSTART:20270710T060000Z\r\n", "LAST-MODIFIED:20261117T090001Z\r\n"} {
			if !strings.Contains(text, w) {
				t.Errorf("%s: no %q in\n%s", mode, w, text)
			}
		}
		if strings.Contains(text, "T223000Z") {
			t.Errorf("%s: text\n%s", mode, text)
		}
		if got := e.keys(href); !slices.Equal(got, []string{"2027-06-30T23:30 1", "2027-07-02T23:30 1",
			"2027-07-09T23:30 0"}) {
			t.Errorf("%s: exceptions %q", mode, got)
		}
		if res := e.importFile(alex, "merge", file, http.StatusOK); res.Unchanged != 4 || res.Updated+res.Added != 0 {
			t.Errorf("%s, then merge again: %+v", mode, res)
		}
	}
}

// TestUTCSeriesPutKeepsTheText (#135, T12): a device that sends again the
// old EXDATE of 1.13 has its text kept byte for byte, without a move: the
// occurrence it names no longer is one, and is shown, as on the device.
func TestUTCSeriesPutKeepsTheText(t *testing.T) {
	e := parisEnv(t)
	if _, err := e.put("arrosage.ics", []byte(seed1131Series), addon.SyncPut{}); err != nil {
		t.Fatal(err)
	}
	if got := e.textAt("arrosage.ics"); got != seed1131Series {
		t.Errorf("text changed:\n%s", got)
	}
	if got := e.startsAt("2027-07-02T12:00:00Z", "2027-07-03T12:00:00Z", "Arrosage"); !slices.Contains(got,
		"2027-07-02T23:30:00.000Z UTC 23:30") {
		t.Errorf("3 July (Paris) not shown: %q", got)
	}
}

// TestUTCSeriesRereadSkipsMoved (#135): a row whose revision moved since
// the pass listed it is left: its text and columns stay.
func TestUTCSeriesRereadSkipsMoved(t *testing.T) {
	e := newImportEnv(t)
	seed1131(t, e)
	defer func(n int, f func()) { rereadBatch, rereadBatchDone = n, f }(rereadBatch, rereadBatchDone)
	rereadBatch, rereadBatchDone = 1, func() {
		_, _ = e.db.ExecContext(context.Background(), `UPDATE a_calendar_events SET revision = 9 WHERE href = 'arrosage.ics'`)
	}
	if _, _, err := e.restart(t.Context()); err != nil {
		t.Fatal(err)
	}
	wantColumns(t, e.columns("arrosage.ics", "tz", "revision", "ical"), map[string]string{"tz": "Europe/Paris",
		"revision": "9", "ical": seed1131Series})
	wantColumns(t, e.columns("plain.ics", "tz"), map[string]string{"tz": "UTC"})
}

// TestUTCSeriesRereadKeysOnly (#135): a series in UTC whose EXDATE (a
// device's, in winter) is already on an occurrence keeps its text and
// revision, and has its exception keyed again on UTC's clock.
func TestUTCSeriesRereadKeysOnly(t *testing.T) {
	e := newImportEnv(t)
	seed1131(t, e)
	if _, err := e.db.ExecContext(t.Context(), `UPDATE a_calendar_events SET ical = replace(ical, 'RRULE:FREQ=DAILY;COUNT=200',
		'RRULE:FREQ=DAILY;COUNT=200'||char(13)||char(10)||'EXDATE:20270109T233000Z') WHERE href = 'plain.ics';
		INSERT INTO a_calendar_exceptions (event_id, owner_id, calendar_id, occurrence, cancelled, colour, updated_at)
		VALUES (5000000000000001, 1, 4254623886776420, '2027-01-10T00:30', 1, 'teal', 1794906000000)`); err != nil {
		t.Fatal(err)
	}
	if _, _, err := e.restart(t.Context()); err != nil {
		t.Fatal(err)
	}
	if got := e.keys("plain.ics"); !slices.Equal(got, []string{"2027-01-09T23:30 1"}) {
		t.Errorf("exceptions %q", got)
	}
	wantColumns(t, e.columns("plain.ics", "tz", "revision"), map[string]string{"tz": "UTC", "revision": "6"})
}

// sprintRow is a row of rowsOf, each value as text.
func sprintRow(r map[string]any) map[string]string {
	out := map[string]string{}
	for k, v := range r {
		out[k] = fmt.Sprint(v)
	}
	return out
}
