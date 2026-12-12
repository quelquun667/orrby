package caldav

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"io/fs"
	"net/http"
	"net/http/httptest"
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
// does on its first sync, then on a change of its own.
func TestEndToEndWithRealAddons(t *testing.T) {
	cal, rem := calendar.New(), reminders.New()
	var calSrc, remSrc addon.SyncSource = cal, rem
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

// e2eCollections turns on the tests of the collections of 1.9.0 with the
// real Calendar and Reminders: their routes of calendars, lists and shares
// come with their own changes, which this package is built apart from. Set
// to true once all of 1.9.0 is in the same tree.
const e2eCollections = true

// realShareEnv is the real Calendar and Reminders, on one database, with
// alex (7) and sam (9); calHost and remHost are their hosts, whose caller
// as() changes along with the protocol's.
type realShareEnv struct {
	*env
	cal, rem         http.Handler
	calHost, remHost *addontest.Host
}

func newRealShareEnv(t *testing.T) *realShareEnv {
	t.Helper()
	if !e2eCollections {
		t.Skip("waiting for the Calendar's and the Reminders' collections of 1.9.0 (e2eCollections)")
	}
	cal, rem := calendar.New(), reminders.New()
	db, err := sql.Open("sqlite", "file:"+t.Name()+"?mode=memory&cache=shared&_pragma=foreign_keys(1)")
	if err != nil {
		t.Fatal(err)
	}
	db.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = db.Close() })
	if _, err := db.ExecContext(t.Context(), `CREATE TABLE users (id INTEGER PRIMARY KEY AUTOINCREMENT, username TEXT NOT NULL);
		INSERT INTO users (id, username) VALUES (7, 'alex'), (9, 'sam')`); err != nil {
		t.Fatal(err)
	}
	accounts := map[addon.UserID]addon.Account{
		alex: {ID: alex, Username: "alex", Language: "en", ByToken: true},
		sam:  {ID: sam, Username: "sam", Language: "en", ByToken: true},
	}
	// The routes of calendars, lists and shares are the web's, in a
	// session: an API token is refused there (token_not_allowed).
	web := map[addon.UserID]addon.Account{}
	for id, a := range accounts {
		a.ByToken = false
		web[id] = a
	}
	hosts := map[string]*addontest.Host{}
	for _, a := range []addon.Addon{cal, rem} {
		id := a.Manifest().ID
		migrate(t, db, id, a.Migrations())
		hosts[id] = &addontest.Host{AddonID: id, Database: db, CallerID: alex, Accounts: web}
		if err := a.Start(t.Context(), hosts[id]); err != nil {
			t.Fatal(err)
		}
	}
	e := newEnv(t)
	e.h.Accounts = accounts
	e.h.Sources = []addon.SyncSource{cal, rem}
	return &realShareEnv{env: e, cal: cal.Handler(), rem: rem.Handler(), calHost: hosts["calendar"], remHost: hosts["reminders"]}
}

func (e *realShareEnv) as(who addon.UserID) {
	e.h.CallerID, e.calHost.CallerID, e.remHost.CallerID = who, who, who
}

