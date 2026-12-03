package api

// The Recent page (#131): GET /recent pages through the recently modified
// files the caller reaches, with the rules and order of the home
// page's recent files (home.go), so its first items are the home block's.

import (
	"encoding/base64"
	"fmt"
	"math"
	"net/http"
	"strconv"
	"strings"
)

const (
	// recentListDefault and recentListMax bound ?limit= of GET /recent.
	recentListDefault = 50
	recentListMax     = 100
)

type recentResponse struct {
	Items      []recentJSON `json:"items"`
	NextCursor *string      `json:"nextCursor"`
}

// listRecent: GET /recent?cursor=&limit= (RecentResponse).
func (s *Server) listRecent(w http.ResponseWriter, r *http.Request) {
	query := r.URL.Query()
	limit := recentListDefault
	if v := query.Get("limit"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 || n > recentListMax {
			writeError(w, http.StatusBadRequest, "bad_request", "limit must be a number from 1 to 100.")
			return
		}
		limit = n
	}
	before := firstRecent
	if v := query.Get("cursor"); v != "" {
		c, err := parseRecentCursor(v)
		if err != nil {
			writeError(w, http.StatusBadRequest, "bad_request", "The cursor is not valid.")
			return
		}
		before = c
	}
	ctx := r.Context()
	u := currentSession(r).user
	p, err := personOf(ctx, s.q, u)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	all, err := s.q.ListSpaces(ctx)
	if err != nil {
		s.internalError(w, r, fmt.Errorf("list spaces: %w", err))
		return
	}
	// One more than asked tells whether another page follows.
	found, err := s.recentItems(ctx, p, all, limit+1, before)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	resp := recentResponse{}
	if len(found) > limit {
		found = found[:limit]
		last := found[limit-1]
		next := recentCursor{At: last.At, ID: last.Node.ID}.String()
		resp.NextCursor = &next
	}
	if resp.Items, err = recentView(ctx, s.q, u.ID, found); err == nil {
		err = s.markLinkedRecent(ctx, u.ID, resp.Items)
	}
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, resp)
}

// String encodes the cursor for ?cursor=: the time and the id, opaque to
// the client.
func (c recentCursor) String() string {
	return base64.RawURLEncoding.EncodeToString([]byte(strconv.FormatInt(c.At, 10) + "." + c.ID))
}

// parseRecentCursor decodes what recentCursor.String gave.
func parseRecentCursor(v string) (recentCursor, error) {
	b, err := base64.RawURLEncoding.DecodeString(v)
	if err != nil {
		return recentCursor{}, fmt.Errorf("decode cursor: %w", err)
	}
	at, id, ok := strings.Cut(string(b), ".")
	if !ok || id == "" {
		return recentCursor{}, fmt.Errorf("cursor %q: no id", b)
	}
	n, err := strconv.ParseInt(at, 10, 64)
	if err != nil || n == math.MaxInt64 {
		return recentCursor{}, fmt.Errorf("cursor %q: bad time", b)
	}
	return recentCursor{At: n, ID: id}, nil
}
