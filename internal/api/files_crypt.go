package api

// The routes of the encryption of the files in the S3 bucket (1.12.0,
// issue #138), administrators only: the check of the bucket, the recovery
// key, the start and the end of a pass, its pause, resume, retry and the
// approval of its problems. The engine (internal/filecryptmove) does the
// work; the decisions are filecrypt.Next's. A start or a disable runs under
// storageMu, as a move's start does: neither starts across the other.

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/base64"
	"errors"
	"net/http"

	"github.com/go-chi/chi/v5"

	"github.com/quelquun667/orrby/internal/audit"
	"github.com/quelquun667/orrby/internal/db/store"
	"github.com/quelquun667/orrby/internal/filecrypt"
	"github.com/quelquun667/orrby/internal/filecryptmove"
	"github.com/quelquun667/orrby/internal/secrets"
	"github.com/quelquun667/orrby/internal/serverzone"
	"github.com/quelquun667/orrby/internal/storage"
	"github.com/quelquun667/orrby/internal/storagemove"
)

// filesCryptProblemsPage is the problems one page lists.
const filesCryptProblemsPage = 100

// filesKeySecret is the vault's name of the files key id (contract, "Les
// clés").
func filesKeySecret(id string) string { return "files.key." + id }

func (s *Server) filesCryptRoutes(r chi.Router) {
	r.Post("/storage/encryption/check", s.filesCryptCheck)
	r.Post("/storage/encryption/key", s.filesCryptKey)
	r.Post("/storage/encryption/start", s.filesCryptStart)
	r.Post("/storage/encryption/disable", s.filesCryptDisable)
	r.Post("/storage/encryption/pause", s.filesCryptPause)
	r.Post("/storage/encryption/resume", s.filesCryptResume)
	r.Post("/storage/encryption/retry", s.filesCryptRetry)
	r.Post("/storage/encryption/approve", s.filesCryptApprove)
	r.Get("/storage/encryption/problems", s.filesCryptProblems)
}

var (
	errCryptVaultLocked = &apiError{status: http.StatusConflict, code: "vault_locked",
		message: "The secrets store is locked: put secret.key back first."}
	errCryptLocal = &apiError{status: http.StatusConflict, code: string(filecrypt.RefuseLocalStorage),
		message: "Only files in an S3 bucket are encrypted."}
	errCryptKeyLocked = &apiError{status: http.StatusServiceUnavailable, code: "files_key_locked",
		message: "The files key is locked: put secret.key back, or import the recovery key."}
	errCryptKeyChanged = &apiError{status: http.StatusConflict, code: "files_key_changed",
		message: "The files key changed: download the recovery key again."}
	errCryptWritesRunning = &apiError{status: http.StatusConflict, code: "writes_running",
		message: "Files are being uploaded: try again in a moment."}
	errCryptProblemsChanged = &apiError{status: http.StatusConflict, code: "problems_changed",
		message: "The problems changed since you saw them: look at them again."}
)

// filesCryptError words an error of Next or of the engine as the API
// answers it; any other error stays as it is (500).
func filesCryptError(err error) error {
	var ref filecrypt.Refusal
	switch {
	case err == nil:
		return nil
	case errors.As(err, &ref):
		status := http.StatusConflict
		if ref == filecrypt.RefuseRecoveryNotStored || ref == filecrypt.RefusePlainNotAccepted {
			status = http.StatusUnprocessableEntity
		}
		return &apiError{status: status, code: string(ref), message: "The encryption of the files cannot do this now: " + string(ref) + "."}
	case errors.Is(err, filecrypt.ErrKeyLocked):
		return errCryptKeyLocked
	case errors.Is(err, storage.ErrFreezeTimeout), errors.Is(err, storage.ErrFrozen):
		return errCryptWritesRunning
	case errors.Is(err, filecryptmove.ErrProblemsChanged):
		return errCryptProblemsChanged
	case errors.Is(err, filecryptmove.ErrNoRawStorage):
		return errCryptLocal
	case errors.Is(err, filecryptmove.ErrStateChanged), errors.Is(err, filecryptmove.ErrBadDirection):
		return filesCryptError(filecrypt.RefuseNotAllowed)
	}
	return err
}

