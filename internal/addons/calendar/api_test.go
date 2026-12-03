package calendar

import (
	"net/http"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/quelquun667/orrby/internal/addon"
)

func TestManifestIsValid(t *testing.T) {
	a := New()
	if err := addon.Validate(a.Manifest(), a.Migrations()); err != nil {
		t.Fatal(err)
	}
}

// Erasing drops the tables of the manifest: they are exactly what the
// migrations leave, shadow tables of the search index included, and
// nothing else is named a_calendar_.
func TestTablesAreExactlyTheManifest(t *testing.T) {
	db := open(t)
	m := New().Manifest()
	rows, err := db.QueryContext(t.Context(), `SELECT name FROM sqlite_master WHERE type = 'table' AND name LIKE 'a\_calendar\_%' ESCAPE '\'`)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rows.Close() }()
	var names []string
	for rows.Next() {
		var n string
		if err := rows.Scan(&n); err != nil {
			t.Fatal(err)
		}
		names = append(names, n)
		if n != addon.VersionTable(ID) && !m.Owns(n) {
			t.Errorf("table %s is not the addon's", n)
		}
	}
	for _, tb := range m.Tables {
		if !slices.Contains(names, tb.Name) {
			t.Errorf("table %s of the manifest is missing", tb.Name)
		}
	}
}

// create makes an event as who and returns it.
func (e *env) create(who addon.UserID, body string) eventJSON {
	e.t.Helper()
	var out eventJSON
	e.must(who, http.MethodPost, "/events", body, http.StatusCreated, &out)
	e.tick()
	return out
}

// window lists the occurrences of who between two moments.
func (e *env) window(who addon.UserID, from, to string) []eventJSON {
	e.t.Helper()
	var out struct {
		Occurrences []eventJSON `json:"occurrences"`
	}
	e.must(who, http.MethodGet, "/occurrences?from="+from+"&to="+to, "", http.StatusOK, &out)
	return out.Occurrences
}

const meeting = `{"title":"Point d'équipe","place":"Salle 2","start":{"date":"2026-10-15","time":"09:00"},
	"end":{"date":"2026-10-15","time":"10:00"},"tz":"Europe/Paris","repeat":"weekly","colour":"blue"}`

func TestImpactCountsEvents(t *testing.T) {
	e := newEnv(t)
	e.create(alex, meeting)
	e.create(camille, meeting)
	counts, err := impact(t.Context(), e.db)
	if err != nil || len(counts) != 1 || counts[0].N != 2 || counts[0].Key != "addon_calendar_impact_events" {
		t.Fatalf("impact = %v, %v", counts, err)
	}
}

func TestCreateGetUpdateDelete(t *testing.T) {
	e := newEnv(t)
	ev := e.create(alex, `{"title":"  Dentiste ","start":{"date":"2026-11-24","time":"14:30"},
		"end":{"date":"2026-11-24","time":"15:00"},"tz":"Europe/Paris","description":"Apporter la carte"}`)
	if ev.Title != "Dentiste" || ev.Colour != "teal" || ev.Repeat != "none" || ev.Occurrence != nil ||
		ev.StartAt != "2026-11-24T13:30:00.000Z" || ev.EndAt != "2026-11-24T14:00:00.000Z" {
		t.Fatalf("created = %+v", ev)
	}
	var got eventJSON
	e.must(alex, http.MethodGet, "/events/"+ev.ID, "", http.StatusOK, &got)
	if got.Description == nil || *got.Description != "Apporter la carte" {
		t.Fatalf("got = %+v", got)
	}
	e.must(alex, http.MethodPatch, "/events/"+ev.ID, `{"allDay":true,"start":{"date":"2026-11-24","time":"14:30"},
		"end":{"date":"2026-11-26","time":""}}`, http.StatusOK, &got)
	if !got.AllDay || got.Start.Time != "00:00" || got.StartAt != "2026-11-23T23:00:00.000Z" ||
		got.EndAt != "2026-11-26T23:00:00.000Z" {
		t.Fatalf("over whole days = %+v", got)
	}
	if list := e.window(alex, "2026-11-25T00:00:00Z", "2026-11-26T00:00:00Z"); len(list) != 1 {
		t.Fatalf("the middle day shows %d events", len(list))
	}
	e.must(alex, http.MethodDelete, "/events/"+ev.ID, "", http.StatusNoContent, nil)
	e.must(alex, http.MethodGet, "/events/"+ev.ID, "", http.StatusNotFound, nil)
}

