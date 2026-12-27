package reminders

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/quelquun667/orrby/internal/addon"
	"github.com/quelquun667/orrby/internal/addonshare"
)

// apiReminder is a reminder as the API returns it.
type apiReminder struct {
	ID      string  `json:"id"`
	Title   string  `json:"title"`
	Note    *string `json:"note"`
	Excerpt *string `json:"excerpt"`
	Due     *struct {
		Date string `json:"date"`
		Time string `json:"time"`
		TZ   string `json:"tz"`
	} `json:"due"`
	DueAt  *string `json:"dueAt"`
	Repeat string  `json:"repeat"`
	Done   bool    `json:"done"`
	DoneAt *string `json:"doneAt"`
}

type apiList struct {
	Reminders []apiReminder `json:"reminders"`
	More      bool          `json:"more"`
}

// create makes a reminder as who and returns it.
func (e *env) create(who addon.UserID, body string) apiReminder {
	e.t.Helper()
	var r apiReminder
	e.must(who, http.MethodPost, "/reminders", body, http.StatusCreated, &r)
	return r
}

func (e *env) list(who addon.UserID, query string) []string {
	e.t.Helper()
	var l apiList
	e.must(who, http.MethodGet, "/reminders"+query, "", http.StatusOK, &l)
	out := make([]string, len(l.Reminders))
	for i, r := range l.Reminders {
		out[i] = r.Title
	}
	return out
}

func (e *env) errorCode(who addon.UserID, method, target, body string, want int) string {
	e.t.Helper()
	var out struct {
		Error struct {
			Code   string            `json:"code"`
			Fields map[string]string `json:"fields"`
		} `json:"error"`
	}
	e.must(who, method, target, body, want, &out)
	if len(out.Error.Fields) > 0 {
		var parts []string
		for k, v := range out.Error.Fields {
			parts = append(parts, k+"="+v)
		}
		slices.Sort(parts)
		return strings.Join(parts, ",")
	}
	return out.Error.Code
}

// due is the JSON of a due date in Paris.
func due(date, clock string) string {
	return `{"date":"` + date + `","time":"` + clock + `","tz":"Europe/Paris"}`
}

func TestManifestIsValid(t *testing.T) {
	a := New()
	if err := addon.Validate(a.Manifest(), a.Migrations()); err != nil {
		t.Fatal(err)
	}
}

// Erasing drops the tables of the manifest: they are exactly what the
// migrations leave, shadow tables of the search index included, and
// nothing else is named a_reminders_.
func TestTablesAreExactlyTheManifest(t *testing.T) {
	db := open(t)
	m := New().Manifest()
	rows, err := db.QueryContext(t.Context(), `SELECT name FROM sqlite_master WHERE type = 'table' AND name LIKE 'a\_reminders\_%' ESCAPE '\'`)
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
	// 1.9.0: a_reminders_lists, a_reminders_removed, a_reminders_views (M1);
	// 1.14.0: a_reminders_utc_reread_done (#135).
	if len(m.Tables) != 9 {
		t.Errorf("manifest lists %d tables", len(m.Tables))
	}
}

func TestImpactCountsReminders(t *testing.T) {
	e := newEnv(t)
	e.create(alex, `{"title":"un"}`)
	e.create(camille, `{"title":"deux"}`)
	counts, err := impact(t.Context(), e.db)
	if err != nil || len(counts) != 1 || counts[0].N != 2 || counts[0].Key != "addon_reminders_impact_reminders" {
		t.Fatalf("impact = %v, %v", counts, err)
	}
}