// cryptStatus is row as Next sees it.
func cryptStatus(row store.FilesCrypt) filecrypt.Status {
	return filecrypt.Status{State: filecrypt.State(row.State), Paused: row.Paused != 0,
		Reason: filecrypt.PauseReason(row.PauseReason), KeyPending: row.KeyID != "", KeyShown: row.RecoveryShownAt.Valid}
}

// cryptFacts are what Next needs besides the row: a move open (before its
// switch, or erasing the old storage), a restore, the local disk.
type cryptFacts struct{ move, restore, local bool }

func (s *Server) readCryptFacts(ctx context.Context) (cryptFacts, error) {
	var f cryptFacts
	_, st := s.blobs.Current()
	f.local = st.Kind != storage.KindS3
	m, ok, err := s.lastMove(ctx)
	if err != nil {
		return f, err
	}
	ms := storagemove.State(m.State)
	f.move = ok && storagemove.Open(ms) && (storagemove.BeforeSwitch(ms) || ms == storagemove.OldDeleting)
	s.restore.mu.Lock()
	f.restore = s.restore.busyLocked()
	s.restore.mu.Unlock()
	return f, nil
}

// bucketGuards reads the guards of the managed S3 bucket; false when the
// managed storage is not one.
func (s *Server) bucketGuards(ctx context.Context) (filecrypt.Guards, bool) {
	cur, _ := s.blobs.Current()
	g, ok := cur.(interface {
		BucketGuards(ctx context.Context) storage.BucketGuards
	})
	if !ok {
		return filecrypt.Guards{}, false
	}
	guards := g.BucketGuards(ctx)
	if (guards.Versioning == filecrypt.VersioningEnabled || guards.Versioning == filecrypt.VersioningSuspended) && !guards.CanDeleteVersions {
		s.logger.WarnContext(ctx, "storage: the bucket keeps versions and these keys may not delete one, "+
			"so a 5-byte probe object .orrby-probe-<hex> may stay as old versions with a delete marker; it can be deleted by hand")
	}
	return guards, true
}

// cryptWarnings are the warnings of the activation for g.
func (s *Server) cryptWarnings(ctx context.Context, g filecrypt.Guards) ([]filecrypt.Warning, error) {
	oldKind, err := s.setting(ctx, storage.SettingOldKind, "")
	if err != nil {
		return nil, err
	}
	return filecrypt.Warnings(g, oldKind, s.offsiteUnprotected(ctx)), nil
}

func (s *Server) vaultUsable() bool { return s.secrets != nil && !s.secrets.Locked() }

// writeEncryption answers {encryption} with the row as it is now.
func (s *Server) writeEncryption(w http.ResponseWriter, r *http.Request, status int) {
	row, err := s.filesCryptRow(r.Context())
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	j, err := s.filesEncryptionOf(r.Context(), row)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	writeJSON(w, status, map[string]any{"encryption": j})
}

