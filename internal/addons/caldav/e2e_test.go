package caldav

import (
	"database/sql"
	"io/fs"
	"net/http"
	"strings"
	"testing"

	"github.com/pressly/goose/v3"
	_ "modernc.org/sqlite"

	"github.com/quelquun667/orrby/internal/addon"
	"github.com/quelquun667/orrby/internal/addon/addontest"
	"github.com/quelquun667/orrby/internal/addons/calendar"
	"github.com/quelquun667/orrby/internal/addons/reminders"
)

// migrate applies an addon's migrations in its own goose table, as the
// registry does.
func migrate(t *testing.T, db *sql.DB, id string, migrations fs.FS) {
	t.Helper()
	p, err := goose.NewProvider(goose.DialectSQLite3, db, migrations,
		goose.WithTableName(addon.VersionTable(id)), goose.WithDisableGlobalRegistry(true))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := p.Up(t.Context()); err != nil {
		t.Fatal(err)
	}
}

// From end to end with the real Calendar and Reminders (#68): what a phone
// does on its first sync, then on a change of its own. It runs once both
// addons serve a SyncSource; until then it is skipped, and the integration
// of the calendar sync turns it on.
func TestEndToEndWithRealAddons(t *testing.T) {
	cal, rem := calendar.New(), reminders.New()
	calSrc, okCal := any(cal).(addon.SyncSource)
	remSrc, okRem := any(rem).(addon.SyncSource)
	if !okCal || !okRem {
		t.Skip("the Calendar and the Reminders do not serve a SyncSource on this branch yet: the integration of #68 turns this test on")
	}
	db, err := sql.Open("sqlite", "file:caldav-e2e?mode=memory&cache=shared&_pragma=foreign_keys(1)")
	if err != nil {
		t.Fatal(err)
	}
	db.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = db.Close() })
	if _, err := db.ExecContext(t.Context(), `CREATE TABLE users (id INTEGER PRIMARY KEY AUTOINCREMENT, username TEXT NOT NULL);
		INSERT INTO users (id, username) VALUES (7, 'alex'), (8, 'camille')`); err != nil {
		t.Fatal(err)
	}
	accounts := map[addon.UserID]addon.Account{alex: {ID: alex, Username: "alex", Language: "en", ByToken: true}}
	for _, a := range []addon.Addon{cal, rem} {
		migrate(t, db, a.Manifest().ID, a.Migrations())
		if err := a.Start(t.Context(), &addontest.Host{AddonID: a.Manifest().ID, Database: db, CallerID: alex, Accounts: accounts}); err != nil {
			t.Fatal(err)
		}
	}
	e := newEnv(t)
	e.h.Sources = []addon.SyncSource{calSrc, remSrc}

	// A first sync: the collections, then nothing in them.
	home := e.do("PROPFIND", "/calendars/7/", propfindOf(`<D:resourcetype/><CS:getctag/>`), "Depth", "1")
	wantIn(t, home, http.StatusMultiStatus, ev, "/calendars/7/reminders/")
	first := e.do("REPORT", ev, syncReport(""))
	wantIn(t, first, http.StatusMultiStatus, "<D:sync-token>urn:orrby:sync:events:")
	tok := tokenIn(first.Body.String())

	// An event and a to-do written by the phone are kept byte for byte.
	body := event("e2e@x", "Dentist")
	put := e.do(http.MethodPut, ev+"e2e.ics", body, "Content-Type", "text/calendar", "If-None-Match", "*")
	wantIn(t, put, http.StatusCreated)
	get := e.do(http.MethodGet, ev+"e2e.ics", "")
	if get.Body.String() != body || get.Header().Get("ETag") != put.Header().Get("ETag") {
		t.Fatalf("GET: %q %q, want the bytes and the ETag of the PUT", get.Body.String(), get.Header().Get("ETag"))
	}
	wantIn(t, e.do(http.MethodPut, "/calendars/7/reminders/t.ics", todo("t@x")), http.StatusCreated)
	wantIn(t, e.do(http.MethodPut, ev+"t.ics", todo("t2@x")), http.StatusForbidden, "caldav_wrong_component")
	wantIn(t, e.do(http.MethodPut, ev+"other.ics", event("e2e@x", "Again")), http.StatusForbidden, "caldav_uid_conflict")

	// The next sync gives the event; the query finds it by its day.
	next := e.do("REPORT", ev, syncReport(tok))
	wantIn(t, next, http.StatusMultiStatus, ev+"e2e.ics")
	tok = tokenIn(next.Body.String())
	q := e.do("REPORT", ev, query(`<C:comp-filter name="VEVENT"><C:time-range start="20261210T000000Z" end="20261211T000000Z"/></C:comp-filter>`))
	wantIn(t, q, http.StatusMultiStatus, ev+"e2e.ics")
	mg := e.do("REPORT", ev, multiget(prefix+ev+"e2e.ics"))
	wantIn(t, mg, http.StatusMultiStatus, "SUMMARY:Dentist")

	// Deleted by the phone: gone, and the next sync says so.
	if w := e.do(http.MethodDelete, ev+"e2e.ics", "", "If-Match", put.Header().Get("ETag")); w.Code != http.StatusNoContent {
		t.Fatalf("DELETE: %d %s", w.Code, w.Body.String())
	}
	gone := e.do("REPORT", ev, syncReport(tok))
	if !strings.Contains(gone.Body.String(), ev+"e2e.ics</D:href><D:status>HTTP/1.1 404 Not Found") {
		t.Fatalf("no deletion in %s", gone.Body.String())
	}

	// The name and the colour a device sets come back.
	wantIn(t, e.do("PROPPATCH", ev, proppatch(`<D:displayname>Work</D:displayname><A:calendar-color>#112233</A:calendar-color>`, "")),
		http.StatusMultiStatus, "200 OK")
	wantIn(t, e.do("PROPFIND", ev, propfindOf(`<D:displayname/><A:calendar-color/>`), "Depth", "0"), http.StatusMultiStatus,
		"<D:displayname>Work</D:displayname>", "#112233FF")

	// The Calendar removed: its collection is gone, the Reminders' stays.
	e.h.Sources = []addon.SyncSource{remSrc}
	wantErr(t, e.do("PROPFIND", ev, ""), http.StatusNotFound, "caldav_not_found", "")
	wantIn(t, e.do("PROPFIND", "/calendars/7/reminders/", "", "Depth", "1"), http.StatusMultiStatus, "t.ics")
}
