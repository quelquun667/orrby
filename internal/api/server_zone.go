package api

// The server's time zone (#168, internal/serverzone): put in effect at
// every start (ApplyServerZone, called by internal/app).

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/quelquun667/orrby/internal/db/store"
	"github.com/quelquun667/orrby/internal/serverzone"
)

// ApplyServerZone puts the server's zone in effect (serverzone.Set), from
// the setting server_time_zone and the machine's zone, and logs it. Called
// by internal/app at every start, after the migrations and before the
// background tasks and the HTTP server: the lines logged before it are in
// the machine's zone.
func ApplyServerZone(ctx context.Context, database *sql.DB, logger *slog.Logger) error {
	return applyServerZone(ctx, database, logger, serverzone.ThisMachine(time.Now()))
}

// applyServerZone is ApplyServerZone with the machine's zone m given.
func applyServerZone(ctx context.Context, database *sql.DB, logger *slog.Logger, m serverzone.Machine) error {
	q := store.New(database)
	var st serverzone.Stored
	var err error
	if st.Value, st.HasValue, err = storedSetting(ctx, q, serverzone.SettingKey); err != nil {
		return fmt.Errorf("read the server's time zone: %w", err)
	}
	b := serverzone.AtStart(st, m)
	serverzone.Set(b.Loc)
	if b.Refused != "" {
		logger.Warn("server time zone: the stored zone is not one this version accepts, so Orrby follows the machine's zone",
			"stored", b.Refused, "machine", m.Label)
	}
	logger.Info("server time zone", "value", b.Value, "label", b.Label, "source", b.Source)
	return nil
}

// storedSetting is the setting key, and whether it is there.
func storedSetting(ctx context.Context, q *store.Queries, key string) (string, bool, error) {
	v, err := q.GetSetting(ctx, key)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	return v, err == nil, err
}