func TestCreateGetUpdateDelete(t *testing.T) {
	e := newEnv(t)
	r := e.create(alex, `{"title":"  Appeler le garage  ","note":"pneus","due":`+due("2026-11-20", "09:00")+`,"repeat":"none"}`)
	if r.Title != "Appeler le garage" || *r.Note != "pneus" || r.Due == nil || r.Due.Date != "2026-11-20" ||
		r.Due.TZ != "Europe/Paris" || *r.DueAt != "2026-11-20T08:00:00.000Z" || r.Repeat != "none" || r.Done {
		t.Fatalf("created %+v", r)
	}
	var got apiReminder
	e.must(alex, http.MethodGet, "/reminders/"+r.ID, "", http.StatusOK, &got)
	if got.Title != r.Title || *got.DueAt != *r.DueAt {
		t.Errorf("read %+v", got)
	}
	e.must(alex, http.MethodPatch, "/reminders/"+r.ID, `{"title":"Garage","due":null}`, http.StatusOK, &got)
	if got.Title != "Garage" || got.Due != nil || got.DueAt != nil || *got.Note != "pneus" {
		t.Errorf("updated %+v", got)
	}
	e.must(alex, http.MethodDelete, "/reminders/"+r.ID, "", http.StatusNoContent, nil)
	e.must(alex, http.MethodGet, "/reminders/"+r.ID, "", http.StatusNotFound, nil)
	if n := e.countRows(`SELECT count(*) FROM a_reminders_search WHERE a_reminders_search MATCH 'garage'`); n != 0 {
		t.Errorf("search index keeps %d rows", n)
	}
}

func TestValidation(t *testing.T) {
	e := newEnv(t)
	r := e.create(alex, `{"title":"ok"}`)
	cases := []struct {
		method, target, body string
		status               int
		want                 string
	}{
		{"POST", "/reminders", `{}`, 422, "title=required"},
		{"POST", "/reminders", `{"title":"   "}`, 422, "title=required"},
		{"POST", "/reminders", `{"title":"` + strings.Repeat("é", 301) + `"}`, 422, "title=too_long"},
		{"POST", "/reminders", `{"title":"a\u202eb"}`, 422, "title=invalid"},
		{"POST", "/reminders", `{"title":"a","note":"` + strings.Repeat("x", MaxNote+1) + `"}`, 422, "note=too_long"},
		{"POST", "/reminders", `{"title":"a","due":{"date":"2026-02-30","time":"09:00","tz":"Europe/Paris"}}`, 422, "due=invalid"},
		{"POST", "/reminders", `{"title":"a","due":{"date":"2026-02-03","time":"09:00","tz":"Local"}}`, 422, "tz=invalid"},
		{"POST", "/reminders", `{"title":"a","repeat":"hourly","due":` + due("2026-02-03", "09:00") + `}`, 422, "repeat=invalid"},
		{"POST", "/reminders", `{"title":"a","repeat":"daily"}`, 422, "repeat=needs_date"},
		{"PATCH", "/reminders/" + r.ID, `{"repeat":"weekly"}`, 422, "repeat=needs_date"},
		{"PATCH", "/reminders/" + r.ID, `{"title":""}`, 422, "title=required"},
		{"POST", "/reminders", `{"title":"a","pinned":true}`, 400, "bad_request"},
		{"POST", "/reminders", `{"title":"a"} {}`, 400, "bad_request"},
		{"POST", "/reminders", `{"title":"a","note":"` + strings.Repeat("\\u0001", maxRequest/6+10) + `"}`, 413, "reminders_body_too_large"},
		{"GET", "/reminders?list=later", ``, 400, "bad_request"},
		{"GET", "/reminders?list=today", ``, 400, "bad_request"},
		{"GET", "/reminders?sort=size", ``, 400, "bad_request"},
		{"GET", "/reminders?limit=501", ``, 400, "bad_request"},
		{"GET", "/summary?until=tomorrow", ``, 400, "bad_request"},
		{"GET", "/search?q=" + strings.Repeat("a", 201), ``, 400, "bad_request"},
		{"GET", "/reminders/abc", ``, 404, "not_found"},
		{"GET", "/nowhere", ``, 404, "not_found"},
	}
	for _, c := range cases {
		if got := e.errorCode(alex, c.method, c.target, c.body, c.status); got != c.want {
			t.Errorf("%s %s %.60s = %s, want %s", c.method, c.target, c.body, got, c.want)
		}
	}
	var got apiReminder
	e.must(alex, http.MethodGet, "/reminders/"+r.ID, "", http.StatusOK, &got)
	if got.Title != "ok" || got.Repeat != "none" {
		t.Errorf("a refused change changed the reminder: %+v", got)
	}
}

