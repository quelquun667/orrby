package calendar

import (
	"database/sql"
	"errors"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/pressly/goose/v3"

	"github.com/quelquun667/orrby/internal/addon"
	"github.com/quelquun667/orrby/internal/addon/addontest"
	"github.com/quelquun667/orrby/internal/addonshare"
)

// titles are the titles of a list of events.
func titles(list []eventJSON) string {
	out := make([]string, len(list))
	for i, e := range list {
		out[i] = e.Title
	}
	return strings.Join(out, ",")
}

// TestWindowCalendars: the window shows the calendars not hidden, one's
// own and those shared, or those of ?calendars= (an id not seen left out),
// each occurrence with its calendar and the person's level.
func TestWindowCalendars(t *testing.T) {
	e := newEnv(t)
	def := e.calendars(alex)[0]
	work := e.newCalendar(alex, "Travail")
	club := e.newCalendar(camille, "Club")
	e.shareWith(camille, club.ID, alex, "read")
	e.create(alex, evBody("A-perso", ""))
	e.create(alex, evBody("B-travail", inCal(work.ID)))
	e.create(camille, evBody("C-club", inCal(club.ID)))
	e.create(camille, evBody("D-camille", ""))
	from, to := "2026-11-20T00:00:00Z", "2026-11-21T00:00:00Z"
	list := e.window(alex, from, to)
	if got := titles(list); got != "A-perso,B-travail,C-club" {
		t.Fatalf("window = %s", got)
	}
	if list[0].CalendarID != def.ID || list[0].Level != "owner" || list[2].CalendarID != club.ID || list[2].Level != "read" {
		t.Fatalf("window = %+v", list)
	}
	e.must(alex, http.MethodPut, "/calendars/"+work.ID+"/view", `{"hidden":true}`, http.StatusOK, nil)
	e.must(alex, http.MethodPut, "/calendars/"+club.ID+"/view", `{"hidden":true}`, http.StatusOK, nil)
	if got := titles(e.window(alex, from, to)); got != "A-perso" {
		t.Fatalf("window with hidden calendars = %s", got)
	}
	var out struct {
		Occurrences []eventJSON `json:"occurrences"`
	}
	own := e.calendars(camille)[0].ID
	e.must(alex, http.MethodGet, "/occurrences?from="+from+"&to="+to+"&calendars="+work.ID+","+own, "", http.StatusOK, &out)
	if got := titles(out.Occurrences); got != "B-travail" {
		t.Fatalf("window of ?calendars= = %s", got)
	}
	ids := strings.TrimSuffix(strings.Repeat(work.ID+",", maxShown+1), ",")
	for _, q := range []string{"&calendars=" + ids, "&calendars=x", "&calendars=" + work.ID + ",,"} {
		if code := e.errorCode(alex, http.MethodGet, "/occurrences?from="+from+"&to="+to+q, "", http.StatusBadRequest); code != "bad_request" {
			t.Fatalf("%s = %s", q, code)
		}
	}
}

// TestSearchShared: the search looks in the calendars a person shows,
// shared ones included, never in the other calendars of their owners.
func TestSearchShared(t *testing.T) {
	e := newEnv(t)
	club := e.newCalendar(camille, "Club")
	e.create(alex, evBody("Réunion perso", ""))
	e.create(camille, evBody("Réunion club", inCal(club.ID)))
	e.create(camille, evBody("Réunion privée", ""))
	search := func() string {
		var out struct {
			Events []eventJSON `json:"events"`
		}
		e.must(alex, http.MethodGet, "/search?q=r%C3%A9union", "", http.StatusOK, &out)
		got := titles(out.Events)
		hits, err := e.a.Search(t.Context(), alex, "réunion", 20)
		if err != nil || len(hits) != len(out.Events) {
			t.Fatalf("Search = %v %v, route %s", hits, err, got)
		}
		return got
	}
	if got := search(); got != "Réunion perso" {
		t.Fatalf("search before the share = %s", got)
	}
	e.shareWith(camille, club.ID, alex, "read")
	if got := search(); !strings.Contains(got, "Réunion club") || strings.Contains(got, "privée") {
		t.Fatalf("search with the share = %s", got)
	}
	e.must(alex, http.MethodPut, "/calendars/"+club.ID+"/view", `{"hidden":true}`, http.StatusOK, nil)
	if got := search(); got != "Réunion perso" {
		t.Fatalf("search with the share hidden = %s", got)
	}
}

