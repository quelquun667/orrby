package filecryptmove

import (
	"context"
	"errors"

	"github.com/quelquun667/orrby/internal/db/store"
	"github.com/quelquun667/orrby/internal/storage"
)

// errStopped: the round stopped on a pause.
var errStopped = errors.New("filecryptmove: stopped")

// round handles the keys not handled yet.
func (e *Engine) round(ctx context.Context, raw storage.RawObjects, row store.FilesCrypt) (int, error) {
	return 0, nil
}
