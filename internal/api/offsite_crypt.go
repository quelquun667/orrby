package api

import "context"

// offsiteUnprotected reports whether the off-site copy sends backups that
// have no passphrase: the copy is set and the schedule writes backups
// without one (the warning offsite_unprotected of the encryption's check).
// A database that cannot say counts as unprotected (the warning shows).
// The archives already sent are looked at later (A-F-e).
func (s *Server) offsiteUnprotected(ctx context.Context) bool {
	set, _, err := s.offsiteSettingsOf(ctx)
	if err != nil {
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