// TestMoveEvent: an event moves to another calendar of its owner where the
// person may write; its id and links stay, a trace leaves the old one, a
// name taken in the new one becomes orrby-<id>.ics, the same UID there
// refuses the move; never to another owner.
func TestMoveEvent(t *testing.T) {
	e := newEnv(t)
	def := defaultCal(t, e.db, alex)
	work := e.newCalendar(alex, "Travail")
	ev := e.create(alex, evBody("Déplacé", ""))
	e.must(alex, http.MethodPut, "/events/"+ev.ID+"/links/doc", "", http.StatusNoContent, nil)
	_, tok, err := e.changes("")
	if err != nil {
		t.Fatal(err)
	}
	var href string
	if err := e.db.QueryRowContext(t.Context(), `SELECT href FROM a_calendar_events WHERE id = ?`, ev.ID).Scan(&href); err != nil {
		t.Fatal(err)
	}
	var moved eventJSON
	e.must(alex, http.MethodPatch, "/events/"+ev.ID, `{"calendarId":"`+work.ID+`"}`, http.StatusOK, &moved)
	if moved.ID != ev.ID || moved.CalendarID != work.ID || moved.Level != "owner" {
		t.Fatalf("moved = %+v", moved)
	}
	if links, _ := e.h.Links().OfNode(t.Context(), alex, "doc"); len(links) != 1 || links[0] != ev.ID {
		t.Fatalf("links after the move = %v", links)
	}
	gone, _, err := e.changes(tok)
	if err != nil || !gone[href] {
		t.Fatalf("changes of the old calendar = %v %v", gone, err)
	}
	var items int
	if err := e.a.Items(t.Context(), alex, "e-"+work.ID, false, func(addon.SyncItem) error { items++; return nil }); err != nil || items != 1 {
		t.Fatalf("items of the new calendar = %d %v", items, err)
	}
	// Another owner's calendar, even with Edit: 422 other_owner.
	club := e.newCalendar(camille, "Club")
	e.shareWith(camille, club.ID, alex, "edit")
	for _, cid := range []string{club.ID, "123", "x"} {
		rec := e.do(alex, http.MethodPatch, "/events/"+ev.ID, `{"calendarId":"`+cid+`"}`)
		if rec.Code != http.StatusUnprocessableEntity || !strings.Contains(rec.Body.String(), `"calendarId":"other_owner"`) {
			t.Fatalf("move to %s = %d %s", cid, rec.Code, rec.Body)
		}
	}
	// The same UID in the calendar it goes to: 409, nothing changed.
	twin := e.create(alex, evBody("Jumeau", ""))
	if _, err := e.db.ExecContext(t.Context(), `UPDATE a_calendar_events SET uid = (SELECT uid FROM a_calendar_events
		WHERE id = ?) WHERE id = ?`, ev.ID, twin.ID); err != nil {
		t.Fatal(err)
	}
	if code := e.errorCode(alex, http.MethodPatch, "/events/"+twin.ID, `{"calendarId":"`+work.ID+`","title":"x"}`, http.StatusConflict); code != "calendar_uid_conflict" {
		t.Fatalf("move onto the same UID = %s", code)
	}
	if got := e.get(alex, "/events/"+twin.ID); got.CalendarID != strconv.FormatInt(def.id, 10) || got.Title != "Jumeau" {
		t.Fatalf("after a refused move = %+v", got)
	}
	// A name taken in the new calendar.
	other := e.create(alex, evBody("Homonyme", ""))
	if _, err := e.db.ExecContext(t.Context(), `UPDATE a_calendar_events SET href = ? WHERE id = ?`, href, other.ID); err != nil {
		t.Fatal(err)
	}
	e.must(alex, http.MethodPatch, "/events/"+other.ID, `{"calendarId":"`+work.ID+`"}`, http.StatusOK, nil)
	if n := e.countRows(`SELECT count(*) FROM a_calendar_events WHERE id = ? AND href = ?`, other.ID, "orrby-"+other.ID+".ics"); n != 1 {
		t.Fatal("a name taken in the new calendar is kept")
	}
	// Camille with Edit on two of Alex's calendars moves between them.
	e.shareWith(alex, work.ID, camille, "edit")
	if code := e.errorCode(camille, http.MethodPatch, "/events/"+ev.ID, `{"calendarId":"`+strconv.FormatInt(def.id, 10)+`"}`,
		http.StatusUnprocessableEntity); code != "validation" {
		t.Fatalf("a move to a calendar Camille does not see = %s", code)
	}
	e.shareWith(alex, strconv.FormatInt(def.id, 10), camille, "edit")
	e.must(alex, http.MethodDelete, "/events/"+twin.ID, "", http.StatusNoContent, nil) // its UID is ev's
	e.must(camille, http.MethodPatch, "/events/"+ev.ID, `{"calendarId":"`+strconv.FormatInt(def.id, 10)+`"}`, http.StatusOK, nil)
	if _, err := e.a.Collection(t.Context(), alex, "e-nope"); !errors.Is(err, addon.ErrSyncNotFound) {
		t.Fatal(err)
	}
}