// api calls a route of the Calendar or the Reminders and decodes its JSON
// answer into out (nil: none), checking its status.
func (e *realShareEnv) api(h http.Handler, method, p, body string, status int, out any) {
	e.t.Helper()
	r := httptest.NewRequestWithContext(e.t.Context(), method, p, strings.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != status {
		e.t.Fatalf("%s %s: %d %s, want %d", method, p, w.Code, w.Body.String(), status)
	}
	if out != nil {
		if err := json.Unmarshal(w.Body.Bytes(), out); err != nil {
			e.t.Fatalf("%s %s: %v in %s", method, p, err, w.Body.String())
		}
	}
}

func shareTo(who addon.UserID, level string) string {
	return fmt.Sprintf(`{"entries":[{"kind":"user","id":%d,"level":%q}]}`, who, level)
}

// From end to end (1.9.0, e2eCollections): sam shares a calendar and a list
// with alex, who sees them on his phone beside his own, at the level given.
func TestEndToEndSharedCollections(t *testing.T) {
	e := newRealShareEnv(t)

	// alex's phone synced before: its token of "events" stays good.
	wantIn(t, e.do(http.MethodPut, ev+"old.ics", event("old@x", "Old")), http.StatusCreated)
	oldTok := tokenIn(e.do("REPORT", ev, syncReport("")).Body.String())
	if !strings.HasPrefix(oldTok, "urn:orrby:sync:events:") {
		t.Fatalf("token %q", oldTok)
	}
	var mine struct {
		Calendars []struct {
			ID     string `json:"id"`
			Legacy bool   `json:"legacy"`
		} `json:"calendars"`
	}
	e.api(e.cal, http.MethodGet, "/calendars", "", http.StatusOK, &mine)
	if len(mine.Calendars) == 0 || !mine.Calendars[0].Legacy {
		t.Fatalf("alex's calendars: %+v", mine)
	}
	legacyID := mine.Calendars[0].ID

	// sam makes "Famille" and a list, and shares both with alex to read.
	e.as(sam)
	var c, l struct {
		ID string `json:"id"`
	}
	e.api(e.cal, http.MethodPost, "/calendars", `{"name":"Famille"}`, http.StatusCreated, &c)
	e.api(e.cal, http.MethodPut, "/calendars/"+c.ID+"/shares", shareTo(alex, "read"), http.StatusOK, nil)
	e.api(e.rem, http.MethodPost, "/lists", `{"name":"Courses"}`, http.StatusCreated, &l)
	e.api(e.rem, http.MethodPut, "/lists/"+l.ID+"/shares", shareTo(alex, "read"), http.StatusOK, nil)
	wantIn(t, e.do(http.MethodPut, "/calendars/9/e-"+c.ID+"/s.ics", event("s@x", "Dinner")), http.StatusCreated)

	e.as(alex)
	famP, listP := "/calendars/7/e-"+c.ID+"/", "/calendars/7/t-"+l.ID+"/"
	home := e.do("PROPFIND", "/calendars/7/", propfindOf(`<D:displayname/><D:owner/><D:current-user-privilege-set/>`), "Depth", "1")
	body := home.Body.String()
	iEv, iFam, iRem, iList := strings.Index(body, ev+"</D:href>"), strings.Index(body, famP+"</D:href>"),
		strings.Index(body, "/calendars/7/reminders/</D:href>"), strings.Index(body, listP+"</D:href>")
	if iEv < 0 || iFam < iEv || iRem < iFam || iList < iRem || !strings.Contains(body, "<D:displayname>Famille (sam)</D:displayname>") ||
		!strings.Contains(body, "<D:displayname>Courses (sam)</D:displayname>") || strings.Contains(body, "/e-"+legacyID+"/") {
		t.Fatalf("alex's home: %s", body)
	}
	wantErr(t, e.do("PROPFIND", "/calendars/7/e-"+legacyID+"/", "", "Depth", "0"), http.StatusNotFound, "caldav_not_found", "")
	// The same for the default list (oneAddress): its token is named
	// "reminders", and it is never served as t-<id> too.
	var lists struct {
		Lists []struct {
			ID     string `json:"id"`
			Legacy bool   `json:"legacy"`
		} `json:"lists"`
	}
	e.api(e.rem, http.MethodGet, "/lists", "", http.StatusOK, &lists)
	legacyList := ""
	for _, x := range lists.Lists {
		if x.Legacy {
			legacyList = x.ID
		}
	}
	if legacyList == "" {
		t.Fatalf("alex's lists: %+v", lists)
	}
	if tok := tokenIn(e.do("REPORT", "/calendars/7/reminders/", syncReport("")).Body.String()); !strings.HasPrefix(tok, "urn:orrby:sync:reminders:") {
		t.Fatalf("reminders token %q", tok)
	}
	wantErr(t, e.do("PROPFIND", "/calendars/7/t-"+legacyList+"/", "", "Depth", "0"), http.StatusNotFound, "caldav_not_found", "")
	// A sync-collection report asks only the ETags: the text comes by GET.
	wantIn(t, e.do("REPORT", famP, syncReport("")), http.StatusMultiStatus, famP+"s.ics")
	wantIn(t, e.do(http.MethodGet, famP+"s.ics", ""), http.StatusOK, "SUMMARY:Dinner")

	// Read: every write refused with need-privileges, nothing kept.
	w := e.do(http.MethodPut, famP+"a.ics", event("a@x", "A"))
	if w.Code != http.StatusForbidden || w.Body.String() != needBody(prefix+famP, "bind") {
		t.Fatalf("PUT to read: %d %s", w.Code, w.Body.String())
	}
	w = e.do(http.MethodPut, famP+"s.ics", event("s@x", "Changed"))
	if w.Code != http.StatusForbidden || w.Body.String() != needBody(prefix+famP+"s.ics", "write-content") {
		t.Fatalf("PUT over to read: %d %s", w.Code, w.Body.String())
	}
	w = e.do(http.MethodDelete, famP+"s.ics", "")
	if w.Code != http.StatusForbidden || w.Body.String() != needBody(prefix+famP, "unbind") {
		t.Fatalf("DELETE to read: %d %s", w.Code, w.Body.String())
	}
	wantIn(t, e.do(http.MethodPut, listP+"t.ics", todo("t@x")), http.StatusForbidden, "caldav_read_only")

	// Edit: alex writes into sam's calendar; sam's phone sees it.
	e.as(sam)
	e.api(e.cal, http.MethodPut, "/calendars/"+c.ID+"/shares", shareTo(alex, "edit"), http.StatusOK, nil)
	e.as(alex)
	put := e.do(http.MethodPut, famP+"a.ics", event("a@x", "From alex"))
	wantIn(t, put, http.StatusCreated)
	e.as(sam)
	wantIn(t, e.do("REPORT", "/calendars/9/e-"+c.ID+"/", syncReport("")), http.StatusMultiStatus, "/calendars/9/e-"+c.ID+"/a.ics")
	wantIn(t, e.do(http.MethodGet, "/calendars/9/e-"+c.ID+"/a.ics", ""), http.StatusOK, "SUMMARY:From alex")
	e.api(e.cal, http.MethodPut, "/calendars/"+c.ID+"/shares", shareTo(alex, "read"), http.StatusOK, nil)
	e.as(alex)
	w = e.do(http.MethodPut, famP+"a.ics", event("a@x", "Again"), "If-Match", put.Header().Get("ETag"))
	if w.Code != http.StatusForbidden || w.Body.String() != needBody(prefix+famP+"a.ics", "write-content") {
		t.Fatalf("PUT after Edit became Read: %d %s", w.Code, w.Body.String())
	}

	// A colour of alex's own; a name refused.
	wantIn(t, e.do("PROPPATCH", famP, proppatch(`<A:calendar-color>#123456</A:calendar-color>`, "")), http.StatusMultiStatus, "200 OK")
	wantIn(t, e.do("PROPPATCH", famP, proppatch(`<D:displayname>Mine</D:displayname>`, "")), http.StatusMultiStatus, "403 Forbidden")
	wantIn(t, e.do("PROPFIND", famP, propfindOf(`<A:calendar-color/><D:displayname/>`), "Depth", "0"), http.StatusMultiStatus,
		"#123456FF", "<D:displayname>Famille (sam)</D:displayname>")

	// The old token gives only what changed in alex's own calendar.
	wantIn(t, e.do(http.MethodPut, ev+"new.ics", event("new@x", "New")), http.StatusCreated)
	since := e.do("REPORT", ev, syncReport(oldTok)).Body.String()
	if strings.Count(since, "<D:response>") != 1 || !strings.Contains(since, ev+"new.ics") {
		t.Fatalf("the old token: %s", since)
	}

	// Hidden by alex: 404, and gone from his home.
	e.api(e.cal, http.MethodPut, "/calendars/"+c.ID+"/view", `{"hidden":true}`, http.StatusOK, nil)
	wantErr(t, e.do("PROPFIND", famP, "", "Depth", "0"), http.StatusNotFound, "caldav_not_found", "")
	if body := e.do("PROPFIND", "/calendars/7/", "", "Depth", "1").Body.String(); strings.Contains(body, famP) {
		t.Fatalf("a hidden calendar is listed: %s", body)
	}
}
