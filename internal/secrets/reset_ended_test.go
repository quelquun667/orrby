package secrets

import (
	"context"
	"database/sql"
	"errors"
	"testing"

	"github.com/quelquun667/orrby/internal/inflight"
)

// #329: a reset asked by a request that a change of its account ended
// erases nothing, even on a context detached from the request (the vault
// reset route runs it so, to rebuild the storage whatever the client does).
func TestResetOfAnEndedRequestErasesNothing(t *testing.T) {
	e := newEnv(t)
	withSecret(t, e)
	s := e.open(t)
	g := inflight.New()
	req, leave := g.Enter(context.Background(), g.Ticket(), 1, []byte("a session"))
	defer leave()
	if !inflight.UseAdmin(req) {
		t.Fatal("the request was not let in as an administrator")
	}
	if err := g.RunTx(context.Background(), e.db, func(tx *sql.Tx) error {
		return g.AccountChanged(context.Background(), tx, inflight.Scope{UserID: 1, AdminOnly: true})
	}); err != nil {
		t.Fatal(err)
	}
	err := s.Reset(context.WithoutCancel(req))
	if !errors.Is(err, inflight.ErrAdminWithdrawn) {
		t.Errorf("Reset() error = %v, want ErrAdminWithdrawn", err)
	}
	if v := e.raw(t, "s3.main.secret"); len(v) == 0 {
		t.Error("the stored secret was erased")
	}
	// The same reset of a live request erases.
	if err := s.Reset(context.Background()); err != nil {
		t.Fatal(err)
	}
	var n int
	if err := e.db.QueryRowContext(t.Context(), `SELECT count(*) FROM secrets WHERE name = 's3.main.secret'`).Scan(&n); err != nil || n != 0 {
		t.Errorf("after a live reset: %d secret(s) left, err %v", n, err)
	}
}
