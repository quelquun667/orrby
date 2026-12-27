package api

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/base64"
	"errors"
	"fmt"
	"log/slog"
	"math/big"
	"path/filepath"
	"time"

	"github.com/quelquun667/orrby/internal/audit"
	"github.com/quelquun667/orrby/internal/auth"
	"github.com/quelquun667/orrby/internal/db"
	"github.com/quelquun667/orrby/internal/db/store"
	"github.com/quelquun667/orrby/internal/directory"
	"github.com/quelquun667/orrby/internal/filecrypt"
	"github.com/quelquun667/orrby/internal/inflight"
	"github.com/quelquun667/orrby/internal/secrets"
	"github.com/quelquun667/orrby/internal/serverzone"
	"github.com/quelquun667/orrby/internal/storage"
)

// ErrNotLocal is the error of ResetPassword for an account that has no
// password here (a directory or SSO account): its password is the
// directory's or the provider's.
var ErrNotLocal = errors.New("the account is not a local account")

// ErrUserDisabled is the error of ResetPassword for an account an
// administrator disabled, without enable: a reset never undoes that
// decision unless asked (owner's decision, 2026-11-26).
var ErrUserDisabled = errors.New("the account was disabled by an administrator")

// ErrNoSecretsStore is the error of ResetSecrets for a server without one.
var ErrNoSecretsStore = errors.New("no secrets store")

// tempPasswordAlphabet leaves out the characters that read alike.
const tempPasswordAlphabet = "abcdefghjkmnpqrstuvwxyzABCDEFGHJKMNPQRSTUVWXYZ23456789"

// tempPassword is a temporary password of 20 random characters that meets
// any rule the page allows (the four kinds, up to 20 characters).
func tempPassword() (string, error) {
	b := make([]byte, 0, 24)
	for range 20 {
		n, err := rand.Int(rand.Reader, big.NewInt(int64(len(tempPasswordAlphabet))))
		if err != nil {
			return "", err
		}
		b = append(b, tempPasswordAlphabet[n.Int64()])
	}
	// One of each kind, whatever the draw gave.
	return string(b[:16]) + "Aa7-" + string(b[16:]), nil
}

// ResetPassword answers `orrby admin reset-password <user>` (internal/control,
// the local control socket only: there is no HTTP route): the local account
// gets a temporary password, to change at its next sign-in, and loses its
// sessions, its API tokens, its known places and its sign-ins waiting for
// a code. A disabled account is refused (ErrUserDisabled), unless enable:
// it is then enabled again, and enabled says so (the way back in when the
// last administrator is locked out). Returns the temporary password, which
// is shown once and never logged.
func (s *Server) ResetPassword(ctx context.Context, actor, username string, enable bool) (pw string, enabled bool, err error) {
	pw, err = tempPassword()
	if err != nil {
		return "", false, err
	}
	hash, err := auth.HashPassword(ctx, pw, s.params)
	if err != nil {
		return "", false, err
	}
	var userID int64
	err = s.withSQLTx(ctx, func(tx *sql.Tx, q *store.Queries) error {
		u, err := q.GetUserByUsername(ctx, username)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrUserNotFound
		}
		if err != nil {
			return err
		}
		if u.Source != directory.SourceLocal {
			return ErrNotLocal
		}
		if u.Disabled && !enable {
			return ErrUserDisabled
		}
		userID = u.ID
		now := s.now()
		if _, err := q.SetMustChangePassword(ctx, store.SetMustChangePasswordParams{
			PasswordHash: sql.NullString{String: hash, Valid: true}, MustChangePassword: 1,
			PasswordChangedAt: sql.NullInt64{Int64: now.Unix(), Valid: true}, ID: u.ID,
		}); err != nil {
			return err
		}
		if u.Disabled {
			if err := directory.EnableAccount(ctx, q, u.ID); err != nil {
				return err
			}
			enabled = true
		}
		if err := s.gate.EndSessions(ctx, tx, inflight.Scope{UserID: u.ID, Tokens: true}); err != nil {
			return err
		}
		if err := revokeUserTokens(ctx, q, u.ID, now); err != nil {
			return err
		}
		if _, err := q.DeleteUserKnownLogins(ctx, store.DeleteUserKnownLoginsParams{UserID: u.ID}); err != nil {
			return err
		}
		return audit.Record(ctx, q, audit.Event{At: now, Action: audit.UserPasswordReset, Target: userTarget(u),
			Details: map[string]any{"reason": "command"}})
	})
	if err != nil {
		return "", false, err
	}
	s.challenges.dropUser(userID)
	s.logger.WarnContext(ctx, "password reset from the command line", "user", username, "by", actor, "enabled", enabled)
	return pw, enabled, nil
}

