// Package inflight ends what an account's old state let in (#329).
//
// The session middleware reads a session before the handler reads the
// request's body, which may take up to the server's read timeout (60 s): a
// request let in by a session that is ended meanwhile (a new password, a
// disabled or deleted account, an administrator demoted, two-step sign-in
// turned on or off, a sign-out) would still write in its name. The Gate keeps
// the requests in flight per account; every change of that state goes
// through it (EndSessions, AccountChanged), in the transaction that writes
// it, and cancels the context of the requests in flight it concerns. Their
// transactions take that context (BeginTx), so they fail: no write made in
// the name of a session commits after the session ended.
//
// The order that makes it hold, with SQLite's single writer (BEGIN
// IMMEDIATE):
//   - the middleware takes a Ticket before it reads the session, and enters
//     the request once it knows the account;
//   - a change, inside its transaction (it holds the write lock), cancels the
//     requests already entered and marks the account as changing;
//   - when the transaction is over (Track's end), the mark is lifted and the
//     change gets a new generation: a request whose ticket is older than it
//     read the session before the commit, and is cancelled as it enters,
//     as is any request entering while the mark is on.
//
// So a request that is not cancelled read the account after the change was
// committed, or committed its own writes before the change began (and the
// change sees them).
//
// A handler may write with a context detached from the request
// (context.WithoutCancel: a mounted space's disk and its index move
// together, a finished upload is stored even if the client hangs up). Such
// a context is never cancelled, but it still carries the request: RunTx
// asks Ended at the head of every transaction, under the write lock, so a
// request that a change ended writes nothing, detached or not. Cleanup
// detaches a context from its request for the work that must run anyway
// (the cleanup of a failed write, an audit line of what is done).
//
// Withdrawing the administrator role (Scope.AdminOnly) ends only the
// requests that were let in as an administrator (UseAdmin); the person's
// other requests go on, and one that asks UseAdmin afterwards is refused.
package inflight

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"sync"

	"github.com/quelquun667/orrby/internal/db/store"
)

// ErrEnded is the cause of a request's context cancelled by a change of
// its account.
var ErrEnded = errors.New("the session or the account changed while the request was in flight")

// ErrAdminWithdrawn is the cause of a request let in as an administrator
// whose role was withdrawn while it ran; errors.Is(it, ErrEnded) holds.
var ErrAdminWithdrawn = fmt.Errorf("%w: the administrator role was withdrawn", ErrEnded)

// errUntracked is returned by a change asked in a transaction the Gate does
// not track: it could not lift its mark when the transaction ends.
var errUntracked = errors.New("inflight: account change outside a tracked transaction (use Gate.Track or Gate.RunTx)")

// Scope says which requests in flight a change concerns.
type Scope struct {
	// UserID is the account; 0 with Session: whoever holds that session.
	UserID int64
	// Session, when set, limits the change to that session's requests.
	Session []byte
	// Keep is a session whose requests go on (the caller's own, when it
	// ends the other sessions).
	Keep []byte
	// Tokens: the requests let in by an API token are concerned too (a
	// change that revokes the tokens, or a disabled or deleted account).
	Tokens bool
	// TokenID, when set, limits the change to the requests of that API
	// token (its revocation).
	TokenID int64
	// AdminOnly limits the change to what the administrator role let in
	// (its withdrawal): see UseAdmin.
	AdminOnly bool
}

func (s Scope) matches(r *request) bool {
	if s.UserID != 0 && r.user != s.UserID {
		return false
	}
	if s.TokenID != 0 {
		return r.session == nil && r.token == s.TokenID
	}
	if s.AdminOnly {
		return r.session != nil
	}
	if s.Session != nil {
		return r.session != nil && bytes.Equal(r.session, s.Session)
	}
	if r.session == nil {
		return s.Tokens
	}
	return s.Keep == nil || !bytes.Equal(r.session, s.Keep)
}

