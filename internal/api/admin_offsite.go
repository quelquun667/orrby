package api

// Administration > Backup > Off-site copy (issue #54): its state in GET
// /admin/backup, its settings (PUT /admin/backup/offsite) and "Copy now"
// (POST /admin/backup/offsite/run). Administrators only (the /admin
// router); both writes ask a recent confirmation (confirmedRoutes).

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"time"

	"github.com/quelquun667/orrby/internal/audit"
	"github.com/quelquun667/orrby/internal/db/store"
	"github.com/quelquun667/orrby/internal/secrets"
	"github.com/quelquun667/orrby/internal/storage"
)

// offsiteStateJSON is offsite of GET /admin/backup.
type offsiteStateJSON struct {
	Enabled             bool                `json:"enabled"`
	Keep                int                 `json:"keep"`
	S3                  adminS3JSON         `json:"s3"`
	SameBucketAsStorage bool                `json:"same_bucket_as_storage"`
	Running             *offsiteRunningJSON `json:"running"`
	Last                *offsiteLastJSON    `json:"last"`
	NextRetryAt         *time.Time          `json:"next_retry_at"`
	Bucket              *offsiteBucketJSON  `json:"bucket"`
	// PausedAfterRestore: the copy was turned off at the first start of
	// this restored server, until the next PUT /admin/backup/offsite.
	PausedAfterRestore bool `json:"paused_after_restore"`
}

// offsiteRequest is PUT /admin/backup/offsite's body.
type offsiteRequest struct {
	Enabled bool    `json:"enabled"`
	Keep    int     `json:"keep"`
	S3      s3Input `json:"s3"`
}

// offsiteState reads offsite of GET /admin/backup.
func (s *Server) offsiteState(ctx context.Context) (offsiteStateJSON, error) {
	set, _, err := s.offsiteSettingsOf(ctx)
	if err != nil {
		return offsiteStateJSON{}, err
	}
	out := offsiteStateJSON{Enabled: set.Enabled, Keep: set.Keep, S3: adminS3JSON{Endpoint: set.Endpoint,
		Region: set.Region, Bucket: set.Bucket, Prefix: set.Prefix, PathStyle: set.PathStyle},
		PausedAfterRestore: set.PausedAfterRestore}
	if s.secrets != nil && !s.secrets.Locked() {
		entries, err := s.secrets.List(ctx, "")
		if err != nil {
			return offsiteStateJSON{}, err
		}
		for _, e := range entries {
			out.S3.AccessKeySet = out.S3.AccessKeySet || e.Name == offsiteAccessKeyName
			out.S3.SecretKeySet = out.S3.SecretKeySet || e.Name == offsiteSecretKeyName
		}
	}
	if set.Bucket != "" {
		id, isS3, err := s.storageS3Identity(ctx)
		if err != nil {
			return offsiteStateJSON{}, err
		}
		_, out.SameBucketAsStorage = offsiteOverlap(isS3, id, set.identity())
	}
	r := &s.backups.offsite
	r.mu.Lock()
	job, catchUpAt := r.job, r.catchUpAt
	r.mu.Unlock()
	if job != nil {
		out.Running = job.json()
	}
	var last offsiteLastJSON
	if ok, err := s.backupSettingJSON(ctx, offsiteLastKey, &last); err != nil {
		return offsiteStateJSON{}, err
	} else if ok {
		out.Last = &last
		// None while a copy runs: that copy is the next try.
		if set.Enabled && !last.OK && job == nil {
			t := offsiteNextRetry(last.end(), catchUpAt).UTC()
			out.NextRetryAt = &t
		}
	}
	var bucket offsiteBucketJSON
	if ok, err := s.backupSettingJSON(ctx, offsiteBucketKey, &bucket); err != nil {
		return offsiteStateJSON{}, err
	} else if ok {
		// A listing saved by an older version has no protection.
		for i := range bucket.Archives {
			if bucket.Archives[i].Protection == "" {
				bucket.Archives[i].Protection = backupProtectionUnknown
			}
		}
		out.Bucket = &bucket
	}
	return out, nil
}

