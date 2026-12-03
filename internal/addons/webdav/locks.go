package webdav

import (
	"sync"
	"time"

	"golang.org/x/net/webdav"

	"github.com/quelquun667/orrby/internal/addon"
)

// Locks are what Windows, macOS and davfs2 need before they write: a LOCK
// that answers a token, UNLOCK, and the If header of the writes that
// follow. They live in memory (owner's choice of the issue: nothing to
// keep across a restart, where a client simply locks again), each person
// in their own table (the drive's paths are a person's: "/Personal" is not
// the same space for two people), at most maxLocksPerPerson at once and
// maxLocksTotal for the whole server, for at most maxLockTimeout without a
// refresh, with an owner of at most maxLockOwner bytes. They do not bind
// the web app nor the API, which have no locks.

type locks struct {
	mu     sync.Mutex
	byUser map[addon.UserID]*personLocks
	all    *lockCount
}

func newLocks() *locks {
	return &locks{byUser: map[addon.UserID]*personLocks{}, all: &lockCount{ends: map[lockKey]time.Time{}, max: maxLocksTotal}}
}

// lockKey names a lock in the whole server: tokens are only unique in
// their person's table.
type lockKey struct {
	p     *personLocks
	token string
}

// lockCount is the server's count of live locks. Its mutex is always taken
// after a person's, never before.
type lockCount struct {
	mu   sync.Mutex
	ends map[lockKey]time.Time
	max  int
}

// full prunes the locks that ended and reports whether no new one fits.
// Called with mu held.
func (c *lockCount) full(now time.Time) bool {
	if len(c.ends) < c.max {
		return false
	}
	for k, end := range c.ends {
		if !now.Before(end) {
			delete(c.ends, k)
		}
	}
	return len(c.ends) >= c.max
}

func (c *lockCount) drop(k lockKey) {
	c.mu.Lock()
	delete(c.ends, k)
	c.mu.Unlock()
}

func (c *lockCount) set(k lockKey, end time.Time) {
	c.mu.Lock()
	c.ends[k] = end
	c.mu.Unlock()
}

// lockOwner is the owner XML a lock keeps: as sent up to maxLockOwner
// bytes, none beyond. Pure.
func lockOwner(x string) string {
	if len(x) > maxLockOwner {
		return ""
	}
	return x
}

// of returns the lock table of a person.
func (l *locks) of(id addon.UserID) webdav.LockSystem {
	l.mu.Lock()
	defer l.mu.Unlock()
	p := l.byUser[id]
	if p == nil {
		p = &personLocks{ls: webdav.NewMemLS(), held: map[string]time.Time{}, all: l.all}
		l.byUser[id] = p
	}
	return p
}

// personLocks bounds a webdav.MemLS: how many locks, and for how long.
type personLocks struct {
	ls   webdav.LockSystem
	mu   sync.Mutex
	held map[string]time.Time // token: when it ends
	all  *lockCount
}

func (p *personLocks) prune(now time.Time) {
	for t, end := range p.held {
		if !now.Before(end) {
			delete(p.held, t)
			p.all.drop(lockKey{p, t})
		}
	}
}

func (p *personLocks) Confirm(now time.Time, name0, name1 string, conditions ...webdav.Condition) (func(), error) {
	return p.ls.Confirm(now, name0, name1, conditions...)
}

func (p *personLocks) Create(now time.Time, details webdav.LockDetails) (string, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.prune(now)
	if len(p.held) >= maxLocksPerPerson {
		return "", webdav.ErrLocked
	}
	// The server's count is checked and grown in one step, so that two
	// people never both take the last place.
	p.all.mu.Lock()
	defer p.all.mu.Unlock()
	if p.all.full(now) {
		return "", webdav.ErrLocked
	}
	details.Duration = lockTimeout(details.Duration)
	details.OwnerXML = lockOwner(details.OwnerXML)
	token, err := p.ls.Create(now, details)
	if err == nil {
		end := now.Add(details.Duration)
		p.held[token] = end
		p.all.ends[lockKey{p, token}] = end
	}
	return token, err
}

func (p *personLocks) Refresh(now time.Time, token string, duration time.Duration) (webdav.LockDetails, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	duration = lockTimeout(duration)
	d, err := p.ls.Refresh(now, token, duration)
	if err == nil {
		p.held[token] = now.Add(duration)
		p.all.set(lockKey{p, token}, now.Add(duration))
	}
	return d, err
}

func (p *personLocks) Unlock(now time.Time, token string) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	delete(p.held, token)
	p.all.drop(lockKey{p, token})
	return p.ls.Unlock(now, token)
}
