package api

// What the addon host reads of the core for the calendar sync (#68): the
// read-only marker of a token request (addon.Account.ReadOnly) and the
// server's sync generation (addon.Host.SyncGeneration), drawn again by each
// restore of a server backup.

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"fmt"

	"github.com/quelquun667/orrby/internal/db/store"
	"github.com/quelquun667/orrby/internal/storage"
)

// SyncGenerationSetting is the core's setting that holds the sync
// generation: 8 lowercase hexadecimal characters.
const SyncGenerationSetting = "sync.generation"

// SyncGeneratorSetting holds the calobj.GeneratorVersion the sync
// generation was drawn under (addonhost: renewed when it differs).
const SyncGeneratorSetting = "sync.generator"

// syncRenewedForSetting holds the storage's sweep marker that a database
// older than its storage was last given a new sync generation for (C-M1).
const syncRenewedForSetting = "sync.renewed_for_marker"

// NewSyncGeneration draws a sync generation (4 random bytes, in hex).
func NewSyncGeneration() string {
	var b [4]byte
	_, _ = rand.Read(b[:]) // crypto/rand.Read never fails (Go 1.24+)
	return hex.EncodeToString(b[:])
}

// ValidSyncGeneration reports whether s is a sync generation: exactly 8
// lowercase hexadecimal characters. Pure.
func ValidSyncGeneration(s string) bool {
	if len(s) != 8 {
		return false
	}
	for _, c := range []byte(s) {
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}

// renewSyncGeneration gives the restored database a new sync generation:
// its revisions are those of the backup, so a client synced since then
// must not take its old ETags and sync tokens for current ones. It runs on
// the restored database before it is put in place, so a restore that fails
// changes nothing; a restart never draws one again.
func renewSyncGeneration(ctx context.Context, conn *sql.DB) error {
	if _, err := conn.ExecContext(ctx, `INSERT INTO settings (key, value) VALUES (?, ?)
		ON CONFLICT (key) DO UPDATE SET value = excluded.value`, SyncGenerationSetting, NewSyncGeneration()); err != nil {
		return fmt.Errorf("renew the sync generation: %w", err)
	}
	return nil
}

// RenewSyncGeneration draws a new sync generation, for `orrby sync renew`:
// after a whole volume is put back, the database and the storage's marker
// come back together and nothing else can see it. Every device loads its
// calendars again.
func (s *Server) RenewSyncGeneration(ctx context.Context, actor string) error {
	if err := renewSyncGeneration(ctx, s.db); err != nil {
		return err
	}
	s.logger.Info("calendar sync: a new sync generation, devices load their calendars again", "by", actor)
	return nil
}

// renewSyncForOlderDatabase gives a database older than its storage (the
// copy put back by a roll back, a volume put back while the files are on
// S3: the marker names another database) a new sync generation, once for
// each marker: its revisions went back, and a device's ETags and tokens
// would be taken for current ones.
func (s *Server) renewSyncForOlderDatabase(ctx context.Context, st storage.Storage) {
	mark, err := readSweepMarker(ctx, st)
	if err != nil || mark == "" {
		return
	}
	done, err := s.sweepSetting(ctx, syncRenewedForSetting)
	if err != nil || done == mark {
		return
	}
	if err := renewSyncGeneration(ctx, s.db); err != nil {
		s.logger.Warn("calendar sync: the new sync generation could not be written", "error", err.Error())
		return
	}
	if err := s.setSweepSetting(ctx, syncRenewedForSetting, mark); err != nil {
		s.logger.Warn("calendar sync: the new sync generation could not be recorded", "error", err.Error())
	}
	s.logger.Warn("calendar sync: the database is older than the storage (a copy put back): a new sync generation, devices load their calendars again")
}

// RequestTokenReadOnly reports whether ctx is a request made with an API
// token of the account id that may only read (scope "read"). A session
// cookie, or the run of a task, is never read-only.
func RequestTokenReadOnly(ctx context.Context, id int64) bool {
	sess, _ := ctx.Value(sessionKey{}).(*session)
	return sess != nil && sess.apiToken && sess.readOnly && sess.user.ID == id
}

// ContextWithReadOnlyAPIToken is ContextWithAPIToken for a token that may
// only read, for the tests of the addon host.
func ContextWithReadOnlyAPIToken(ctx context.Context, u store.User) context.Context {
	u.IsAdmin = false
	return context.WithValue(ctx, sessionKey{}, &session{user: u, apiToken: true, readOnly: true})
}
