package api

// The off-site copy of a restored server is paused at its first start. The
// restored database brings the copy's setting: a server restored for a
// trial, while the old one still runs, would send its archives under the
// same prefix, and its rotation would remove the old server's. The copy
// stays off, flagged (paused_after_restore in GET /admin/backup), until an
// administrator saves it again (PUT /admin/backup/offsite), maybe with
// another prefix.

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"

	"github.com/quelquun667/orrby/internal/db/store"
)

// offsitePauseAfterRestore is the setting at the first start of a restored
// server: a copy that was on is turned off and flagged; changed false when
// it was already off. Pure.
func offsitePauseAfterRestore(set offsiteSettings) (next offsiteSettings, changed bool) {
	if !set.Enabled {
		return set, false
	}
	set.Enabled, set.PausedAfterRestore = false, true
	return set, true
}

// PauseOffsiteAfterRestore runs at the first start of a restored server,
// before it serves: the off-site copy the restored database turns on is
// turned off and flagged, and its alert goes (a setting turned off clears
// it, as PUT does). A copy that was off is left as it is.
func PauseOffsiteAfterRestore(ctx context.Context, conn *sql.DB, logger *slog.Logger) error {
	tx, err := conn.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	q := store.New(tx)
	raw, err := q.GetSetting(ctx, offsiteKey)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	set := defaultOffsiteSettings
	if err := json.Unmarshal([]byte(raw), &set); err != nil {
		return fmt.Errorf("setting %s: %w", offsiteKey, err)
	}
	next, changed := offsitePauseAfterRestore(set)
	if !changed {
		return nil
	}
	out, err := jsonString(next)
	if err != nil {
		return err
	}
	if err := q.SetSetting(ctx, store.SetSettingParams{Key: offsiteKey, Value: out}); err != nil {
		return err
	}
	if _, err := q.DeleteSetting(ctx, offsiteAlertKey); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	logger.Warn("off-site copy paused after a restore",
		"endpoint", next.Endpoint, "bucket", next.Bucket, "prefix", next.Prefix)
	return nil
}
