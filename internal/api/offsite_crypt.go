package api

import (
	"context"

	"github.com/quelquun667/orrby/internal/audit"
)

// offsiteUnprotected reports whether the off-site copy sends backups that
// have no passphrase: the copy is set and the schedule writes backups
// without one (the warning offsite_unprotected of the encryption's check).
// A database that cannot say counts as unprotected (the warning shows).
// Archives without a passphrase already sent count too (A-F-e).
func (s *Server) offsiteUnprotected(ctx context.Context) bool {
	set, _, err := s.offsiteSettingsOf(ctx)
	if err != nil {
		return true
	}
	// Archives without a passphrase already sent (A-F-e): the journal of
	// each copy counts them (backup.offsite_copy, unprotected).
	var sent int
	err = s.db.QueryRowContext(ctx, `SELECT count(*) FROM audit_log WHERE action = ?
		AND json_extract(details, '$.unprotected') > 0`, string(audit.BackupOffsiteCopy)).Scan(&sent)
	if err != nil || sent > 0 {
		return true
	}
	if !set.Enabled {
		return false
	}
	sched, err := s.backupScheduleOf(ctx)
	if err != nil {
		return true
	}
	return sched.Enabled && sched.NoPassphrase
}
