// Package control is the local command of Orrby (#119): `orrby install`,
// `orrby uninstall` and `orrby list` ask the running Orrby, through a Unix
// socket in its data directory, to make the same changes as Administration >
// Components (the registry's ApplyChanges, without HTTP).
//
// The socket is <data>/run/orrby.sock: the directory is 0700, the socket
// file is created 0600 (its mode is set on the socket before bind, so the
// file never exists with a wider mode), and a caller whose uid is not the
// server's (or root) is refused, as is the overflow uid 65534 (a uid that
// does not map into the server's user namespace, as with rootless Docker).
// Nothing listens on the network. Any process of the host running with the
// server's uid can use it: the same trust as orrby.db, which that process
// can open anyway.
//
// One JSON request per connection, one JSON answer, each carrying the
// protocol version.
package control

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"

	"github.com/quelquun667/orrby/internal/api"
	"github.com/quelquun667/orrby/internal/serverbackup"
)

// Version is the protocol version of a request and its answer.
const Version = 1

// The operations of a request.
const (
	OpList      = "list"
	OpInstall   = "install"
	OpUninstall = "uninstall"
	// OpImpact asks what erasing ID would delete (the counts of the
	// page's removal dialog), before `orrby uninstall --erase` asks for the
	// name.
	OpImpact = "impact"
	// OpTwoFactorReset turns off the two-step sign-in of User and ends its
	// sessions (`orrby 2fa reset <name>`): for the last administrator, who
	// lost their phone and their recovery codes.
	OpTwoFactorReset = "2fa_reset"
	// OpPasswordReset gives the local account User a temporary password to
	// change at its next sign-in (`orrby admin reset-password <name>`):
	// the way back in for the rescue administrator (#303). The answer's
	// Password is shown once.
	OpPasswordReset = "password_reset"
	// OpSecretsReset erases every secret and makes a new key, after a copy
	// of the database (`orrby secrets reset`): the way out when secret.key
	// is lost (#303). The answer's Backup names the copy.
	OpSecretsReset = "secrets_reset"
	// OpFilesKeyExport gives the recovery key file of the files key in use
	// (`orrby files-key export`): Response.FilesKey, with KeyID.
	OpFilesKeyExport = "files_key_export"
	// OpFilesKeyImport puts the files key of Request.RecoveryKey back into
	// the vault (`orrby files-key import`), when it is the key in use.
	OpFilesKeyImport = "files_key_import"
	// OpSyncRenew draws a new sync generation for the calendar sync
	// (`orrby sync renew`): every device loads its calendars again, after
	// a whole volume was put back (#68).
	OpSyncRenew = "sync_renew"
	// OpAddressReset clears Orrby's address saved in Administration >
	// Security (`orrby admin reset-address`, #95): the way back when a wrong
	// address refuses every write. It never touches ORRBY_BASE_URL. The
	// answer's Old is the address cleared, Env ORRBY_BASE_URL.
	OpAddressReset = "address_reset"
	// OpStorageStatus asks the storage move's state (`orrby storage
	// status`), OpStorageCancel cancels it (`orrby storage cancel`,
	// 1.10.0). The answer's Storage is the state after the request.
	OpStorageStatus = "storage_status"
	OpStorageCancel = "storage_cancel"
)

