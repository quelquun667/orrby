package reminders

import (
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"testing"

	"github.com/quelquun667/orrby/internal/addon"
	"github.com/quelquun667/orrby/internal/addon/addontest"
	"github.com/quelquun667/orrby/internal/addonshare"
)

// legacyList is who's default list, made when they have none.
func legacyList(t *testing.T, db *sql.DB, who addon.UserID) list {
	t.Helper()
	l, err := ensureDefault(t.Context(), db, who)
	if err != nil {
		t.Fatal(err)
	}
	return l
}

func legacyID(t *testing.T, db *sql.DB, who addon.UserID) int64 { return legacyList(t, db, who).id }

// listInfo is the JSON of a list (ReminderListInfo).
type listInfo struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Legacy bool   `json:"legacy"`
	Colour string `json:"colour"`
	Level  string `json:"level"`
	Owner  *struct {
		ID   int64  `json:"id"`
		Name string `json:"name"`
	} `json:"owner"`
	Hidden   bool    `json:"hidden"`
	MyColour *string `json:"myColour"`
	Ordering int     `json:"ordering"`
	Shared   int     `json:"shared"`
}

// remJSON is the part of a reminder's JSON these tests read.
type remJSON struct {
	ID     string `json:"id"`
	Title  string `json:"title"`
	ListID string `json:"listId"`
	Level  string `json:"level"`
}

func (e *env) lists(who addon.UserID) []listInfo {
	e.t.Helper()
	var out struct {
		Lists []listInfo `json:"lists"`
	}
	e.must(who, http.MethodGet, "/lists", "", http.StatusOK, &out)
	return out.Lists
}

func (e *env) newList(who addon.UserID, name string) listInfo {
	e.t.Helper()
	var l listInfo
	e.must(who, http.MethodPost, "/lists", `{"name":"`+name+`"}`, http.StatusCreated, &l)
	return l
}

// legacyInfo is who's legacy list as GET /lists gives it.
func (e *env) legacyInfo(who addon.UserID) listInfo {
	e.t.Helper()
	for _, l := range e.lists(who) {
		if l.Legacy && l.Level == "owner" {
			return l
		}
	}
	e.t.Fatalf("no legacy list for %d", who)
	return listInfo{}
}

// share replaces the entries of the list lid, owned by owner, in the fake
// core.
func (e *env) share(lid string, owner addon.UserID, entries ...addonshare.Entry) {
	if e.h.SharesRows == nil {
		e.h.SharesRows = map[string]addontest.ShareRow{}
	}
	e.h.SharesRows[lid] = addontest.ShareRow{Owner: owner, Entries: addonshare.Normalize(entries)}
}

func user(id addon.UserID, l addonshare.Level) addonshare.Entry {
	return addonshare.Entry{Kind: addonshare.KindUser, ID: int64(id), Level: l}
}

// add creates a reminder in the list lid as who.
func (e *env) add(who addon.UserID, lid, title string) remJSON {
	e.t.Helper()
	var r remJSON
	e.must(who, http.MethodPost, "/reminders", `{"title":"`+title+`","listId":"`+lid+`"}`, http.StatusCreated, &r)
	return r
}

// code is the error code of an answer.
func code(body string) string {
	var out struct {
		Error struct {
			Code string `json:"code"`
		} `json:"error"`
	}
	_ = json.Unmarshal([]byte(body), &out)
	return out.Error.Code
}

// expect checks the status and the error code of a request.
func (e *env) expect(who addon.UserID, method, target, body string, status int, want string) {
	e.t.Helper()
	rec := e.do(who, method, target, body)
	if got := code(rec.Body.String()); rec.Code != status || got != want {
		e.t.Errorf("%s %s as %d = %d %s, want %d %s", method, target, who, rec.Code, rec.Body, status, want)
	}
}

