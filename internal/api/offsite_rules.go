package api

// The pure rules of the off-site copy (issue #54): its settings, the
// overlap with the server's own files, when a copy starts, its alert, and
// when the saved keys may be kept. Tested without a database or HTTP.

import (
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/quelquun667/orrby/internal/auth"
	"github.com/quelquun667/orrby/internal/netguard"
	"github.com/quelquun667/orrby/internal/serverbackup"
	"github.com/quelquun667/orrby/internal/storage"
)

// The triggers of a copy (running.trigger, last.trigger).
const (
	offsiteAfterBackup = "after_backup"
	offsiteRetry       = "retry"
	offsiteEnabled     = "enabled"
	offsiteNow         = "now"
)

// offsiteRetryAfter is how long after a failed copy the next one starts.
const offsiteRetryAfter = time.Hour

// The codes of a copy that did not succeed (last.error.code, the alert).
const (
	offsiteUnreachable    = "offsite_unreachable"
	offsiteDenied         = "offsite_denied"
	offsiteNoBucket       = "offsite_no_bucket"
	offsiteSizeMismatch   = "offsite_size_mismatch"
	offsiteOverlaps       = "offsite_overlaps_storage"
	offsiteKeysMissing    = "offsite_keys_missing"
	offsiteFolderBad      = "offsite_folder_unreadable"
	offsiteFailed         = "offsite_failed"
	offsiteStopped        = "offsite_stopped" // Orrby stopped during the copy: no alert
	offsiteRemoveRefusedW = "offsite_remove_refused"
)

// offsiteMessages are the messages of last.error, never an error's text
// (the log has it).
var offsiteMessages = map[string]string{
	offsiteUnreachable:  "The bucket could not be reached: the address, the network or the service is down.",
	offsiteDenied:       "The bucket refused the keys: check them, their rights and the server's clock.",
	offsiteNoBucket:     "The bucket does not exist, or lives in another region.",
	offsiteSizeMismatch: "The bucket holds another size than the archive sent: the copy was removed.",
	offsiteOverlaps: "The server's files now live under the same bucket and prefix: " +
		"choose another bucket, or a prefix outside theirs.",
	offsiteKeysMissing: "The keys of the bucket cannot be read: the secret store is locked, or they are missing.",
	offsiteFolderBad:   "The backup folder cannot be read.",
	offsiteFailed:      "The copy failed: the server log says why.",
	offsiteStopped:     "Orrby stopped during the copy: it starts again soon after Orrby does.",
}

// offsiteErrorJSON is last.error for code.
func offsiteErrorJSON(code string) *backupErrorJSON {
	msg, ok := offsiteMessages[code]
	if !ok {
		code, msg = offsiteFailed, offsiteMessages[offsiteFailed]
	}
	return &backupErrorJSON{Code: code, Message: msg}
}

var (
	errOffsiteKeep = &apiError{status: http.StatusBadRequest, code: "invalid_keep",
		message: "Keep between 1 and 365 archives in the bucket."}
	errOffsiteOverlaps = &apiError{status: http.StatusBadRequest, code: offsiteOverlaps,
		message: "The copies must go elsewhere than the server's files: choose another bucket, or a prefix outside theirs."}
	errOffsiteOff = &apiError{status: http.StatusConflict, code: "offsite_off",
		message: "The off-site copy is turned off: turn it on first."}
	errOffsiteRunning = &apiError{status: http.StatusConflict, code: "offsite_running",
		message: "An off-site copy is already running."}
)

// offsiteSettings is the setting backup.offsite. The keys are in the vault
// (offsiteAccessKeyName, offsiteSecretKeyName), never here.
type offsiteSettings struct {
	Enabled   bool   `json:"enabled"`
	Endpoint  string `json:"endpoint"`
	Region    string `json:"region"`
	Bucket    string `json:"bucket"`
	Prefix    string `json:"prefix"`
	PathStyle bool   `json:"path_style"`
	Keep      int    `json:"keep"`
	// PausedAfterRestore: the first start of a restored server turned the
	// copy off (offsitePauseAfterRestore); the next PUT clears it.
	PausedAfterRestore bool `json:"paused_after_restore,omitempty"`
}

