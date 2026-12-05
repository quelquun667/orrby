package api

// The off-site copy of a restored server is paused at its first start. The
// restored database brings the copy's setting: a server restored for a
// trial, while the old one still runs, would send its archives under the
// same prefix, and its rotation would remove the old server's. The copy
// stays off, flagged (paused_after_restore in GET /admin/backup), until an
// administrator saves it again (PUT /admin/backup/offsite), maybe with
// another prefix. A copy that was off but set up is flagged too: the form
// shows the old server's bucket and prefix, and one click on "turn on"
// would send there.

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"

	"github.com/quelquun667/orrby/internal/audit"
	"github.com/quelquun667/orrby/internal/db/store"
)

// offsitePauseAfterRestore is the setting at the first start of a restored
// server: a copy that was on, or off with a bucket set, is turned off and
// flagged; changed false when there is nothing to pause (no bucket) or it
// is already paused. Pure.
func offsitePauseAfterRestore(set offsiteSettings) (next offsiteSettings, changed bool) {
	if !set.Enabled && (set.Bucket == "" || set.PausedAfterRestore) {
		return set, false
	}
	set.Enabled, set.PausedAfterRestore = false, true
	return set, true
}

// offsiteOldServerFacts are the settings of the copy that tell what the
// old server's copies did: its last copy (with the retry it schedules), the
// bucket as that copy saw it, and its alert. A restored server has done no
// copy yet.
var offsiteOldServerFacts = []string{offsiteLastKey, offsiteBucketKey, offsiteAlertKey}

// PauseOffsiteAfterRestore runs at the first start of a restored server,
// before it serves: the off-site copy the restored database sets up is
// turned off and flagged (offsitePauseAfterRestore), and the facts of the
// old server's copies go (offsiteOldServerFacts). The notes are audit events
// written in the same transaction ("restore done" at the start of a
// restored server): they are written with the pause, or not at all.
// Running it again without notes changes nothing.
func PauseOffsiteAfterRestore(ctx context.Context, conn *sql.DB, logger *slog.Logger, notes ...audit.Event) error {
	tx, err := conn.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	q := store.New(tx)
	var next offsiteSettings
	changed := false
	raw, err := q.GetSetting(ctx, offsiteKey)
	switch {
	case errors.Is(err, sql.ErrNoRows):
	case err != nil:
		return err
	default:
		set := defaultOffsiteSettings
		if err := json.Unmarshal([]byte(raw), &set); err != nil {
			return fmt.Errorf("setting %s: %w", offsiteKey, err)
		}
		if next, changed = offsitePauseAfterRestore(set); changed {
			out, err := jsonString(next)
			if err != nil {
				return err
			}
			if err := q.SetSetting(ctx, store.SetSettingParams{Key: offsiteKey, Value: out}); err != nil {
				return err
			}
		}
	}
	for _, key := range offsiteOldServerFacts {
		if _, err := q.DeleteSetting(ctx, key); err != nil {
			return err
		}
	}
	for _, ev := range notes {
		if err := audit.Record(ctx, q, ev); err != nil {
			return fmt.Errorf("audit: %w", err)
		}
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	if changed {
		logger.Warn("off-site copy paused after a restore",
			"endpoint", next.Endpoint, "bucket", next.Bucket, "prefix", next.Prefix)
	}
	return nil
}
