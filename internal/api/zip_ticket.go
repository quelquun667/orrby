package api

// The tickets of POST /zip (zip.go): the selection travels in a JSON body,
// not in the address (1,000 ids are some 40 KB of URL, past the 8 KB a
// proxy allows by default), and the GET that the browser follows names the
// plan made then by a short token. What the check said and what is sent are
// the same selection.

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"errors"
	"sync"
	"time"
)

const (
	// zipTicketLife is how long a ticket waits for its GET: the web app
	// follows the link at once.
	zipTicketLife = 2 * time.Minute
	// maxZipTicketsPerUser and maxZipTickets bound the plans kept. A new
	// ticket of an account at its cap replaces its oldest; past the
	// server's cap, 503 busy.
	//
	// Two per account lets a person prepare a second zip while the first is
	// not yet followed. 32 in all (from a review) is 16 accounts at their
	// cap: with 8, four accounts that ask and never follow could keep every
	// other account out for two minutes.
	//
	// Memory at the worst: a plan holds up to defaultZipLimits.Entries
	// (50,000) entries, some 40 MB (a path, a node and a few pointers each).
	// 32 such plans would be 1.3 GB, reached only if 16 accounts each made
	// two zips of 50,000 entries within two minutes; a real selection holds
	// a few hundred entries (some tens of KB), and the roots do not keep
	// their trees (zipPrepare). On a small host, lower maxZipTickets rather
	// than the per-account cap.
	//
	// The entries kept are bounded too, whatever the number of tickets:
	// past maxZipTicketEntries in all (some 160 MB), a new ticket is
	// refused with 503 busy like one past maxZipTickets, so the worst case
	// above stops at four plans of 50,000 entries.
	maxZipTicketsPerUser = 2
	maxZipTickets        = 32
	maxZipTicketEntries  = 200_000
)

// zipSweepAfter is when the purge timer first fires after a ticket is
// kept (arm); tests lower it.
var zipSweepAfter = zipTicketLife

// errZipTicketsFull refuses a ticket while the server keeps maxZipTickets.
var errZipTicketsFull = errors.New("zip: too many tickets")

// zipTicket is a planned zip waiting for its GET.
type zipTicket struct {
	user int64
	// session is the token hash of the session that made it: another
	// session of the same account does not get it.
	session []byte
	roots   []zipRoot
	plan    zipPlan
	made    time.Time
}

// zipTickets keeps the tickets, by the SHA-256 of their token: a map
// lookup then tells nothing of the token's bytes, and a leaked memory dump
// holds no usable token.
type zipTickets struct {
	mu sync.Mutex
	m  map[[sha256.Size]byte]*zipTicket
	// timer is the one pending purge, nil when none is armed.
	timer *time.Timer
}

func zipTicketKey(token string) [sha256.Size]byte { return sha256.Sum256([]byte(token)) }

// purge drops the tickets past their life. The caller holds z.mu.
func (z *zipTickets) purge(now time.Time) {
	for k, t := range z.m {
		if !zipTicketLive(t, now) {
			delete(z.m, k)
		}
	}
}

// zipTicketLive reports whether t may still be used at now (a clock moved
// back counts as expired too).
func zipTicketLive(t *zipTicket, now time.Time) bool {
	return !now.Before(t.made) && now.Sub(t.made) < zipTicketLife
}

// put keeps t and returns its token (128 bits and more of crypto/rand).
func (z *zipTickets) put(t *zipTicket) (string, error) {
	z.mu.Lock()
	defer z.mu.Unlock()
	if z.m == nil {
		z.m = map[[sha256.Size]byte]*zipTicket{}
	}
	z.purge(t.made)
	var (
		mine   int
		oldest [sha256.Size]byte
		at     time.Time
	)
	for k, o := range z.m {
		if o.user != t.user {
			continue
		}
		if mine++; at.IsZero() || o.made.Before(at) {
			oldest, at = k, o.made
		}
	}
	if mine >= maxZipTicketsPerUser {
		delete(z.m, oldest)
	} else if len(z.m) >= maxZipTickets {
		return "", errZipTicketsFull
	}
	if z.entries()+len(t.plan.Entries) > maxZipTicketEntries {
		return "", errZipTicketsFull
	}
	token := rand.Text()
	z.m[zipTicketKey(token)] = t
	return token, nil
}

// take gives the ticket of token once, to the session that made it, within
// its life; anything else gives false and leaves the ticket as it was.
func (z *zipTickets) take(token string, user int64, session []byte, now time.Time) (*zipTicket, bool) {
	z.mu.Lock()
	defer z.mu.Unlock()
	z.purge(now)
	k := zipTicketKey(token)
	t, ok := z.m[k]
	if !ok || t.user != user || subtle.ConstantTimeCompare(t.session, session) != 1 {
		return nil, false
	}
	delete(z.m, k)
	return t, true
}

// restore puts back a ticket that take gave and that could not be used yet
// (no zip slot free), so the same link may be followed again. It keeps the
// ticket's own time, and respects the caps: if others took its place
// meanwhile, the ticket is lost and the link gives 404.
func (z *zipTickets) restore(token string, t *zipTicket, now time.Time) {
	z.mu.Lock()
	defer z.mu.Unlock()
	if z.m == nil || !zipTicketLive(t, now) || len(z.m) >= maxZipTickets {
		return
	}
	mine := 0
	for _, o := range z.m {
		if o.user == t.user {
			mine++
		}
	}
	if mine < maxZipTicketsPerUser && z.entries()+len(t.plan.Entries) <= maxZipTicketEntries {
		z.m[zipTicketKey(token)] = t
	}
}

// entries is the entries of all the plans kept. The caller holds z.mu.
func (z *zipTickets) entries() int {
	n := 0
	for _, t := range z.m {
		n += len(t.plan.Entries)
	}
	return n
}

// arm starts the purge timer if none is pending: after zipSweepAfter the
// expired tickets go, so the plans of links never followed do not stay in
// memory, and the timer is armed again while some are kept. One timer for
// all tickets, never one per request: nothing piles up under a flood of
// POST, and a ticket outlives its life by zipSweepAfter at most.
func (z *zipTickets) arm(now func() time.Time) {
	z.mu.Lock()
	defer z.mu.Unlock()
	z.armLocked(now)
}

func (z *zipTickets) armLocked(now func() time.Time) {
	if z.timer != nil {
		return
	}
	z.timer = time.AfterFunc(zipSweepAfter, func() {
		z.mu.Lock()
		defer z.mu.Unlock()
		z.timer = nil
		z.purge(now())
		if len(z.m) > 0 {
			z.armLocked(now)
		}
	})
}

// len is how many tickets are kept, expired ones included until a purge.
func (z *zipTickets) len() int {
	z.mu.Lock()
	defer z.mu.Unlock()
	return len(z.m)
}

// sweep drops the tickets past their life at now: run once a ticket's
// life is over, so the plans of links never followed do not stay in memory.
func (z *zipTickets) sweep(now time.Time) {
	z.mu.Lock()
	defer z.mu.Unlock()
	z.purge(now)
}