// A reminder is its author's alone: another member and an administrator
// get the 404 of a reminder that does not exist, on every route, and find
// nothing of it in a listing, a search, a count or a link.
func TestPrivateToItsAuthor(t *testing.T) {
	e := newEnv(t)
	r := e.create(alex, `{"title":"Anniversaire secret","due":`+due("2026-11-18", "09:00")+`}`)
	e.must(alex, http.MethodPut, "/reminders/"+r.ID+"/links/doc", "", http.StatusNoContent, nil)
	missing := strconv.FormatInt(maxReminderID, 10)
	for _, who := range []addon.UserID{camille, leo} {
		for _, id := range []string{r.ID, missing} {
			for _, c := range [][3]string{
				{"GET", "/reminders/" + id, ""},
				{"PATCH", "/reminders/" + id, `{"done":true}`},
				{"DELETE", "/reminders/" + id, ""},
				{"GET", "/reminders/" + id + "/links", ""},
				{"PUT", "/reminders/" + id + "/links/doc", ""},
				{"DELETE", "/reminders/" + id + "/links/1", ""},
			} {
				rec := e.do(who, c[0], c[1], c[2])
				if rec.Code != http.StatusNotFound || !strings.Contains(rec.Body.String(), `"not_found"`) {
					t.Errorf("%s %s as %d = %d %s", c[0], c[1], who, rec.Code, rec.Body)
				}
			}
		}
		if got := e.list(who, ""); len(got) != 0 {
			t.Errorf("list as %d = %v", who, got)
		}
		if got := e.list(who, "?node=doc"); len(got) != 0 {
			t.Errorf("list of the linked file as %d = %v", who, got)
		}
		var s summary
		e.must(who, http.MethodGet, "/summary", "", http.StatusOK, &s)
		if s != (summary{}) {
			t.Errorf("summary as %d = %+v", who, s)
		}
		if hits, err := e.a.Search(t.Context(), who, "anniversaire", 8); err != nil || len(hits) != 0 {
			t.Errorf("search as %d = %v, %v", who, hits, err)
		}
		if objs, err := e.a.LinkedObjects(t.Context(), who, []string{r.ID}); err != nil || len(objs) != 0 {
			t.Errorf("linked objects as %d = %v, %v", who, objs, err)
		}
	}
	var got apiReminder
	e.must(alex, http.MethodGet, "/reminders/"+r.ID, "", http.StatusOK, &got)
	if got.Done {
		t.Error("another account marked it done")
	}
}

func TestDoneOnceAndUndo(t *testing.T) {
	e := newEnv(t)
	r := e.create(alex, `{"title":"Payer","due":`+due("2026-11-17", "08:00")+`}`)
	var got apiReminder
	e.must(alex, http.MethodPatch, "/reminders/"+r.ID, `{"done":true}`, http.StatusOK, &got)
	if !got.Done || got.DoneAt == nil || *got.DoneAt != "2026-11-17T09:00:00.000Z" || got.Due.Date != "2026-11-17" {
		t.Fatalf("done %+v", got)
	}
	if l := e.list(alex, "?list=done"); !slices.Equal(l, []string{"Payer"}) {
		t.Errorf("done list = %v", l)
	}
	if l := e.list(alex, ""); len(l) != 0 {
		t.Errorf("todo list = %v", l)
	}
	e.must(alex, http.MethodPatch, "/reminders/"+r.ID, `{"done":false}`, http.StatusOK, &got)
	if got.Done || got.DoneAt != nil {
		t.Errorf("undone %+v", got)
	}
}

