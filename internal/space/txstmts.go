package space

import (
	"context"
	"database/sql"

	"github.com/quelquun667/orrby/internal/db/store"
)

// txStmts runs the queries of one transaction through statements prepared
// once in it, then reused (issue #147). A statement that writes nodes is
// compiled along with the triggers on nodes (the name index, the change
// feed, the links, the previews, the hashes): compiling them again for each
// item cost more than writing it, and Apply writes a folder's items with
// the same few statements. SQLite keeps the triggers compiled in the
// prepared statement; it compiles it again by itself when the schema
// changed.
//
// The statements are closed with the transaction (Commit or Rollback). Not
// safe for concurrent use, and the rows of a query must be closed before
// the same query runs again, as the store's methods do.
type txStmts struct {
	tx    *sql.Tx
	stmts map[string]*sql.Stmt
}

var _ store.DBTX = (*txStmts)(nil)

func newTxStmts(tx *sql.Tx) *txStmts {
	return &txStmts{tx: tx, stmts: map[string]*sql.Stmt{}}
}

// stmt returns the statement of query, prepared on first use.
func (c *txStmts) stmt(ctx context.Context, query string) (*sql.Stmt, error) {
	if s, ok := c.stmts[query]; ok {
		return s, nil
	}
	s, err := c.tx.PrepareContext(ctx, query)
	if err != nil {
		return nil, err
	}
	c.stmts[query] = s
	return s, nil
}

func (c *txStmts) ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error) {
	s, err := c.stmt(ctx, query)
	if err != nil {
		return nil, err
	}
	return s.ExecContext(ctx, args...)
}

func (c *txStmts) PrepareContext(ctx context.Context, query string) (*sql.Stmt, error) {
	return c.stmt(ctx, query)
}

func (c *txStmts) QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error) {
	s, err := c.stmt(ctx, query)
	if err != nil {
		return nil, err
	}
	return s.QueryContext(ctx, args...)
}

func (c *txStmts) QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row {
	s, err := c.stmt(ctx, query)
	if err != nil {
		// Only database/sql makes a *sql.Row that carries an error: the
		// transaction prepares the query again and returns it.
		return c.tx.QueryRowContext(ctx, query, args...)
	}
	return s.QueryRowContext(ctx, args...)
}
