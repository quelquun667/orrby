package api

import (
	"context"
	"database/sql"
	"errors"

	"github.com/quelquun667/orrby/internal/db/store"
	"github.com/quelquun667/orrby/internal/storagemove"
)

// moveBeforeSwitch returns the open move when it is before switched (the
// source is in use): GetOpenStorageMove, then storagemove.BeforeSwitch.
// ok false when there is none, or when it is switched or later. On an error
// of the database ok is true, with the error: the answer is the closed one,
// as if a move were open.
//
// It is the only reader of GetOpenStorageMove in internal/api: the guards
// of the sweep, the backup, the vault, the S3 keys and the limit of an
// object read the move through it. An error of the database never reads as
// "no move": a caller that tests ok before err still stops (the sweep does
// not run, the backup is refused).
func (s *Server) moveBeforeSwitch(ctx context.Context) (m store.StorageMove, ok bool, err error) {
	m, err = s.q.GetOpenStorageMove(ctx)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return store.StorageMove{}, false, nil
	case err != nil:
		return store.StorageMove{}, true, err
	}
	if !storagemove.BeforeSwitch(storagemove.State(m.State)) {
		return m, false, nil
	}
	return m, true, nil
}