// A repeating reminder marked done comes back at its next time to come, on
// the same wall-clock time, and stays to do.
func TestDoneRepeatingComesBack(t *testing.T) {
	e := newEnv(t)
	e.h.Clock = time.Date(2026, 3, 28, 10, 0, 0, 0, time.UTC) // 11:00 in Paris, the day before the change
	r := e.create(alex, `{"title":"Médicament","due":`+due("2026-03-28", "09:00")+`,"repeat":"daily"}`)
	var got apiReminder
	e.must(alex, http.MethodPatch, "/reminders/"+r.ID, `{"done":true}`, http.StatusOK, &got)
	if got.Done || got.DoneAt != nil || got.Due.Date != "2026-03-29" || got.Due.Time != "09:00" ||
		*got.DueAt != "2026-03-29T07:00:00.000Z" || got.Repeat != "daily" {
		t.Fatalf("after done %+v", got)
	}
	// A monthly series of the 31st keeps its day after a short month.
	m := e.create(alex, `{"title":"Loyer","due":`+due("2026-03-31", "09:00")+`,"repeat":"monthly"}`)
	e.must(alex, http.MethodPatch, "/reminders/"+m.ID, `{"done":true}`, http.StatusOK, &got)
	if got.Due.Date != "2026-04-30" {
		t.Fatalf("monthly after done: %s", got.Due.Date)
	}
	e.h.Clock = time.Date(2026, 4, 30, 10, 0, 0, 0, time.UTC)
	e.must(alex, http.MethodPatch, "/reminders/"+m.ID, `{"done":true}`, http.StatusOK, &got)
	if got.Due.Date != "2026-05-31" {
		t.Fatalf("monthly back to the 31st: %s", got.Due.Date)
	}
	// Changing the date starts a new series from it.
	e.must(alex, http.MethodPatch, "/reminders/"+m.ID, `{"due":`+due("2026-06-15", "09:00")+`}`, http.StatusOK, &got)
	e.must(alex, http.MethodPatch, "/reminders/"+m.ID, `{"done":true}`, http.StatusOK, &got)
	if got.Due.Date != "2026-07-15" {
		t.Fatalf("new series: %s", got.Due.Date)
	}
}

func TestListsSortsAndSummary(t *testing.T) {
	e := newEnv(t) // now: 2026-11-17 9:00 UTC, 10:00 in Paris
	e.create(alex, `{"title":"B en retard","due":`+due("2026-11-16", "18:00")+`}`)
	e.tick()
	e.create(alex, `{"title":"A ce soir","due":`+due("2026-11-17", "20:00")+`}`)
	e.tick()
	e.create(alex, `{"title":"C demain","due":`+due("2026-11-18", "09:00")+`}`)
	e.tick()
	e.create(alex, `{"title":"D sans date"}`)
	e.tick()
	done := e.create(alex, `{"title":"E fait","due":`+due("2026-11-10", "09:00")+`}`)
	e.must(alex, http.MethodPatch, "/reminders/"+done.ID, `{"done":true}`, http.StatusOK, nil)
	e.create(camille, `{"title":"Z autre compte","due":`+due("2026-11-16", "09:00")+`}`)
	until := "&until=" + "2026-11-17T23:00:00Z" // midnight in Paris
	cases := map[string][]string{
		"":                       {"B en retard", "A ce soir", "C demain", "D sans date"},
		"?list=today" + until:    {"B en retard", "A ce soir"},
		"?list=scheduled":        {"B en retard", "A ce soir", "C demain"},
		"?list=done":             {"E fait"},
		"?sort=title":            {"A ce soir", "B en retard", "C demain", "D sans date"},
		"?sort=title&order=desc": {"D sans date", "C demain", "B en retard", "A ce soir"},
		"?sort=created":          {"D sans date", "C demain", "A ce soir", "B en retard"},
		"?sort=due&order=desc":   {"C demain", "A ce soir", "B en retard", "D sans date"},
	}
	for q, want := range cases {
		if got := e.list(alex, q); !slices.Equal(got, want) {
			t.Errorf("list %q = %v, want %v", q, got, want)
		}
	}
	var l apiList
	e.must(alex, http.MethodGet, "/reminders?limit=2", "", http.StatusOK, &l)
	if len(l.Reminders) != 2 || !l.More || l.Reminders[0].Excerpt == nil || l.Reminders[0].Note != nil {
		t.Errorf("limited list = %+v", l)
	}
	var s summary
	e.must(alex, http.MethodGet, "/summary?until=2026-11-17T23:00:00Z", "", http.StatusOK, &s)
	if s != (summary{Overdue: 1, Today: 2, Todo: 4, Scheduled: 3, Done: 1}) {
		t.Errorf("summary = %+v", s)
	}
	// Later in the evening the one of tonight is overdue too.
	e.h.Clock = time.Date(2026, 11, 17, 19, 30, 0, 0, time.UTC)
	e.must(alex, http.MethodGet, "/summary", "", http.StatusOK, &s)
	if s.Overdue != 2 || s.Today != 2 {
		t.Errorf("summary in the evening = %+v", s)
	}
}

