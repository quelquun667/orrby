package calendar

import (
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/quelquun667/orrby/internal/addon"
	"github.com/quelquun667/orrby/internal/addon/addontest"
	"github.com/quelquun667/orrby/internal/addonshare"
)

// defaultCal is owner's default calendar, made when missing (q may be the
// transaction a test holds: the databases of the tests have one
// connection).
func defaultCal(t *testing.T, q querier, owner addon.UserID) cal {
	t.Helper()
	c, err := ensureDefault(t.Context(), q, owner)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

// calendars is who's GET /calendars.
func (e *env) calendars(who addon.UserID) []calendarJSON {
	e.t.Helper()
	var out struct {
		Calendars []calendarJSON `json:"calendars"`
	}
	e.must(who, http.MethodGet, "/calendars", "", http.StatusOK, &out)
	return out.Calendars
}

// newCalendar creates a calendar of who named name.
func (e *env) newCalendar(who addon.UserID, name string) calendarJSON {
	e.t.Helper()
	var out calendarJSON
	e.must(who, http.MethodPost, "/calendars", `{"name":"`+name+`"}`, http.StatusCreated, &out)
	return out
}

// shareWith shares the calendar cid of owner with one account at level.
func (e *env) shareWith(owner addon.UserID, cid string, who addon.UserID, level string) {
	e.t.Helper()
	e.must(owner, http.MethodPut, "/calendars/"+cid+"/shares",
		`{"entries":[{"kind":"user","id":`+strconv.FormatInt(int64(who), 10)+`,"level":"`+level+`"}]}`, http.StatusOK, nil)
}

// evBody is the body of an event on 2026-11-20 at 9:00, extra JSON fields
// after it ("" for none).
func evBody(title, extra string) string {
	return `{"title":"` + title + `","start":{"date":"2026-11-20","time":"09:00"},"end":{"date":"2026-11-20","time":"10:00"},` +
		`"tz":"Europe/Paris"` + extra + `}`
}

// inCal is the extra field of an event in the calendar cid.
func inCal(cid string) string { return `,"calendarId":"` + cid + `"` }

// TestCalendarLevels: each route asks the level of its calendar (S1 to S3):
// None answers 404 byte for byte as an unknown id, Read may look, Edit may
// change events but not link, rename nor share, on a new calendar and on
// the default one (the calendar of before 1.9.0).
func TestCalendarLevels(t *testing.T) {
	e := newEnv(t)
	work := e.newCalendar(alex, "Travail")
	def := e.calendars(alex)[0]
	if !def.Legacy || def.Level != "owner" || def.Owner != nil || work.Level != "owner" {
		t.Fatalf("calendars = %+v, %+v", def, work)
	}
	for _, cid := range []string{work.ID, def.ID} {
		ev := e.create(alex, evBody("Réunion", inCal(cid)))
		if ev.CalendarID != cid || ev.Level != "owner" {
			t.Fatalf("created = %+v", ev)
		}
		path := "/events/" + ev.ID
		e.must(alex, http.MethodPut, path+"/links/doc", "", http.StatusNoContent, nil)
		// None: as an event that does not exist, byte for byte (S2).
		unknown := e.do(leo, http.MethodGet, "/events/12345", "")
		for _, m := range []string{http.MethodGet, http.MethodPatch, http.MethodDelete} {
			got := e.do(camille, m, path, `{"title":"x"}`)
			if got.Code != http.StatusNotFound || got.Body.String() != unknown.Body.String() {
				t.Fatalf("%s as None = %d %s, want %s", m, got.Code, got.Body, unknown.Body)
			}
		}
		if got := e.do(camille, http.MethodGet, path+"/links", ""); got.Body.String() != unknown.Body.String() {
			t.Fatalf("links as None = %s", got.Body)
		}
		if objs, err := e.a.LinkedObjects(t.Context(), camille, []string{ev.ID}); err != nil || len(objs) != 0 {
			t.Fatalf("linked objects as None = %v %v", objs, err)
		}
		// Read: looks, never writes (403 calendar_read_only).
		e.shareWith(alex, cid, camille, "read")
		if got := e.get(camille, path); got.Level != "read" || got.CalendarID != cid {
			t.Fatalf("GET as Read = %+v", got)
		}
		e.must(camille, http.MethodGet, path+"/links", "", http.StatusOK, nil)
		if objs, err := e.a.LinkedObjects(t.Context(), camille, []string{ev.ID}); err != nil || len(objs) != 1 || objs[ev.ID].Mine {
			t.Fatalf("linked objects as Read = %v %v", objs, err)
		}
		for _, c := range []struct{ method, target, body string }{
			{http.MethodPost, "/events", evBody("Moi", inCal(cid))},
			{http.MethodPatch, path, `{"title":"Changé"}`},
			{http.MethodDelete, path, ""},
		} {
			if code := e.errorCode(camille, c.method, c.target, c.body, http.StatusForbidden); code != "calendar_read_only" {
				t.Fatalf("%s %s as Read = %s", c.method, c.target, code)
			}
		}
		// Edit: changes events, never the calendar nor its links.
		e.shareWith(alex, cid, camille, "edit")
		var changed eventJSON
		e.must(camille, http.MethodPatch, path, `{"title":"Changé"}`, http.StatusOK, &changed)
		if changed.Title != "Changé" || changed.Level != "edit" {
			t.Fatalf("PATCH as Edit = %+v", changed)
		}
		for _, c := range []struct{ method, target, body string }{
			{http.MethodPut, path + "/links/dir", ""},
			{http.MethodDelete, path + "/links/1", ""},
			{http.MethodPatch, "/calendars/" + cid, `{"name":"Autre"}`},
			{http.MethodDelete, "/calendars/" + cid, ""},
			{http.MethodGet, "/calendars/" + cid + "/shares", ""},
			{http.MethodPut, "/calendars/" + cid + "/shares", `{"entries":[]}`},
			{http.MethodGet, "/calendars/" + cid + "/export", ""},
			{http.MethodPost, "/calendars/" + cid + "/import/merge", "BEGIN:VCALENDAR\r\nEND:VCALENDAR\r\n"},
		} {
			if code := e.errorCode(camille, c.method, c.target, c.body, http.StatusForbidden); code != "calendar_not_owner" {
				t.Fatalf("%s %s as Edit = %s", c.method, c.target, code)
			}
		}
		// Another account without a share: 404 on the calendar's routes.
		if code := e.errorCode(leo, http.MethodPatch, "/calendars/"+cid, `{"name":"Autre"}`, http.StatusNotFound); code != "not_found" {
			t.Fatalf("PATCH a calendar as None = %s", code)
		}
	}
}

// TestOwnerPays: an event written by someone with Edit is the calendar
// owner's (S5): the base refuses another owner, and the owner's ceilings
// apply, the answer naming the owner.
func TestOwnerPays(t *testing.T) {
	e := newEnv(t)
	work := e.newCalendar(alex, "Travail")
	e.shareWith(alex, work.ID, camille, "edit")
	ev := e.create(camille, evBody("Par Camille", inCal(work.ID)))
	if n := e.countRows(`SELECT count(*) FROM a_calendar_events WHERE id = ? AND owner_id = ?`, ev.ID, int64(alex)); n != 1 {
		t.Fatalf("the event of Camille in Alex's calendar is not Alex's")
	}
	e.seedDaily(alex, MaxEventsPerAccount-1, 8)
	rec := e.do(camille, http.MethodPost, "/events", evBody("Trop", inCal(work.ID)))
	var out struct {
		Error errorDetail `json:"error"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil || rec.Code != http.StatusConflict ||
		out.Error.Code != "calendar_too_many" || out.Error.Details["owner"] != "alex" {
		t.Fatalf("over the owner's ceiling = %d %s", rec.Code, rec.Body)
	}
	if rec := e.do(alex, http.MethodPost, "/events", evBody("Trop", "")); strings.Contains(rec.Body.String(), "details") {
		t.Fatalf("the owner's own refusal names him: %s", rec.Body)
	}
	e.create(camille, evBody("À moi", "")) // Camille's own ceiling is hers
}

// TestDeleteCalendar: the owner deletes a calendar with its events, links,
// share (one share.forget line) and choices; the last one stays (409).
func TestDeleteCalendar(t *testing.T) {
	e := newEnv(t)
	work := e.newCalendar(alex, "Travail")
	ev := e.create(alex, evBody("Réunion", inCal(work.ID)))
	e.must(alex, http.MethodPut, "/events/"+ev.ID+"/links/doc", "", http.StatusNoContent, nil)
	e.shareWith(alex, work.ID, camille, "read")
	e.must(camille, http.MethodPut, "/calendars/"+work.ID+"/view", `{"hidden":true}`, http.StatusOK, nil)
	e.must(alex, http.MethodDelete, "/calendars/"+work.ID, "", http.StatusNoContent, nil)
	if _, ok := e.h.SharesRows[work.ID]; ok {
		t.Fatal("the share of a deleted calendar stays")
	}
	if n := len(e.h.ShareJournal); n == 0 || e.h.ShareJournal[n-1].Action != "share.forget" || e.h.ShareJournal[n-1].By != alex {
		t.Fatalf("journal = %+v", e.h.ShareJournal)
	}
	if n := e.countRows(`SELECT count(*) FROM a_calendar_events WHERE id = ?`, ev.ID) +
		e.countRows(`SELECT count(*) FROM a_calendar_views WHERE calendar_id = ?`, work.ID); n != 0 {
		t.Fatalf("%d rows of the deleted calendar stay", n)
	}
	if links, _ := e.h.Links().OfNode(t.Context(), alex, "doc"); len(links) != 0 {
		t.Fatalf("links stay: %v", links)
	}
	// The legacy one goes too while another is left, never the last.
	def := e.calendars(alex)[0]
	if code := e.errorCode(alex, http.MethodDelete, "/calendars/"+def.ID, "", http.StatusConflict); code != "calendar_last" {
		t.Fatalf("delete the last = %s", code)
	}
	other := e.newCalendar(alex, "Perso")
	e.must(alex, http.MethodDelete, "/calendars/"+def.ID, "", http.StatusNoContent, nil)
	// An account with calendars but no legacy one gets none back: the
	// default is the first, and the address of before is gone.
	if list := e.calendars(alex); len(list) != 1 || list[0].ID != other.ID {
		t.Fatalf("calendars after = %+v", list)
	}
	if ev := e.create(alex, evBody("Sans calendrier", "")); ev.CalendarID != other.ID {
		t.Fatalf("default calendar = %s, want %s", ev.CalendarID, other.ID)
	}
	if _, err := e.a.Collection(t.Context(), alex, "events"); !errors.Is(err, addon.ErrSyncNotFound) {
		t.Fatalf("events/ without a legacy calendar = %v", err)
	}
	// A new account gets its legacy calendar at its first request.
	if list := e.calendars(camille); len(list) != 1 || !list[0].Legacy || list[0].Name != "" {
		t.Fatalf("a new account's calendars = %+v", list)
	}
}

// TestCalendarRoutes: the fields and refusals of /calendars.
func TestCalendarRoutes(t *testing.T) {
	e := newEnv(t)
	for body, field := range map[string]string{`{}`: "name", `{"name":" "}`: "name", `{"name":"a\u0007"}`: "name",
		`{"name":"` + strings.Repeat("é", 101) + `"}`: "name", `{"name":"x","colour":"pink"}`: "colour"} {
		rec := e.do(alex, http.MethodPost, "/calendars", body)
		if rec.Code != http.StatusUnprocessableEntity || !strings.Contains(rec.Body.String(), `"`+field+`"`) {
			t.Errorf("POST %s = %d %s", body, rec.Code, rec.Body)
		}
	}
	def := e.calendars(alex)[0]
	var got calendarJSON
	e.must(alex, http.MethodPatch, "/calendars/"+def.ID, `{"name":"Perso","colour":"blue"}`, http.StatusOK, &got)
	if got.Name != "Perso" || got.Colour != "blue" {
		t.Fatalf("PATCH = %+v", got)
	}
	e.must(alex, http.MethodPatch, "/calendars/"+def.ID, `{"name":""}`, http.StatusOK, &got)
	if got.Name != "" {
		t.Fatalf("an empty name on the legacy calendar = %q", got.Name)
	}
	work := e.newCalendar(alex, "Travail")
	if code := e.errorCode(alex, http.MethodPatch, "/calendars/"+work.ID, `{"name":""}`, http.StatusUnprocessableEntity); code != "validation" {
		t.Fatalf("an empty name = %s", code)
	}
	e.must(alex, http.MethodPut, "/calendars/"+work.ID+"/view", `{"colour":"red","ordering":4}`, http.StatusOK, &got)
	if got.MyColour == nil || *got.MyColour != "red" || got.Ordering != 4 {
		t.Fatalf("view = %+v", got)
	}
	e.must(alex, http.MethodPut, "/calendars/"+work.ID+"/view", `{"colour":null}`, http.StatusOK, &got)
	if got.MyColour != nil {
		t.Fatalf("colour null = %+v", got)
	}
	if code := e.errorCode(alex, http.MethodPut, "/calendars/"+work.ID+"/view", `{"colour":"pink"}`, http.StatusUnprocessableEntity); code != "validation" {
		t.Fatalf("a bad colour = %s", code)
	}
	for range MaxCalendarsPerAccount - 2 {
		e.newCalendar(alex, "Encore")
	}
	if code := e.errorCode(alex, http.MethodPost, "/calendars", `{"name":"Trop"}`, http.StatusConflict); code != "calendar_too_many_calendars" {
		t.Fatalf("the 51st = %s", code)
	}
	// 50 shown at most: one hidden, one shared shown, then the hidden one
	// cannot come back.
	e.must(alex, http.MethodPut, "/calendars/"+work.ID+"/view", `{"hidden":true}`, http.StatusOK, nil)
	club := e.newCalendar(camille, "Club")
	e.shareWith(camille, club.ID, alex, "read")
	if code := e.errorCode(alex, http.MethodPut, "/calendars/"+work.ID+"/view", `{"hidden":false}`, http.StatusConflict); code != "calendar_too_many_shown" {
		t.Fatalf("the 51st shown = %s", code)
	}
	// A new event without a colour takes its calendar's (null).
	if ev := e.create(alex, evBody("Sans couleur", "")); ev.Colour != nil {
		t.Fatalf("colour = %v", *ev.Colour)
	}
}

// TestSharesPeople (S9): only an administrator gets the count of the people
// of a share; anyone else never sees people, and preview answers as a route
// that does not exist. A token gets neither the share nor the export.
func TestSharesPeople(t *testing.T) {
	e := newEnv(t)
	e.h.Admins = map[addon.UserID]bool{leo: true}
	mine := e.newCalendar(alex, "Travail")
	e.shareWith(alex, mine.ID, camille, "read")
	unknown := e.do(alex, http.MethodGet, "/no-such-route", "")
	for _, c := range []struct{ method, body string }{{http.MethodGet, ""},
		{http.MethodPut, `{"entries":[{"kind":"user","id":2,"level":"edit"}]}`}} {
		rec := e.do(alex, c.method, "/calendars/"+mine.ID+"/shares", c.body)
		if rec.Code != http.StatusOK || strings.Contains(rec.Body.String(), "people") || !strings.Contains(rec.Body.String(), `"name":"camille"`) {
			t.Fatalf("%s shares as a member = %d %s", c.method, rec.Code, rec.Body)
		}
	}
	rec := e.do(alex, http.MethodGet, "/calendars/"+mine.ID+"/shares/preview?user=2", "")
	if rec.Code != http.StatusNotFound || rec.Body.String() != unknown.Body.String() {
		t.Fatalf("preview as a member = %d %s", rec.Code, rec.Body)
	}
	theirs := e.newCalendar(leo, "Admin")
	e.shareWith(leo, theirs.ID, camille, "read")
	var out struct {
		People *int `json:"people"`
	}
	e.must(leo, http.MethodGet, "/calendars/"+theirs.ID+"/shares", "", http.StatusOK, &out)
	if out.People == nil || *out.People != 1 {
		t.Fatalf("people for an administrator = %v", out.People)
	}
	e.must(leo, http.MethodGet, "/calendars/"+theirs.ID+"/shares/preview?user=1&user=2", "", http.StatusOK, &out)
	if out.People == nil || *out.People != 2 {
		t.Fatalf("preview for an administrator = %v", out.People)
	}
	if code := e.errorCode(leo, http.MethodGet, "/calendars/"+theirs.ID+"/shares/preview?user=x", "", http.StatusBadRequest); code != "bad_request" {
		t.Fatalf("an unreadable preview = %s", code)
	}
	// Refusals of Set as fields.
	for body, want := range map[string]string{
		`{"entries":[{"kind":"user","id":3,"level":"read"}]}`:  `"entries":"self"`,
		`{"entries":[{"kind":"user","id":9,"level":"read"}]}`:  `"users":"unknown"`,
		`{"entries":[{"kind":"group","id":9,"level":"read"}]}`: `"groups":"unknown"`,
		`{"entries":[{"kind":"user","id":2,"level":"all"}]}`:   `"entries":"invalid"`,
	} {
		rec := e.do(leo, http.MethodPut, "/calendars/"+theirs.ID+"/shares", body)
		if rec.Code != http.StatusUnprocessableEntity || !strings.Contains(rec.Body.String(), want) {
			t.Errorf("PUT %s = %d %s", body, rec.Code, rec.Body)
		}
	}
	if code := e.errorCode(leo, http.MethodPut, "/calendars/"+theirs.ID+"/shares", `{"entries":[],"x":1}`, http.StatusBadRequest); code != "bad_request" {
		t.Fatalf("an unknown field = %s", code)
	}
	e.h.CallerReadOnly = true
	for _, target := range []string{"/shares", "/shares/preview?user=2", "/export"} {
		if code := e.errorCode(leo, http.MethodGet, "/calendars/"+theirs.ID+target, "", http.StatusForbidden); code != "token_not_allowed" {
			t.Fatalf("%s with a token = %s", target, code)
		}
	}
}

// TestSyncLevels: a calendar seen over CalDAV under its key, at the
// person's level: Read is refused writes with need-privileges, a name, and
// a shared calendar hidden is absent; the person's colour and order stay
// theirs.
func TestSyncLevels(t *testing.T) {
	e := newEnv(t)
	club := e.newCalendar(camille, "Club")
	e.shareWith(camille, club.ID, alex, "read")
	key := "e-" + club.ID
	put := func(href string) error {
		_, err := e.a.Put(t.Context(), alex, key, addon.SyncPut{Href: href,
			Body: []byte("BEGIN:VCALENDAR\r\nVERSION:2.0\r\nPRODID:x\r\nBEGIN:VEVENT\r\nUID:" + href + "\r\nDTSTAMP:20261120T090000Z\r\n" +
				"DTSTART:20261120T090000Z\r\nDTEND:20261120T100000Z\r\nSUMMARY:x\r\nEND:VEVENT\r\nEND:VCALENDAR\r\n")})
		return err
	}
	var se *addon.SyncError
	if err := put("a.ics"); !errors.As(err, &se) || se.Status != http.StatusForbidden || se.Code != "caldav_read_only" ||
		se.Element != "{DAV:}need-privileges" || se.Privilege != "bind" {
		t.Fatalf("PUT as Read = %v", err)
	}
	e.shareWith(camille, club.ID, alex, "edit")
	if err := put("a.ics"); err != nil {
		t.Fatalf("PUT as Edit = %v", err)
	}
	if n := e.countRows(`SELECT count(*) FROM a_calendar_events WHERE href = 'a.ics' AND owner_id = ?`, int64(camille)); n != 1 {
		t.Fatal("the event Alex put is not Camille's")
	}
	e.shareWith(camille, club.ID, alex, "read")
	if err := put("a.ics"); !errors.As(err, &se) || se.Privilege != "write-content" {
		t.Fatalf("PUT over an item as Read = %v", err)
	}
	if err := e.a.Delete(t.Context(), alex, key, "a.ics", nil); !errors.As(err, &se) || se.Privilege != "unbind" {
		t.Fatalf("DELETE as Read = %v", err)
	}
	name, colour, order := "Mien", "#00FF00FF", 7
	if err := e.a.SetProps(t.Context(), alex, key, addon.SyncProps{Name: &name}); !errors.Is(err, addon.ErrSyncNameRefused) {
		t.Fatalf("a name from another = %v", err)
	}
	if err := e.a.SetProps(t.Context(), alex, key, addon.SyncProps{Colour: &colour, Order: &order}); err != nil {
		t.Fatal(err)
	}
	coll, err := e.a.Collection(t.Context(), alex, key)
	if err != nil || coll.Colour != colour || coll.Order != 7 || coll.Name != "Club" || coll.OwnerName != "camille" ||
		coll.Level != addonshare.Read || !strings.Contains(coll.Token, key) {
		t.Fatalf("collection = %+v %v", coll, err)
	}
	if mine, _ := e.a.Collection(t.Context(), camille, key); mine.Colour != paletteHex["teal"] || mine.Level != addonshare.Owner {
		t.Fatalf("the owner's collection = %+v", mine)
	}
	refs, err := e.a.Collections(t.Context(), alex)
	if err != nil || len(refs) != 2 || refs[0].Key != "events" || refs[1].Key != key || refs[1].OwnerName != "camille" {
		t.Fatalf("collections = %+v %v", refs, err)
	}
	// One's own legacy calendar only under events/.
	if _, err := e.a.Collection(t.Context(), alex, "e-"+e.calendars(alex)[0].ID); !errors.Is(err, addon.ErrSyncNotFound) {
		t.Fatalf("one's legacy under e-<id> = %v", err)
	}
	for _, k := range []string{"e-0", "e-01", "e-x", "t-1", "e-" + strconv.FormatInt(maxEventID+1, 10)} {
		if _, err := e.a.Collection(t.Context(), alex, k); !errors.Is(err, addon.ErrSyncNotFound) {
			t.Fatalf("key %s = %v", k, err)
		}
	}
	// Hidden: absent from the devices too; one's own hidden stays.
	e.must(alex, http.MethodPut, "/calendars/"+club.ID+"/view", `{"hidden":true}`, http.StatusOK, nil)
	if refs, _ := e.a.Collections(t.Context(), alex); len(refs) != 1 {
		t.Fatalf("collections with a hidden share = %+v", refs)
	}
	if _, err := e.a.Collection(t.Context(), alex, key); !errors.Is(err, addon.ErrSyncNotFound) {
		t.Fatalf("a hidden share = %v", err)
	}
	if _, err := e.a.Collection(t.Context(), leo, key); !errors.Is(err, addon.ErrSyncNotFound) {
		t.Fatalf("a calendar not shared = %v", err)
	}
	own := e.newCalendar(alex, "Caché")
	e.must(alex, http.MethodPut, "/calendars/"+own.ID+"/view", `{"hidden":true}`, http.StatusOK, nil)
	if _, err := e.a.Collection(t.Context(), alex, "e-"+own.ID); err != nil {
		t.Fatalf("one's own hidden calendar = %v", err)
	}
}

// TestCollectionsCeiling: one's own first (50), then the shared ones, 100
// collections in all.
func TestCollectionsCeiling(t *testing.T) {
	e := newEnv(t)
	for range MaxCalendarsPerAccount - 1 {
		e.newCalendar(alex, "Mien")
	}
	e.h.SharesRows = map[string]addontest.ShareRow{}
	for range 60 {
		c := cal{owner: camille, name: "Partagé", colour: "teal"}
		if err := insertCalendar(t.Context(), e.db, &c); err != nil {
			t.Fatal(err)
		}
		e.h.SharesRows[c.objectID()] = addontest.ShareRow{Owner: camille,
			Entries: []addonshare.Entry{{Kind: addonshare.KindUser, ID: int64(alex), Level: addonshare.Read}}}
	}
	refs, err := e.a.Collections(t.Context(), alex)
	if err != nil || len(refs) != maxCollections || refs[0].Key != "events" || refs[49].Owner != alex || refs[50].Owner != camille {
		t.Fatalf("collections = %d %v", len(refs), err)
	}
}

// TestPaletteHex: the CalDAV colours are those of the web palette.
func TestPaletteHex(t *testing.T) {
	src, err := os.ReadFile("../../../web/src/lib/addons/calendar/view.ts")
	if err != nil {
		t.Fatal(err)
	}
	found := regexp.MustCompile(`(\w+): '#([0-9a-f]{6})'`).FindAllStringSubmatch(string(src), -1)
	if len(found) != len(Colours) {
		t.Fatalf("palette = %v", found)
	}
	for _, m := range found {
		if paletteHex[m[1]] != "#"+strings.ToUpper(m[2])+"FF" {
			t.Errorf("%s = %s, web %s", m[1], paletteHex[m[1]], m[2])
		}
	}
}