// TestListLevels: a list and its reminders answer each person at the level
// the core gives (S1 to S3): nothing is 404 as for an id that does not
// exist, Read reads, Edit writes, the owner alone manages, shares and links.
func TestListLevels(t *testing.T) {
	e := newEnv(t)
	work := e.newList(alex, "Travail")
	r := e.add(alex, work.ID, "Rapport")
	unknown := e.do(camille, http.MethodGet, "/reminders/123", "")
	none := e.do(camille, http.MethodGet, "/reminders/"+r.ID, "")
	if none.Code != http.StatusNotFound || none.Body.String() != unknown.Body.String() {
		t.Fatalf("None = %d %s, want the answer of an unknown id %s", none.Code, none.Body, unknown.Body)
	}
	e.expect(camille, http.MethodPost, "/reminders", `{"title":"x","listId":"`+work.ID+`"}`, http.StatusNotFound, "not_found")
	e.expect(camille, http.MethodPatch, "/lists/"+work.ID, `{"name":"y"}`, http.StatusNotFound, "not_found")

	e.share(work.ID, alex, user(camille, addonshare.Read))
	var got remJSON
	e.must(camille, http.MethodGet, "/reminders/"+r.ID, "", http.StatusOK, &got)
	if got.Level != "read" || got.ListID != work.ID {
		t.Errorf("read: %+v", got)
	}
	e.expect(camille, http.MethodPatch, "/reminders/"+r.ID, `{"done":true}`, http.StatusForbidden, "reminders_read_only")
	e.expect(camille, http.MethodDelete, "/reminders/"+r.ID, "", http.StatusForbidden, "reminders_read_only")
	e.expect(camille, http.MethodPost, "/reminders", `{"title":"x","listId":"`+work.ID+`"}`, http.StatusForbidden, "reminders_read_only")
	e.expect(camille, http.MethodGet, "/reminders/"+r.ID+"/links", "", http.StatusOK, "")

	e.share(work.ID, alex, user(camille, addonshare.Edit))
	e.must(camille, http.MethodPatch, "/reminders/"+r.ID, `{"done":true}`, http.StatusOK, &got)
	if got.Level != "edit" {
		t.Errorf("edit: %+v", got)
	}
	e.add(camille, work.ID, "Relire")
	e.expect(camille, http.MethodPut, "/reminders/"+r.ID+"/links/doc", "", http.StatusForbidden, "reminders_not_owner")
	e.expect(camille, http.MethodDelete, "/reminders/"+r.ID+"/links/1", "", http.StatusForbidden, "reminders_not_owner")
	for _, c := range []struct{ method, path, body string }{
		{http.MethodPatch, "/lists/" + work.ID, `{"name":"y"}`},
		{http.MethodDelete, "/lists/" + work.ID, ""},
		{http.MethodGet, "/lists/" + work.ID + "/shares", ""},
		{http.MethodPut, "/lists/" + work.ID + "/shares", `{"entries":[]}`},
		{http.MethodGet, "/lists/" + work.ID + "/export", ""},
	} {
		e.expect(camille, c.method, c.path, c.body, http.StatusForbidden, "reminders_not_owner")
	}
	e.must(alex, http.MethodPut, "/reminders/"+r.ID+"/links/doc", "", http.StatusNoContent, nil)
	e.must(camille, http.MethodDelete, "/reminders/"+r.ID, "", http.StatusNoContent, nil)

	// A legacy list (the one of before 1.9.0) answers alike.
	old := e.legacyInfo(alex)
	r2 := e.add(alex, old.ID, "Ancien")
	e.expect(camille, http.MethodGet, "/reminders/"+r2.ID, "", http.StatusNotFound, "not_found")
	e.share(old.ID, alex, user(camille, addonshare.Read))
	e.must(camille, http.MethodGet, "/reminders/"+r2.ID, "", http.StatusOK, &got)
	e.expect(camille, http.MethodPatch, "/reminders/"+r2.ID, `{"title":"z"}`, http.StatusForbidden, "reminders_read_only")
	e.expect(camille, http.MethodPatch, "/lists/"+old.ID, `{"name":"y"}`, http.StatusForbidden, "reminders_not_owner")
	// Closed to camille (#78): nothing of it, shared or not.
	e.h.Closed = map[addon.UserID]bool{camille: true}
	e.expect(camille, http.MethodGet, "/reminders/"+r2.ID, "", http.StatusNotFound, "not_found")
}

