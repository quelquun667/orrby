package checkup

import (
	"github.com/quelquun667/orrby/internal/filecrypt"
	"github.com/quelquun667/orrby/internal/storage"
)

// FilesCrypt is the encryption of the files in the S3 bucket as the
// checkup sees it (the files_crypt row).
type FilesCrypt struct {
	// State is files_crypt.state (off, encrypting, on, decrypting).
	State filecrypt.State
	// KeyPrepared: a key is made (files_crypt.key_id set). With State off,
	// the encryption was prepared but not started ("Encrypt later" in the
	// wizard, or an activation window closed after the download).
	KeyPrepared bool
	// Paused and PauseReason are files_crypt.paused and pause_reason.
	Paused      bool
	PauseReason filecrypt.PauseReason
	// Problems is files_crypt.problems_count.
	Problems int64
	// RecoveryShown: files_crypt.recovery_shown_at is set (the recovery key
	// was given out at least once).
	RecoveryShown bool
}

// The reasons of s3.encryption and s3.versions (a contract with the
// interface, web/src/lib/storage/checkup.ts).
const (
	ReasonEncryptionOff         = "off"
	ReasonEncryptionDecrypting  = "decrypting"
	ReasonEncryptionPending     = "pending"
	ReasonEncryptionKeyNotShown = "key_not_downloaded"
	ReasonEncryptionPaused      = "paused"
	ReasonEncryptionProblems    = "problems"
	ReasonVersionsKept          = "kept"

	findingEncryption = "s3.encryption"
	findingVers       = "s3.versions"
)

// FilesCryptFindings judges the encryption of the files (s3.encryption) and
// what the bucket keeps in the clear outside Orrby's reach (s3.versions,
// only when g is known: the overview does not read the guards). It keeps
// nothing between calls.
//
// s3.encryption, the first that holds:
//  1. off with a key made: warning pending (prepared, not started; it goes
//     away as soon as key_id is cleared);
//  2. off: ok off (nothing prepared);
//  3. warning key_not_downloaded: the files need a key nobody has a copy of
//     (it goes away as soon as recovery_shown_at is set, by the page or by
//     orrby files-key export);
//  4. warning problems: objects the pass could not handle, or a pause for
//     them (a pause for problems says problems, not paused);
//  5. warning paused (any other pause);
//  6. decrypting: ok decrypting (a plain ok would say "encrypted");
//  7. ok (on, or encrypting).
//
// s3.versions: ok when off; warning kept when a copy in the clear stays out
// of Orrby's reach: a versioned bucket where the replaced version cannot be
// deleted, a versioning the service will not tell, an object lock or a
// replication that is on or unknown; ok otherwise.
func FilesCryptFindings(fc FilesCrypt, g *storage.BucketGuards) []Finding {
	enc := Finding{ID: findingEncryption, Status: OK}
	off := fc.State == filecrypt.StateOff || fc.State == ""
	switch {
	case off && fc.KeyPrepared:
		enc.Status, enc.Reason = Warning, ReasonEncryptionPending
	case off:
		enc.Reason = ReasonEncryptionOff
	case !fc.RecoveryShown:
		enc.Status, enc.Reason = Warning, ReasonEncryptionKeyNotShown
	case fc.Problems > 0 || (fc.Paused && fc.PauseReason == filecrypt.PauseProblems):
		enc.Status, enc.Reason = Warning, ReasonEncryptionProblems
		enc.Params = map[string]any{"count": fc.Problems}
	case fc.Paused:
		enc.Status, enc.Reason = Warning, ReasonEncryptionPaused
		enc.Params = map[string]any{"pauseReason": string(fc.PauseReason)}
	case fc.State == filecrypt.StateDecrypting:
		enc.Reason = ReasonEncryptionDecrypting
	}
	out := []Finding{enc}
	if g == nil {
		return out
	}
	vers := Finding{ID: findingVers, Status: OK}
	if !off {
		for _, w := range filecrypt.Warnings(*g, "", false) {
			switch w {
			// versions_history is left out: it holds for every versioned
			// bucket, while the pass deletes the versions it replaces when
			// it may (CanDeleteVersions, versions_kept otherwise).
			case filecrypt.WarnVersionsKept, filecrypt.WarnVersionsUnknown,
				filecrypt.WarnObjectLock, filecrypt.WarnReplication:
				vers.Status, vers.Reason = Warning, ReasonVersionsKept
			}
		}
	}
	return append(out, vers)
}

// checkFilesCrypt emits the encryption lines only when S3 is the storage
// and the API gave the files_crypt row.
func checkFilesCrypt(in Input) []Finding {
	if in.FilesCrypt == nil || in.Storage.Kind != storage.KindS3 {
		return nil
	}
	return FilesCryptFindings(*in.FilesCrypt, in.Guards)
}