// ResetSecrets answers `orrby secrets reset` (the local control socket
// only): as the Storage page's reset, a copy of the database first, then
// every secret erased and a new key; the addons' secrets (ldap, sso) are
// entered again. The way out when secret.key is lost and the page cannot be
// reached.
func (s *Server) ResetSecrets(ctx context.Context, actor string) (string, error) {
	return s.ResetSecretsKeeping(ctx, actor, "")
}

// ResetSecretsKeeping is ResetSecrets with the recovery key of the files
// key (`orrby secrets reset --recovery-key <file>`, recovery its text; ""
// without). While files are encrypted it is needed (ErrFilesEncrypted);
// it is checked before anything, the copy included (ErrRecoveryKeyInvalid,
// ErrRecoveryKeyMismatch: nothing erased, the refusal journaled, A-F-a),
// and the reset keeps the files key in its transaction (R8).
func (s *Server) ResetSecretsKeeping(ctx context.Context, actor, recovery string) (string, error) {
	if s.secrets == nil || s.resetVault == nil || s.dataDir == "" {
		return "", ErrNoSecretsStore
	}
	s.storageMu.Lock()
	defer s.storageMu.Unlock()
	// 1.10.0: not during a storage move before its switch, nor while an
	// old S3 storage is kept (R7): ErrStorageMoveRunning for the command.
	if err := s.storageChangeRefusal(ctx, true); err != nil {
		return "", errors.Join(ErrStorageMoveRunning, err)
	}
	keyReset, reason, err := s.judgeFilesKeyReset(ctx, recovery)
	if reason != "" {
		ev := filesKeyRefusedEvent(s.now(), reason, "command")
		if aerr := s.withTx(ctx, func(q *store.Queries) error { return audit.Record(ctx, q, ev) }); aerr != nil {
			s.logger.ErrorContext(ctx, "audit: secrets reset refused", "error", aerr.Error())
		}
		s.logger.WarnContext(ctx, "secrets reset refused: the files key would be lost", "by", actor, "reason", reason)
	}
	if err != nil {
		return "", err
	}
	backups := filepath.Join(s.dataDir, "backups")
	backup, err := db.BackupBefore(ctx, s.db, backups, vaultResetCopy, s.now(), s.logger)
	if err != nil {
		return "", fmt.Errorf("copy the database first: %w; nothing was erased", err)
	}
	resetErr := s.resetVaultKeeping(ctx, keyReset)
	if backend, err := s.setting(ctx, storage.SettingKind, storage.KindLocal); err == nil && backend == storage.KindS3 {
		if err := s.reloadS3(ctx); err != nil {
			resetErr = errors.Join(resetErr, err)
		}
	}
	s.addonsAfterVaultReset(ctx)
	ev := storageEvent("vault_reset")
	if resetErr != nil {
		ev.Details["reason"] = "failed"
	}
	ev.At = s.now()
	if err := s.withTx(ctx, func(q *store.Queries) error { return audit.Record(ctx, q, ev) }); err != nil {
		resetErr = errors.Join(resetErr, err)
	}
	if resetErr != nil {
		return backup, resetErr
	}
	// Older copies go once the reset succeeded, never for one that failed:
	// the copy just taken stays whatever happens (#329).
	if err := db.PruneBefore(backups, vaultResetCopy, keepVaultResetCopies, backup); err != nil {
		s.logger.WarnContext(ctx, "vault reset: remove old database copies", "dir", backups, "error", err.Error())
	}
	s.logger.WarnContext(ctx, "secrets store reset from the command line, every secret erased", "by", actor, "backup", backup)
	return backup, nil
}

// The refusals of a reset of the secrets around the files key (R8; contract,
// "Les clés"): nothing is erased.
var (
	// ErrFilesEncrypted: files are encrypted (state other than off) and no
	// recovery key was given; the reset would lose them.
	ErrFilesEncrypted = errors.New("files are encrypted: give the recovery key of the files key")
	// ErrRecoveryKeyInvalid: the recovery key is not one (format or
	// checksum).
	ErrRecoveryKeyInvalid = errors.New("the recovery key is mistyped or not a recovery key")
	// ErrRecoveryKeyMismatch: the recovery key is not the files key in use.
	ErrRecoveryKeyMismatch = errors.New("the recovery key is not the files key in use")
)

