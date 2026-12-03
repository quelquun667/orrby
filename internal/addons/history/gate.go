package history

// What the restores and the counts may cost the server, as the search's
// bound does (internal/api/searchgate.go). A dry run reads the whole tree of
// the date and of now (about 1.8 s for a large space on a small server), a
// count walks the items and their history, and a restore writes up to
// addon.MaxRestoreChanges changes (about 26 s for 20,000). Three bounds hold
// them:
//
//   - an account runs at most readsPerUser dry runs or counts at once (the
//     screens send one at a time);
//   - an account runs at most restoresPerUser restores at once;
//   - the server runs at most restoresAtOnce restores at once, all accounts
//     together, so that a few accounts restoring large folders in several
//     spaces leave room for the uploads and the sign-ins.
//
// A request that finds no room is answered 429 rate_limited with
// Retry-After, like the other limits of the API; it never queues. The
// bounds come after the validation (422 first), before the core is asked.

import (
	"net/http"
	"strconv"
	"sync"

	"github.com/quelquun667/orrby/internal/addon"
)

const (
	// readsPerUser is how many dry runs and counts one account runs at once.
	readsPerUser = 2
	// restoresPerUser is how many restores one account runs at once.
	restoresPerUser = 1
	// restoresAtOnce is how many restores the server runs at once.
	restoresAtOnce = 2
	// gateRetryAfter is the Retry-After of a refused request, in seconds.
	gateRetryAfter = 2
)

// gate counts the dry runs, counts and restores in flight. Its zero value is
// ready.
type gate struct {
	mu       sync.Mutex
	reads    map[addon.UserID]int
	restores map[addon.UserID]int
	running  int // restores, all accounts
}

// enter admits one more dry run or count (restore false) or one more
// restore of user, or says no when a bound is reached. leave must be called
// once it is done.
func (g *gate) enter(user addon.UserID, restore bool) (leave func(), ok bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if !restore {
		if g.reads[user] >= readsPerUser {
			return nil, false
		}
		if g.reads == nil {
			g.reads = map[addon.UserID]int{}
		}
		g.reads[user]++
		return func() { g.release(g.reads, user, false) }, true
	}
	if g.restores[user] >= restoresPerUser || g.running >= restoresAtOnce {
		return nil, false
	}
	if g.restores == nil {
		g.restores = map[addon.UserID]int{}
	}
	g.restores[user]++
	g.running++
	return func() { g.release(g.restores, user, true) }, true
}

func (g *gate) release(m map[addon.UserID]int, user addon.UserID, restore bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if m[user]--; m[user] <= 0 {
		delete(m, user)
	}
	if restore {
		g.running--
	}
}

// writeBusy answers 429 rate_limited with Retry-After.
func writeBusy(w http.ResponseWriter) {
	w.Header().Set("Retry-After", strconv.Itoa(gateRetryAfter))
	writeError(w, http.StatusTooManyRequests, "rate_limited", "Too many restores or counts at once. Try again in a moment.")
}