func TestValidation(t *testing.T) {
	e := newEnv(t)
	for body, field := range map[string]string{
		`{"start":{"date":"2026-11-24","time":"14:30"},"end":{"date":"2026-11-24","time":"15:00"},"tz":"UTC"}`:                                                        "title",
		`{"title":"x","end":{"date":"2026-11-24","time":"15:00"},"tz":"UTC"}`:                                                                                         "start",
		`{"title":"x","start":{"date":"2026-11-31","time":"14:30"},"end":{"date":"2026-11-24","time":"15:00"},"tz":"UTC"}`:                                            "start",
		`{"title":"x","start":{"date":"2026-11-24","time":"14:30"},"end":{"date":"2026-11-24","time":"14:00"},"tz":"UTC"}`:                                            "end",
		`{"title":"x","start":{"date":"2026-11-24","time":"14:30"},"end":{"date":"2026-11-24","time":"15:00"},"tz":"Mars/Base"}`:                                      "tz",
		`{"title":"x","start":{"date":"2026-11-24","time":"14:30"},"end":{"date":"2026-11-24","time":"15:00"},"tz":"Local"}`:                                          "tz",
		`{"title":"x","start":{"date":"2026-11-24","time":"14:30"},"end":{"date":"2026-11-24","time":"15:00"},"tz":"UTC","colour":"pink"}`:                            "colour",
		`{"title":"x","start":{"date":"2026-11-24","time":"14:30"},"end":{"date":"2026-11-24","time":"15:00"},"tz":"UTC","repeat":"hourly"}`:                          "repeat",
		`{"title":"a\u0007b","start":{"date":"2026-11-24","time":"14:30"},"end":{"date":"2026-11-24","time":"15:00"},"tz":"UTC"}`:                                     "title",
		`{"title":"x","place":"` + strings.Repeat("p", 301) + `","start":{"date":"2026-11-24","time":"14:30"},"end":{"date":"2026-11-24","time":"15:00"},"tz":"UTC"}`: "place",
	} {
		rec := e.do(alex, http.MethodPost, "/events", body)
		if rec.Code != http.StatusUnprocessableEntity || !strings.Contains(rec.Body.String(), `"`+field+`"`) {
			t.Errorf("%s = %d %s, want a %s error", body, rec.Code, rec.Body, field)
		}
	}
	if rec := e.do(alex, http.MethodPost, "/events", `{"title":"x","extra":1}`); rec.Code != http.StatusBadRequest {
		t.Errorf("unknown field = %d", rec.Code)
	}
	for _, q := range []string{"", "?from=2026-11-01T00:00:00Z", "?from=2026-11-02T00:00:00Z&to=2026-11-01T00:00:00Z",
		"?from=2026-01-01T00:00:00Z&to=2026-12-01T00:00:00Z", "?from=2026-11-01T00:00:00Z&to=2026-11-02T00:00:00Z&limit=0"} {
		if rec := e.do(alex, http.MethodGet, "/occurrences"+q, ""); rec.Code != http.StatusBadRequest {
			t.Errorf("GET /occurrences%s = %d", q, rec.Code)
		}
	}
}

// Each account has its own calendar: nobody else sees, changes, deletes or
// links an event, an administrator included, and the answer is the one of
// an event that does not exist.
func TestPrivateToItsAuthor(t *testing.T) {
	e := newEnv(t)
	ev := e.create(alex, meeting)
	missing := e.do(alex, http.MethodGet, "/events/12345", "")
	for _, who := range []addon.UserID{camille, leo, 0} {
		for _, req := range [][2]string{
			{http.MethodGet, "/events/" + ev.ID},
			{http.MethodGet, "/events/" + ev.ID + "?occurrence=2026-10-22T09:00"},
			{http.MethodPatch, "/events/" + ev.ID},
			{http.MethodPatch, "/events/" + ev.ID + "?occurrence=2026-10-22T09:00"},
			{http.MethodDelete, "/events/" + ev.ID + "?occurrence=2026-10-22T09:00"},
			{http.MethodDelete, "/events/" + ev.ID},
			{http.MethodGet, "/events/" + ev.ID + "/links"},
			{http.MethodPut, "/events/" + ev.ID + "/links/doc"},
			{http.MethodDelete, "/events/" + ev.ID + "/links/1"},
		} {
			body := ""
			if req[0] == http.MethodPatch {
				body = `{"title":"pris"}`
			}
			rec := e.do(who, req[0], req[1], body)
			want := http.StatusNotFound
			if who == 0 {
				want = http.StatusUnauthorized
			}
			if rec.Code != want || (who != 0 && rec.Body.String() != missing.Body.String()) {
				t.Errorf("%s %s as %d = %d %s", req[0], req[1], who, rec.Code, rec.Body)
			}
		}
		if who != 0 && len(e.window(who, "2026-10-20T00:00:00Z", "2026-11-03T00:00:00Z")) != 0 {
			t.Errorf("account %d sees another's events", who)
		}
	}
	e.must(alex, http.MethodGet, "/events/"+ev.ID, "", http.StatusOK, nil)
}