type request struct {
	g       *Gate
	user    int64
	session []byte // nil: an API token
	token   int64  // the API token's id, 0 for a session
	cancel  context.CancelCauseFunc
	// Under g.mu. ended is the cause once a change ended the request: it
	// outlives context.WithoutCancel, which drops the cancellation.
	ended error
	// usesAdmin: the request was let in as an administrator (UseAdmin);
	// adminGone: the role was withdrawn since the session was read.
	usesAdmin, adminGone bool
}

// endLocked ends r with cause; g.mu is held.
func (r *request) endLocked(cause error) {
	if r.ended == nil {
		r.ended = cause
	}
	r.cancel(cause)
}

// hitLocked applies a change of scope c to r, which it matches; g.mu is
// held. It reports whether r ended.
func (r *request) hitLocked(c Scope) bool {
	if !c.AdminOnly {
		r.endLocked(ErrEnded)
		return true
	}
	r.adminGone = true
	if r.usesAdmin {
		r.endLocked(ErrAdminWithdrawn)
		return true
	}
	return false
}

// record is a change: active while its transaction runs, then kept as long
// as a ticket older than its generation is out.
type record struct {
	scope  Scope
	gen    uint64
	active bool
}

// Gate keeps the requests in flight and the changes. The zero value is not
// usable: use New. Its memory is the requests in flight, the tickets out
// (one per request in the middleware) and the changes of the last instants.
type Gate struct {
	mu      sync.Mutex
	gen     uint64
	tickets map[uint64]int
	reqs    map[*request]struct{}
	changes []*record
	txs     map[*sql.Tx][]*record
}

// New returns an empty Gate.
func New() *Gate {
	return &Gate{tickets: map[uint64]int{}, reqs: map[*request]struct{}{}, txs: map[*sql.Tx][]*record{}}
}

type ctxKey struct{}

// Ticket is taken before a request's session is read. Release it if the
// request is not entered (Release after Enter does nothing).
type Ticket struct {
	g    *Gate
	gen  uint64
	done bool
}

// Ticket takes a ticket at the current generation.
func (g *Gate) Ticket() *Ticket {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.tickets[g.gen]++
	return &Ticket{g: g, gen: g.gen}
}

// Release gives the ticket back.
func (t *Ticket) Release() {
	t.g.mu.Lock()
	defer t.g.mu.Unlock()
	t.releaseLocked()
}

func (t *Ticket) releaseLocked() {
	if t.done {
		return
	}
	t.done = true
	if t.g.tickets[t.gen]--; t.g.tickets[t.gen] <= 0 {
		delete(t.g.tickets, t.gen)
	}
	t.g.pruneLocked()
}

// Enter registers the request of ctx as one of user's, let in by session
// (nil: an API token), with the ticket taken before the session was read.
// It returns the request's context, cancelled with ErrEnded by a change
// that concerns it; already cancelled when a change began since the ticket
// or is still running. leave must run when the request ends.
func (g *Gate) Enter(ctx context.Context, t *Ticket, user int64, session []byte) (context.Context, func()) {
	return g.enter(ctx, t, &request{user: user, session: bytes.Clone(session)})
}

// EnterToken is Enter for a request let in by the API token tokenID.
func (g *Gate) EnterToken(ctx context.Context, t *Ticket, user, tokenID int64) (context.Context, func()) {
	return g.enter(ctx, t, &request{user: user, token: tokenID})
}

func (g *Gate) enter(ctx context.Context, t *Ticket, r *request) (context.Context, func()) {
	ctx, cancel := context.WithCancelCause(ctx)
	r.g, r.cancel = g, cancel
	ctx = context.WithValue(ctx, ctxKey{}, r)
	g.mu.Lock()
	defer g.mu.Unlock()
	// The ticket is given back after the check: it keeps the changes
	// newer than it from being pruned.
	defer t.releaseLocked()
	for _, c := range g.changes {
		if (c.active || c.gen > t.gen) && c.scope.matches(r) && r.hitLocked(c.scope) {
			return ctx, func() {}
		}
	}
	g.reqs[r] = struct{}{}
	// leave forgets the request without cancelling its context: the
	// server cancels it once the handler returns, and work the handler
	// handed on with it keeps the context it had.
	return ctx, func() {
		g.mu.Lock()
		delete(g.reqs, r)
		g.mu.Unlock()
	}
}

