//go:build addontest

package addonhost

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/quelquun667/orrby/internal/addon"
	"github.com/quelquun667/orrby/internal/addon/addontest/sample"
	"github.com/quelquun667/orrby/internal/api"
	"github.com/quelquun667/orrby/internal/db"
	"github.com/quelquun667/orrby/internal/db/store"
)

// The sample addon, which has an FTS5 table: added, used, removed keeping
// its data, added again with its data back (searchable too), then erased:
// no a_sample_ object left, and the copy taken first has the item.
func TestApplyWithTheSampleAddon(t *testing.T) {
	database := testDB(t)
	dir := t.TempDir()
	ctx := t.Context()
	u, err := store.New(database).CreateUser(ctx, store.CreateUserParams{Username: "alex", Source: "local"})
	if err != nil {
		t.Fatal(err)
	}
	s := sample.New()
	reg := applyRegistry(t, database, dir, time.Second, s)
	call := func(method, body string) *httptest.ResponseRecorder {
		t.Helper()
		h, state := reg.Route(sample.ID)
		if state != api.AddonRunning || h == nil {
			t.Fatalf("sample route: state %v", state)
		}
		req := httptest.NewRequestWithContext(api.ContextWithUser(ctx, u), method, "/items", strings.NewReader(body))
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec
	}
	search := func() []addon.SearchResult {
		t.Helper()
		got, err := s.Search(ctx, addon.UserID(u.ID), "bonjour", 10)
		if err != nil {
			t.Fatal(err)
		}
		return got
	}

	mustApply(t, reg, Change{ID: sample.ID})
	if rec := call(http.MethodPost, `{"title":"bonjour le monde"}`); rec.Code != http.StatusCreated {
		t.Fatalf("POST /items: %d %s", rec.Code, rec.Body)
	}
	if got := search(); len(got) != 1 {
		t.Fatalf("search before the removal: %+v", got)
	}

	mustApply(t, reg, Change{ID: sample.ID, Remove: true})
	if _, state := reg.Route(sample.ID); state != api.AddonAbsent {
		t.Fatalf("route after the removal: %v", state)
	}
	if !tableExists(t, database, "a_sample_items") || !tableExists(t, database, "a_sample_fts_data") {
		t.Fatal("a removal keeping the data dropped a table")
	}

	mustApply(t, reg, Change{ID: sample.ID})
	rec := call(http.MethodGet, "")
	var items []sample.Item
	if err := json.Unmarshal(rec.Body.Bytes(), &items); err != nil || len(items) != 1 || items[0].Title != "bonjour le monde" {
		t.Fatalf("items added again: %d %s (%v)", rec.Code, rec.Body, err)
	}
	if got := search(); len(got) != 1 {
		t.Fatalf("search added again: %+v", got)
	}

	out := mustApply(t, reg, Change{ID: sample.ID, Remove: true, Erase: true})
	if n := count(t, database, `SELECT count(*) FROM sqlite_master WHERE substr(name, 1, 9) = 'a_sample_'`); n != 0 {
		t.Fatalf("%d a_sample_ objects left after the erase", n)
	}
	if addonRow(t, database, sample.ID) != "" {
		t.Fatal("the addons row is left after the erase")
	}
	if out.Backup == "" || !strings.HasPrefix(out.Backup, dir) {
		t.Fatalf("copy %q, want one in %s", out.Backup, dir)
	}
	cp, err := db.Open(out.Backup)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = cp.Close() }()
	if n := count(t, cp, `SELECT count(*) FROM a_sample_fts WHERE a_sample_fts MATCH '"bonjour"'`); n != 1 {
		t.Fatalf("the copy's index finds %d items", n)
	}
}