// TestOwnerPays: a reminder written in someone else's list is its owner's
// (S5): owner_id is the list's owner, and the owner's ceilings answer, with
// the owner's name.
func TestOwnerPays(t *testing.T) {
	e := newEnv(t)
	work := e.newList(alex, "Travail")
	e.share(work.ID, alex, user(camille, addonshare.Edit))
	r := e.add(camille, work.ID, "Courses")
	if n := e.countRows(`SELECT count(*) FROM a_reminders_reminders WHERE id = ? AND owner_id = ?`, r.ID, int64(alex)); n != 1 {
		t.Errorf("owner_id is not the list's owner")
	}
	e.seed(alex, MaxRemindersPerAccount-1, 0)
	rec := e.do(camille, http.MethodPost, "/reminders", `{"title":"x","listId":"`+work.ID+`"}`)
	if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), `"reminders_too_many"`) ||
		!strings.Contains(rec.Body.String(), `"details":{"owner":"alex"}`) {
		t.Errorf("past the owner's ceiling = %d %s", rec.Code, rec.Body)
	}
	e.add(camille, e.legacyInfo(camille).ID, "Les miens")
	e.expect(alex, http.MethodPost, "/reminders", `{"title":"x"}`, http.StatusConflict, "reminders_too_many")
}

// TestListsShown: the listing reads the lists shown, a hidden one only by
// its id; the lists and the lists shown have their ceilings.
func TestListsShown(t *testing.T) {
	e := newEnv(t)
	old := e.legacyInfo(alex)
	work := e.newList(alex, "Travail")
	e.add(alex, old.ID, "A")
	e.add(alex, work.ID, "B")
	theirs := e.newList(camille, "Club")
	e.add(camille, theirs.ID, "C")
	e.share(theirs.ID, camille, user(alex, addonshare.Read))
	titles := func(target string) string {
		var out struct {
			Reminders []remJSON `json:"reminders"`
		}
		e.must(alex, http.MethodGet, target, "", http.StatusOK, &out)
		var s []string
		for _, r := range out.Reminders {
			s = append(s, r.Title+":"+r.Level)
		}
		return strings.Join(s, ",")
	}
	if got := titles("/reminders?sort=title"); got != "A:owner,B:owner,C:read" {
		t.Errorf("shown = %q", got)
	}
	e.must(alex, http.MethodPut, "/lists/"+work.ID+"/view", `{"hidden":true}`, http.StatusOK, nil)
	e.must(alex, http.MethodPut, "/lists/"+theirs.ID+"/view", `{"hidden":true,"colour":"red"}`, http.StatusOK, nil)
	if got := titles("/reminders?sort=title"); got != "A:owner" {
		t.Errorf("hidden ones listed: %q", got)
	}
	if got := titles("/reminders?listId=" + theirs.ID); got != "C:read" {
		t.Errorf("one hidden list by its id = %q", got)
	}
	e.expect(alex, http.MethodGet, "/reminders?listId=123", "", http.StatusNotFound, "not_found")
	e.expect(leo, http.MethodGet, "/reminders?listId="+theirs.ID, "", http.StatusNotFound, "not_found")
	var mine []listInfo
	for _, l := range e.lists(alex) {
		if l.ID == theirs.ID {
			if !l.Hidden || l.MyColour == nil || *l.MyColour != "red" || l.Owner == nil || l.Owner.Name != "camille" || l.Level != "read" {
				t.Errorf("the shared list = %+v", l)
			}
			continue
		}
		mine = append(mine, l)
	}
	if len(mine) != 2 || !mine[0].Legacy {
		t.Errorf("own lists = %+v", mine)
	}
	for i := 2; i < MaxListsPerAccount; i++ {
		e.newList(alex, "L"+strconv.Itoa(i))
	}
	e.expect(alex, http.MethodPost, "/lists", `{"name":"de trop"}`, http.StatusConflict, "reminders_too_many_lists")
	// 49 own shown and one shared: the hidden one stays hidden.
	e.must(alex, http.MethodPut, "/lists/"+theirs.ID+"/view", `{"hidden":false}`, http.StatusOK, nil)
	e.expect(alex, http.MethodPut, "/lists/"+work.ID+"/view", `{"hidden":false}`, http.StatusConflict, "reminders_too_many_shown")
	e.expect(alex, http.MethodPost, "/lists", `{"name":""}`, http.StatusUnprocessableEntity, "validation")
}