// The weekly event of the issue: it crosses the change of hour at the same
// local time, one occurrence changed on its own keeps its key across the
// change, and "all" keeps it unless the series moves.
func TestRepeatingAcrossTheChangeOfHour(t *testing.T) {
	e := newEnv(t)
	ev := e.create(alex, meeting)
	list := e.window(alex, "2026-10-20T00:00:00Z", "2026-11-03T00:00:00Z")
	if len(list) != 2 || *list[0].Occurrence != "2026-10-22T09:00" || list[0].StartAt != "2026-10-22T07:00:00.000Z" ||
		*list[1].Occurrence != "2026-10-29T09:00" || list[1].StartAt != "2026-10-29T08:00:00.000Z" ||
		list[1].Start.Time != "09:00" || list[1].End.Time != "10:00" {
		t.Fatalf("window = %+v", list)
	}
	// This one: the 29th, after the change, moved to 11:00 and renamed.
	var one eventJSON
	e.must(alex, http.MethodPatch, "/events/"+ev.ID+"?occurrence=2026-10-29T09:00",
		`{"title":"Point décalé","start":{"date":"2026-10-29","time":"11:00"},"end":{"date":"2026-10-29","time":"12:00"}}`,
		http.StatusOK, &one)
	if !one.Moved || one.StartAt != "2026-10-29T10:00:00.000Z" || one.Repeat != "weekly" {
		t.Fatalf("this one = %+v", one)
	}
	// This one deleted: the 5 November.
	e.must(alex, http.MethodDelete, "/events/"+ev.ID+"?occurrence=2026-11-05T09:00", "", http.StatusNoContent, nil)
	e.must(alex, http.MethodGet, "/events/"+ev.ID+"?occurrence=2026-11-05T09:00", "", http.StatusNotFound, nil)
	e.must(alex, http.MethodPatch, "/events/"+ev.ID+"?occurrence=2026-11-05T09:00", `{"title":"x"}`, http.StatusNotFound, nil)
	titles := func() []string {
		var out []string
		for _, o := range e.window(alex, "2026-10-20T00:00:00Z", "2026-11-14T00:00:00Z") {
			out = append(out, o.Start.Date+" "+o.Start.Time+" "+o.Title)
		}
		return out
	}
	want := []string{"2026-10-22 09:00 Point d'équipe", "2026-10-29 11:00 Point décalé", "2026-11-12 09:00 Point d'équipe"}
	if got := titles(); !slices.Equal(got, want) {
		t.Fatalf("after this one = %v", got)
	}
	// Not an occurrence: 404, and no repeat for one occurrence.
	for _, key := range []string{"2026-10-30T09:00", "2026-10-29T08:00", "nope"} {
		e.must(alex, http.MethodPatch, "/events/"+ev.ID+"?occurrence="+key, `{"title":"x"}`, http.StatusNotFound, nil)
	}
	if rec := e.do(alex, http.MethodPatch, "/events/"+ev.ID+"?occurrence=2026-10-22T09:00", `{"repeat":"daily"}`); rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("a repeat for one = %d", rec.Code)
	}
	// All, a new title: the changed occurrences stay.
	e.must(alex, http.MethodPatch, "/events/"+ev.ID, `{"title":"Point hebdo"}`, http.StatusOK, nil)
	want = []string{"2026-10-22 09:00 Point hebdo", "2026-10-29 11:00 Point décalé", "2026-11-12 09:00 Point hebdo"}
	if got := titles(); !slices.Equal(got, want) {
		t.Fatalf("after all = %v", got)
	}
	// All, a new time: the series starts again, the exceptions go.
	e.must(alex, http.MethodPatch, "/events/"+ev.ID, `{"start":{"date":"2026-10-15","time":"08:30"},"end":{"date":"2026-10-15","time":"09:30"}}`, http.StatusOK, nil)
	if got := titles(); len(got) != 4 || got[1] != "2026-10-29 08:30 Point hebdo" || got[2] != "2026-11-05 08:30 Point hebdo" {
		t.Fatalf("after a new time = %v", got)
	}
	if n := e.countRows(`SELECT count(*) FROM a_calendar_exceptions`); n != 0 {
		t.Fatalf("%d exceptions left", n)
	}
	// Deleting the event deletes its exceptions.
	e.must(alex, http.MethodDelete, "/events/"+ev.ID+"?occurrence=2026-10-22T08:30", "", http.StatusNoContent, nil)
	e.must(alex, http.MethodDelete, "/events/"+ev.ID, "", http.StatusNoContent, nil)
	if n := e.countRows(`SELECT count(*) FROM a_calendar_exceptions`); n != 0 {
		t.Fatalf("%d exceptions left after the event", n)
	}
}

