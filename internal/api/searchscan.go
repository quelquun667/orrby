package api

// A 2-character search reads the whole name index (scanSource): about 100 ms
// on 100 000 nodes, and again for every page. The candidates it found are
// kept for a few seconds, per (query, spaces), and only while nothing changed
// in the files: the version is the last row of the change feed (node_changes,
// which every creation, rename, move, trash, restore and delete writes).
// A change of rights empties it (forget): the scope tells most of them, but
// not all (a folder without entries that inherits again writes no change).

import (
	"context"
	"database/sql"
	"fmt"
	"net/http"
	"sync"
	"time"

	"github.com/go-chi/chi/v5/middleware"
)

const (
	searchScanCacheEntries = 8
	searchScanCacheTTL     = 10 * time.Second
)

type searchScanEntry struct {
	key     string
	version int64
	gen     uint64 // the cache's gen when the scan started
	at      time.Time
	found   []searchCandidate // never changed once stored
}

// searchScanCache is the last scans; the zero value is ready.
type searchScanCache struct {
	mu      sync.Mutex
	gen     uint64            // forget counts up: an older scan is stale
	entries []searchScanEntry // oldest first
}

// generation is read before a scan and given back to put.
func (c *searchScanCache) generation() uint64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.gen
}

// forget drops every scan, and those still running when it is called: after
// a change of rights, whoever regains a folder finds its names at once.
func (c *searchScanCache) forget() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.gen++
	c.entries = nil
}

func (c *searchScanCache) get(key string, version int64, now time.Time) ([]searchCandidate, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, e := range c.entries {
		if e.key == key && e.version == version && e.gen == c.gen && now.Sub(e.at) < searchScanCacheTTL {
			return e.found, true
		}
	}
	return nil, false
}

func (c *searchScanCache) put(key string, version int64, gen uint64, now time.Time, found []searchCandidate) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if gen != c.gen {
		return // rights changed during the scan
	}
	kept := c.entries[:0]
	for _, e := range c.entries {
		if e.key != key && now.Sub(e.at) < searchScanCacheTTL {
			kept = append(kept, e)
		}
	}
	if len(kept) >= searchScanCacheEntries {
		kept = kept[len(kept)-searchScanCacheEntries+1:]
	}
	c.entries = append(kept, searchScanEntry{key: key, version: version, gen: gen, at: now, found: found})
}

// changeVersion is the sequence number of the last change of the files.
func changeVersion(ctx context.Context, db *sql.DB) (int64, error) {
	var v int64
	if err := db.QueryRowContext(ctx, `SELECT COALESCE(MAX(seq), 0) FROM node_changes`).Scan(&v); err != nil {
		return 0, fmt.Errorf("read the change feed version: %w", err)
	}
	return v, nil
}

// forgetScans empties the 2-character search cache once a request that
// changes rights (entries, inheritance, a team space's root, groups and
// their members, a person's role) has succeeded, after its write. It wraps the handler, not the
// route: the middleware of each route stays as TestV02RoutesMiddleware lists it.
func (s *Server) forgetScans(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		ww := middleware.NewWrapResponseWriter(w, r.ProtoMajor)
		next(ww, r)
		if st := ww.Status(); st == 0 || st < http.StatusMultipleChoices {
			s.searchScans.forget()
		}
	}
}
