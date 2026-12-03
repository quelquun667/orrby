package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"testing"

	"github.com/quelquun667/orrby/internal/db/store"
)

// searchingAddons is a registry whose addons also search.
type searchingAddons struct {
	fakeAddons
	searchers []Searcher
}

func (f searchingAddons) Searchers() []Searcher { return f.searchers }

// A registry that offers AddonSearch feeds GET /search: each addon's group
// in its order, one that fails listed as unavailable.
func TestSearchAsksTheRegistry(t *testing.T) {
	reg := searchingAddons{
		fakeAddons: fakeAddons{states: map[string]AddonState{"notes": AddonRunning}},
		searchers:  []Searcher{fakeSearcher{id: "notes"}, fakeSearcher{id: "broken", err: errors.New("stopped")}},
	}
	e := newEnv(t, func(o *Options) { o.Addons = reg })
	admin := e.setupAdmin()
	w := e.do(http.MethodGet, "/api/v1/search?q=ecole", nil, withCookie(admin))
	if w.Code != http.StatusOK {
		t.Fatalf("GET /search: %d %s", w.Code, w.Body)
	}
	var got searchResponse
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if len(got.Addons) != 1 || got.Addons[0].Addon != "notes" || len(got.Addons[0].Items) != 1 ||
		got.Addons[0].Items[0].Title != "found ecole" {
		t.Errorf("addons = %+v", got.Addons)
	}
	if len(got.Unavailable) != 1 || got.Unavailable[0] != "broken" {
		t.Errorf("unavailable = %q", got.Unavailable)
	}
}

// panickingSearcher is an addon whose search panics.
type panickingSearcher struct{ id string }

func (s panickingSearcher) AddonID() string { return s.id }

func (panickingSearcher) Search(context.Context, store.User, string) ([]AddonSearchItem, error) {
	panic("addon search panics")
}

// An addon whose search panics is listed as unavailable: the others still
// answer, and the server keeps running.
func TestSearchSurvivesAnAddonThatPanics(t *testing.T) {
	reg := searchingAddons{
		fakeAddons: fakeAddons{states: map[string]AddonState{"notes": AddonRunning}},
		searchers:  []Searcher{panickingSearcher{id: "broken"}, fakeSearcher{id: "notes"}},
	}
	e := newEnv(t, func(o *Options) { o.Addons = reg })
	admin := e.setupAdmin()
	for range 2 {
		w := e.do(http.MethodGet, "/api/v1/search?q=ecole", nil, withCookie(admin))
		if w.Code != http.StatusOK {
			t.Fatalf("GET /search: %d %s", w.Code, w.Body)
		}
		var got searchResponse
		if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
			t.Fatal(err)
		}
		if len(got.Addons) != 1 || got.Addons[0].Addon != "notes" || len(got.Unavailable) != 1 || got.Unavailable[0] != "broken" {
			t.Errorf("addons = %+v, unavailable = %q", got.Addons, got.Unavailable)
		}
	}
}
