package history

import "context"

// PrunedAtCap is the bytes of old versions the purge would delete under
// the common cap cap (the spaces without a quota), for the confirmation of
// a storage move whose default cap changes (1.10.0).
//
// Provisional body (0, nil) laid by the move's core so that the API
// compiles against it; the WRITES work of 1.10.0 fills it.
func (k *Keeper) PrunedAtCap(ctx context.Context, cap int64) (int64, error) {
	_, _ = ctx, cap
	return 0, nil
}