// TestSearchShared: the search reads the lists shown, never a list of an
// owner the caller does not see.
func TestSearchShared(t *testing.T) {
	e := newEnv(t)
	e.add(alex, e.legacyInfo(alex).ID, "Pelote basque")
	club := e.legacyInfo(camille)
	e.add(camille, club.ID, "Pelote du club")
	secret := e.newList(camille, "Secret")
	e.add(camille, secret.ID, "Pelote secrète")
	find := func() string {
		var out struct {
			Reminders []remJSON `json:"reminders"`
		}
		e.must(alex, http.MethodGet, "/search?q=pelote", "", http.StatusOK, &out)
		var s []string
		for _, r := range out.Reminders {
			s = append(s, r.Title+":"+r.Level)
		}
		return strings.Join(s, ",")
	}
	if got := find(); got != "Pelote basque:owner" {
		t.Errorf("before the share: %q", got)
	}
	e.share(club.ID, camille, user(alex, addonshare.Read))
	if got := find(); got != "Pelote basque:owner,Pelote du club:read" && got != "Pelote du club:read,Pelote basque:owner" {
		t.Errorf("shared: %q", got)
	}
	hits, err := e.a.Search(t.Context(), alex, "pelote", 10)
	if err != nil || len(hits) != 2 {
		t.Errorf("palette = %v, %v", hits, err)
	}
	e.must(alex, http.MethodPut, "/lists/"+club.ID+"/view", `{"hidden":true}`, http.StatusOK, nil)
	if got := find(); got != "Pelote basque:owner" {
		t.Errorf("hidden: %q", got)
	}
}

// TestDeleteList: its owner deletes a list with its reminders, their links
// and its shares; never the last one; a legacy one goes too, and its
// address with it.
func TestDeleteList(t *testing.T) {
	e := newEnv(t)
	old := e.legacyInfo(alex)
	work := e.newList(alex, "Travail")
	r := e.add(alex, work.ID, "Rapport")
	e.must(alex, http.MethodPut, "/reminders/"+r.ID+"/links/doc", "", http.StatusNoContent, nil)
	e.share(work.ID, alex, user(camille, addonshare.Edit))
	e.must(camille, http.MethodPut, "/lists/"+work.ID+"/view", `{"colour":"blue"}`, http.StatusOK, nil)
	e.must(alex, http.MethodDelete, "/lists/"+work.ID, "", http.StatusNoContent, nil)
	if _, ok := e.h.SharesRows[work.ID]; ok {
		t.Error("the share stays")
	}
	if n := len(e.h.ShareJournal); n == 0 || e.h.ShareJournal[n-1].Action != "share.forget" || e.h.ShareJournal[n-1].ObjectID != work.ID {
		t.Errorf("journal = %+v", e.h.ShareJournal)
	}
	if n := e.countRows(`SELECT count(*) FROM a_reminders_reminders WHERE id = ?`, r.ID) +
		e.countRows(`SELECT count(*) FROM a_reminders_views`); n != 0 {
		t.Errorf("%d rows stay", n)
	}
	if ids, _ := e.h.Links().OfNode(t.Context(), alex, "doc"); len(ids) != 0 {
		t.Errorf("links stay: %v", ids)
	}
	e.expect(alex, http.MethodDelete, "/lists/"+old.ID, "", http.StatusConflict, "reminders_list_last")
	second := e.newList(alex, "Autre")
	e.must(alex, http.MethodDelete, "/lists/"+old.ID, "", http.StatusNoContent, nil)
	if _, err := e.a.Collection(t.Context(), alex, "reminders"); !errors.Is(err, addon.ErrSyncNotFound) {
		t.Errorf("reminders/ after its list = %v", err)
	}
	if r := e.add(alex, second.ID, "x"); r.ListID != second.ID {
		t.Errorf("into %s", r.ListID)
	}
	var def remJSON
	e.must(alex, http.MethodPost, "/reminders", `{"title":"sans liste"}`, http.StatusCreated, &def)
	if def.ListID != second.ID {
		t.Errorf("default list = %s, want %s", def.ListID, second.ID)
	}
}