// filesKeyReset is what a reset of the vault does with the files key,
// judged before anything is erased (A-F-a).
type filesKeyReset struct {
	// keep is the files key written again in the reset's transaction
	// (secrets.Store.ResetKeeping); nil keeps nothing.
	keep map[string]secrets.Value
	// ring is the keyring the storage reads with after the reset.
	ring *filecrypt.Keyring
	// forget: state off with a key made for an activation not begun; its
	// key_id goes back to "" (the key is erased with the others).
	forget bool
}

// describe is what every form of a filesKeyReset prints: never the key
// (C6 of the 1.12.0 review; fmt does not call the methods of the
// unexported fields keep and ring).
func (j filesKeyReset) describe() string {
	return fmt.Sprintf("filesKeyReset{keep: %d key(s), ring: %t, forget: %t}", len(j.keep), j.ring != nil, j.forget)
}

func (j filesKeyReset) String() string             { return j.describe() }
func (j filesKeyReset) GoString() string           { return j.describe() }
func (j filesKeyReset) Format(f fmt.State, _ rune) { _, _ = f.Write([]byte(j.describe())) }
func (j filesKeyReset) LogValue() slog.Value       { return slog.StringValue(j.describe()) }

// judgeFilesKeyReset reads the encryption of the files and the recovery
// key text ("" when none was given). In state off nothing is needed; a key
// given is still checked, and kept. Otherwise the recovery key must decode
// (format and checksum) and be the key of files_crypt.key_id. The refusal
// is one of ErrFilesEncrypted, ErrRecoveryKeyInvalid and
// ErrRecoveryKeyMismatch, with its journal reason.
func (s *Server) judgeFilesKeyReset(ctx context.Context, recovery string) (filesKeyReset, string, error) {
	row, err := s.q.GetFilesCrypt(ctx)
	if err != nil {
		return filesKeyReset{}, "", fmt.Errorf("read the encryption of the files: %w", err)
	}
	if recovery == "" {
		if row.State != string(filecrypt.StateOff) {
			return filesKeyReset{}, "files_encrypted", ErrFilesEncrypted
		}
		ring, err := filecrypt.NewKeyring(nil)
		if err != nil {
			return filesKeyReset{}, "", err
		}
		return filesKeyReset{ring: ring, forget: row.KeyID != ""}, "", nil
	}
	key, err := filecrypt.DecodeRecovery(recovery)
	if err != nil {
		return filesKeyReset{}, "recovery_key_invalid", ErrRecoveryKeyInvalid
	}
	id := filecrypt.KeyID(key)
	if id != row.KeyID {
		return filesKeyReset{}, "recovery_key_mismatch", ErrRecoveryKeyMismatch
	}
	ring, err := filecrypt.NewKeyring(map[string][]byte{id: key})
	if err != nil {
		return filesKeyReset{}, "", err
	}
	return filesKeyReset{ring: ring,
		keep: map[string]secrets.Value{filesKeySecret(id): secrets.NewValue(base64.StdEncoding.EncodeToString(key))}}, "", nil
}

// filesKeyRefusedEvent is the journal line of a reset refused for the
// files key (by: "command" or "admin").
func filesKeyRefusedEvent(at time.Time, reason, by string) audit.Event {
	return audit.Event{At: at, Action: audit.StorageFilesKeyRefused, Details: map[string]any{"reason": reason, "by": by},
		Target: audit.Target{Kind: audit.TargetStorage}}
}

// resetVaultKeeping erases the secrets, keeping j's files key in the same
// transaction (ResetKeeping), then gives the storage the keyring it reads
// with and forgets a key made for an activation not begun. Only the ring
// changes in the storage's Crypt: its state is the engine's (R3).
func (s *Server) resetVaultKeeping(ctx context.Context, j filesKeyReset) error {
	var err error
	if j.keep == nil {
		err = s.resetVault(ctx)
	} else {
		err = s.secrets.ResetKeeping(ctx, j.keep)
	}
	if err != nil {
		return err
	}
	if j.forget {
		if _, err := s.q.SetFilesCryptKey(ctx, store.SetFilesCryptKeyParams{KeyID: "", Now: s.now().Unix()}); err != nil {
			return fmt.Errorf("forget the files key made for an activation not begun: %w", err)
		}
	}
	if s.factory != nil && j.ring != nil {
		s.factory.Crypt().SetRing(j.ring)
	}
	return nil
}

// AddonVaultReset is what the addon registry (*addonhost.Registry) does
// after a reset of the secrets store, when it implements it: the addons
// that read with the store's key (the version history) take the new one,
// without a restart of Orrby (#142).
type AddonVaultReset interface {
	VaultReset(ctx context.Context)
}

