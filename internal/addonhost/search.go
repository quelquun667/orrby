package addonhost

import (
	"context"
	"net/url"
	"path"
	"strings"

	"github.com/quelquun667/orrby/internal/addon"
	"github.com/quelquun667/orrby/internal/api"
	"github.com/quelquun667/orrby/internal/db/store"
)

// searchLimit is how many objects each addon brings to a search (its group
// of the palette).
const searchLimit = 8

// Searchers lists the added addons that answer searches (addon.Searcher),
// in the order of the registry, for GET /search. One in error is listed
// too and fails at once, so the palette shows it as unavailable.
func (r *Registry) Searchers() []api.Searcher {
	var out []api.Searcher
	for _, e := range r.order {
		s, ok := e.addon.(addon.Searcher)
		if !ok {
			continue
		}
		run := e.cur.Load()
		if run == nil {
			continue
		}
		if run.state != api.AddonRunning {
			s = nil
		}
		out = append(out, searcher{id: e.id, s: s})
	}
	return out
}

var _ api.AddonSearch = (*Registry)(nil)

// searcher is an addon's Searcher as the API asks it; s is nil while the
// addon is in error.
type searcher struct {
	id string
	s  addon.Searcher
}

func (s searcher) AddonID() string { return s.id }

func (s searcher) Search(ctx context.Context, u store.User, q string) ([]api.AddonSearchItem, error) {
	if s.s == nil {
		return nil, addon.ErrStopped
	}
	got, err := s.s.Search(ctx, addon.UserID(u.ID), q, searchLimit)
	if err != nil {
		return nil, err
	}
	out := make([]api.AddonSearchItem, 0, min(len(got), searchLimit))
	for _, r := range got[:min(len(got), searchLimit)] {
		item := api.AddonSearchItem{ID: r.ObjectID, Title: r.Title, Path: objectPath(s.id, r.ObjectID, r.Path)}
		if r.Snippet != "" {
			item.Detail = &r.Snippet
		}
		out = append(out, item)
	}
	return out, nil
}

// objectPath is the route that opens an addon's object: the addon's own
// when it is a clean path under /a/<addon>/, /a/<addon>/<object id>
// otherwise (the rule of the links).
func objectPath(addonID, objectID, p string) string {
	prefix := "/a/" + addonID + "/"
	if len(p) > len(prefix) && strings.HasPrefix(p, prefix) && path.Clean(p) == p {
		return p
	}
	return prefix + url.PathEscape(objectID)
}