// The codes of an answer's error.
const (
	// CodeForbidden: the caller's uid is not allowed.
	CodeForbidden = "forbidden"
	// CodeBadRequest: an unreadable request, a wrong version, an unknown op.
	CodeBadRequest = "bad_request"
	// CodeBadVersion: the command and the running Orrby differ.
	CodeBadVersion = "bad_version"
	// CodeBusy: another orrby command is being served.
	CodeBusy = "busy"
	// The registry's refusals (nothing changed).
	CodeInvalid         = "invalid"
	CodeNotFound        = "addon_not_found"
	CodeConfirmMismatch = "addon_confirm_mismatch"
	CodeAddonBusy       = "addon_busy"
	// CodeNoData: an erase of a component with nothing to erase (never
	// added, or erased already).
	CodeNoData = "addon_no_data"
	// CodeChanged: an erase whose component was added or removed since the
	// command counted its data.
	CodeChanged = "addon_changed"
	// CodeUnknownTables: an erase of a component whose prefix names tables
	// of the database that it does not own (nothing was changed or erased).
	CodeUnknownTables = "addon_unknown_tables"
	// CodeNotConfigurable: --config for an addon without settings.
	CodeNotConfigurable = "addon_not_configurable"
	// CodeConfigUnsupported: --config for an addon with settings, which the
	// core cannot store yet (no addon of v0.2 has settings).
	CodeConfigUnsupported = "config_unsupported"
	// CodeChangeFailed: the change stopped half way (Failed, Done, NotRun,
	// Backup say what it did).
	CodeChangeFailed = "change_failed"
	// CodeInternal: anything else (the server log has the cause).
	CodeInternal = "internal"
	// The refusals of OpTwoFactorReset (nothing changed).
	CodeUserNotFound = "user_not_found"
	CodeTwoFactorOff = "two_factor_off"
	// CodeNotLocal: OpPasswordReset of a directory or SSO account.
	CodeNotLocal = "user_not_local"
	// CodeUserDisabled: OpPasswordReset of an account an administrator
	// disabled, without Request.Enable.
	CodeUserDisabled = "user_disabled"
	// The refusals around the files key (OpSecretsReset with or without
	// Request.RecoveryKey, and the files-key commands): nothing changed.
	// CodeFilesEncrypted: files are encrypted and no recovery key was
	// given; CodeRecoveryKeyInvalid: not a recovery key, or mistyped;
	// CodeRecoveryKeyMismatch: not the files key in use.
	CodeFilesEncrypted      = "files_encrypted"
	CodeRecoveryKeyInvalid  = "recovery_key_invalid"
	CodeRecoveryKeyMismatch = "recovery_key_mismatch"
)

// Request is what the command sends.
type Request struct {
	V  int    `json:"v"`
	Op string `json:"op"`
	// ID is the addon of install and uninstall.
	ID string `json:"id,omitempty"`
	// Erase (uninstall only) deletes the addon's data; Confirm is the name
	// typed to allow it, compared by the registry as the page's.
	Erase   bool   `json:"erase,omitempty"`
	Confirm string `json:"confirm,omitempty"`
	// From (erase only) is the addon's state when the command counted
	// what the erase deletes (Response.From of OpImpact): the registry
	// refuses the erase when it is not the state any more (CodeChanged).
	From string `json:"from,omitempty"`
	// AddedAt (erase only) is the addon's added_at counted with From
	// (Response.AddedAt), "" when it had none: the registry refuses the
	// erase when it was added again since, even if its state is From again.
	AddedAt string `json:"addedAt,omitempty"`
	// Config (install only) is the addon's settings, a JSON object.
	Config json.RawMessage `json:"config,omitempty"`
	// User is the account of OpTwoFactorReset and OpPasswordReset.
	User string `json:"user,omitempty"`
	// Enable (OpPasswordReset only) enables the account again if an
	// administrator disabled it; without it, such an account is refused.
	Enable bool `json:"enable,omitempty"`
	// Out is OpBackup's file, an absolute path the server writes; and
	// Passphrase the backup's (never logged).
	Out        string `json:"out,omitempty"`
	Passphrase string `json:"passphrase,omitempty"` //nolint:gosec // G117: sent on the local socket only
	// NoPassphrase asks OpBackup for a backup without a passphrase
	// (`orrby backup --no-passphrase`); never with Passphrase.
	NoPassphrase bool `json:"no_passphrase,omitempty"`
	// RecoveryKey is the text of a recovery key file: OpSecretsReset keeps
	// the files key with it (`--recovery-key`). Never logged.
	RecoveryKey string `json:"recoveryKey,omitempty"` //nolint:gosec // G117: sent on the local socket only
}