// TestMoveReminder: a reminder moves between lists of the same owner; it
// keeps its id, leaves a trace in the first and enters the second; never
// to another owner's list, never onto a UID the list holds.
func TestMoveReminder(t *testing.T) {
	e := newEnv(t)
	old := e.legacyInfo(alex)
	work := e.newList(alex, "Travail")
	r := e.add(alex, old.ID, "Rapport")
	_, _, tok, _ := e.changes(alex, "")
	var got remJSON
	e.must(alex, http.MethodPatch, "/reminders/"+r.ID, `{"listId":"`+work.ID+`"}`, http.StatusOK, &got)
	if got.ID != r.ID || got.ListID != work.ID {
		t.Errorf("moved = %+v", got)
	}
	_, gone, _, err := e.changes(alex, tok)
	if err != nil || len(gone) != 1 {
		t.Errorf("trace in the first list = %v, %v", gone, err)
	}
	theirs := e.newList(camille, "Club")
	e.share(theirs.ID, camille, user(alex, addonshare.Edit))
	rec := e.do(alex, http.MethodPatch, "/reminders/"+r.ID, `{"listId":"`+theirs.ID+`"}`)
	if rec.Code != http.StatusUnprocessableEntity || !strings.Contains(rec.Body.String(), `"listId":"other_owner"`) {
		t.Errorf("to another owner = %d %s", rec.Code, rec.Body)
	}
	// A UID the target holds: 409, nothing changes.
	var uid string
	if err := e.db.QueryRowContext(t.Context(), `SELECT uid FROM a_reminders_reminders WHERE id = ?`, r.ID).Scan(&uid); err != nil {
		t.Fatal(err)
	}
	if _, err := e.a.Put(t.Context(), alex, "reminders", addon.SyncPut{Href: "copie.ics", Body: devTodo(uid, "Copie")}); err != nil {
		t.Fatal(err)
	}
	e.expect(alex, http.MethodPatch, "/reminders/"+r.ID, `{"listId":"`+old.ID+`","title":"Neuf"}`, http.StatusConflict, "reminders_uid_conflict")
	e.must(alex, http.MethodGet, "/reminders/"+r.ID, "", http.StatusOK, &got)
	if got.ListID != work.ID || got.Title != "Rapport" {
		t.Errorf("after the conflict: %+v", got)
	}
	// A name the target holds: orrby-<id>.ics.
	r3 := e.add(alex, work.ID, "Autre")
	var href string
	if err := e.db.QueryRowContext(t.Context(), `SELECT href FROM a_reminders_reminders WHERE id = ?`, r3.ID).Scan(&href); err != nil {
		t.Fatal(err)
	}
	if _, err := e.a.Put(t.Context(), alex, "reminders", addon.SyncPut{Href: href, Body: devTodo("other-uid", "Pris")}); err != nil {
		t.Fatal(err)
	}
	e.must(alex, http.MethodPatch, "/reminders/"+r3.ID, `{"listId":"`+old.ID+`"}`, http.StatusOK, nil)
	if n := e.countRows(`SELECT count(*) FROM a_reminders_reminders WHERE id = ? AND href = ?`, r3.ID, "orrby-"+r3.ID+".ics"); n != 1 {
		t.Error("the moved reminder did not take orrby-<id>.ics")
	}
}

// devTodo is a to-do a device sends.
func devTodo(uid, summary string) []byte {
	return crlf("BEGIN:VCALENDAR\nVERSION:2.0\nPRODID:-//t//EN\nBEGIN:VTODO\nUID:" + uid +
		"\nDTSTAMP:20261117T090000Z\nSUMMARY:" + summary + "\nEND:VTODO\nEND:VCALENDAR\n")
}