// defaultOffsiteSettings: off, 14 archives under orrby-backups/.
var defaultOffsiteSettings = offsiteSettings{Prefix: serverbackup.OffsitePrefixDefault, Keep: serverbackup.OffsiteKeepDefault}

// config is the S3 config of the copy, without its keys.
func (o offsiteSettings) config() storage.S3Config {
	return storage.S3Config{Endpoint: o.Endpoint, Region: o.Region, Bucket: o.Bucket,
		Prefix: storage.NormalizePrefix(o.Prefix), PathStyle: o.PathStyle}
}

// identity is where the copies go.
func (o offsiteSettings) identity() storage.S3Identity { return o.config().Identity() }

// samePlace reports whether two settings send the copies to the same place:
// same identity, region and path style. A PUT that changes any of them, or
// turns the copy off, stops the copy running.
func (o offsiteSettings) samePlace(p offsiteSettings) bool {
	return o.identity() == p.identity() && o.Region == p.Region && o.PathStyle == p.PathStyle
}

// offsiteKeysFor is where the keys of the copy were confirmed: the vault
// keeps it beside them (offsiteKeysForName), and a copy refuses to send
// them anywhere else.
type offsiteKeysFor struct {
	Endpoint  string `json:"endpoint"`
	Region    string `json:"region"`
	Bucket    string `json:"bucket"`
	PathStyle bool   `json:"path_style"`
}

// keysFor is where the setting sends the keys.
func (o offsiteSettings) keysFor() offsiteKeysFor {
	id := o.identity()
	return offsiteKeysFor{Endpoint: id.Endpoint, Region: o.Region, Bucket: id.Bucket, PathStyle: o.PathStyle}
}

// offsiteKeepError is errOffsiteKeep when keep is out of 1..365. Pure.
func offsiteKeepError(keep int) error {
	if keep < 1 || keep > serverbackup.OffsiteKeepMax {
		return errOffsiteKeep
	}
	return nil
}

// The fate of the keys of a PUT (validateOffsiteSettings).
type offsiteKeys int

const (
	offsiteKeysNew  offsiteKeys = iota // the request's keys replace the vault's
	offsiteKeysKeep                    // the vault's keys stay, for the same endpoint and bucket
	offsiteKeysDrop                    // the vault's keys go: the copy points elsewhere and none came
)

// offsiteKeysInput is what validateOffsiteSettings judges.
type offsiteKeysInput struct {
	Enabled bool
	// Prefix is the normalized prefix asked.
	Prefix               string
	AccessKey, SecretKey string
	// Saved is where the keys were confirmed (HasSaved false: nowhere),
	// Next where the request sends them.
	Saved    offsiteKeysFor
	HasSaved bool
	Next     offsiteKeysFor
	// Stored: both keys are in the vault.
	Stored bool
}

// offsiteKeysRequired reports whether the keys must be typed again: always
// for another endpoint, bucket or path style than the saved ones (the path
// style decides the host: <bucket>.<host> or <host>), so the saved keys
// never go anywhere else. Pure.
func offsiteKeysRequired(saved offsiteKeysFor, hasSaved bool, next offsiteKeysFor) bool {
	return !hasSaved || saved.Endpoint != next.Endpoint || saved.Bucket != next.Bucket ||
		saved.PathStyle != next.PathStyle
}

// validateOffsiteSettings judges the prefix and the keys of a PUT (keep and
// the S3 fields are checked before it): the field errors (s3.prefix,
// s3.accessKey, s3.secretKey), and what becomes of the keys. Pure.
//
//   - the prefix may not be empty: the copy lists and removes under it;
//   - one key alone: the other is required;
//   - both empty: the saved keys stay, only when both are stored and the
//     endpoint and bucket do not change (offsiteKeysRequired); otherwise
//     both are required to turn the copy on, and, turned off, the saved
//     keys are dropped when the copy points elsewhere.
func validateOffsiteSettings(in offsiteKeysInput) (offsiteKeys, map[string]string) {
	fields := map[string]string{}
	if in.Prefix == "" {
		fields["s3.prefix"] = auth.FieldRequired
	}
	access, secret := in.AccessKey != "", in.SecretKey != ""
	keys := offsiteKeysNew
	switch {
	case access && secret:
	case access:
		fields["s3.secretKey"] = auth.FieldRequired
	case secret:
		fields["s3.accessKey"] = auth.FieldRequired
	case !offsiteKeysRequired(in.Saved, in.HasSaved, in.Next) && (in.Stored || !in.Enabled):
		keys = offsiteKeysKeep
	case in.Enabled:
		fields["s3.accessKey"], fields["s3.secretKey"] = auth.FieldRequired, auth.FieldRequired
	default:
		keys = offsiteKeysDrop
	}
	return keys, fields
}

