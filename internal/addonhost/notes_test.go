package addonhost

import (
	"context"
	"database/sql"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/quelquun667/orrby/internal/addon"
	"github.com/quelquun667/orrby/internal/addons/notes"
	"github.com/quelquun667/orrby/internal/api"
	"github.com/quelquun667/orrby/internal/db/store"
	"github.com/quelquun667/orrby/internal/scheduler"
	"github.com/quelquun667/orrby/internal/storage"
)

// schema lists every table, index, trigger and view of the database.
func schema(t *testing.T, database *sql.DB) []string {
	t.Helper()
	rows, err := database.QueryContext(t.Context(), `SELECT type || ' ' || name FROM sqlite_master ORDER BY 1`)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rows.Close() }()
	var out []string
	for rows.Next() {
		var s string
		if err := rows.Scan(&s); err != nil {
			t.Fatal(err)
		}
		out = append(out, s)
	}
	return out
}

// Notes through the real core and registry: two accounts that never see
// each other's notes (routes, palette, links, the notes of a file), the
// impact counts, removal keeping the data, an account deleted meanwhile,
// adding it again, and the erase that leaves the schema as before.
func TestNotesThroughTheCore(t *testing.T) {
	database := testDB(t)
	ctx := t.Context()
	q := store.New(database)
	alex, err := q.CreateUser(ctx, store.CreateUserParams{Username: "alex", Source: "local"})
	if err != nil {
		t.Fatal(err)
	}
	camille, err := q.CreateUser(ctx, store.CreateUserParams{Username: "camille", Source: "local"})
	if err != nil {
		t.Fatal(err)
	}
	for _, stmt := range []string{
		`INSERT INTO spaces (id, name, type) VALUES (300, 'Team', 'managed')`,
		`INSERT INTO nodes (id, space_id, parent_id, name, is_dir) VALUES ('dir', 300, NULL, 'Projets', 1)`,
		`INSERT INTO nodes (id, space_id, parent_id, name, is_dir) VALUES ('doc', 300, 'dir', 'plan.txt', 0)`,
	} {
		if _, err := database.ExecContext(ctx, stmt); err != nil {
			t.Fatal(err)
		}
	}
	for _, u := range []int64{alex.ID, camille.ID} {
		if _, err := database.ExecContext(ctx, `INSERT INTO acl_entries (space_id, node_id, principal_type, principal_id, level)
			VALUES (300, NULL, 'user', ?, 'read')`, u); err != nil {
			t.Fatal(err)
		}
	}
	before := schema(t, database)

	var reg *Registry
	sched := scheduler.New(scheduler.Options{OnTooManyPanics: func(owner string) { reg.TooManyPanics(owner) }})
	reg = New(Options{DB: database, Addons: []addon.Addon{notes.New()}, Scheduler: sched, StartTimeout: 2 * time.Second,
		BackupDir: t.TempDir(), DrainTimeout: time.Second})
	t.Cleanup(func() {
		reg.Stop()
		_ = sched.Stop(context.Background())
	})
	blobs, err := storage.NewLocal(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	srv, err := api.NewServer(api.Options{Logger: slog.New(slog.DiscardHandler), DB: database, Storage: blobs,
		UploadDir: t.TempDir(), Addons: reg})
	if err != nil {
		t.Fatal(err)
	}
	if err := reg.Boot(ctx, srv); err != nil {
		t.Fatal(err)
	}
	if len(reg.Searchers()) != 0 || len(reg.Linking()) != 0 {
		t.Fatal("Notes searches or links before it is added")
	}
	mustApply(t, reg, Change{ID: notes.ID})

	call := func(u store.User, method, target, body string, want int, out any) {
		t.Helper()
		h, state := reg.Route(notes.ID)
		if state != api.AddonRunning || h == nil {
			t.Fatalf("notes route: state %v", state)
		}
		req := httptest.NewRequestWithContext(api.ContextWithUser(ctx, u), method, target, strings.NewReader(body))
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != want {
			t.Fatalf("%s %s as %s = %d %s, want %d", method, target, u.Username, rec.Code, rec.Body, want)
		}
		if out != nil {
			if err := json.Unmarshal(rec.Body.Bytes(), out); err != nil {
				t.Fatal(err)
			}
		}
	}
	var nb, tag struct{ ID int64 }
	call(alex, http.MethodPost, "/notebooks", `{"name":"Travail"}`, http.StatusCreated, &nb)
	call(alex, http.MethodPost, "/tags", `{"name":"urgent"}`, http.StatusCreated, &tag)
	var mine, theirs struct{ ID string }
	call(alex, http.MethodPost, "/notes", `{"title":"Budget","body":"Les licornes coûtent cher","notebookId":`+
		jsonInt(nb.ID)+`,"tagIds":[`+jsonInt(tag.ID)+`]}`, http.StatusCreated, &mine)
	call(camille, http.MethodPost, "/notes", `{"title":"Courses","body":"licornes en chocolat"}`, http.StatusCreated, &theirs)
	call(alex, http.MethodPut, "/notes/"+mine.ID+"/links/doc", "", http.StatusNoContent, nil)
	call(camille, http.MethodPut, "/notes/"+theirs.ID+"/links/doc", "", http.StatusNoContent, nil)
	call(camille, http.MethodPut, "/notes/"+mine.ID+"/links/dir", "", http.StatusNotFound, nil)
	call(camille, http.MethodGet, "/notes/"+mine.ID, "", http.StatusNotFound, nil)

	// The palette: each finds only their own note.
	searchers := reg.Searchers()
	if len(searchers) != 1 || searchers[0].AddonID() != notes.ID {
		t.Fatalf("Searchers() = %+v", searchers)
	}
	for _, c := range []struct {
		who  store.User
		want string
	}{{alex, mine.ID}, {camille, theirs.ID}} {
		items, err := searchers[0].Search(ctx, c.who, "licorne")
		if err != nil || len(items) != 1 || items[0].ID != c.want || items[0].Path != "/a/notes/"+c.want {
			t.Errorf("palette as %s = %+v, %v", c.who.Username, items, err)
		}
	}
	// The notes linked to doc, as each sees them through the core.
	linking := reg.Linking()
	if len(linking) != 1 || linking[0].Target == nil {
		t.Fatalf("Linking() = %+v", linking)
	}
	h := reg.byID[notes.ID].cur.Load().host
	all, err := h.Links().OfNode(ctx, addon.UserID(camille.ID), "doc")
	if err != nil || len(all) != 2 {
		t.Fatalf("OfNode(doc) = %v, %v", all, err)
	}
	for _, c := range []struct {
		who  store.User
		want string
	}{{alex, mine.ID}, {camille, theirs.ID}} {
		objs, err := linking[0].Target.LinkedObjects(ctx, c.who.ID, all)
		if err != nil || len(objs) != 1 || !objs[c.want].Mine {
			t.Errorf("LinkedObjects(%s) = %+v, %v", c.who.Username, objs, err)
		}
	}
	var list struct {
		Notes []struct{ ID string } `json:"notes"`
	}
	call(camille, http.MethodGet, "/notes?node=doc", "", http.StatusOK, &list)
	if len(list.Notes) != 1 || list.Notes[0].ID != theirs.ID {
		t.Errorf("Camille's notes on doc: %+v", list)
	}
	// The removal dialog counts every account's notes (the admin sees them
	// as numbers only).
	counts, err := notes.New().Manifest().Impact(ctx, database)
	if err != nil || len(counts) != 3 || counts[0].N != 2 || counts[1].N != 1 || counts[2].N != 1 {
		t.Errorf("impact = %+v, %v", counts, err)
	}

	// Removed keeping the data; Camille's account deleted meanwhile takes
	// her notes and their index rows.
	mustApply(t, reg, Change{ID: notes.ID, Remove: true})
	if len(reg.Searchers()) != 0 {
		t.Error("a removed addon still searches")
	}
	if _, state := reg.Route(notes.ID); state == api.AddonRunning {
		t.Error("a removed addon still serves")
	}
	if _, err := database.ExecContext(ctx, `DELETE FROM users WHERE id = ?`, camille.ID); err != nil {
		t.Fatal(err)
	}
	if n := count(t, database, `SELECT count(*) FROM a_notes_notes WHERE owner_id = ?`, camille.ID); n != 0 {
		t.Errorf("%d notes of the deleted account kept", n)
	}
	if n := count(t, database, `SELECT count(*) FROM a_notes_search WHERE a_notes_search MATCH 'chocolat'`); n != 0 {
		t.Errorf("%d index rows of the deleted account kept", n)
	}

	// Added again: Alex finds his note, its notebook, tag and link.
	mustApply(t, reg, Change{ID: notes.ID})
	var got struct {
		Body       string  `json:"body"`
		NotebookID *int64  `json:"notebookId"`
		TagIDs     []int64 `json:"tagIds"`
	}
	call(alex, http.MethodGet, "/notes/"+mine.ID, "", http.StatusOK, &got)
	if got.Body != "Les licornes coûtent cher" || got.NotebookID == nil || *got.NotebookID != nb.ID ||
		!slices.Equal(got.TagIDs, []int64{tag.ID}) {
		t.Errorf("Alex's note added again: %+v", got)
	}
	var links struct {
		Links []struct {
			Path *string `json:"path"`
		} `json:"links"`
	}
	call(alex, http.MethodGet, "/notes/"+mine.ID+"/links", "", http.StatusOK, &links)
	if len(links.Links) != 1 || links.Links[0].Path == nil || *links.Links[0].Path != "/Projets/plan.txt" {
		t.Errorf("Alex's links added again: %+v", links)
	}
	if items, err := reg.Searchers()[0].Search(ctx, alex, "licornes"); err != nil || len(items) != 1 {
		t.Errorf("palette added again = %+v, %v", items, err)
	}

	// Erased: no a_notes_ table, shadow table, index or trigger, no link;
	// the schema is the one before Notes was added.
	mustApply(t, reg, Change{ID: notes.ID, Remove: true, Erase: true})
	if after := schema(t, database); !slices.Equal(after, before) {
		t.Errorf("schema after the erase differs:\nbefore %v\nafter  %v", before, after)
	}
	if n := count(t, database, `SELECT count(*) FROM sqlite_master WHERE name LIKE 'a\_notes\_%' ESCAPE '\'`); n != 0 {
		t.Errorf("%d a_notes_ objects left", n)
	}
	if n := count(t, database, `SELECT count(*) FROM node_links WHERE addon_id = ?`, notes.ID); n != 0 {
		t.Errorf("%d links left", n)
	}
	// And adding it once more starts empty.
	mustApply(t, reg, Change{ID: notes.ID})
	call(alex, http.MethodGet, "/notes", "", http.StatusOK, &list)
	if len(list.Notes) != 0 {
		t.Errorf("notes after erase and add: %+v", list)
	}
}

func jsonInt(n int64) string {
	b, _ := json.Marshal(n)
	return string(b)
}
