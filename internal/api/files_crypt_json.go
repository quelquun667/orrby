package api

// The JSON of the encryption of the files (web/src/lib/api/types.ts,
// FilesEncryption and its neighbours; TestFilesCryptJSONMatchesWeb).

import (
	"context"
	"database/sql"
	"fmt"
	"log/slog"

	"github.com/quelquun667/orrby/internal/db/store"
	"github.com/quelquun667/orrby/internal/filecrypt"
)

// filesEncryptionJSON is FilesEncryption.
type filesEncryptionJSON struct {
	State            string `json:"state"`
	Paused           bool   `json:"paused"`
	Reason           string `json:"reason,omitempty"`
	WaitingForBackup bool   `json:"waitingForBackup"`
	KeyID            string `json:"keyId,omitempty"`
	RecoveryShownAt  *int64 `json:"recoveryShownAt,omitempty"`
	ObjectsTotal     int64  `json:"objectsTotal"`
	ObjectsDone      int64  `json:"objectsDone"`
	BytesTotal       int64  `json:"bytesTotal"`
	BytesDone        int64  `json:"bytesDone"`
	Rate             *int64 `json:"rate,omitempty"`
	EtaSeconds       *int64 `json:"etaSeconds,omitempty"`
	Problems         int64  `json:"problems"`
	BlockingProblems int64  `json:"blockingProblems"`
	VersionsRemoved  int64  `json:"versionsRemoved"`
	VersionsKept     int64  `json:"versionsKept"`
	StartedAt        *int64 `json:"startedAt,omitempty"`
	FinishedAt       *int64 `json:"finishedAt,omitempty"`
}

// filesEncryptionCheckJSON is FilesEncryptionCheck.
type filesEncryptionCheckJSON struct {
	Versioning        string   `json:"versioning"`
	ObjectLock        string   `json:"objectLock"`
	Replication       string   `json:"replication"`
	CanDeleteVersions *bool    `json:"canDeleteVersions,omitempty"`
	Warnings          []string `json:"warnings"`
	Refusal           string   `json:"refusal,omitempty"`
	Objects           int64    `json:"objects"`
	Bytes             int64    `json:"bytes"`
	OldBucket         string   `json:"oldBucket,omitempty"`
}

// filesEncryptionStartRequest is FilesEncryptionStart.
type filesEncryptionStartRequest struct {
	KeyID             string `json:"keyId"`
	KeyStored         bool   `json:"keyStored"`
	AcceptPlainCopies bool   `json:"acceptPlainCopies"`
}

// filesCryptProblemJSON is FilesCryptProblem.
type filesCryptProblemJSON struct {
	Key       string `json:"key"`
	Kind      string `json:"kind"`
	NodeName  string `json:"nodeName,omitempty"`
	ThumbOf   string `json:"thumbOf,omitempty"`
	VersionOf string `json:"versionOf,omitempty"`
	AddonID   string `json:"addonId,omitempty"`
}

// RecoveryKeyFile is the recovery key as POST …/encryption/key gives it:
// the only answer that carries a key (R2). Printed, formatted or logged, it
// shows its id and file name only (A-F-g).
type RecoveryKeyFile struct {
	KeyID    string `json:"keyId"`
	FileName string `json:"fileName"`
	Text     string `json:"text"`
}

func (f RecoveryKeyFile) describe() string {
	return fmt.Sprintf("recovery key file %s (key id %s)", f.FileName, f.KeyID)
}

// String, GoString, Format and LogValue never show Text.
func (f RecoveryKeyFile) String() string             { return f.describe() }
func (f RecoveryKeyFile) GoString() string           { return f.describe() }
func (f RecoveryKeyFile) Format(s fmt.State, _ rune) { _, _ = s.Write([]byte(f.describe())) }
func (f RecoveryKeyFile) LogValue() slog.Value {
	return slog.GroupValue(slog.String("keyId", f.KeyID), slog.String("fileName", f.FileName))
}

func nullUnix(v sql.NullInt64) *int64 {
	if !v.Valid {
		return nil
	}
	return &v.Int64
}

// filesEncryptionOf is the JSON of row; the blocking problems are counted
// for its pass.
func (s *Server) filesEncryptionOf(ctx context.Context, row store.FilesCrypt) (*filesEncryptionJSON, error) {
	st := filecrypt.State(row.State)
	out := &filesEncryptionJSON{
		State: row.State, Paused: row.Paused != 0, Reason: row.PauseReason, KeyID: row.KeyID,
		RecoveryShownAt: nullUnix(row.RecoveryShownAt),
		ObjectsTotal:    row.ObjectsTotal, ObjectsDone: row.ObjectsDone, BytesTotal: row.BytesTotal, BytesDone: row.BytesDone,
		Problems: row.ProblemsCount, VersionsRemoved: row.VersionsRemoved, VersionsKept: row.VersionsKept,
		StartedAt: nullUnix(row.StartedAt), FinishedAt: nullUnix(row.FinishedAt),
	}
	if st == filecrypt.StateEncrypting || st == filecrypt.StateDecrypting {
		out.WaitingForBackup = !out.Paused && s.backups.running() != nil
		n, err := s.q.CountFilesCryptBlocking(ctx, row.PassID)
		if err != nil {
			return nil, err
		}
		out.BlockingProblems = n
	}
	return out, nil
}
