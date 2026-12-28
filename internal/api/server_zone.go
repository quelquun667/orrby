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

	"github.com/quelquun667/orrby/internal/audit"
	"github.com/quelquun667/orrby/internal/db/store"
	"github.com/quelquun667/orrby/internal/serverzone"
)

// ApplyServerZone puts the server's zone in effect (serverzone.Set), from
// the setting server_time_zone and the machine's zone, and logs it. Called
// by internal/app at every start, after the migrations and before the
// background tasks and the HTTP server: the lines logged before it are in
// the machine's zone.
//
// A server installed before the setting (the key missing, setup_done
// there) notes the value serverzone.ForExistingInstall gives, once: it
// keeps the time it had. A server not yet installed notes nothing; the
// setup writes FollowMachine.
func ApplyServerZone(ctx context.Context, database *sql.DB, logger *slog.Logger) error {
	tz, tzSet := serverzone.TZ()
	return applyServerZone(ctx, database, logger, zoneEnv{machine: serverzone.ThisMachine(time.Now()), tzSet: tzSet, tz: tz})
}

// zoneEnv is what a start reads of the machine: its zone and TZ.
type zoneEnv struct {
	machine serverzone.Machine
	tzSet   bool
	tz      string
}

// applyServerZone is ApplyServerZone with the machine given.
func applyServerZone(ctx context.Context, database *sql.DB, logger *slog.Logger, env zoneEnv) error {
	q := store.New(database)
	st := serverzone.Stored{TZSet: env.tzSet, TZ: env.tz}
	var err error
	if st.Value, st.HasValue, err = storedSetting(ctx, q, serverzone.SettingKey); err != nil {
		return fmt.Errorf("read the server's time zone: %w", err)
	}
	if st.Installed, err = isSetupDone(ctx, q); err != nil {
		return fmt.Errorf("read the server's time zone: %w", err)
	}
	b := serverzone.AtStart(st, env.machine)
	if b.Noted {
		if err := q.SetSetting(ctx, store.SetSettingParams{Key: serverzone.SettingKey, Value: b.Value}); err != nil {
			return fmt.Errorf("note the server's time zone: %w", err)
		}
	}
	serverzone.Set(b.Loc)
	if b.Refused != "" {
		logger.Warn("server time zone: the stored zone is not one this version accepts, so Orrby follows the machine's zone",
			"stored", b.Refused, "machine", env.machine.Label)
	}
	logger.Info("server time zone", "value", b.Value, "label", b.Label, "source", b.Source, "noted", b.Noted)
	return noteMachineZone(ctx, database, logger, env.machine, b.Value == serverzone.FollowMachine && st.Installed)
}

// noteMachineZone keeps the machine's zone of this start (serverzone.MachineKey).
// When it is not the one of the last start and the server follows the machine,
// its times moved without anyone asking: that goes to the logs (Warn) and to the
// audit log (setting.update, no actor). The first start writes the key and
// nothing else, and so does a server not installed yet: no administrator
// exists to read the alert, and the setup is still to come.
func noteMachineZone(ctx context.Context, database *sql.DB, logger *slog.Logger, m serverzone.Machine, follows bool) error {
	now := m.Signature()
	tx, err := database.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("note the machine's time zone: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	q := store.New(database).WithTx(tx)
	old, had, err := storedSetting(ctx, q, serverzone.MachineKey)
	if err != nil || (had && old == now) {
		return err
	}
	if had && follows {
		ev := settingEvent(serverzone.MachineKey, old, true, now, true)
		ev.At = time.Now()
		if err := audit.Record(ctx, q, ev); err != nil {
			return fmt.Errorf("note the machine's time zone: %w", err)
		}
	}
	if err := q.SetSetting(ctx, store.SetSettingParams{Key: serverzone.MachineKey, Value: now}); err != nil {
		return fmt.Errorf("note the machine's time zone: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("note the machine's time zone: %w", err)
	}
	if had && follows {
		logger.Warn("server time zone: the machine's zone changed since the last start, so the server's times moved with it", "from", old, "to", now)
	}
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