// Ended reports whether the request of ctx was ended by a change of its
// account, even when ctx was detached from it (context.WithoutCancel).
func Ended(ctx context.Context) bool {
	return Cause(ctx) != nil
}

// Cause is why the request of ctx was ended (ErrEnded, ErrAdminWithdrawn),
// or nil.
func Cause(ctx context.Context) error {
	if c := context.Cause(ctx); errors.Is(c, ErrEnded) {
		return c
	}
	r, _ := ctx.Value(ctxKey{}).(*request)
	if r == nil {
		return nil
	}
	r.g.mu.Lock()
	defer r.g.mu.Unlock()
	return r.ended
}

// Cleanup is ctx detached from its request and from its cancellation, for
// the work that runs whatever happened to the request (the cleanup of a
// failed write, an audit line of a change already made): RunTx does not
// refuse it.
func Cleanup(ctx context.Context) context.Context {
	return context.WithValue(context.WithoutCancel(ctx), ctxKey{}, (*request)(nil))
}

// AdminWithdrawn reports whether the administrator role of the request of
// ctx was withdrawn since its session was read, without marking it: for a
// decision made inside a write transaction (the effective access), which a
// withdrawal cannot interleave with.
func AdminWithdrawn(ctx context.Context) bool {
	r, _ := ctx.Value(ctxKey{}).(*request)
	if r == nil {
		return false
	}
	r.g.mu.Lock()
	defer r.g.mu.Unlock()
	return r.adminGone
}

// UseAdmin is asked where the administrator role lets the request of ctx
// in (requireAdmin and the like). It reports false when the role was
// withdrawn since the session was read: the caller refuses as if the
// person were not an administrator. Otherwise the request is marked, and
// a withdrawal of the role ends it (ErrAdminWithdrawn). A context the gate
// does not follow (no request) is let in.
func UseAdmin(ctx context.Context) bool {
	r, _ := ctx.Value(ctxKey{}).(*request)
	if r == nil {
		return true
	}
	r.g.mu.Lock()
	defer r.g.mu.Unlock()
	if r.adminGone || r.ended != nil {
		return false
	}
	r.usesAdmin = true
	return true
}

// Track marks tx as one the changes may run in; end must run once tx is
// committed or rolled back (RunTx does both).
func (g *Gate) Track(tx *sql.Tx) (end func()) {
	g.mu.Lock()
	g.txs[tx] = nil
	g.mu.Unlock()
	return func() {
		g.mu.Lock()
		defer g.mu.Unlock()
		recs := g.txs[tx]
		delete(g.txs, tx)
		if len(recs) == 0 {
			return
		}
		g.gen++
		for _, c := range recs {
			c.active = false
			c.gen = g.gen
		}
		g.pruneLocked()
	}
}

// RunTx runs fn in a write transaction of db that Track follows.
func (g *Gate) RunTx(ctx context.Context, db *sql.DB, fn func(tx *sql.Tx) error) error {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin transaction: %w", err)
	}
	defer g.Track(tx)()
	// Asked under the write lock (BEGIN IMMEDIATE), which a change holds
	// while it ends requests: either the change committed and ended the
	// request, or the change waits for this transaction (#329, #352).
	if err := Cause(ctx); err != nil {
		return errors.Join(err, tx.Rollback())
	}
	if err := fn(tx); err != nil {
		return errors.Join(err, tx.Rollback())
	}
	return tx.Commit()
}