// TestSyncLevels: the CalDAV source by key answers each person at their
// level: Read refused with need-privileges before the text is read, a name
// set by someone else refused, a hidden shared list absent.
func TestSyncLevels(t *testing.T) {
	e := newEnv(t)
	club := e.newList(camille, "Club")
	e.add(camille, club.ID, "Ballon")
	var href string
	if err := e.db.QueryRowContext(t.Context(), `SELECT href FROM a_reminders_reminders WHERE owner_id = ?`, int64(camille)).Scan(&href); err != nil {
		t.Fatal(err)
	}
	key := "t-" + club.ID
	if _, err := e.a.Collection(t.Context(), alex, key); !errors.Is(err, addon.ErrSyncNotFound) {
		t.Errorf("not shared = %v", err)
	}
	e.share(club.ID, camille, user(alex, addonshare.Read))
	refs, err := e.a.Collections(t.Context(), alex)
	if err != nil || len(refs) != 2 || refs[0].Key != "reminders" || refs[1].Key != key || refs[1].Level != addonshare.Read ||
		refs[1].OwnerName != "camille" {
		t.Fatalf("collections = %+v, %v", refs, err)
	}
	var se *addon.SyncError
	if _, err := e.a.Put(t.Context(), alex, key, addon.SyncPut{Href: "neuf.ics", Body: []byte("not a text")}); !errors.As(err, &se) ||
		se.Status != 403 || se.Privilege != "bind" || se.Element != "{DAV:}need-privileges" {
		t.Errorf("Put new at Read = %v", err)
	}
	if _, err := e.a.Put(t.Context(), alex, key, addon.SyncPut{Href: href, Body: devTodo("x", "y")}); !errors.As(err, &se) || se.Privilege != "write-content" {
		t.Errorf("Put existing at Read = %v", err)
	}
	if err := e.a.Delete(t.Context(), alex, key, href, nil); !errors.As(err, &se) || se.Privilege != "unbind" {
		t.Errorf("Delete at Read = %v", err)
	}
	name, colour, order := "Mien", "#00FF00FF", 4
	if err := e.a.SetProps(t.Context(), alex, key, addon.SyncProps{Name: &name, Colour: &colour}); !errors.Is(err, addon.ErrSyncNameRefused) {
		t.Errorf("a name from someone else = %v", err)
	}
	if err := e.a.SetProps(t.Context(), alex, key, addon.SyncProps{Colour: &colour, Order: &order}); err != nil {
		t.Fatal(err)
	}
	mine, _ := e.a.Collection(t.Context(), alex, key)
	theirs, _ := e.a.Collection(t.Context(), camille, key)
	if mine.Colour != colour || mine.Order != 4 || mine.Name != "Club" || mine.Level != addonshare.Read ||
		theirs.Colour != paletteHex["teal"] || theirs.Level != addonshare.Owner {
		t.Errorf("collection: mine %+v, theirs %+v", mine, theirs)
	}
	empty := ""
	if err := e.a.SetProps(t.Context(), camille, key, addon.SyncProps{Name: &empty}); err != nil {
		t.Errorf("no name on a list that is not legacy = %v", err)
	}
	e.share(club.ID, camille, user(alex, addonshare.Edit))
	if res, err := e.a.Put(t.Context(), alex, key, addon.SyncPut{Href: "neuf.ics", Body: devTodo("neuf", "Neuf")}); err != nil || !res.Created {
		t.Errorf("Put at Edit = %+v, %v", res, err)
	}
	if n := e.countRows(`SELECT count(*) FROM a_reminders_reminders WHERE href = 'neuf.ics' AND owner_id = ?`, int64(camille)); n != 1 {
		t.Error("a device's reminder in a shared list is not its owner's")
	}
	e.must(alex, http.MethodPut, "/lists/"+club.ID+"/view", `{"hidden":true}`, http.StatusOK, nil)
	if refs, _ := e.a.Collections(t.Context(), alex); len(refs) != 1 {
		t.Errorf("hidden listed: %+v", refs)
	}
	if _, err := e.a.Collection(t.Context(), alex, key); !errors.Is(err, addon.ErrSyncNotFound) {
		t.Errorf("hidden = %v", err)
	}
	// One's own legacy list has one address.
	own := e.legacyInfo(alex)
	if _, err := e.a.Collection(t.Context(), alex, "t-"+own.ID); !errors.Is(err, addon.ErrSyncNotFound) {
		t.Errorf("t-<own legacy> = %v", err)
	}
	// Someone else's legacy list, shared, is t-<id>.
	theirOld := e.legacyInfo(camille)
	e.share(theirOld.ID, camille, user(alex, addonshare.Read))
	if c, err := e.a.Collection(t.Context(), alex, "t-"+theirOld.ID); err != nil || c.OwnerName != "camille" {
		t.Errorf("t-<their legacy> = %+v, %v", c, err)
	}
	for _, k := range []string{"t-0", "t-01", "e-" + club.ID, "t-", "events"} {
		if _, err := e.a.Collection(t.Context(), alex, k); !errors.Is(err, addon.ErrSyncNotFound) {
			t.Errorf("%s = %v", k, err)
		}
	}
}