func TestSearch(t *testing.T) {
	e := newEnv(t)
	r := e.create(alex, `{"title":"Réserver l'hôtel","note":"à Étretat, pièce avec vue"}`)
	done := e.create(alex, `{"title":"Hôtel de Lyon"}`)
	e.must(alex, http.MethodPatch, "/reminders/"+done.ID, `{"done":true}`, http.StatusOK, nil)
	e.create(alex, `{"title":"Autre chose"}`)
	hits, err := e.a.Search(t.Context(), alex, "hotel", 8)
	if err != nil || len(hits) != 2 || hits[0].ObjectID != r.ID || hits[0].Path != "/a/reminders/"+r.ID {
		t.Fatalf("search = %+v, %v", hits, err)
	}
	var l apiList
	e.must(alex, http.MethodGet, "/search?q=etre", "", http.StatusOK, &l)
	if len(l.Reminders) != 1 || l.Reminders[0].ID != r.ID || !strings.Contains(*l.Reminders[0].Excerpt, "Étretat") {
		t.Errorf("search route = %+v", l)
	}
	for _, q := range []string{`"`, `*`, `NEAR(`, `hotel OR`, ``, `-`} {
		if _, err := e.a.Search(t.Context(), alex, q, 8); err != nil {
			t.Errorf("Search(%q): %v", q, err)
		}
	}
	e.must(alex, http.MethodPatch, "/reminders/"+r.ID, `{"title":"Réserver le train"}`, http.StatusOK, nil)
	if hits, _ := e.a.Search(t.Context(), alex, "train", 8); len(hits) != 1 {
		t.Errorf("search after rename = %v", hits)
	}
}

func TestLinks(t *testing.T) {
	e := newEnv(t)
	r := e.create(alex, `{"title":"Relire le plan","due":`+due("2026-11-20", "14:00")+`}`)
	e.must(alex, http.MethodPut, "/reminders/"+r.ID+"/links/doc", "", http.StatusNoContent, nil)
	e.must(alex, http.MethodPut, "/reminders/"+r.ID+"/links/nowhere", "", http.StatusNotFound, nil)
	var links struct {
		Links []struct {
			LinkID int64   `json:"linkId"`
			State  string  `json:"state"`
			Name   *string `json:"name"`
		} `json:"links"`
	}
	e.must(alex, http.MethodGet, "/reminders/"+r.ID+"/links", "", http.StatusOK, &links)
	if len(links.Links) != 1 || links.Links[0].State != "live" || *links.Links[0].Name != "plan.txt" {
		t.Fatalf("links = %+v", links)
	}
	if got := e.list(alex, "?node=doc"); !slices.Equal(got, []string{"Relire le plan"}) {
		t.Errorf("linked to doc = %v", got)
	}
	objs, err := e.a.LinkedObjects(t.Context(), alex, []string{r.ID, "nope", "42"})
	if err != nil || len(objs) != 1 || objs[r.ID].Title != "Relire le plan" || objs[r.ID].Detail != "2026-11-20 14:00" ||
		!objs[r.ID].Mine || objs[r.ID].Path != "/a/reminders/"+r.ID {
		t.Errorf("linked objects = %+v, %v", objs, err)
	}
	// Camille may not link her reminder to a file she may not read.
	c := e.create(camille, `{"title":"le sien"}`)
	e.must(camille, http.MethodPut, "/reminders/"+c.ID+"/links/secret", "", http.StatusNotFound, nil)
	// A link id of another reminder is left alone.
	other := e.create(alex, `{"title":"autre"}`)
	e.must(alex, http.MethodDelete, "/reminders/"+other.ID+"/links/"+strconv.FormatInt(links.Links[0].LinkID, 10), "", http.StatusNoContent, nil)
	e.must(alex, http.MethodGet, "/reminders/"+r.ID+"/links", "", http.StatusOK, &links)
	if len(links.Links) != 1 {
		t.Fatal("unlinking through another reminder took the link")
	}
	e.must(alex, http.MethodDelete, "/reminders/"+r.ID+"/links/"+strconv.FormatInt(links.Links[0].LinkID, 10), "", http.StatusNoContent, nil)
	e.must(alex, http.MethodGet, "/reminders/"+r.ID+"/links", "", http.StatusOK, &links)
	if len(links.Links) != 0 {
		t.Fatalf("links after unlink = %+v", links)
	}
	// Deleting a reminder deletes its links.
	e.must(alex, http.MethodPut, "/reminders/"+r.ID+"/links/dir", "", http.StatusNoContent, nil)
	e.must(alex, http.MethodDelete, "/reminders/"+r.ID, "", http.StatusNoContent, nil)
	if ids, _ := e.h.Links().OfNode(t.Context(), alex, "dir"); len(ids) != 0 {
		t.Errorf("links left after delete: %v", ids)
	}
}