// addonsAfterVaultReset tells the registry that the secrets store was
// reset, whatever the reset's outcome (as the storage, rebuilt whatever
// happened): the version history's ids derive from secret.key, and a
// component put in error because the store was locked starts again.
func (s *Server) addonsAfterVaultReset(ctx context.Context) {
	if r, ok := s.addons.(AddonVaultReset); ok {
		r.VaultReset(ctx)
	}
}

// The refusals of `orrby files-key export` and `import`.
var (
	// ErrFilesKeyNone: no files key was made.
	ErrFilesKeyNone = errors.New("no files key")
	// ErrFilesKeyLocked: the secrets store is locked (secret.key lost).
	ErrFilesKeyLocked = errors.New("the secrets store is locked")
)

// FilesKeyID is files_crypt.key_id, "" when no files key was made.
func (s *Server) FilesKeyID(ctx context.Context) (string, error) {
	row, err := s.q.GetFilesCrypt(ctx)
	if err != nil {
		return "", fmt.Errorf("read the encryption of the files: %w", err)
	}
	return row.KeyID, nil
}

// ExportFilesKey answers `orrby files-key export`: the recovery key file of
// the files key in use (filecrypt.RecoveryFile), its id, and
// recovery_shown_at noted, as the Storage page's route does.
func (s *Server) ExportFilesKey(ctx context.Context, actor string) (string, []byte, error) {
	if s.secrets == nil {
		return "", nil, ErrNoSecretsStore
	}
	id, err := s.FilesKeyID(ctx)
	if err != nil {
		return "", nil, err
	}
	if id == "" {
		return "", nil, ErrFilesKeyNone
	}
	key, err := s.readFilesKey(ctx, id)
	if errors.Is(err, filecrypt.ErrKeyLocked) {
		return "", nil, ErrFilesKeyLocked
	}
	if err != nil {
		return "", nil, err
	}
	now := s.now()
	_, body := filecrypt.RecoveryFile(key, now.In(serverzone.Current()))
	ev := audit.Event{At: now, Action: audit.StorageFilesKeyExported, Details: map[string]any{"keyId": id, "by": "command"},
		Target: audit.Target{Kind: audit.TargetStorage}}
	if err := s.withTx(ctx, func(q *store.Queries) error {
		if err := q.SetFilesCryptRecoveryShown(ctx, now.Unix()); err != nil {
			return err
		}
		return audit.Record(ctx, q, ev)
	}); err != nil {
		return "", nil, err
	}
	s.logger.InfoContext(ctx, "files key exported from the command line", "by", actor, "keyId", id)
	return id, body, nil
}

// ImportFilesKey answers `orrby files-key import`: key goes back into the
// vault as files.key.<id> when it is the key of files_crypt.key_id
// (ErrRecoveryKeyMismatch otherwise) and the vault is open
// (ErrFilesKeyLocked: the way then is `orrby secrets reset
// --recovery-key`). The storage then reads with it.
func (s *Server) ImportFilesKey(ctx context.Context, actor string, key []byte) (string, error) {
	if s.secrets == nil {
		return "", ErrNoSecretsStore
	}
	s.storageMu.Lock()
	defer s.storageMu.Unlock()
	cur, err := s.FilesKeyID(ctx)
	if err != nil {
		return "", err
	}
	id := filecrypt.KeyID(key)
	if len(key) != 32 || cur == "" || id != cur {
		return "", ErrRecoveryKeyMismatch
	}
	if s.secrets.Locked() {
		return "", ErrFilesKeyLocked
	}
	ring, err := filecrypt.NewKeyring(map[string][]byte{id: key})
	if err != nil {
		return "", err
	}
	if err := s.secrets.Put(ctx, filesKeySecret(id), secrets.NewValue(base64.StdEncoding.EncodeToString(key))); err != nil {
		if errors.Is(err, secrets.ErrLocked) {
			return "", ErrFilesKeyLocked
		}
		return "", err
	}
	if s.factory != nil {
		s.factory.Crypt().SetRing(ring)
	}
	ev := audit.Event{At: s.now(), Action: audit.StorageFilesKeyImported, Details: map[string]any{"keyId": id},
		Target: audit.Target{Kind: audit.TargetStorage}}
	if err := s.withTx(ctx, func(q *store.Queries) error { return audit.Record(ctx, q, ev) }); err != nil {
		s.logger.ErrorContext(ctx, "audit: files key imported", "error", err.Error())
	}
	s.logger.WarnContext(ctx, "files key imported from the command line", "by", actor, "keyId", id)
	return id, nil
}