// offsiteOverlap judges where the copies go against the server's own
// files: overlap when the storage is S3 with the same endpoint and bucket
// and one prefix starts the other (an empty prefix overlaps all); same
// bucket under disjoint prefixes is allowed with a warning. Different
// endpoints never overlap, even if they reach the same service. Pure.
func offsiteOverlap(storageIsS3 bool, st, copies storage.S3Identity) (overlaps, sameBucket bool) {
	if !storageIsS3 || st.Endpoint != copies.Endpoint || st.Bucket != copies.Bucket {
		return false, false
	}
	return storage.PrefixesOverlap(st.Prefix, copies.Prefix), true
}

// offsiteDueInput is what offsiteDue judges.
type offsiteDueInput struct {
	Enabled bool
	// BackupRunning: a backup of the server (any kind) is being made;
	// CopyRunning: a copy is.
	BackupRunning, CopyRunning bool
	// Pending is the trigger of a copy asked and not started yet.
	Pending string
	// LastFailed: the last copy did not succeed (failed or stopped);
	// LastEnd is when it ended.
	LastFailed bool
	LastEnd    time.Time
	// CatchUpAt is when a copy left failed or stopped by the last run of
	// Orrby starts again (zero: none).
	CatchUpAt time.Time
	Now       time.Time
}

// offsiteDue says whether a copy starts now, and its trigger: never while
// the setting is off, nor while a backup or a copy runs (a pending ask
// waits); a pending ask first; then, after a failure, the catch-up at the
// start of Orrby or the hourly retry. Pure.
func offsiteDue(in offsiteDueInput) (string, bool) {
	switch {
	case !in.Enabled, in.BackupRunning, in.CopyRunning:
		return "", false
	case in.Pending != "":
		return in.Pending, true
	case !in.LastFailed:
		return "", false
	}
	if at := offsiteNextRetry(in.LastEnd, in.CatchUpAt); !in.Now.Before(at) {
		return offsiteRetry, true
	}
	return "", false
}

// offsiteNextRetry is when a copy after a failure starts: an hour after it
// ended, or the catch-up at the start when sooner. Pure.
func offsiteNextRetry(lastEnd, catchUpAt time.Time) time.Time {
	at := lastEnd.Add(offsiteRetryAfter)
	if !catchUpAt.IsZero() && catchUpAt.Before(at) {
		return catchUpAt
	}
	return at
}

// offsiteAlertAfter is what the outcome of a copy does to the alert
// backup.offsite.alert: set by a failure while the setting is on, cleared
// by a success (and by turning the setting off, at PUT); a copy stopped
// because Orrby stops leaves it. Pure.
func offsiteAlertAfter(ok, stopped, enabled bool) backupAlertChange {
	switch {
	case ok:
		return backupAlertClear
	case !stopped && enabled:
		return backupAlertSet
	default:
		return backupAlertKeep
	}
}

// offsiteCodeOf is the code of a copy's error: by the S3 reason
// (storage.S3Reason) for the service's, offsite_failed for the rest. Pure.
func offsiteCodeOf(err error) string {
	if errors.Is(err, storage.ErrArchiveSize) {
		return offsiteSizeMismatch
	}
	if errors.Is(err, netguard.ErrBlocked) || strings.Contains(err.Error(), netguard.ErrBlocked.Error()) {
		return offsiteUnreachable
	}
	switch storage.S3Reason(err) {
	case storage.S3ReasonDNS, storage.S3ReasonRefused, storage.S3ReasonTimeout, storage.S3ReasonTLS, storage.S3ReasonNotS3:
		return offsiteUnreachable
	case storage.S3ReasonAccessKey, storage.S3ReasonSignature, storage.S3ReasonTimeSkewed, storage.S3ReasonDenied:
		return offsiteDenied
	case storage.S3ReasonNoBucket, storage.S3ReasonWrongRegion:
		return offsiteNoBucket
	}
	return offsiteFailed
}