// TestSummaryShared: the badge counts the lists shown.
func TestSummaryShared(t *testing.T) {
	e := newEnv(t)
	past := `"due":{"date":"2026-11-16","time":"08:00","tz":"UTC"}`
	e.must(alex, http.MethodPost, "/reminders", `{"title":"a",`+past+`}`, http.StatusCreated, nil)
	club := e.newList(camille, "Club")
	e.must(camille, http.MethodPost, "/reminders", `{"title":"c","listId":"`+club.ID+`",`+past+`}`, http.StatusCreated, nil)
	overdue := func() int64 {
		var s summary
		e.must(alex, http.MethodGet, "/summary", "", http.StatusOK, &s)
		return s.Overdue
	}
	if n := overdue(); n != 1 {
		t.Errorf("own = %d", n)
	}
	e.share(club.ID, camille, user(alex, addonshare.Read))
	if n := overdue(); n != 2 {
		t.Errorf("shared = %d", n)
	}
	e.must(alex, http.MethodPut, "/lists/"+club.ID+"/view", `{"hidden":true}`, http.StatusOK, nil)
	if n := overdue(); n != 1 {
		t.Errorf("shared hidden = %d", n)
	}
	e.must(alex, http.MethodPut, "/lists/"+e.legacyInfo(alex).ID+"/view", `{"hidden":true}`, http.StatusOK, nil)
	if n := overdue(); n != 0 {
		t.Errorf("all hidden = %d", n)
	}
}

// TestSummaryOfOneList: with listId the counts are of that list alone, as
// the listing; a list the caller does not see answers as one that does not
// exist.
func TestSummaryOfOneList(t *testing.T) {
	e := newEnv(t)
	past := `"due":{"date":"2026-11-16","time":"08:00","tz":"UTC"}`
	e.must(alex, http.MethodPost, "/reminders", `{"title":"a",`+past+`}`, http.StatusCreated, nil)
	e.must(alex, http.MethodPost, "/reminders", `{"title":"b"}`, http.StatusCreated, nil)
	club := e.newList(camille, "Club")
	e.must(camille, http.MethodPost, "/reminders", `{"title":"c","listId":"`+club.ID+`",`+past+`}`, http.StatusCreated, nil)
	e.share(club.ID, camille, user(alex, addonshare.Read))
	get := func(target string) summary {
		var s summary
		e.must(alex, http.MethodGet, target, "", http.StatusOK, &s)
		return s
	}
	if s := get("/summary"); s.Todo != 3 || s.Overdue != 2 {
		t.Errorf("all = %+v", s)
	}
	if s := get("/summary?listId=" + club.ID); s.Todo != 1 || s.Overdue != 1 {
		t.Errorf("club = %+v", s)
	}
	if s := get("/summary?listId=" + e.legacyInfo(alex).ID); s.Todo != 2 || s.Overdue != 1 {
		t.Errorf("own = %+v", s)
	}
	hidden := e.newList(camille, "Hidden")
	e.must(alex, http.MethodGet, "/summary?listId="+hidden.ID, "", http.StatusNotFound, nil)
	e.must(alex, http.MethodGet, "/summary?listId=9007199254740990", "", http.StatusNotFound, nil)
}

