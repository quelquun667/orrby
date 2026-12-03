package api

// Favorites (#131): the files and folders a person starred. A favorite is
// listed only while its owner reaches it by browsing (reach.go): one in the
// trash, or out of reach after its access was removed, is left out without
// being deleted and comes back with a restore or the access. One deleted
// for good goes with its node (ON DELETE CASCADE).

import (
	"context"
	"fmt"
	"net/http"

	"github.com/go-chi/chi/v5"

	"github.com/quelquun667/orrby/internal/access"
	"github.com/quelquun667/orrby/internal/db/store"
)

// favoritesBatch is how many ids one FavoritesAmong query takes, well under
// SQLite's limit on bound parameters.
const favoritesBatch = 500

type favoriteJSON struct {
	nodeJSON
	SpaceName   string         `json:"spaceName"`
	SpaceKind   string         `json:"spaceKind"`
	Path        []pathItemJSON `json:"path"`
	FavoritedAt string         `json:"favoritedAt"`
}

type favoritesResponse struct {
	Favorites []favoriteJSON `json:"favorites"`
}

// listFavorites: GET /favorites (FavoritesResponse).
func (s *Server) listFavorites(w http.ResponseWriter, r *http.Request) {
	out, err := s.favoritesOf(r.Context(), currentSession(r).user)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, favoritesResponse{Favorites: out})
}

// favoritesOf lists u's favorites that u reaches, newest star first.
func (s *Server) favoritesOf(ctx context.Context, u store.User) ([]favoriteJSON, error) {
	rows, err := s.q.ListFavorites(ctx, u.ID)
	if err != nil {
		return nil, fmt.Errorf("list favorites of %d: %w", u.ID, err)
	}
	out := []favoriteJSON{}
	if len(rows) == 0 {
		return out, nil
	}
	p, err := personOf(ctx, s.q, u)
	if err != nil {
		return nil, err
	}
	spaces, err := s.q.ListSpaces(ctx)
	if err != nil {
		return nil, fmt.Errorf("list spaces: %w", err)
	}
	bySpace := map[int64][]store.Node{}
	at := make(map[string]int64, len(rows))
	for _, row := range rows {
		bySpace[row.Node.SpaceID] = append(bySpace[row.Node.SpaceID], row.Node)
		at[row.Node.ID] = row.FavoritedAt
	}
	reached := map[string]favoriteJSON{}
	for _, sp := range spaces {
		nodes := bySpace[sp.ID]
		if len(nodes) == 0 {
			continue
		}
		j, ok, err := s.reachJudge(ctx, p, sp)
		if err != nil {
			return nil, err
		}
		if !ok {
			continue // the whole space is out of reach (access removed, offline)
		}
		reach, err := newSpaceReach(ctx, s.q, sp, j)
		if err != nil {
			return nil, err
		}
		items, err := reach.ReachItems(ctx, nodes)
		if err != nil {
			return nil, err
		}
		for _, it := range items {
			var count int64
			if it.Node.IsDir {
				if count, err = reach.childCount(ctx, it); err != nil {
					return nil, err
				}
			}
			nj := toNodeJSON(it.Node, count)
			nj.Favorite = true
			reached[it.Node.ID] = favoriteJSON{
				nodeJSON: nj, SpaceName: sp.Name, SpaceKind: kindName(sp),
				Path: pathJSON(it.Path), FavoritedAt: isoTime(at[it.Node.ID]),
			}
		}
	}
	for _, row := range rows { // the order of the query: newest star first
		if f, ok := reached[row.Node.ID]; ok {
			out = append(out, f)
		}
	}
	marks := make([]*nodeJSON, len(out))
	for i := range out {
		marks[i] = &out[i].nodeJSON
	}
	return out, s.markLinked(ctx, u.ID, marks)
}

// childCount counts the children a listing of the reached folder it would
// show the caller (as listChildren does).
func (r *spaceReach) childCount(ctx context.Context, it reachedItem) (int64, error) {
	children, err := r.q.ListChildren(ctx, store.ListChildrenParams{SpaceID: r.space.ID, ParentID: nullID(it.Node.ID)})
	if err != nil {
		return 0, fmt.Errorf("list children of %s: %w", it.Node.ID, err)
	}
	return int64(len(visibleChildren(r.judge.Person, r.space, it.Chain, children, r.acl))), nil
}

// putFavorite: PUT /favorites/{nodeId} (204, also when it already was).
func (s *Server) putFavorite(w http.ResponseWriter, r *http.Request) {
	s.setFavorite(w, r, true)
}

// deleteFavorite: DELETE /favorites/{nodeId} (204, also when it was not).
func (s *Server) deleteFavorite(w http.ResponseWriter, r *http.Request) {
	s.setFavorite(w, r, false)
}

// setFavorite stars or unstars a node. Both need read on the node: a node
// the caller cannot read answers 404, like an unknown id.
func (s *Server) setFavorite(w http.ResponseWriter, r *http.Request, on bool) {
	ctx := r.Context()
	u := currentSession(r).user
	na, err := accessNode(ctx, s.q, u, chi.URLParam(r, "nodeId"))
	if err != nil {
		s.writeTxError(w, r, err)
		return
	}
	if !canReadNode(na) {
		s.writeTxError(w, r, errNodeNotFound)
		return
	}
	if on {
		err = s.q.AddFavorite(ctx, store.AddFavoriteParams{UserID: u.ID, NodeID: na.Node.ID, CreatedAt: s.now().Unix()})
	} else {
		err = s.q.RemoveFavorite(ctx, store.RemoveFavoriteParams{UserID: u.ID, NodeID: na.Node.ID})
	}
	if err != nil {
		s.internalError(w, r, fmt.Errorf("favorite %s of %d: %w", na.Node.ID, u.ID, err))
		return
	}
	s.homeMemo.forget(u.ID) // the home page's recent files carry the star
	w.WriteHeader(http.StatusNoContent)
}

// canReadNode reports whether the caller reads the node: a folder they may
// list, a file they may open. A drop box (upload without seeing) is not
// enough.
func canReadNode(na nodeAccess) bool {
	if na.Node.IsDir {
		return access.Allows(na.Level, access.List)
	}
	return access.Allows(na.Level, access.View)
}

// favoriteSet returns those of ids that user starred.
func favoriteSet(ctx context.Context, q *store.Queries, user int64, ids []string) (map[string]bool, error) {
	set := map[string]bool{}
	for start := 0; start < len(ids); start += favoritesBatch {
		got, err := q.FavoritesAmong(ctx, store.FavoritesAmongParams{UserID: user, Ids: ids[start:min(start+favoritesBatch, len(ids))]})
		if err != nil {
			return nil, fmt.Errorf("favorites of %d: %w", user, err)
		}
		for _, id := range got {
			set[id] = true
		}
	}
	return set, nil
}

// markFavorites sets Favorite on the nodes user starred.
func markFavorites(ctx context.Context, q *store.Queries, user int64, nodes []*nodeJSON) error {
	if len(nodes) == 0 {
		return nil
	}
	ids := make([]string, len(nodes))
	for i, n := range nodes {
		ids[i] = n.ID
	}
	set, err := favoriteSet(ctx, q, user, ids)
	if err != nil {
		return err
	}
	for _, n := range nodes {
		n.Favorite = set[n.ID]
	}
	return nil
}
