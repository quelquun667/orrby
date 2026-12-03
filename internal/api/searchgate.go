package api

// What one search may cost the server (GET /search).
//
// A query of 2 characters reads the whole name index (about 100 ms on 100,000
// nodes, searchscan.go), and only a short-lived cache stands between a caller
// who varies the query and that read. Two bounds hold it:
//
//   - an account has at most searchPerUser searches running at once (the
//     palette sends one at a time and cancels the one before it);
//   - the full reads of the index run at most searchScanSlots() at once, all
//     callers together. A scan folds every name in Go on one core, so half of
//     the cores is left to it: the other half stays for the uploads, the
//     hashing and the previews that share the machine. One core at least.
//
// A search that finds no room is answered 429 rate_limited with Retry-After,
// like the other limits of the API; it does not queue (a queue of slow
// searches is what the limits are there to prevent).

import (
	"net/http"
	"runtime"
	"strconv"
	"sync"
)

const (
	// searchPerUser is how many searches one account runs at once.
	searchPerUser = 2
	// searchRetryAfter is the Retry-After of a refused search, in seconds.
	searchRetryAfter = 2
	// searchQueryMaxRunes is the longest query: the longest name there is
	// (files.NameMaxBytes), since a longer query matches none.
	searchQueryMaxRunes = 255
	// searchQueryMaxBytes is a cheap bound to test before counting runes: a
	// rune takes 4 bytes at most.
	searchQueryMaxBytes = 4 * searchQueryMaxRunes
)

// searchScanSlots is how many full reads of the index run at once.
func searchScanSlots() int { return max(1, runtime.NumCPU()/2) }

// searchGate counts the searches in flight. Its zero value is ready.
type searchGate struct {
	mu      sync.Mutex
	perUser map[int64]int
	// scans has one place per full read of the index allowed; nil until
	// first used (searchScanSlots places).
	scans chan struct{}
}

// enter admits one more search of user, or says no when they already run
// searchPerUser. leave must be called when it is done.
func (g *searchGate) enter(user int64) (leave func(), ok bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.perUser[user] >= searchPerUser {
		return nil, false
	}
	if g.perUser == nil {
		g.perUser = map[int64]int{}
	}
	g.perUser[user]++
	return func() {
		g.mu.Lock()
		defer g.mu.Unlock()
		if g.perUser[user]--; g.perUser[user] <= 0 {
			delete(g.perUser, user)
		}
	}, true
}

// scan admits one more full read of the index, or says no when every place
// is taken. release must be called when the read is done.
func (g *searchGate) scan() (release func(), ok bool) {
	g.mu.Lock()
	if g.scans == nil {
		g.scans = make(chan struct{}, searchScanSlots())
	}
	slots := g.scans
	g.mu.Unlock()
	select {
	case slots <- struct{}{}:
		return func() { <-slots }, true
	default:
		return nil, false
	}
}

// errSearchBusy is what a search that found no room gets.
var errSearchBusy = &apiError{status: http.StatusTooManyRequests, code: "rate_limited",
	message: "Too many searches at once. Try again in a moment."}

// writeSearchBusy answers 429 with Retry-After.
func writeSearchBusy(w http.ResponseWriter) {
	w.Header().Set("Retry-After", strconv.Itoa(searchRetryAfter))
	writeError(w, errSearchBusy.status, errSearchBusy.code, errSearchBusy.message)
}