// Links both ways: the event lists its files, the file's details panel lists
// the viewer's own events only, even when others may read the file.
func TestLinks(t *testing.T) {
	e := newEnv(t)
	mine := e.create(alex, meeting)
	theirs := e.create(camille, meeting)
	e.must(alex, http.MethodPut, "/events/"+mine.ID+"/links/doc", "", http.StatusNoContent, nil)
	e.must(camille, http.MethodPut, "/events/"+theirs.ID+"/links/doc", "", http.StatusNoContent, nil)
	e.must(camille, http.MethodPut, "/events/"+theirs.ID+"/links/secret", "", http.StatusNotFound, nil)
	var links struct {
		Links []linkJSON `json:"links"`
	}
	e.must(alex, http.MethodGet, "/events/"+mine.ID+"/links", "", http.StatusOK, &links)
	if len(links.Links) != 1 || *links.Links[0].Name != "plan.txt" {
		t.Fatalf("links = %+v", links)
	}
	var linked struct {
		Events []eventJSON `json:"events"`
	}
	e.must(alex, http.MethodGet, "/events?node=doc", "", http.StatusOK, &linked)
	if len(linked.Events) != 1 || linked.Events[0].ID != mine.ID {
		t.Fatalf("events of the file = %+v", linked)
	}
	objs, err := e.a.LinkedObjects(t.Context(), alex, []string{mine.ID, theirs.ID})
	if err != nil || len(objs) != 1 || objs[mine.ID].Title != "Point d'équipe" || objs[mine.ID].Detail != "2026-10-15 09:00" ||
		objs[mine.ID].Path != "/a/calendar/"+mine.ID {
		t.Fatalf("LinkedObjects = %+v, %v", objs, err)
	}
	e.must(alex, http.MethodDelete, "/events/"+mine.ID+"/links/"+itoa(links.Links[0].LinkID), "", http.StatusNoContent, nil)
	e.must(alex, http.MethodGet, "/events?node=doc", "", http.StatusOK, &linked)
	if len(linked.Events) != 0 {
		t.Fatal("the link is still there")
	}
}

func TestSearchOwnEventsOnly(t *testing.T) {
	e := newEnv(t)
	e.create(alex, meeting)
	e.create(camille, `{"title":"Point budget","start":{"date":"2026-11-24","time":"14:30"},
		"end":{"date":"2026-11-24","time":"15:00"},"tz":"UTC","description":"équipe"}`)
	res, err := e.a.Search(t.Context(), alex, "equipe", 10)
	if err != nil || len(res) != 1 || res[0].Title != "Point d'équipe" {
		t.Fatalf("Search = %+v, %v", res, err)
	}
	var out struct {
		Events []eventJSON `json:"events"`
	}
	e.must(alex, http.MethodGet, "/search?q=sal", "", http.StatusOK, &out)
	if len(out.Events) != 1 {
		t.Fatalf("by place = %+v", out)
	}
	e.must(camille, http.MethodGet, "/search?q=point%20%22", "", http.StatusOK, &out)
	if len(out.Events) != 1 || out.Events[0].Title != "Point budget" {
		t.Fatalf("camille = %+v", out)
	}
}

func TestStoppedAndSignedOut(t *testing.T) {
	e := newEnv(t)
	if rec := e.do(0, http.MethodGet, "/occurrences", ""); rec.Code != http.StatusUnauthorized {
		t.Fatalf("signed out = %d", rec.Code)
	}
	_ = e.a.Stop(t.Context())
	if rec := e.do(alex, http.MethodGet, "/occurrences", ""); rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("stopped = %d", rec.Code)
	}
}

func itoa(n int64) string { return strconv.FormatInt(n, 10) }
