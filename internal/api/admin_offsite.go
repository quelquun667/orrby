package api

// Administration > Backup > Off-site copy (issue #54): its state in GET
// /admin/backup, its settings (PUT /admin/backup/offsite) and "Copy now"
// (POST /admin/backup/offsite/run). Administrators only (the /admin
// router); both writes ask a recent confirmation (confirmedRoutes).

import (
	"context"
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
		if set.Enabled && !last.OK {
			t := offsiteNextRetry(last.end(), catchUpAt).UTC()
			out.NextRetryAt = &t
		}
	}
	var bucket offsiteBucketJSON
	if ok, err := s.backupSettingJSON(ctx, offsiteBucketKey, &bucket); err != nil {
		return offsiteStateJSON{}, err
	} else if ok {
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
	if err := offsiteKeepError(req.Keep); err != nil {
		s.writeTxError(w, r, err)
		return
	}
	access, secret := req.S3.AccessKey, req.S3.SecretKey
	cfg, fields := s.s3Config(ctx, &req.S3, "s3.")
	// The keys are judged below (kept, or to type again).
	delete(fields, "s3.accessKey")
	delete(fields, "s3.secretKey")
	saved, hasSaved, err := s.offsiteSettingsOf(ctx)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	stored := false
	vaultLocked := s.secrets == nil || s.secrets.Locked()
	if !vaultLocked {
		_, _, kerr := s.offsiteKeysOf(ctx)
		switch {
		case kerr == nil:
			stored = true
		case errors.Is(kerr, errBackupVaultLocked):
			vaultLocked = true
		case !errors.Is(kerr, secrets.ErrNotFound):
			s.internalError(w, r, kerr)
			return
		}
	}
	keys, keyFields := validateOffsiteSettings(offsiteKeysInput{Enabled: req.Enabled, Prefix: cfg.Prefix,
		AccessKey: access, SecretKey: secret, Saved: saved.identity(), HasSaved: hasSaved && saved.Bucket != "",
		Next: cfg.Identity(), Stored: stored})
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
		findings := s.testS3(ctx, cfg)
		release()
		if setupStorageTestFailed(findings) {
			writeErrorBody(w, http.StatusUnprocessableEntity, errorDetail{Code: "storage_test_failed",
				Message: "The bucket does not work: nothing was saved.", Findings: findings})
			return
		}
	}
	if err := s.saveOffsiteKeys(ctx, keys, cfg); err != nil {
		if errors.Is(err, secrets.ErrLocked) {
			s.writeTxError(w, r, errBackupVaultLocked)
			return
		}
		s.internalError(w, r, err)
		return
	}
	next := offsiteSettings{Enabled: req.Enabled, Endpoint: cfg.Endpoint, Region: cfg.Region, Bucket: cfg.Bucket,
		Prefix: cfg.Prefix, PathStyle: cfg.PathStyle, Keep: req.Keep}
	if err := s.saveOffsiteSettings(r, next, keys != offsiteKeysKeep); err != nil {
		s.internalError(w, r, err)
		return
	}
	// A copy starts when the setting is turned on, or points elsewhere.
	if next.Enabled && (!saved.Enabled || saved.identity() != next.identity()) {
		s.askOffsite(ctx, offsiteEnabled)
	}
	out, err := s.backupState(ctx)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

// saveOffsiteKeys writes the new keys to the vault, or removes the saved
// ones (offsiteKeysDrop).
func (s *Server) saveOffsiteKeys(ctx context.Context, keys offsiteKeys, cfg storage.S3Config) error {
	switch keys {
	case offsiteKeysNew:
		if err := s.secrets.Put(ctx, offsiteAccessKeyName, cfg.AccessKey); err != nil {
			return err
		}
		return s.secrets.Put(ctx, offsiteSecretKeyName, cfg.SecretKey)
	case offsiteKeysDrop:
		for _, name := range []string{offsiteAccessKeyName, offsiteSecretKeyName} {
			if err := s.secrets.Delete(ctx, name); err != nil && !errors.Is(err, secrets.ErrNotFound) {
				return err
			}
		}
	}
	return nil
}

// saveOffsiteSettings writes the setting and its audit line in one
// transaction; turned off, the copy's alert goes.
func (s *Server) saveOffsiteSettings(r *http.Request, set offsiteSettings, keysChanged bool) error {
	raw, err := jsonString(set)
	if err != nil {
		return err
	}
	ev := audit.Event{Action: audit.BackupOffsiteSettings, Details: map[string]any{
		"enabled": set.Enabled, "endpoint": set.Endpoint, "bucket": set.Bucket, "prefix": set.Prefix,
		"path_style": set.PathStyle, "keep": set.Keep, "keys_changed": keysChanged,
	}}
	ctx := r.Context()
	return s.withTx(ctx, func(q *store.Queries) error {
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
	}
	s.askOffsite(ctx, offsiteNow)
	out, err := s.backupState(ctx)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	writeJSON(w, http.StatusAccepted, out)
}
