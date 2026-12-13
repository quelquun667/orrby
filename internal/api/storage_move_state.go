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
// ok false when there is none, or when it is switched or later.
//
// It is the only reader of GetOpenStorageMove in internal/api: the guards
// of the sweep, the backup, the vault, the S3 keys and the limit of an
// object read the move through it. On an error of the database, the
// caller behaves as if a move were open (the sweep does not run, the
// backup is refused), never the reverse.
func (s *Server) moveBeforeSwitch(ctx context.Context) (m store.StorageMove, ok bool, err error) {
	m, err = s.q.GetOpenStorageMove(ctx)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return store.StorageMove{}, false, nil
	case err != nil:
		return store.StorageMove{}, false, err
	}
	if !storagemove.BeforeSwitch(storagemove.State(m.State)) {
		return m, false, nil
	}
	return m, true, nil
}