// POST /admin/storage/encryption/check: the bucket's guards, the warnings,
// a refusal if any, and what a pass would handle. Changes nothing (a probe
// object, written then deleted, when the versioning is on).
func (s *Server) filesCryptCheck(w http.ResponseWriter, r *http.Request) {
	if !s.vaultUsable() {
		s.writeTxError(w, r, errCryptVaultLocked)
		return
	}
	release, ok := s.beginStorageTest(w, r)
	if !ok {
		return
	}
	defer release()
	ctx := r.Context()
	row, err := s.filesCryptRow(ctx)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	f, err := s.readCryptFacts(ctx)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	out := filesEncryptionCheckJSON{Versioning: string(filecrypt.VersioningOff), ObjectLock: string(filecrypt.SettingOff),
		Replication: string(filecrypt.SettingOff), Warnings: []string{}}
	st := filecrypt.State(row.State)
	switch {
	case f.local:
		out.Refusal = string(filecrypt.RefuseLocalStorage)
	case f.move:
		out.Refusal = string(filecrypt.RefuseStorageMoveRunning)
	case f.restore:
		out.Refusal = string(filecrypt.RefuseRestoreRunning)
	case st == filecrypt.StateEncrypting || st == filecrypt.StateDecrypting:
		out.Refusal = string(filecrypt.RefuseFilesCryptRunning)
	}
	if !f.local {
		if _, cs := s.blobs.Current(); cs.State != storage.StateReady {
			writeStorageUnavailable(w)
			return
		}
		g, _ := s.bucketGuards(ctx)
		out.Versioning, out.ObjectLock, out.Replication = string(g.Versioning), string(g.ObjectLock), string(g.Replication)
		if g.Versioning == filecrypt.VersioningEnabled || g.Versioning == filecrypt.VersioningSuspended {
			can := g.CanDeleteVersions
			out.CanDeleteVersions = &can
		}
		ws, err := s.cryptWarnings(ctx, g)
		if err != nil {
			s.internalError(w, r, err)
			return
		}
		for _, x := range ws {
			out.Warnings = append(out.Warnings, string(x))
			if x == filecrypt.WarnOldStoragePlain {
				if out.OldBucket, err = s.setting(ctx, storage.SettingOldS3Bucket, ""); err != nil {
					s.internalError(w, r, err)
					return
				}
			}
		}
	}
	tot, err := s.q.StorageMoveTotals(ctx)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	out.Objects, out.Bytes = tot.Objects, anyInt64(tot.Bytes)
	writeJSON(w, http.StatusOK, out)
}

// POST /admin/storage/encryption/key (confirmed): in state off without a
// key, makes the files key (files.key.<id> in the vault, key_id in the
// row); with one, gives the same again. Either way recovery_shown_at is
// set and the journal says so (keyId only, never the key: R2).
func (s *Server) filesCryptKey(w http.ResponseWriter, r *http.Request) {
	if !s.vaultUsable() {
		s.writeTxError(w, r, errCryptVaultLocked)
		return
	}
	if _, st := s.blobs.Current(); st.Kind != storage.KindS3 {
		s.writeTxError(w, r, errCryptLocal)
		return
	}
	ctx := r.Context()
	s.storageMu.Lock()
	defer s.storageMu.Unlock()
	row, err := s.filesCryptRow(ctx)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	// A key made by the setup has never been given out (a key made here is
	// given out at once): its first download is the setup's.
	by := "admin"
	var key []byte
	if row.KeyID == "" {
		if key, err = s.makeFilesKey(ctx); err != nil {
			s.writeTxError(w, r, filesCryptError(err))
			return
		}
	} else {
		if !row.RecoveryShownAt.Valid && row.State == string(filecrypt.StateOff) {
			by = "setup"
		}
		if key, err = s.readFilesKey(ctx, row.KeyID); err != nil {
			s.writeTxError(w, r, filesCryptError(err))
			return
		}
	}
	now := s.now()
	if err := s.q.SetFilesCryptRecoveryShown(ctx, now.Unix()); err != nil {
		s.internalError(w, r, err)
		return
	}
	name, body := filecrypt.RecoveryFile(key, now.In(serverzone.Current()))
	f := RecoveryKeyFile{KeyID: filecrypt.KeyID(key), FileName: name, Text: string(body)}
	ev := audit.Event{Action: audit.StorageFilesKeyExported, Details: map[string]any{"keyId": f.KeyID, "by": by},
		Target: audit.Target{Kind: audit.TargetStorage}}
	if err := s.auditAlone(r, ev); err != nil {
		s.logger.ErrorContext(ctx, "audit: files key exported", "error", err.Error())
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, f)
}