// seed adds n reminders of one owner, each with a recorded text size.
func (e *env) seed(owner addon.UserID, n int, bytes int64) {
	e.t.Helper()
	if _, err := e.db.ExecContext(e.t.Context(), `WITH RECURSIVE seq(i) AS (SELECT 1 UNION ALL SELECT i + 1 FROM seq WHERE i < ?)
		INSERT INTO a_reminders_reminders (id, owner_id, title, title_key, text_bytes, created_at, updated_at, list_id)
		SELECT 1000000 + i + ?, ?, 'x', 'x', ?, 0, 0, ? FROM seq`, n, int64(owner)*100000000, int64(owner), bytes,
		legacyID(e.t, e.db, owner)); err != nil {
		e.t.Fatal(err)
	}
}

func TestCountCeiling(t *testing.T) {
	e := newEnv(t)
	e.seed(alex, MaxRemindersPerAccount-1, 0)
	last := e.create(alex, `{"title":"le dernier"}`)
	if code := e.errorCode(alex, "POST", "/reminders", `{"title":"de trop"}`, http.StatusConflict); code != "reminders_too_many" {
		t.Errorf("code = %q", code)
	}
	e.create(camille, `{"title":"une autre personne"}`)
	// Ticking off and changing the date still work at the ceiling.
	e.must(alex, http.MethodPatch, "/reminders/"+last.ID, `{"done":true,"due":`+due("2026-12-01", "09:00")+`}`, http.StatusOK, nil)
	e.must(alex, http.MethodDelete, "/reminders/"+last.ID, "", http.StatusNoContent, nil)
	e.create(alex, `{"title":"de nouveau de la place"}`)
}

func TestTextCeiling(t *testing.T) {
	e := newEnv(t)
	small := e.create(alex, `{"title":"abc"}`)
	e.seed(alex, 1, MaxBytesPerAccount-3-10)
	// 3 + (32 MiB - 13) + 10 = the ceiling, to the byte.
	e.create(alex, `{"title":"0123456789"}`)
	if code := e.errorCode(alex, "POST", "/reminders", `{"title":"y"}`, http.StatusConflict); code != "reminders_too_much_text" {
		t.Errorf("create over the ceiling: %q", code)
	}
	if code := e.errorCode(alex, "PATCH", "/reminders/"+small.ID, `{"note":"d"}`, http.StatusConflict); code != "reminders_too_much_text" {
		t.Errorf("grow over the ceiling: %q", code)
	}
	var got apiReminder
	e.must(alex, http.MethodGet, "/reminders/"+small.ID, "", http.StatusOK, &got)
	if *got.Note != "" {
		t.Errorf("note after the refusal = %q", *got.Note)
	}
	e.must(alex, http.MethodPatch, "/reminders/"+small.ID, `{"title":"xyz","done":true}`, http.StatusOK, nil)
	e.must(alex, http.MethodPatch, "/reminders/"+small.ID, `{"title":"x"}`, http.StatusOK, nil)
	e.must(alex, http.MethodPatch, "/reminders/"+small.ID, `{"note":"yz"}`, http.StatusOK, nil)
	e.must(alex, http.MethodPatch, "/reminders/"+small.ID, `{"note":"yzw"}`, http.StatusConflict, nil)
}

