package addonhost

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/quelquun667/orrby/internal/access"
	"github.com/quelquun667/orrby/internal/addon"
	"github.com/quelquun667/orrby/internal/api"
)

// LinkCore is the part of the core behind Host.Links (*api.Server): the
// links of node_links, with the access rules of the file routes. Its
// methods answer api.ErrLinkNotFound for a node the person may not read.
type LinkCore interface {
	LinkNode(ctx context.Context, addonID string, by int64, objectID, nodeID string) error
	UnlinkNode(ctx context.Context, addonID, objectID string, linkID int64) error
	UnlinkObject(ctx context.Context, addonID, objectID string) error
	UnlinkObjectIn(ctx context.Context, tx *sql.Tx, addonID, objectID string) error
	NodeObjects(ctx context.Context, addonID string, viewer int64, nodeID string) ([]string, error)
	ObjectLinks(ctx context.Context, addonID string, viewer int64, objectID string) ([]api.LinkView, error)
	ObjectsLinks(ctx context.Context, addonID string, viewer int64, objectIDs []string) (map[string][]api.LinkView, error)
}

var _ LinkCore = (*api.Server)(nil)

// links is the addon.Links of a Host: the core's links, bound to the
// addon's id.
type links struct{ h *host }

func (l links) core() (LinkCore, error) {
	if err := l.h.live(); err != nil {
		return nil, err
	}
	c, ok := l.h.r.core.(LinkCore)
	if !ok {
		return nil, errors.New("addon host: no core for links")
	}
	return c, nil
}

// notFound turns the core's "no such node" and "too many links" into the
// contract's.
func notFound(nodeID string, err error) error {
	switch {
	case errors.Is(err, api.ErrLinkNotFound):
		return fmt.Errorf("node %s: %w", nodeID, addon.ErrNotFound)
	case errors.Is(err, api.ErrTooManyLinks):
		return fmt.Errorf("link to %s: %w", nodeID, addon.ErrTooManyLinks)
	}
	return err
}

func (l links) Link(ctx context.Context, by addon.UserID, objectID, nodeID string) error {
	c, err := l.core()
	if err != nil {
		return err
	}
	return notFound(nodeID, c.LinkNode(ctx, l.h.id, int64(by), objectID, nodeID))
}

func (l links) Unlink(ctx context.Context, objectID string, linkID int64) error {
	c, err := l.core()
	if err != nil {
		return err
	}
	return c.UnlinkNode(ctx, l.h.id, objectID, linkID)
}

func (l links) UnlinkObject(ctx context.Context, objectID string) error {
	c, err := l.core()
	if err != nil {
		return err
	}
	return c.UnlinkObject(ctx, l.h.id, objectID)
}

func (l links) UnlinkObjectIn(ctx context.Context, tx *sql.Tx, objectID string) error {
	c, err := l.core()
	if err != nil {
		return err
	}
	return c.UnlinkObjectIn(ctx, tx, l.h.id, objectID)
}

func (l links) OfNode(ctx context.Context, viewer addon.UserID, nodeID string) ([]string, error) {
	c, err := l.core()
	if err != nil {
		return nil, err
	}
	ids, err := c.NodeObjects(ctx, l.h.id, int64(viewer), nodeID)
	return ids, notFound(nodeID, err)
}

// linkStates maps the core's sights to the contract's states.
var linkStates = map[access.LinkSight]addon.LinkState{
	access.SightLive:        addon.LinkLive,
	access.SightTrashed:     addon.LinkTrashed,
	access.SightGone:        addon.LinkGone,
	access.SightUnavailable: addon.LinkUnavailable,
}

func (l links) OfObject(ctx context.Context, viewer addon.UserID, objectID string) ([]addon.LinkedNode, error) {
	c, err := l.core()
	if err != nil {
		return nil, err
	}
	views, err := c.ObjectLinks(ctx, l.h.id, int64(viewer), objectID)
	if err != nil {
		return nil, err
	}
	return linkedNodes(views), nil
}

func (l links) OfObjects(ctx context.Context, viewer addon.UserID, objectIDs []string) (map[string][]addon.LinkedNode, error) {
	c, err := l.core()
	if err != nil {
		return nil, err
	}
	got, err := c.ObjectsLinks(ctx, l.h.id, int64(viewer), objectIDs)
	if err != nil {
		return nil, err
	}
	out := make(map[string][]addon.LinkedNode, len(got))
	for id, views := range got {
		out[id] = linkedNodes(views)
	}
	return out, nil
}

// linkedNodes maps the core's views to the contract's nodes: the name, path
// and kind only for a node that is still there (live or trashed).
func linkedNodes(views []api.LinkView) []addon.LinkedNode {
	out := make([]addon.LinkedNode, len(views))
	for i, v := range views {
		state, ok := linkStates[v.Sight]
		if !ok {
			state = addon.LinkUnavailable
		}
		out[i] = addon.LinkedNode{LinkID: v.LinkID, State: state}
		if state == addon.LinkLive || state == addon.LinkTrashed {
			out[i].NodeID, out[i].Name, out[i].Path, out[i].IsDir = v.NodeID, v.Name, v.Path, v.IsDir
		}
	}
	return out
}

// Linking lists the added addons that link to files (api.AddonLinks), in
// the registry's order; Target is nil while one is in error.
func (r *Registry) Linking() []api.LinkingAddon {
	var out []api.LinkingAddon
	for _, e := range r.order {
		lt, ok := e.addon.(addon.LinkTarget)
		if !ok {
			continue
		}
		run := e.cur.Load()
		if run == nil {
			continue
		}
		la := api.LinkingAddon{ID: e.id}
		if run.state == api.AddonRunning {
			la.Target = target{lt}
		}
		out = append(out, la)
	}
	return out
}

var _ api.AddonLinks = (*Registry)(nil)

// target is an addon's LinkTarget as the API asks it.
type target struct{ t addon.LinkTarget }

func (t target) LinkedObjects(ctx context.Context, viewer int64, objectIDs []string) (map[string]api.LinkedObject, error) {
	got, err := t.t.LinkedObjects(ctx, addon.UserID(viewer), objectIDs)
	if err != nil {
		return nil, err
	}
	out := make(map[string]api.LinkedObject, len(got))
	for id, o := range got {
		out[id] = api.LinkedObject{Title: o.Title, Path: o.Path, Mine: o.Mine}
	}
	return out, nil
}