// PUT /admin/backup/offsite
func (s *Server) adminOffsiteSave(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	var req offsiteRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	// One PUT at a time, from the reading of the saved setting and keys to
	// their writing: two PUTs that cross never leave one's place with the
	// other's keys.
	runner := &s.backups.offsite
	runner.putMu.Lock()
	defer runner.putMu.Unlock()
	if err := offsiteKeepError(req.Keep); err != nil {
		s.writeTxError(w, r, err)
		return
	}
	access, secret := req.S3.AccessKey, req.S3.SecretKey
	cfg, fields := s.newS3Config(ctx, &req.S3, "s3.")
	// The keys are judged below (kept, or to type again).
	delete(fields, "s3.accessKey")
	delete(fields, "s3.secretKey")
	saved, hasSaved, err := s.offsiteSettingsOf(ctx)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	next := offsiteSettings{Enabled: req.Enabled, Endpoint: cfg.Endpoint, Region: cfg.Region, Bucket: cfg.Bucket,
		Prefix: cfg.Prefix, PathStyle: cfg.PathStyle, Keep: req.Keep}
	// Where the saved keys may go: where the vault says they were
	// confirmed; with the vault locked (they cannot be used then), the
	// saved setting.
	stored := false
	savedFor, hasSavedFor := saved.keysFor(), hasSaved && saved.Bucket != ""
	vaultLocked := s.secrets == nil || s.secrets.Locked()
	if !vaultLocked {
		_, _, kerr := s.offsiteKeysOf(ctx)
		bound, hasBound, berr := s.offsiteKeysBound(ctx)
		switch {
		case errors.Is(kerr, errBackupVaultLocked), errors.Is(berr, errBackupVaultLocked):
			vaultLocked = true
		case kerr != nil && !errors.Is(kerr, secrets.ErrNotFound):
			s.internalError(w, r, kerr)
			return
		case berr != nil:
			s.internalError(w, r, berr)
			return
		case kerr == nil && hasBound:
			stored = true
			savedFor, hasSavedFor = bound, true
		}
	}
	keys, keyFields := validateOffsiteSettings(offsiteKeysInput{Enabled: req.Enabled, Prefix: cfg.Prefix,
		AccessKey: access, SecretKey: secret, Saved: savedFor, HasSaved: hasSavedFor,
		Next: next.keysFor(), Stored: stored})
	for k, v := range keyFields {
		if _, ok := fields[k]; !ok {
			fields[k] = v
		}
	}
	if len(fields) > 0 {
		writeValidation(w, "Some settings of the off-site copy are invalid.", fields)
		return
	}
	id, isS3, err := s.storageS3Identity(ctx)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	if overlaps, _ := offsiteOverlap(isS3, id, cfg.Identity()); overlaps {
		s.writeTxError(w, r, errOffsiteOverlaps)
		return
	}
	// The target of a storage move before its switch is the storage to be
	// (1.10.0): the copies may not land there either.
	if overlaps, err := s.offsiteOverlapsMoveTarget(ctx, cfg.Identity()); err != nil {
		s.internalError(w, r, err)
		return
	} else if overlaps {
		s.writeTxError(w, r, errOffsiteOverlaps)
		return
	}
	// The vault is read (keys kept for a copy turned on) or written (new
	// keys, or keys dropped).
	if vaultLocked && (keys != offsiteKeysKeep || req.Enabled) {
		s.writeTxError(w, r, errBackupVaultLocked)
		return
	}
	if req.Enabled {
		if keys == offsiteKeysKeep {
			if cfg.AccessKey, cfg.SecretKey, err = s.offsiteKeysOf(ctx); err != nil {
				s.writeTxError(w, r, errBackupVaultLocked)
				return
			}
		}
		release, ok := s.beginStorageTest(w, r)
		if !ok {
			return
		}
		findings := s.testOffsiteS3(ctx, cfg)
		release()
		if setupStorageTestFailed(findings) {
			writeErrorBody(w, http.StatusUnprocessableEntity, errorDetail{Code: "storage_test_failed",
				Message: "The bucket does not work: nothing was saved.", Findings: findings})
			return
		}
	}
	var last offsiteLastJSON
	hasLast, err := s.backupSettingJSON(ctx, offsiteLastKey, &last)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	// A copy running toward the old place, or one turned off, stops
	// before anything is written: it removes nothing after this PUT.
	runner.mu.Lock()
	if job := runner.job; job != nil && (!next.Enabled || !job.set.samePlace(next)) {
		job.stop()
	}
	err = s.saveOffsite(r, next, keys, cfg, stored)
	runner.mu.Unlock()
	if err != nil {
		if errors.Is(err, secrets.ErrLocked) {
			s.writeTxError(w, r, errBackupVaultLocked)
			return
		}
		s.internalError(w, r, err)
		return
	}
	// A copy starts when the setting is turned on, points elsewhere, gets
	// new keys, or when the last copy did not succeed.
	if next.Enabled && (!saved.Enabled || !saved.samePlace(next) || keys == offsiteKeysNew || (hasLast && !last.OK)) {
		s.askOffsite(ctx, offsiteEnabled)
	}
	out, err := s.backupState(ctx)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

// saveOffsite writes, in one transaction, the keys (new ones, or the saved
// ones dropped) with where they were confirmed (offsiteKeysForName, also
// written again for kept keys that are stored), the setting and its audit
// line; turned off, the copy's alert goes.
func (s *Server) saveOffsite(r *http.Request, set offsiteSettings, keys offsiteKeys, cfg storage.S3Config, stored bool) error {
	raw, err := jsonString(set)
	if err != nil {
		return err
	}
	bound, err := jsonString(set.keysFor())
	if err != nil {
		return err
	}
	ev := audit.Event{Action: audit.BackupOffsiteSettings, Details: map[string]any{
		"enabled": set.Enabled, "endpoint": set.Endpoint, "bucket": set.Bucket, "prefix": set.Prefix,
		"path_style": set.PathStyle, "keep": set.Keep, "keys_changed": keys != offsiteKeysKeep,
	}}
	ctx := r.Context()
	return s.withSQLTx(ctx, func(tx *sql.Tx, q *store.Queries) error {
		switch {
		case keys == offsiteKeysNew:
			for name, v := range map[string]secrets.Value{offsiteAccessKeyName: cfg.AccessKey,
				offsiteSecretKeyName: cfg.SecretKey, offsiteKeysForName: secrets.NewValue(bound)} {
				if err := s.putSecretTx(ctx, tx, name, v); err != nil {
					return err
				}
			}
		case keys == offsiteKeysKeep && stored:
			if err := s.putSecretTx(ctx, tx, offsiteKeysForName, secrets.NewValue(bound)); err != nil {
				return err
			}
		case keys == offsiteKeysDrop:
			if _, err := s.secrets.DeletePrefixTx(ctx, tx, offsiteVaultPrefix); err != nil {
				return err
			}
		}
		if err := q.SetSetting(ctx, store.SetSettingParams{Key: offsiteKey, Value: raw}); err != nil {
			return err
		}
		if !set.Enabled {
			if _, err := q.DeleteSetting(ctx, offsiteAlertKey); err != nil {
				return err
			}
		}
		return s.audit(ctx, q, r, ev)
	})
}

// POST /admin/backup/offsite/run: "Copy now", in the background; 202 with
// the state.
func (s *Server) adminOffsiteRun(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	set, _, err := s.offsiteSettingsOf(ctx)
	switch {
	case err != nil:
		s.internalError(w, r, err)
		return
	case !set.Enabled:
		s.writeTxError(w, r, errOffsiteOff)
		return
	case s.backups.offsite.running() != nil:
		s.writeTxError(w, r, errOffsiteRunning)
		return
	case s.backups.running() != nil:
		s.writeTxError(w, r, errBackupRunning)
		return
	case s.moveBlocksBackup():
		s.writeTxError(w, r, errStorageMoveRunning)
		return
	}
	s.askOffsite(ctx, offsiteNow)
	out, err := s.backupState(ctx)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	writeJSON(w, http.StatusAccepted, out)
}