// A link is a new row: it asks the disk first, like any write that grows the data.
func TestLinkOnFullDisk(t *testing.T) {
	e := newEnv(t)
	r := e.create(alex, `{"title":"Relire le plan"}`)
	room := int64(100)
	e.h.FreeRoom = &room
	if code := e.errorCode(alex, "PUT", "/reminders/"+r.ID+"/links/doc", "", http.StatusInsufficientStorage); code != "reminders_disk_full" {
		t.Errorf("link on a full disk: %q", code)
	}
}

// Every write that makes the data grow asks the disk first; one that does
// not grow it works on a full disk.
func TestDiskAlmostFull(t *testing.T) {
	e := newEnv(t)
	r := e.create(alex, `{"title":"court","note":"un deux trois"}`)
	room := int64(100)
	e.h.FreeRoom = &room
	if code := e.errorCode(alex, "POST", "/reminders", `{"title":"nouveau"}`, http.StatusInsufficientStorage); code != "reminders_disk_full" {
		t.Errorf("create on a full disk: %q", code)
	}
	if code := e.errorCode(alex, "PATCH", "/reminders/"+r.ID, `{"note":"`+strings.Repeat("x", 200)+`"}`, http.StatusInsufficientStorage); code != "reminders_disk_full" {
		t.Errorf("grow on a full disk: %q", code)
	}
	e.must(alex, http.MethodPatch, "/reminders/"+r.ID, `{"note":"un","done":true,"due":`+due("2026-12-01", "09:00")+`}`, http.StatusOK, nil)
	if n := e.countRows(`SELECT count(*) FROM a_reminders_reminders`); n != 1 {
		t.Errorf("%d reminders after a refused creation", n)
	}
}

func TestStoppedAndSignedOut(t *testing.T) {
	e := newEnv(t)
	if code := e.errorCode(0, "GET", "/reminders", "", http.StatusUnauthorized); code != "unauthenticated" {
		t.Errorf("signed out: %q", code)
	}
	_ = e.a.Stop(context.Background())
	if code := e.errorCode(alex, "GET", "/reminders", "", http.StatusServiceUnavailable); code != "addon_in_error" {
		t.Errorf("stopped: %q", code)
	}
	if _, err := e.a.Search(t.Context(), alex, "x", 8); err == nil {
		t.Error("search on a stopped addon")
	}
}

// TestPermit: the level of a list decides every action (1.9.0, S1 to S3):
// below Read, the answer of a reminder that does not exist; a write at
// Read, reminders_read_only; what only the owner does, reminders_not_owner.
func TestPermit(t *testing.T) {
	all := []addonshare.Action{addonshare.View, addonshare.Write, addonshare.Arrange, addonshare.Manage,
		addonshare.Share, addonshare.Link, addonshare.Export}
	for _, a := range all {
		if err := permit(addonshare.None, a); !errors.Is(err, errNotFound) {
			t.Errorf("None, %d = %v", a, err)
		}
		if err := permit(addonshare.Owner, a); err != nil {
			t.Errorf("Owner, %d = %v", a, err)
		}
	}
	if permit(addonshare.Read, addonshare.View) != nil || !errors.Is(permit(addonshare.Read, addonshare.Write), errReadOnly) ||
		permit(addonshare.Edit, addonshare.Write) != nil || !errors.Is(permit(addonshare.Edit, addonshare.Link), errNotOwner) ||
		!errors.Is(permit(addonshare.Edit, addonshare.Manage), errNotOwner) {
		t.Error("permit at Read or Edit is wrong")
	}
}