// TestSharesPeople: the count of the people of a share goes to an
// administrator only (S9); anyone else never gets it, and their preview is
// a route that does not exist. The entries are checked.
func TestSharesPeople(t *testing.T) {
	e := newEnv(t)
	e.h.Admins = map[addon.UserID]bool{leo: true}
	e.h.GroupNames = map[int64]string{10: "Compta"}
	work := e.newList(alex, "Travail")
	body := `{"entries":[{"kind":"user","id":2,"level":"edit"}]}`
	for _, c := range []struct{ method, path, body string }{
		{http.MethodGet, "/lists/" + work.ID + "/shares", ""},
		{http.MethodPut, "/lists/" + work.ID + "/shares", body},
	} {
		rec := e.do(alex, c.method, c.path, c.body)
		if rec.Code != http.StatusOK || strings.Contains(rec.Body.String(), "people") {
			t.Errorf("%s as a member = %d %s", c.method, rec.Code, rec.Body)
		}
	}
	unknown := e.do(alex, http.MethodGet, "/nope", "")
	preview := e.do(alex, http.MethodGet, "/lists/"+work.ID+"/shares/preview?user=2", "")
	if preview.Code != http.StatusNotFound || preview.Body.String() != unknown.Body.String() {
		t.Errorf("preview as a member = %d %s", preview.Code, preview.Body)
	}
	var got sharesJSON
	e.must(alex, http.MethodGet, "/lists/"+work.ID+"/shares", "", http.StatusOK, &got)
	if len(got.Entries) != 1 || got.Entries[0].Name != "camille" || got.Entries[0].Level != "edit" {
		t.Errorf("entries = %+v", got.Entries)
	}
	if l := e.lists(alex); l[len(l)-1].Shared != 1 {
		t.Errorf("shared = %+v", l)
	}
	mine := e.newList(leo, "Admin")
	e.must(leo, http.MethodPut, "/lists/"+mine.ID+"/shares", body, http.StatusOK, &got)
	if got.People == nil || *got.People != 1 {
		t.Errorf("PUT as an administrator = %+v", got)
	}
	got = sharesJSON{}
	e.must(leo, http.MethodGet, "/lists/"+mine.ID+"/shares", "", http.StatusOK, &got)
	if got.People == nil {
		t.Error("GET as an administrator: no people")
	}
	var pv struct {
		People int `json:"people"`
	}
	e.must(leo, http.MethodGet, "/lists/"+mine.ID+"/shares/preview?user=1&user=2", "", http.StatusOK, &pv)
	if pv.People != 2 {
		t.Errorf("preview = %d", pv.People)
	}
	e.expect(leo, http.MethodGet, "/lists/"+mine.ID+"/shares/preview?user=x", "", http.StatusBadRequest, "bad_request")
	e.expect(leo, http.MethodGet, "/lists/"+work.ID+"/shares/preview?user=1", "", http.StatusNotFound, "not_found")
	for _, c := range []struct{ body, field string }{
		{`{"entries":[{"kind":"user","id":1,"level":"read"}]}`, `"entries":"self"`},
		{`{"entries":[{"kind":"user","id":99,"level":"read"}]}`, `"users":"unknown"`},
		{`{"entries":[{"kind":"group","id":99,"level":"read"}]}`, `"groups":"unknown"`},
		{`{"entries":[{"kind":"user","id":2,"level":"owner"}]}`, `"entries":"invalid"`},
		{`{}`, `"entries":"invalid"`},
	} {
		rec := e.do(alex, http.MethodPut, "/lists/"+work.ID+"/shares", c.body)
		if rec.Code != http.StatusUnprocessableEntity || !strings.Contains(rec.Body.String(), c.field) {
			t.Errorf("%s = %d %s", c.body, rec.Code, rec.Body)
		}
	}
	e.expect(alex, http.MethodPut, "/lists/"+work.ID+"/shares", `{"entries":[],"x":1}`, http.StatusBadRequest, "bad_request")
	var many strings.Builder
	many.WriteString(`{"entries":[`)
	for i := range addonshare.MaxEntries + 1 {
		if i > 0 {
			many.WriteString(",")
		}
		many.WriteString(`{"kind":"group","id":` + strconv.Itoa(100+i) + `,"level":"read"}`)
	}
	many.WriteString(`]}`)
	e.expect(alex, http.MethodPut, "/lists/"+work.ID+"/shares", many.String(), http.StatusUnprocessableEntity, "validation")
}