// makeFilesKey makes a files key for an activation: the vault first, then
// key_id (only in state off), then the ring the S3 storage reads.
func (s *Server) makeFilesKey(ctx context.Context) ([]byte, error) {
	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		return nil, err
	}
	id := filecrypt.KeyID(key)
	if err := s.secrets.Put(ctx, filesKeySecret(id), secrets.NewValue(base64.StdEncoding.EncodeToString(key))); err != nil {
		if errors.Is(err, secrets.ErrLocked) {
			return nil, errCryptVaultLocked
		}
		return nil, err
	}
	n, err := s.q.SetFilesCryptKey(ctx, store.SetFilesCryptKeyParams{KeyID: id, Now: s.now().Unix()})
	if err == nil && n != 1 {
		err = filecrypt.RefuseFilesCryptRunning
	}
	if err != nil {
		// No key_id names it: the key just put goes (C5 of the 1.12.0
		// review), even when ctx is done. Its id is new (32 random bytes),
		// so no key in use is ever erased here.
		if derr := s.secrets.Delete(context.WithoutCancel(ctx), filesKeySecret(id)); derr != nil {
			s.logger.WarnContext(ctx, "files key: remove the key no key_id names", "keyId", id, "error", derr.Error())
		}
		return nil, err
	}
	ring, err := filecrypt.NewKeyring(map[string][]byte{id: key})
	if err != nil {
		return nil, err
	}
	s.factory.Crypt().SetRing(ring)
	return key, nil
}

// readFilesKey reads the files key id from the vault.
func (s *Server) readFilesKey(ctx context.Context, id string) ([]byte, error) {
	v, err := s.secrets.Get(ctx, filesKeySecret(id))
	if err != nil {
		if errors.Is(err, secrets.ErrLocked) {
			return nil, filecrypt.ErrKeyLocked
		}
		return nil, err
	}
	key, err := base64.StdEncoding.DecodeString(v.Reveal())
	if err != nil || len(key) != 32 || filecrypt.KeyID(key) != id {
		return nil, errors.New("files key: the vault's value is not the key of its id")
	}
	return key, nil
}

// POST /admin/storage/encryption/start (confirmed): {keyId, keyStored,
// acceptPlainCopies}. Next judges the request (R7: the recovery key given
// out, and stored away); the engine starts the pass under the freeze.
func (s *Server) filesCryptStart(w http.ResponseWriter, r *http.Request) {
	var req filesEncryptionStartRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	if req.KeyID == "" {
		writeValidation(w, "Give the id of the recovery key you stored.", map[string]string{"keyId": "required"})
		return
	}
	ctx := r.Context()
	f, err := s.readCryptFacts(ctx)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	// The bucket's guards before the lock: they ask the service.
	var warnings []filecrypt.Warning
	g, isS3 := s.bucketGuards(ctx)
	if isS3 {
		if warnings, err = s.cryptWarnings(ctx, g); err != nil {
			s.internalError(w, r, err)
			return
		}
	}
	s.storageMu.Lock()
	defer s.storageMu.Unlock()
	row, err := s.filesCryptRow(ctx)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	if row.KeyID != "" && req.KeyID != row.KeyID {
		s.writeTxError(w, r, errCryptKeyChanged)
		return
	}
	ev := filecrypt.Event{Kind: filecrypt.EvStart, Stored: req.KeyStored, AcceptPlain: req.AcceptPlainCopies,
		Warnings: len(warnings), Move: f.move, Restore: f.restore, Local: f.local}
	if _, err := filecrypt.Next(cryptStatus(row), ev); err != nil {
		s.writeTxError(w, r, filesCryptError(err))
		return
	}
	facts := filecryptmove.StartFacts{Versioning: g.Versioning, Warnings: len(warnings)}
	if err := s.filesCrypt.engine.StartWith(ctx, filecrypt.StateEncrypting, req.AcceptPlainCopies, facts); err != nil {
		s.writeTxError(w, r, filesCryptError(err))
		return
	}
	s.writeEncryption(w, r, http.StatusAccepted)
}

