package inflight

import (
	"context"
	"database/sql"
	"errors"
	"testing"
)

func ended(ctx context.Context) bool { return ctx.Err() != nil && Ended(ctx) }

// enter is a request of user on session (nil: a token) let in now.
func enter(g *Gate, user int64, session []byte) (context.Context, func()) {
	return g.Enter(context.Background(), g.Ticket(), user, session)
}

func TestChangeCancelsTheRequestsItConcerns(t *testing.T) {
	g := New()
	a, _ := enter(g, 1, []byte("a"))
	b, _ := enter(g, 1, []byte("b"))
	tok, _ := enter(g, 1, nil)
	other, _ := enter(g, 2, []byte("c"))
	self, _ := enter(g, 1, []byte("b"))
	tx := new(sql.Tx)
	end := g.Track(tx)
	if err := g.AccountChanged(self, tx, Scope{UserID: 1, Keep: []byte("b")}); err != nil {
		t.Fatal(err)
	}
	end()
	if !ended(a) {
		t.Error("another session's request goes on")
	}
	if ended(b) || ended(self) {
		t.Error("the kept session's requests ended")
	}
	if ended(tok) {
		t.Error("a token's request ended by a change that keeps the tokens")
	}
	if ended(other) {
		t.Error("another account's request ended")
	}
}

func TestChangeWithTokensAndOneSession(t *testing.T) {
	g := New()
	tok, _ := enter(g, 1, nil)
	a, _ := enter(g, 1, []byte("a"))
	b, _ := enter(g, 1, []byte("b"))
	tx := new(sql.Tx)
	end := g.Track(tx)
	if err := g.AccountChanged(context.Background(), tx, Scope{Session: []byte("a")}); err != nil {
		t.Fatal(err)
	}
	if !ended(a) || ended(b) || ended(tok) {
		t.Errorf("one session's end: a %v, b %v, token %v", ended(a), ended(b), ended(tok))
	}
	if err := g.AccountChanged(context.Background(), tx, Scope{UserID: 1, Tokens: true}); err != nil {
		t.Fatal(err)
	}
	end()
	if !ended(b) || !ended(tok) {
		t.Errorf("all with tokens: b %v, token %v", ended(b), ended(tok))
	}
}

// The race the ticket closes: a request that read the session before the
// change committed, and enters while it runs or after it, is cancelled;
// one whose ticket is newer than the change's end goes on.
func TestEnterAcrossAChange(t *testing.T) {
	g := New()
	early := g.Ticket() // read the session before the change
	tx := new(sql.Tx)
	end := g.Track(tx)
	if err := g.AccountChanged(context.Background(), tx, Scope{UserID: 1}); err != nil {
		t.Fatal(err)
	}
	during := g.Ticket() // read the session while the change runs
	if ctx, _ := g.Enter(context.Background(), g.Ticket(), 1, []byte("x")); !ended(ctx) {
		t.Error("a request entering while the change runs goes on")
	}
	end()
	if ctx, _ := g.Enter(context.Background(), early, 1, []byte("x")); !ended(ctx) {
		t.Error("a request with a ticket from before the change goes on")
	}
	if ctx, _ := g.Enter(context.Background(), during, 1, []byte("x")); !ended(ctx) {
		t.Error("a request with a ticket from during the change goes on")
	}
	if ctx, _ := g.Enter(context.Background(), g.Ticket(), 1, []byte("x")); ended(ctx) {
		t.Error("a request let in after the change ended")
	}
	if ctx, _ := g.Enter(context.Background(), g.Ticket(), 2, []byte("y")); ended(ctx) {
		t.Error("another account's request ended")
	}
	if len(g.changes) != 0 || len(g.tickets) != 0 {
		t.Errorf("left behind: %d changes, %d tickets", len(g.changes), len(g.tickets))
	}
}

func TestChangeOutsideATrackedTransaction(t *testing.T) {
	g := New()
	if err := g.AccountChanged(context.Background(), new(sql.Tx), Scope{UserID: 1}); !errors.Is(err, errUntracked) {
		t.Fatalf("err = %v, want errUntracked", err)
	}
	if err := g.AccountChanged(context.Background(), new(sql.Tx), Scope{}); err == nil {
		t.Fatal("a change that names nothing was taken")
	}
}

func TestLeaveForgetsTheRequest(t *testing.T) {
	g := New()
	ctx, leave := enter(g, 1, []byte("a"))
	leave()
	if len(g.reqs) != 0 {
		t.Fatalf("%d requests left", len(g.reqs))
	}
	if Ended(ctx) {
		t.Fatal("a request that ended by itself reads as ended by a change")
	}
}

// The request that makes a change is never ended by it, even when the
// change's scope covers it (#352, review finding 5): otherwise a sign-in
// again that ends a stolen session would fail, and the session survive.
func TestChangeSparesTheRequestThatMakesIt(t *testing.T) {
	g := New()
	self, _ := enter(g, 1, []byte("a"))
	other, _ := enter(g, 1, []byte("a"))
	tx := new(sql.Tx)
	end := g.Track(tx)
	if err := g.AccountChanged(self, tx, Scope{UserID: 1, Tokens: true}); err != nil {
		t.Fatal(err)
	}
	end()
	if Ended(self) || self.Err() != nil {
		t.Error("the request that made the change was ended by it")
	}
	if !ended(other) {
		t.Error("another request of the same session went on")
	}
}
