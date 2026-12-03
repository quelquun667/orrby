//go:build addontest

package addonhost

import (
	"encoding/json"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/quelquun667/orrby/internal/addon/addontest/sample"
	"github.com/quelquun667/orrby/internal/db"
)

// With the sample addon, through the routes: the impact announced before a
// removal is what the removal keeps, then what the erase takes (and what
// the copy taken first holds).
func TestAdminImpactIsWhatTheEraseTakes(t *testing.T) {
	e := newAdminEnv(t, sample.New())
	impactOf := func() map[string]int64 {
		t.Helper()
		rec := e.do(http.MethodGet, "/api/v1/admin/addons/sample/impact", "", e.admin)
		e.want(rec, http.StatusOK)
		var body struct {
			Counts []struct {
				LabelKey string `json:"labelKey"`
				Count    int64  `json:"count"`
			} `json:"counts"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
			t.Fatal(err)
		}
		out := map[string]int64{}
		for _, c := range body.Counts {
			out[c.LabelKey] = c.Count
		}
		return out
	}
	e.want(e.apply(e.admin, `{"changes":[{"id":"sample","action":"add"}]}`), http.StatusOK)
	for _, title := range []string{"un", "deux", "trois"} {
		e.want(e.do(http.MethodPost, "/api/v1/addons/sample/items", `{"title":"`+title+`"}`, e.admin), http.StatusCreated)
	}
	e.exec(`INSERT INTO node_links (addon_id, object_id, space_id, node_gone_at) VALUES ('sample', '1', 1, 1), ('sample', '2', 1, 1)`)

	announced := impactOf()
	if want := map[string]int64{"addon_sample_impact_items": 3, "addons_impact_links": 2}; !maps.Equal(announced, want) {
		t.Fatalf("impact %v, want %v", announced, want)
	}
	inDB := func(t *testing.T, items, links int) {
		t.Helper()
		if n := count(t, e.db, `SELECT count(*) FROM a_sample_items`); n != items {
			t.Fatalf("%d items, want %d", n, items)
		}
		if n := count(t, e.db, `SELECT count(*) FROM node_links WHERE addon_id = 'sample'`); n != links {
			t.Fatalf("%d links, want %d", n, links)
		}
	}
	inDB(t, int(announced["addon_sample_impact_items"]), int(announced["addons_impact_links"]))

	// Removed with its data kept: all of it stays, and the dialog says so.
	e.want(e.apply(e.admin, `{"changes":[{"id":"sample","action":"remove","data":"keep"}]}`), http.StatusOK)
	inDB(t, 3, 2)
	if got := impactOf(); !maps.Equal(got, announced) {
		t.Fatalf("impact once removed %v, want %v", got, announced)
	}

	// Erased: what was announced is gone, and in the copy taken first.
	before := e.backupNames()
	e.want(e.apply(e.admin, e.erases(e.erase("sample", "removed"))), http.StatusOK)
	if n := count(t, e.db, `SELECT count(*) FROM sqlite_master WHERE substr(name, 1, 9) = 'a_sample_'`); n != 0 {
		t.Fatalf("%d a_sample_ objects left", n)
	}
	if n := count(t, e.db, `SELECT count(*) FROM node_links WHERE addon_id = 'sample'`); n != 0 {
		t.Fatalf("%d links left", n)
	}
	var taken []string
	for _, name := range e.backupNames() {
		if !slices.Contains(before, name) {
			taken = append(taken, name)
		}
	}
	if len(taken) != 1 {
		t.Fatalf("copies taken by the erase: %v", taken)
	}
	cp, err := db.Open(filepath.Join(e.backups, taken[0]))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = cp.Close() }()
	if n := count(t, cp, `SELECT count(*) FROM a_sample_items`); int64(n) != announced["addon_sample_impact_items"] {
		t.Fatalf("the copy holds %d items, the dialog announced %d", n, announced["addon_sample_impact_items"])
	}
	if n := count(t, cp, `SELECT count(*) FROM node_links WHERE addon_id = 'sample'`); int64(n) != announced["addons_impact_links"] {
		t.Fatalf("the copy holds %d links, the dialog announced %d", n, announced["addons_impact_links"])
	}
	if got := impactOf(); len(got) != 0 {
		t.Fatalf("impact once erased: %v", got)
	}
}

func (e *adminEnv) backupNames() []string {
	e.t.Helper()
	entries, err := os.ReadDir(e.backups)
	if err != nil {
		e.t.Fatal(err)
	}
	out := make([]string, 0, len(entries))
	for _, d := range entries {
		out = append(out, d.Name())
	}
	return out
}