// POST /admin/storage/encryption/disable (confirmed) {confirm: true}: the
// pass that decrypts every file (from on, or Next 9a from a pass paused on
// problems).
func (s *Server) filesCryptDisable(w http.ResponseWriter, r *http.Request) {
	if !decodeMoveConfirm(w, r) {
		return
	}
	ctx := r.Context()
	f, err := s.readCryptFacts(ctx)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	s.storageMu.Lock()
	defer s.storageMu.Unlock()
	row, err := s.filesCryptRow(ctx)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	ev := filecrypt.Event{Kind: filecrypt.EvDisable, Move: f.move, Restore: f.restore, Local: f.local}
	if _, err := filecrypt.Next(cryptStatus(row), ev); err != nil {
		s.writeTxError(w, r, filesCryptError(err))
		return
	}
	if err := s.filesCrypt.engine.Disable(ctx); err != nil {
		s.writeTxError(w, r, filesCryptError(err))
		return
	}
	s.writeEncryption(w, r, http.StatusAccepted)
}

// POST /admin/storage/encryption/pause, resume and retry: the engine's
// actions; nothing is lost by any of them.
func (s *Server) filesCryptPause(w http.ResponseWriter, r *http.Request) {
	s.filesCryptAction(w, r, s.filesCrypt.engine.Pause)
}

func (s *Server) filesCryptResume(w http.ResponseWriter, r *http.Request) {
	s.filesCryptAction(w, r, s.filesCrypt.engine.Resume)
}

func (s *Server) filesCryptRetry(w http.ResponseWriter, r *http.Request) {
	s.filesCryptAction(w, r, s.filesCrypt.engine.Retry)
}

func (s *Server) filesCryptAction(w http.ResponseWriter, r *http.Request, act func(context.Context) error) {
	if err := act(r.Context()); err != nil {
		s.writeTxError(w, r, filesCryptError(err))
		return
	}
	s.writeEncryption(w, r, http.StatusOK)
}

// POST /admin/storage/encryption/approve (confirmed) {problems: n}: the
// problems of a decrypting pass, as many as the administrator saw.
func (s *Server) filesCryptApprove(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Problems *int64 `json:"problems"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}
	if req.Problems == nil || *req.Problems < 0 {
		writeValidation(w, "Give the number of problems you saw.", map[string]string{"problems": "required"})
		return
	}
	if err := s.filesCrypt.engine.Approve(r.Context(), *req.Problems); err != nil {
		s.writeTxError(w, r, filesCryptError(err))
		return
	}
	s.writeEncryption(w, r, http.StatusOK)
}

// GET /admin/storage/encryption/problems?after=: the problems of the pass,
// 100 a page, by key.
func (s *Server) filesCryptProblems(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	row, err := s.filesCryptRow(ctx)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	rows, err := s.q.ListFilesCryptProblems(ctx, store.ListFilesCryptProblemsParams{PassID: row.PassID,
		After: r.URL.Query().Get("after"), Limit: filesCryptProblemsPage})
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	out := make([]filesCryptProblemJSON, 0, len(rows))
	next := ""
	for _, p := range rows {
		out = append(out, filesCryptProblemJSON{Key: p.ObjectKey, Kind: p.Kind, NodeName: p.NodeName,
			ThumbOf: p.ThumbOf, VersionOf: p.VersionOf, AddonID: p.AddonID})
	}
	if len(rows) == filesCryptProblemsPage {
		next = rows[len(rows)-1].ObjectKey
	}
	writeJSON(w, http.StatusOK, map[string]any{"problems": out, "next": next})
}

// makeSetupFilesKey makes the files key in the setup's transaction (1.12.0,
// encrypt: true): files.key.<id> in the vault and key_id in the row, the
// state left off (A-M3). The ring is set once the transaction is kept.
func (s *Server) makeSetupFilesKey(ctx context.Context, tx *sql.Tx, q *store.Queries) (*filecrypt.Keyring, error) {
	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		return nil, err
	}
	id := filecrypt.KeyID(key)
	if err := s.putSecretTx(ctx, tx, filesKeySecret(id), secrets.NewValue(base64.StdEncoding.EncodeToString(key))); err != nil {
		return nil, err
	}
	n, err := q.SetFilesCryptKey(ctx, store.SetFilesCryptKeyParams{KeyID: id, Now: s.now().Unix()})
	if err != nil {
		return nil, err
	}
	if n != 1 {
		return nil, errors.New("setup: the encryption of the files is not off")
	}
	return filecrypt.NewKeyring(map[string][]byte{id: key})
}