// BenchmarkWindowTenCalendars: the month view of 10 calendars of 10,000
// events each (10% of series, daily), SQL and the walk of the series in
// Go, as GET /occurrences answers it (visible, then window, limit 2,000).
// The shares come from the fake Host: the core's SharedWith and LevelOf
// are not measured here.
func BenchmarkWindowTenCalendars(b *testing.B) {
	db, err := sql.Open("sqlite", "file:bench"+strconv.FormatInt(dbSeq.Add(1), 10)+
		"?mode=memory&cache=shared&_pragma=foreign_keys(1)")
	if err != nil {
		b.Fatal(err)
	}
	db.SetMaxOpenConns(1)
	b.Cleanup(func() { _ = db.Close() })
	ctx := b.Context()
	if _, err := db.ExecContext(ctx, `CREATE TABLE users (id INTEGER PRIMARY KEY AUTOINCREMENT, username TEXT NOT NULL);
		WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i + 1 FROM n WHERE i < 11)
		INSERT INTO users (username) SELECT 'user' || i FROM n`); err != nil {
		b.Fatal(err)
	}
	p, err := goose.NewProvider(goose.DialectSQLite3, db, New().Migrations(),
		goose.WithTableName(addon.VersionTable(ID)), goose.WithDisableGlobalRegistry(true))
	if err != nil {
		b.Fatal(err)
	}
	if _, err := p.Up(ctx); err != nil {
		b.Fatal(err)
	}
	h := &addontest.Host{AddonID: ID, Database: db, CallerID: 1, Accounts: map[addon.UserID]addon.Account{},
		SharesRows: map[string]addontest.ShareRow{}, Clock: time.Date(2026, 11, 17, 9, 0, 0, 0, time.UTC)}
	start := time.Date(2026, 1, 1, 8, 0, 0, 0, time.UTC)
	for owner := addon.UserID(2); owner <= 11; owner++ {
		h.Accounts[owner] = addon.Account{ID: owner, Username: "user" + strconv.FormatInt(int64(owner), 10)}
		c := cal{owner: owner, name: "Agenda", colour: "teal"}
		if err := insertCalendar(ctx, db, &c); err != nil {
			b.Fatal(err)
		}
		h.SharesRows[c.objectID()] = addontest.ShareRow{Owner: owner,
			Entries: []addonshare.Entry{{Kind: addonshare.KindUser, ID: 1, Level: addonshare.Read}}}
		// 9,000 single events over the year, one a day of 2026 by turns,
		// and 1,000 daily series from January.
		if _, err := db.ExecContext(ctx, `WITH RECURSIVE n(i) AS (SELECT 0 UNION ALL SELECT i + 1 FROM n WHERE i < 9999)
			INSERT INTO a_calendar_events (id, owner_id, calendar_id, title, title_key, colour, text_bytes, all_day,
				start_local, end_local, tz, start_at, end_at, repeat, anchor_day, anchor_month, created_at, updated_at)
			SELECT ? * 100000 + i, ?, ?, 'Event ' || i, 'event ' || i, 'teal', 8, 0,
				strftime('%Y-%m-%dT%H:%M', ? / 1000 + (i % 365) * 86400, 'unixepoch'),
				strftime('%Y-%m-%dT%H:%M', ? / 1000 + (i % 365) * 86400 + 3600, 'unixepoch'), 'UTC',
				? + (i % 365) * 86400000, ? + (i % 365) * 86400000 + 3600000,
				CASE WHEN i % 10 = 0 THEN 'daily' ELSE 'none' END, 1, 1, 0, 0 FROM n`,
			int64(owner), int64(owner), c.id, start.UnixMilli(), start.UnixMilli(), start.UnixMilli(), start.UnixMilli()); err != nil {
			b.Fatal(err)
		}
	}
	h.Accounts[1] = addon.Account{ID: 1, Username: "user1"}
	a := New()
	if err := a.Start(ctx, h); err != nil {
		b.Fatal(err)
	}
	api := a.Handler()
	target := "/occurrences?from=2026-11-01T00:00:00Z&to=2026-12-13T00:00:00Z&limit=2000"
	for b.Loop() {
		rec := httptest.NewRecorder()
		api.ServeHTTP(rec, httptest.NewRequestWithContext(ctx, http.MethodGet, target, nil))
		if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"more":true`) {
			b.Fatalf("window = %d %.200s", rec.Code, rec.Body)
		}
	}
}