// AccountChanged is the change of what lets scope's requests in, written
// by the caller in tx after it: the requests in flight it concerns are
// cancelled (never the one of ctx, which makes the change), and those that
// enter before tx is over are too. It writes nothing itself. Call it in
// the transaction that writes the change; tx must be tracked.
func (g *Gate) AccountChanged(ctx context.Context, tx *sql.Tx, scope Scope) error {
	if scope.UserID == 0 && scope.Session == nil && scope.TokenID == 0 {
		return errors.New("inflight: a change names an account, a session or a token")
	}
	self, _ := ctx.Value(ctxKey{}).(*request)
	g.mu.Lock()
	defer g.mu.Unlock()
	recs, ok := g.txs[tx]
	if !ok {
		return errUntracked
	}
	c := &record{scope: scope, active: true}
	g.txs[tx] = append(recs, c)
	g.changes = append(g.changes, c)
	for r := range g.reqs {
		if r != self && scope.matches(r) && r.hitLocked(scope) {
			delete(g.reqs, r)
		}
	}
	return nil
}

// EndSessions is the one way to end sessions (#329): it cancels the
// requests in flight they let in (AccountChanged), then deletes them in tx:
// scope.Session alone, or the account's sessions but scope.Keep. The
// tokens, when scope.Tokens is set, are the caller's to revoke.
func (g *Gate) EndSessions(ctx context.Context, tx *sql.Tx, scope Scope) error {
	if err := g.AccountChanged(ctx, tx, scope); err != nil {
		return err
	}
	q := store.New(tx)
	switch {
	case scope.Session != nil:
		return q.DeleteSession(ctx, scope.Session)
	case scope.Keep != nil:
		_, err := q.DeleteOtherUserSessions(ctx, store.DeleteOtherUserSessionsParams{UserID: scope.UserID, KeepTokenHash: scope.Keep})
		return err
	default:
		_, err := q.DeleteUserSessions(ctx, scope.UserID)
		return err
	}
}

// RenewSession gives the live session old the token hash renewed, in tx
// (#329): a copy of its row (same account, expiry, creation time and
// device) under renewed, and old deleted, so a copy of the old cookie no
// longer lets anyone in. It returns sql.ErrNoRows when old is gone or
// expired. The requests in flight of old end with it, but the one of ctx,
// which makes the change and goes on: a copy of the cookie (the stolen one
// the renewal is there to kill) holds the same session, so a request of
// that copy held across the change (a token asked for with a slow body)
// must not finish after it. The person's own other requests of the moment
// end too (an upload or a socket in another tab of the same browser): tus
// resumes the upload and the front opens the socket again, with the new
// cookie (owner's decision, 2026-11-28). The caller ends the other
// sessions with EndSessions in the same tx.
//
// confirmedAt is when the person typed their password for the change (0:
// not in this session); the copy is confirmed at the later of it and the
// old session's confirmation (#329, confirmed_at).
func (g *Gate) RenewSession(ctx context.Context, tx *sql.Tx, old, renewed []byte, now, confirmedAt int64) (store.Session, error) {
	if err := g.AccountChanged(ctx, tx, Scope{Session: old}); err != nil {
		return store.Session{}, err
	}
	q := store.New(tx)
	was, err := q.GetSessionByTokenHash(ctx, store.GetSessionByTokenHashParams{TokenHash: old, Now: now})
	if err != nil {
		return store.Session{}, err
	}
	if was.ConfirmedAt.Valid && was.ConfirmedAt.Int64 > confirmedAt {
		confirmedAt = was.ConfirmedAt.Int64
	}
	row, err := q.ReplaceSession(ctx, store.ReplaceSessionParams{NewTokenHash: renewed, OldTokenHash: old, Now: now,
		ConfirmedAt: sql.NullInt64{Int64: confirmedAt, Valid: confirmedAt > 0}})
	if err != nil {
		return store.Session{}, err
	}
	return row, q.DeleteSession(ctx, old)
}

// pruneLocked forgets the changes no request can still be concerned by:
// over, and with no ticket out older than them.
func (g *Gate) pruneLocked() {
	oldest, any := uint64(0), false
	for gen := range g.tickets {
		if !any || gen < oldest {
			oldest, any = gen, true
		}
	}
	kept := g.changes[:0]
	for _, c := range g.changes {
		if c.active || (any && c.gen > oldest) {
			kept = append(kept, c)
		}
	}
	clear(g.changes[len(kept):])
	g.changes = kept
}
