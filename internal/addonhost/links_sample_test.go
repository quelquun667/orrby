//go:build addontest

package addonhost

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/quelquun667/orrby/internal/addon"
	"github.com/quelquun667/orrby/internal/addon/addontest/sample"
	"github.com/quelquun667/orrby/internal/api"
	"github.com/quelquun667/orrby/internal/db/store"
	"github.com/quelquun667/orrby/internal/scheduler"
	"github.com/quelquun667/orrby/internal/storage"
)

// The sample addon's links through the real core: its routes link an item
// of the caller only (another account's item, guessed, is 404), a node the
// caller cannot read is 404 too, the API asks the addon about its objects,
// removing it keeps the links, adding it again finds them, erasing it
// deletes them.
func TestLinksWithTheSampleAddon(t *testing.T) {
	database := testDB(t)
	ctx := t.Context()
	q := store.New(database)
	alex, err := q.CreateUser(ctx, store.CreateUserParams{Username: "alex", Source: "local"})
	if err != nil {
		t.Fatal(err)
	}
	sam, err := q.CreateUser(ctx, store.CreateUserParams{Username: "sam", Source: "local"})
	if err != nil {
		t.Fatal(err)
	}
	for _, stmt := range []string{
		`INSERT INTO spaces (id, name, type) VALUES (300, 'Team', 'managed')`,
		`INSERT INTO nodes (id, space_id, parent_id, name, is_dir) VALUES ('dir', 300, NULL, 'Projects', 1)`,
		`INSERT INTO nodes (id, space_id, parent_id, name, is_dir) VALUES ('doc', 300, 'dir', 'plan.txt', 0)`,
		`INSERT INTO nodes (id, space_id, parent_id, name, is_dir) VALUES ('hidden', 300, NULL, 'secret.txt', 0)`,
		`UPDATE nodes SET inherit_acl = 0 WHERE id = 'hidden'`,
	} {
		if _, err := database.ExecContext(ctx, stmt); err != nil {
			t.Fatal(err)
		}
	}
	for _, u := range []int64{alex.ID, sam.ID} {
		if _, err := database.ExecContext(ctx, `INSERT INTO acl_entries (space_id, node_id, principal_type, principal_id, level)
			VALUES (300, NULL, 'user', ?, 'read')`, u); err != nil {
			t.Fatal(err)
		}
	}

	s := sample.New()
	var reg *Registry
	sched := scheduler.New(scheduler.Options{OnTooManyPanics: func(owner string) { reg.TooManyPanics(owner) }})
	reg = New(Options{DB: database, Addons: []addon.Addon{s}, Scheduler: sched, StartTimeout: 2 * time.Second,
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
	mustApply(t, reg, Change{ID: sample.ID})

	call := func(u store.User, method, target, body string) *httptest.ResponseRecorder {
		t.Helper()
		h, state := reg.Route(sample.ID)
		if state != api.AddonRunning || h == nil {
			t.Fatalf("sample route: state %v", state)
		}
		req := httptest.NewRequestWithContext(api.ContextWithUser(ctx, u), method, target, strings.NewReader(body))
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec
	}
	if rec := call(alex, http.MethodPost, "/items", `{"title":"Kickoff"}`); rec.Code != http.StatusCreated {
		t.Fatalf("POST /items: %d %s", rec.Code, rec.Body)
	}
	if rec := call(sam, http.MethodPost, "/items", `{"title":"Private"}`); rec.Code != http.StatusCreated {
		t.Fatalf("POST /items: %d %s", rec.Code, rec.Body)
	}

	for _, c := range []struct {
		who          store.User
		target       string
		want         int
		why          string
		methodIsLink bool
	}{
		{alex, "/items/1/links/doc", http.StatusNoContent, "alex links his item", true},
		{alex, "/items/1/links/dir", http.StatusNoContent, "and to the folder", true},
		{alex, "/items/2/links/doc", http.StatusNotFound, "sam's item, guessed", true},
		{alex, "/items/9/links/doc", http.StatusNotFound, "no such item", true},
		{alex, "/items/1/links/hidden", http.StatusNotFound, "a node alex cannot read", true},
		{alex, "/items/1/links/nope", http.StatusNotFound, "no such node", true},
		{sam, "/items/2/links/doc", http.StatusNoContent, "sam links his own", true},
		{alex, "/items/2/links", http.StatusNotFound, "sam's item's links", false},
	} {
		method := http.MethodGet
		if c.methodIsLink {
			method = http.MethodPut
		}
		if rec := call(c.who, method, c.target, ""); rec.Code != c.want {
			t.Errorf("%s: %s %s = %d, want %d", c.why, method, c.target, rec.Code, c.want)
		}
	}
	rec := call(alex, http.MethodGet, "/items/1/links", "")
	var nodes []addon.LinkedNode
	if err := json.Unmarshal(rec.Body.Bytes(), &nodes); err != nil || len(nodes) != 2 ||
		nodes[0].State != addon.LinkLive || nodes[0].Path != "/Projects/plan.txt" || nodes[1].Name != "Projects" {
		t.Fatalf("alex's links: %s (%v)", rec.Body, err)
	}

	// The host: OfNode needs read on the node; what the API asks the addon.
	h := reg.byID[sample.ID].cur.Load().host
	if ids, err := h.Links().OfNode(ctx, addon.UserID(alex.ID), "doc"); err != nil || strings.Join(ids, ",") != "1,2" {
		t.Errorf("OfNode(alex, doc) = %v, %v", ids, err)
	}
	if _, err := h.Links().OfNode(ctx, addon.UserID(alex.ID), "hidden"); !errors.Is(err, addon.ErrNotFound) {
		t.Errorf("OfNode(alex, hidden) = %v, want ErrNotFound", err)
	}
	// Unlink takes a link only through the object it belongs to: the id of
	// sam's link, given with alex's object (or the reverse), removes nothing.
	var alexLink, samLink int64
	if err := database.QueryRowContext(ctx, `SELECT id FROM node_links WHERE object_id = '1' AND node_id = 'doc'`).Scan(&alexLink); err != nil {
		t.Fatal(err)
	}
	if err := database.QueryRowContext(ctx, `SELECT id FROM node_links WHERE object_id = '2'`).Scan(&samLink); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		object string
		id     int64
	}{{"1", samLink}, {"2", alexLink}, {"9", alexLink}} {
		if err := h.Links().Unlink(ctx, c.object, c.id); err != nil {
			t.Errorf("Unlink(%s, %d) = %v", c.object, c.id, err)
		}
		if n := count(t, database, `SELECT count(*) FROM node_links WHERE addon_id = 'sample'`); n != 3 {
			t.Fatalf("Unlink(%s, %d) left %d links, want 3: it took a link of another object", c.object, c.id, n)
		}
	}
	if err := h.Links().Unlink(ctx, "1", alexLink); err != nil {
		t.Errorf("Unlink of the object's own link = %v", err)
	}
	if n := count(t, database, `SELECT count(*) FROM node_links WHERE id = ?`, alexLink); n != 0 {
		t.Error("Unlink did not remove the object's own link")
	}
	if rec := call(alex, http.MethodPut, "/items/1/links/doc", ""); rec.Code != http.StatusNoContent {
		t.Fatalf("linking again after Unlink = %d", rec.Code)
	}

	linking := reg.Linking()
	if len(linking) != 1 || linking[0].ID != sample.ID || linking[0].Target == nil {
		t.Fatalf("Linking() = %+v", linking)
	}
	objs, err := linking[0].Target.LinkedObjects(ctx, alex.ID, []string{"1", "2"})
	if err != nil || len(objs) != 1 || objs["1"].Title != "Kickoff" || !objs["1"].Mine {
		t.Errorf("LinkedObjects(alex) = %+v, %v", objs, err)
	}
	// More ids than a slice holds (and the ids of others): still right.
	many := []string{"1", "2", "nope"}
	for i := 100; i < 1300; i++ {
		many = append(many, strconv.Itoa(i))
	}
	many = append(many, "1")
	if objs, err = linking[0].Target.LinkedObjects(ctx, alex.ID, many); err != nil || len(objs) != 1 || objs["1"].Title != "Kickoff" {
		t.Errorf("LinkedObjects(alex, %d ids) = %+v, %v", len(many), objs, err)
	}

	// Removed keeping its data: the links stay, the old host refuses work.
	mustApply(t, reg, Change{ID: sample.ID, Remove: true})
	if n := count(t, database, `SELECT count(*) FROM node_links WHERE addon_id = 'sample'`); n != 3 {
		t.Errorf("%d links kept by the removal, want 3", n)
	}
	if len(reg.Linking()) != 0 {
		t.Error("a removed addon still links")
	}
	if _, err := h.Links().OfObject(ctx, addon.UserID(alex.ID), "1"); !errors.Is(err, addon.ErrStopped) {
		t.Errorf("OfObject on a stopped host = %v", err)
	}
	mustApply(t, reg, Change{ID: sample.ID})
	if rec := call(alex, http.MethodGet, "/items/1/links", ""); !strings.Contains(rec.Body.String(), "plan.txt") {
		t.Errorf("links after adding again: %s", rec.Body)
	}

	// Erased: its links go, with its tables.
	mustApply(t, reg, Change{ID: sample.ID, Remove: true, Erase: true})
	if n := count(t, database, `SELECT count(*) FROM node_links`); n != 0 {
		t.Errorf("%d links left after the erase", n)
	}
}