// Response is what the running Orrby answers.
type Response struct {
	V int `json:"v"`
	// Lang is the instance's language ("en" or "fr"), for the messages the
	// command prints.
	Lang string `json:"lang"`
	// TimeZone answers OpStorageStatus and OpStorageCancel: the IANA name
	// of the server's time zone, for the command to write its dates in it
	// and not in the zone of its own process (`docker exec`). "" when the
	// server does not know it, or is older: the command then keeps its
	// own zone.
	TimeZone string `json:"time_zone,omitempty"`
	// Addons is the list after the request (list, install, uninstall).
	Addons []api.AddonRow `json:"addons,omitempty"`
	// Impact answers OpImpact, with the addon's state as Request.From
	// names it (api.AddonFromAdded or api.AddonFromRemoved), and NoData
	// when nothing of it is left to erase: the command then refuses before
	// it asks for the name.
	Impact *api.AddonImpact `json:"impact,omitempty"`
	From   string           `json:"from,omitempty"`
	NoData bool             `json:"noData,omitempty"`
	// AddedAt is the addon's added_at read with From (RFC 3339), "" when
	// it has no row: the command sends it back with the erase.
	AddedAt string `json:"addedAt,omitempty"`
	// Password answers OpPasswordReset: the temporary password.
	Password string `json:"password,omitempty"`
	// Enabled (OpPasswordReset): the account, disabled, was enabled again.
	Enabled bool `json:"enabled,omitempty"`
	// Backup answers OpSecretsReset: the copy of the database taken first.
	Backup string `json:"backup,omitempty"`
	// KeyKept (OpSecretsReset): the files key was kept.
	KeyKept bool `json:"keyKept,omitempty"`
	// KeyID answers OpFilesKeyExport and OpFilesKeyImport; FilesKey is
	// the recovery key file OpFilesKeyExport gives (never logged).
	KeyID    string `json:"keyId,omitempty"`
	FilesKey string `json:"filesKey,omitempty"` //nolint:gosec // G117: sent on the local socket only
	// Old answers OpAddressReset: the address cleared, "" when none was
	// saved; Env is ORRBY_BASE_URL, "" when unset (it still wins then).
	Old string `json:"old,omitempty"`
	Env string `json:"env,omitempty"`
	// OpBackup's lines: each Progress, then the backup's manifest and end.
	Progress       *serverbackup.Progress `json:"progress,omitempty"`
	BackupManifest *serverbackup.Manifest `json:"backupManifest,omitempty"`
	BackupEnd      *serverbackup.End      `json:"backupEnd,omitempty"`
	// Storage answers OpStorageStatus and OpStorageCancel.
	Storage *api.StorageMoveStatus `json:"storage,omitempty"`
	Error   *Error                 `json:"error,omitempty"`
}

// Error is a refused or failed request.
type Error struct {
	Code string `json:"code"`
	// Message is in English, for the logs and for a code the command does
	// not know.
	Message string `json:"message"`
	// UID is the refused caller's (CodeForbidden).
	UID *uint32 `json:"uid,omitempty"`
	// What a change that stopped half way did (CodeChangeFailed).
	Failed string `json:"failed,omitempty"`
	Done   string `json:"done,omitempty"`
	NotRun string `json:"notRun,omitempty"`
	Backup string `json:"backup,omitempty"`
}

// SocketPath is the socket of the Orrby whose data directory is dataDir.
func SocketPath(dataDir string) string {
	return filepath.Join(dataDir, "run", "orrby.sock")
}

// maxPath is the longest path a Unix socket takes on Linux (sun_path is
// 108 bytes with its final NUL).
const maxPath = 107

// ErrPathTooLong: the control socket's path does not fit a Unix socket (a
// long ORRBY_DATA_DIR). The server and the command both say so, with what to
// do about it (owner's decision, 2026-12-03: the socket is opened as before).
var ErrPathTooLong = errors.New("the control socket path is too long for a Unix socket")

// PathTooLong reports whether path is over what a Unix socket takes, with
// its length and the limit.
func PathTooLong(path string) (length, limit int, tooLong bool) {
	return len(path), maxPath, len(path) > maxPath
}

// LangFromEnv is the language of a process: French when LC_ALL, else
// LC_MESSAGES, else LANG (the first one set) starts with "fr", English
// otherwise. The running Orrby uses its own environment: that is the
// instance's language, and `docker exec` shares the container's.
func LangFromEnv() string {
	return langOf(os.Getenv)
}

func langOf(getenv func(string) string) string {
	for _, k := range []string{"LC_ALL", "LC_MESSAGES", "LANG"} {
		if v := getenv(k); v != "" {
			if strings.HasPrefix(strings.ToLower(v), "fr") {
				return "fr"
			}
			return "en"
		}
	}
	return "en"
}
