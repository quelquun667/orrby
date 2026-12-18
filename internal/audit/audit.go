// Package audit writes the audit log (migration 00032, table audit_log):
// who did what, to what, from where, when. The log is visible to
// administrators only and kept 180 days by default (owner's decision,
// 2026-11-25).
//
// Record writes in the caller's transaction, the one that makes the change,
// so that an action and its line are kept or lost together:
//
//	err := s.withTx(ctx, func(q *store.Queries) error {
//		if _, err := q.RenameGroup(ctx, ...); err != nil {
//			return err
//		}
//		return audit.Record(ctx, q, audit.Event{At: now, Actor: ..., Action: audit.GroupRename, ...})
//	})
//
// A line never holds a file's content nor a secret: Details takes small
// facts (an old and a new quota, a level) under the closed list of
// DetailKeys, Check refuses a value that looks like a token of Orrby
// ("orrby_...") and the values of a secret setting, and a failed sign-in
// under an unknown name keeps no name (what was typed may be a password).
// The decisions (Check, Clean, PickQuery) are pure functions; Record and
// List only run what they return.
package audit

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/quelquun667/orrby/internal/db/store"
)

// Action is what happened, "<area>.<verb>". The list is closed: an action
// the log does not know is refused, so that the Journal's filter by kind
// (the area, the part before the dot) stays complete. The audit issue (#277)
// adds the ones it needs here and in web/src/lib/api/types.ts (AuditAction).
type Action string

// The actions of v0.6. Areas: auth, user, group, space, node, link, token,
// setting, storage, mount, addon, upload.
const (
	AuthLogin          Action = "auth.login"
	AuthLoginFailed    Action = "auth.login_failed"
	AuthLogout         Action = "auth.logout"
	AuthPasswordChange Action = "auth.password_change"
	AuthTwoFactorOn    Action = "auth.two_factor_on"
	AuthTwoFactorOff   Action = "auth.two_factor_off"

	UserCreate        Action = "user.create"
	UserUpdate        Action = "user.update"
	UserPasswordReset Action = "user.password_reset"
	UserDisable       Action = "user.disable"
	UserEnable        Action = "user.enable"
	UserDelete        Action = "user.delete"
	// UserDeleteStarted: a deletion of an account judged and begun, written
	// before its personal space is emptied (#329): the space may be gone
	// even when no user.delete follows.
	UserDeleteStarted Action = "user.delete_started"
	UserQuota         Action = "user.quota"

	GroupCreate       Action = "group.create"
	GroupRename       Action = "group.rename"
	GroupDelete       Action = "group.delete"
	GroupMemberAdd    Action = "group.member_add"
	GroupMemberRemove Action = "group.member_remove"
	GroupQuota        Action = "group.quota"
	// GroupUpdate: a group's other settings (its right to create links).
	GroupUpdate Action = "group.update"

	SpaceCreate Action = "space.create"
	SpaceRename Action = "space.rename"
	SpaceDelete Action = "space.delete"
	SpaceQuota  Action = "space.quota"
	SpaceAccess Action = "space.access"
	// SpaceRestore and SpacePurge: a deleted space back from the trash, or
	// gone for good (#277).
	SpaceRestore Action = "space.restore"
	SpacePurge   Action = "space.purge"

	NodeAccess Action = "node.access"

	LinkCreate  Action = "link.create"
	LinkUpdate  Action = "link.update"
	LinkDisable Action = "link.disable"

	TokenCreate Action = "token.create"
	TokenRevoke Action = "token.revoke"

	// AccountExport: a person downloaded the archive of all their data
	// (GET /account/export; target the person, details the counts of the
	// archive, never a name in it).
	AccountExport Action = "account.export"
	// AccountImport: an import of such an archive ended (POST
	// /account/import's task; target the person, details the mode and the
	// counts of its summary, never a name).
	AccountImport Action = "account.import"

	SettingUpdate  Action = "setting.update"
	FileTypeAdd    Action = "setting.file_type_add"
	FileTypeRemove Action = "setting.file_type_remove"
	// SettingSetup: the installation, done once (#277).
	SettingSetup Action = "setting.setup"

	StorageUpdate Action = "storage.update"
	MountAdd      Action = "mount.add"
	MountUpdate   Action = "mount.update"
	MountRemove   Action = "mount.remove"

	AddonAdd    Action = "addon.add"
	AddonRemove Action = "addon.remove"
	AddonUpdate Action = "addon.update"
	// AddonAccess: who may use a component changed (#78; target the
	// component). One line per change: the mode (details kind "everyone",
	// old and new true or false), or an entry (kind "user" with member, or
	// "group" with group; old and new "allowed" or null).
	AddonAccess Action = "addon.access"

	// ShareUpdate: an entry of the share of a calendar or a list changed
	// (1.9.0; target the component). One line per entry: details target
	// (the object's id, never its name), kind "user" with member or "group"
	// with group, old and new "read", "edit" or null.
	ShareUpdate Action = "share.update"
	// ShareForget: a shared calendar or list was deleted (target the
	// component; details target, count: its entries).
	ShareForget Action = "share.forget"

	// The directory (#303): a role of administrator the sync gave or took
	// (details none), a conflict an administrator chose to ignore, a sync
	// the brake held (details reason, count) and one an administrator
	// applied anyway.
	// DirectoryConflictLinked: an administrator linked a local account to a
	// directory entry of the same name (target the local account, details
	// name the directory's). DirectorySyncRun: a sync an administrator
	// launched by hand (details: the counts of the report, and held).
	DirectoryConflictLinked  Action = "directory.conflict_linked"
	DirectorySyncRun         Action = "directory.sync_run"
	DirectoryAdminGranted    Action = "directory.admin_granted"
	DirectoryAdminRevoked    Action = "directory.admin_revoked"
	DirectoryConflictIgnored Action = "directory.conflict_ignored"
	DirectorySyncHeld        Action = "directory.sync_held"
	DirectorySyncForced      Action = "directory.sync_forced"
	// DirectoryRightsImported: an import of Windows rights applied to a
	// space (#308; target the space, details folders and entries).
	DirectoryRightsImported Action = "directory.rights_imported"
	// DirectorySSORefused: an SSO sign-in refused or failed after the
	// provider answered (details.reason: an addon.SSORefusal* code).
	DirectorySSORefused Action = "directory.sso_refused"
	// DirectorySSOLinked, DirectorySSOUnlinked: a person linked their SSO
	// identity to their account from the account page, or unlinked it
	// (target the account).
	DirectorySSOLinked   Action = "directory.sso_linked"
	DirectorySSOUnlinked Action = "directory.sso_unlinked"
	// The ldap addon's connection (#304): "Test" run (details target, the
	// servers, and reason, the result), its service password set or
	// cleared (reason "by_hand" or "settings_changed"). Never the secret.
	DirectoryLDAPTested        Action = "directory.ldap_tested"
	DirectoryLDAPSecretSet     Action = "directory.ldap_secret_set"     //nolint:gosec // an action name, not a credential
	DirectoryLDAPSecretCleared Action = "directory.ldap_secret_cleared" //nolint:gosec // an action name, not a credential
	// DirectorySSOLinkedAuto: an SSO identity linked at its first sign-in
	// to the account an Entra ID sync created, by the token's oid (owner's
	// decision, 2026-12-15; target the account, details name and issuer,
	// never the oid nor the sub).
	DirectorySSOLinkedAuto Action = "directory.sso_linked_auto"
	// DirectorySSORelinkedAuto: the one identity of an Entra ID account an
	// earlier SSO application left, replaced at a sign-in of the new one
	// whose tid and oid are the account's ([RELINK], owner's decision,
	// 2026-12-15; target the account, details old_name, name and issuer,
	// never the oid nor the sub).
	DirectorySSORelinkedAuto Action = "directory.sso_relinked_auto"
	// The entra addon's connection: "Test the connection" (details target,
	// the cloud, and reason, the result), its client secret set (target)
	// or cleared (reason "by_hand" or "settings_changed"), and a secret
	// that expires soon or expired (target, the date; reason "soon" or
	// "expired"). Never the secret, the tenant nor the client id.
	DirectoryEntraTested         Action = "directory.entra_tested"
	DirectoryEntraSecretSet      Action = "directory.entra_secret_set"      //nolint:gosec // an action name, not a credential
	DirectoryEntraSecretCleared  Action = "directory.entra_secret_cleared"  //nolint:gosec // an action name, not a credential
	DirectoryEntraSecretExpiring Action = "directory.entra_secret_expiring" //nolint:gosec // an action name, not a credential
	// The accounts' password rule followed the directory's and changed
	// (#307; details old and new, as "min_length=12 min_kinds=3").
	DirectoryPasswordRule Action = "directory.password_rule"

	// UploadRefused: an upload refused by a quota or a file type rule
	// (details.reason "quota" or "file_type"), counted by the Quotas page
	// (#277).
	UploadRefused Action = "upload.refused"

	// The backup of the whole server (issue #23), never with its
	// passphrase. BackupDownload: an archive sent to a browser or written by
	// `orrby backup` (details.mode "browser" or "command"); BackupFolder: one
	// written to the backup folder (details.mode "auto" or "now"); both with
	// their counts, and a reason when not whole. BackupSchedule: the
	// automatic backup's settings changed (passphrase_changed, never the
	// passphrase). BackupArchiveDownload: a file of the folder downloaded.
	// BackupRestore: the first start of a server restored from a backup.
	// BackupOffsiteSettings: the off-site copy's settings changed (enabled,
	// endpoint, bucket, prefix, path_style, keep, keys_changed; never a key).
	// BackupOffsiteCopy: one off-site copy ended (trigger, ok, the counts
	// sent, removed and warnings, and a reason when it failed or stopped).
	BackupDownload        Action = "backup.download"
	BackupFolder          Action = "backup.folder"
	BackupSchedule        Action = "backup.schedule"
	BackupArchiveDownload Action = "backup.archive_download"
	BackupRestore         Action = "backup.restore"
	BackupOffsiteSettings Action = "backup.offsite_settings"
	BackupOffsiteCopy     Action = "backup.offsite_copy"

	// The move of the storage (1.10.0; target TargetStorage). Never an
	// endpoint, a prefix nor a key of S3: the kind ("local" or "s3") and,
	// for an S3 target, its bucket (storageMoveDetails).
	// StorageMoveStarted: from, to, toBucket, objects, bytes.
	// StorageMovePaused: reason (admin, outage, disk_full, no_space,
	// freeze_timeout, vault_locked). StorageMoveResumed: a resume or a
	// retry. StorageMoveProblemsApproved: problems, the count approved.
	// StorageMoveCancelled: by (admin or command). StorageMoveFailed:
	// reason, and key, the object's key alone (never a file's name).
	// StorageMoveSwitched: from, to, objects, bytes, seconds, problems
	// (approved). StorageOldErased and StorageOldForgotten: kind (the old
	// storage's) and objects (erased, or left on it); StorageOldForgotten also
	// reason, the refusal of the last erase when there was one (#125).
	StorageMoveStarted          Action = "storage.move_started"
	StorageMovePaused           Action = "storage.move_paused"
	StorageMoveResumed          Action = "storage.move_resumed"
	StorageMoveProblemsApproved Action = "storage.move_problems_approved"
	StorageMoveCancelled        Action = "storage.move_cancelled"
	StorageMoveFailed           Action = "storage.move_failed"
	StorageMoveSwitched         Action = "storage.move_switched"
	StorageOldErased            Action = "storage.old_erased"
	StorageOldForgotten         Action = "storage.old_forgotten"

	// The encryption of the files in the S3 bucket (1.12.0; target
	// TargetStorage). Never a key, a salt nor the text of the recovery key
	// (R2): the key's id (a fingerprint) at most (filesCryptDetails).
	// StorageFilesEncryptionStarted: objects, bytes, versioning, warnings
	// (a count). StorageFilesDecryptionStarted: objects, bytes.
	// StorageFilesCryptPaused: direction (encrypt, decrypt), reason.
	// StorageFilesCryptResumed: direction, by (admin, boot).
	// StorageFilesEncryptionFinished: objects, bytes, problems, seconds,
	// versionsRemoved, versionsKept. StorageFilesDecryptionFinished:
	// objects, bytes, problems, seconds, approved, reason ("" or
	// restored_to_local). StorageFilesCryptProblemsApproved: problems.
	// StorageFilesKeyExported: keyId, by (admin, command, setup).
	// StorageFilesKeyImported: keyId. StorageFilesKeyRefused: reason, by.
	StorageFilesEncryptionStarted     Action = "storage.files_encryption_started"
	StorageFilesDecryptionStarted     Action = "storage.files_decryption_started"
	StorageFilesCryptPaused           Action = "storage.files_crypt_paused"
	StorageFilesCryptResumed          Action = "storage.files_crypt_resumed"
	StorageFilesEncryptionFinished    Action = "storage.files_encryption_finished"
	StorageFilesDecryptionFinished    Action = "storage.files_decryption_finished"
	StorageFilesCryptProblemsApproved Action = "storage.files_crypt_problems_approved"
	StorageFilesKeyExported           Action = "storage.files_key_exported"
	StorageFilesKeyImported           Action = "storage.files_key_imported"
	StorageFilesKeyRefused            Action = "storage.files_key_refused"
)

// Actions is every known action, in the order above. The web contract's
// AuditAction lists the same (TestActionsMatchTheWebContract).
var Actions = []Action{
	AuthLogin, AuthLoginFailed, AuthLogout, AuthPasswordChange, AuthTwoFactorOn, AuthTwoFactorOff,
	UserCreate, UserUpdate, UserPasswordReset, UserDisable, UserEnable, UserDelete, UserDeleteStarted, UserQuota,
	GroupCreate, GroupRename, GroupDelete, GroupMemberAdd, GroupMemberRemove, GroupQuota, GroupUpdate,
	SpaceCreate, SpaceRename, SpaceDelete, SpaceQuota, SpaceAccess, SpaceRestore, SpacePurge,
	NodeAccess,
	LinkCreate, LinkUpdate, LinkDisable,
	TokenCreate, TokenRevoke,
	AccountExport, AccountImport,
	SettingUpdate, FileTypeAdd, FileTypeRemove, SettingSetup,
	StorageUpdate, MountAdd, MountUpdate, MountRemove,
	AddonAdd, AddonRemove, AddonUpdate, AddonAccess,
	ShareUpdate, ShareForget,
	DirectoryAdminGranted, DirectoryAdminRevoked, DirectoryConflictIgnored, DirectorySyncHeld, DirectorySyncForced,
	DirectoryConflictLinked, DirectorySyncRun,
	DirectoryRightsImported,
	DirectorySSORefused, DirectorySSOLinked, DirectorySSOUnlinked,
	DirectoryLDAPTested, DirectoryLDAPSecretSet, DirectoryLDAPSecretCleared,
	DirectorySSOLinkedAuto, DirectorySSORelinkedAuto,
	DirectoryEntraTested, DirectoryEntraSecretSet, DirectoryEntraSecretCleared, DirectoryEntraSecretExpiring,
	DirectoryPasswordRule,
	UploadRefused,
	BackupDownload, BackupFolder, BackupSchedule, BackupArchiveDownload, BackupRestore,
	BackupOffsiteSettings, BackupOffsiteCopy,
	StorageMoveStarted, StorageMovePaused, StorageMoveResumed, StorageMoveProblemsApproved,
	StorageMoveCancelled, StorageMoveFailed, StorageMoveSwitched, StorageOldErased, StorageOldForgotten,
	StorageFilesEncryptionStarted, StorageFilesDecryptionStarted, StorageFilesCryptPaused, StorageFilesCryptResumed,
	StorageFilesEncryptionFinished, StorageFilesDecryptionFinished, StorageFilesCryptProblemsApproved,
	StorageFilesKeyExported, StorageFilesKeyImported, StorageFilesKeyRefused,
}

// Area is the part of the action before the dot: the Journal's "Kind of
// action" filter (the column audit_log.area).
func (a Action) Area() string {
	area, _, _ := strings.Cut(string(a), ".")
	return area
}

// TargetKind is the kind of thing an action was done to.
type TargetKind string

// The target kinds, as the table's CHECK lists them.
const (
	TargetNone    TargetKind = ""
	TargetUser    TargetKind = "user"
	TargetGroup   TargetKind = "group"
	TargetSpace   TargetKind = "space"
	TargetNode    TargetKind = "node"
	TargetLink    TargetKind = "link"
	TargetToken   TargetKind = "token"
	TargetSetting TargetKind = "setting"
	TargetAddon   TargetKind = "addon"
	TargetStorage TargetKind = "storage"
	TargetMount   TargetKind = "mount"
)

var targetKinds = []TargetKind{
	TargetNone, TargetUser, TargetGroup, TargetSpace, TargetNode, TargetLink, TargetToken,
	TargetSetting, TargetAddon, TargetStorage, TargetMount,
}

// Actor is who acted. ID 0 is nobody signed in (a failed sign-in for an
// unknown name, a link's visitor, the server itself), and then no name is
// kept (the contract's actor: null); Name is the username as it is now,
// kept as is (the account may be deleted later).
type Actor struct {
	ID   int64
	Name string
}

// Target is what the action was done to. ID is the thing's id as text (a
// node's UUID, an account's number); Label its name as it is now, the only
// way a group is told once deleted (a group id can be given again).
type Target struct {
	Kind  TargetKind
	ID    string
	Label string
}

// Event is one line of the log.
type Event struct {
	// At is when it happened (the caller's clock, so that tests control it).
	At     time.Time
	Actor  Actor
	Action Action
	Target Target
	// SpaceID (0: none) and SpaceName: the space the action touched, for
	// the Journal's "Space" column and filter.
	SpaceID   int64
	SpaceName string
	// IP is the client address as the server sees it (clientIP).
	IP string
	// Details are small facts: numbers, booleans, short strings, under the
	// keys of DetailKeys. Never a file's content nor a secret.
	Details map[string]any
}

// The limits of the table's columns, in bytes here (the table counts
// characters, never more than bytes).
const (
	MaxActorName   = 64
	MaxTargetID    = 64
	MaxLabel       = 256
	MaxIP          = 64
	MaxDetailsJSON = 4096
	// MaxDetailString bounds each string of Details, in characters: a fact,
	// never a text.
	MaxDetailString = 256
)

// RetentionDays is how long the log keeps a line by default (owner's
// decision, 2026-11-25); settings key audit_retention_days, from
// MinRetentionDays to MaxRetentionDays.
const (
	RetentionDays    = 180
	MinRetentionDays = 30
	MaxRetentionDays = 3650
)

// Errors of Check and Clean.
var (
	ErrUnknownAction = errors.New("audit: unknown action")
	ErrTargetKind    = errors.New("audit: unknown target kind")
	ErrNoTime        = errors.New("audit: no time")
	ErrDetailKey     = errors.New("audit: a detail key is not in DetailKeys")
	ErrSecretDetail  = errors.New("audit: a detail may hold a secret")
	ErrDetailValue   = errors.New("audit: a detail is not a small fact")
	ErrDetailsSize   = errors.New("audit: details too large")
	ErrTypedName     = errors.New("audit: a failed sign-in under an unknown name keeps no name")
)

// DetailKeys is the closed list of the keys Details may use (owner's
// decision, 2026-11-25): a key not there is refused, so that no caller
// writes a secret under a name nobody thought of. The web contract's
// AuditDetailKey lists the same (TestDetailKeysMatchTheWebContract). A
// name that changes (a setting's, a component's) is a value, under
// "setting", never a key. The audit issue (#277) adds the keys it needs
// here and in web/src/lib/api/types.ts.
//
//   - name, old_name, new_name: a name, or a renamed thing's two names;
//   - level, old_level, new_level: an access level;
//   - bytes, old_bytes, new_bytes, unlimited, percent, mode: a quota, its
//     alert threshold and its mode at 100 %;
//   - scope, kind, pattern, effect: a file type rule;
//   - setting, old, new: a setting's name and its two values ("old" and
//     "new" only with "setting", and never for a secret setting);
//   - count, days, reason, ip_kind, target, member, group, enabled,
//     read_only: the other small facts.
var DetailKeys = []string{
	"name", "old_name", "new_name",
	"level", "old_level", "new_level",
	"bytes", "old_bytes", "new_bytes", "unlimited", "percent", "mode",
	"scope", "kind", "pattern", "effect",
	"setting", "old", "new",
	"count", "days", "reason", "ip_kind", "target", "member", "group", "enabled", "read_only",
	// A directory sync run by hand (directory.sync_run): the report's counts.
	"created", "updated", "disabled", "reenabled", "missing", "conflicts",
	"groups_created", "groups_updated", "held",
	"folders",
	// An archive of all of a person's data (account.export): its counts,
	// and whether it was encrypted with a passphrase (never the passphrase).
	"files", "addons", "items", "encrypted",
	// Such an archive brought back (account.import): its summary's counts.
	"added", "unchanged", "skipped", "trashed", "cancelled", "replaced",
	// The backup of the server (backup.*): its counts and its schedule.
	"objects", "frequency", "weekday", "time", "keep", "passphrase_changed",
	// The off-site copy (backup.offsite_*): where it goes (never a key) and
	// what one copy did.
	"endpoint", "bucket", "prefix", "path_style", "keys_changed",
	"trigger", "ok", "sent", "removed", "warnings",
	// A backup without a passphrase (1.8.0): the protection of a backup
	// written or restored, the archives a copy sent without one, and the
	// schedule's choice.
	"protection", "unprotected", "no_passphrase", "passphrase_removed",
	// The move of the storage (storage.move_*, storage.old_*): the kinds
	// and the target's bucket, who cancelled, the object a failure names,
	// how long it took, the source problems approved.
	"from", "to", "toBucket", "by", "key", "seconds", "problems",
	// The automatic link of an Entra ID account (1.11.0): the provider's
	// issuer (directory.sso_linked_auto, directory.sso_relinked_auto).
	"issuer",
	// The encryption of the files (1.12.0, storage.files_*): the bucket's
	// versioning, the pass's direction, the versions it removed or kept,
	// the problems approved, the key's id (never the key).
	"versioning", "direction", "versionsRemoved", "versionsKept", "approved", "keyId",
}

// storageMoveDetails are the only detail keys each action of the move of
// the storage may use: never an endpoint, a prefix nor an S3 key (R5).
var storageMoveDetails = map[Action][]string{
	StorageMoveStarted:          {"from", "to", "toBucket", "objects", "bytes"},
	StorageMovePaused:           {"reason"},
	StorageMoveResumed:          {},
	StorageMoveProblemsApproved: {"problems"},
	StorageMoveCancelled:        {"by"},
	StorageMoveFailed:           {"reason", "key"},
	StorageMoveSwitched:         {"from", "to", "objects", "bytes", "seconds", "problems"},
	StorageOldErased:            {"kind", "objects"},
	StorageOldForgotten:         {"kind", "objects", "reason"},
}

// StorageReasons are the only values of the detail "reason" of the actions of
// the move of the storage: a word of the move's own list (storagemove.Reasons,
// which a test compares), never a free text, so a file's name cannot get in
// through it (#125).
var StorageReasons = []string{"admin", "outage", "disk_full", "no_space", "freeze_timeout", "vault_locked",
	"target_refused", "target_mismatch", "source_refused", "erase_failed", "current_incomplete", "old_in_use"}

// filesCryptDetails are the only detail keys each action of the
// encryption of the files may use: never a key, a salt nor a recovery key
// (R2); "key" and "recoveryKey" are refused there.
var filesCryptDetails = map[Action][]string{
	StorageFilesEncryptionStarted:     {"objects", "bytes", "versioning", "warnings"},
	StorageFilesDecryptionStarted:     {"objects", "bytes"},
	StorageFilesCryptPaused:           {"direction", "reason"},
	StorageFilesCryptResumed:          {"direction", "by"},
	StorageFilesEncryptionFinished:    {"objects", "bytes", "problems", "seconds", "versionsRemoved", "versionsKept"},
	StorageFilesDecryptionFinished:    {"objects", "bytes", "problems", "seconds", "approved", "reason"},
	StorageFilesCryptProblemsApproved: {"problems"},
	StorageFilesKeyExported:           {"keyId", "by"},
	StorageFilesKeyImported:           {"keyId"},
	StorageFilesKeyRefused:            {"reason", "by"},
}

// filesCryptWords are the values of the word details of the encryption of
// the files, by action and key: never a free text.
var filesCryptWords = map[Action]map[string][]string{
	StorageFilesEncryptionStarted:  {"versioning": {"enabled", "suspended", "off", "unknown"}},
	StorageFilesCryptPaused:        {"direction": {"encrypt", "decrypt"}, "reason": {"admin", "service_down", "key_locked", "problems"}},
	StorageFilesCryptResumed:       {"direction": {"encrypt", "decrypt"}, "by": {"admin", "boot"}},
	StorageFilesDecryptionFinished: {"reason": {"", "restored_to_local"}},
	StorageFilesKeyExported:        {"by": {"admin", "command", "setup"}},
	StorageFilesKeyRefused: {"reason": {"files_encrypted", "recovery_key_invalid", "recovery_key_mismatch"},
		"by": {"admin", "command"}},
}

// keyIDPattern is a files key's id (filecrypt.KeyID): a fingerprint.
var keyIDPattern = regexp.MustCompile(`^[0-9a-f]{16}$`)

// checkFilesCrypt tells whether the details of an action of the
// encryption of the files keep to its keys and their values.
func checkFilesCrypt(a Action, details map[string]any) error {
	allowed, ok := filesCryptDetails[a]
	if !ok {
		return nil
	}
	for k, v := range details {
		if !slices.Contains(allowed, k) {
			return fmt.Errorf("%w: %q is not a detail of %s", ErrDetailKey, k, a)
		}
		s, isString := v.(string)
		var good bool
		switch words, isWord := filesCryptWords[a][k]; {
		case isWord:
			good = isString && slices.Contains(words, s)
		case k == "keyId":
			good = isString && keyIDPattern.MatchString(s)
		default: // counts
			switch v.(type) {
			case int, int64, float64:
				good = true
			}
		}
		if !good {
			return fmt.Errorf("%w: %q of %s", ErrDetailValue, k, a)
		}
	}
	return nil
}

// objectKeyPattern is a key of the managed storage (storage.ValidKey): a
// UUID, or thumbs/ and a UUID. A failure names its object by it, never by
// a file's name.
var objectKeyPattern = regexp.MustCompile(`^(thumbs/)?[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)

// checkStorageMove tells whether the details of an action of the move of
// the storage keep to its keys and their values.
func checkStorageMove(a Action, details map[string]any) error {
	allowed, ok := storageMoveDetails[a]
	if !ok {
		return nil
	}
	for k, v := range details {
		if !slices.Contains(allowed, k) {
			return fmt.Errorf("%w: %q is not a detail of %s", ErrDetailKey, k, a)
		}
		s, isString := v.(string)
		var good bool
		switch k {
		case "from", "to", "kind":
			good = isString && (s == "local" || s == "s3")
		case "by":
			good = isString && (s == "admin" || s == "command")
		case "key":
			good = isString && objectKeyPattern.MatchString(s)
		case "toBucket":
			good = isString
		case "reason":
			good = isString && slices.Contains(StorageReasons, s)
		default: // counts
			switch v.(type) {
			case int, int64, float64:
				good = true
			}
		}
		if !good {
			return fmt.Errorf("%w: %q of %s", ErrDetailValue, k, a)
		}
	}
	return nil
}

// ReasonUnknownName is the reason of a failed sign-in under a name no
// account has: the line keeps no name, only the address, as the typed name
// may be a password typed in the wrong field.
const ReasonUnknownName = "unknown_name"

// TokenPrefix starts every API token of Orrby (#276).
const TokenPrefix = "orrby_"

// tokenPattern is a whole API token (#276: the prefix, then 43 base64url
// characters): a detail value that holds one anywhere is refused, whatever
// its key. The prefix alone is no token: a group, a space or a person may
// be named "orrby_team" (owner's decision, 2026-11-25).
var tokenPattern = regexp.MustCompile(TokenPrefix + `[A-Za-z0-9_-]{43}`)

// HoldsToken tells whether s holds a whole API token.
func HoldsToken(s string) bool { return tokenPattern.MatchString(s) }

// secretSettings are the settings known to hold a secret; a setting whose
// name holds one of secretSettingWords is held as one too (a false alarm
// only leaves the values out). Its change is logged with its name only.
var (
	secretSettings = []string{
		"smtp_pass", "smtp_password", "s3_secret_key", "s3_access_key",
		"orphan_sweep_token", "orphan_sweep_token_next",
	}
	secretSettingWords = []string{
		"pass", "pwd", "mdp", "secret", "token", "key", "hash", "cookie", "session",
		"cred", "auth", "bearer", "salt", "seed", "sig", "jwt", "otp", "private", "code",
	}
)

// plainSettings are settings whose name holds a word of secretSettingWords
// but whose value is no secret (the password rules, #275): their changes
// keep their values.
var plainSettings = []string{
	"password_accounts_min_length", "password_accounts_upper", "password_accounts_lower",
	"password_accounts_digit", "password_accounts_special", "password_links_min_length",
	"password_links_upper", "password_links_lower", "password_links_digit", "password_links_special",
	"password_flag_outside_rule",
}

// SecretSetting tells whether the setting named name holds a secret.
func SecretSetting(name string) bool {
	n := strings.ToLower(name)
	switch {
	case slices.Contains(secretSettings, n):
		return true
	case slices.Contains(plainSettings, n):
		return false
	}
	return slices.ContainsFunc(secretSettingWords, func(w string) bool { return strings.Contains(n, w) })
}

// Check tells whether ev may be written: a known action and target kind, a
// time, details that are small facts under DetailKeys and hold no token
// nor value of a secret setting, and no name for a failed sign-in under an
// unknown name.
func Check(ev Event) error {
	switch {
	case !slices.Contains(Actions, ev.Action):
		return fmt.Errorf("%w: %q", ErrUnknownAction, ev.Action)
	case !slices.Contains(targetKinds, ev.Target.Kind):
		return fmt.Errorf("%w: %q", ErrTargetKind, ev.Target.Kind)
	case ev.At.IsZero():
		return ErrNoTime
	case ev.Action == AuthLoginFailed && ev.Actor.ID == 0 && (ev.Actor.Name != "" || ev.Target != Target{}):
		return ErrTypedName
	}
	for k, v := range ev.Details {
		if !slices.Contains(DetailKeys, k) {
			return fmt.Errorf("%w: %q", ErrDetailKey, k)
		}
		switch v := v.(type) {
		case nil, bool, int, int64, float64:
		case string:
			if utf8.RuneCountInString(v) > MaxDetailString {
				return fmt.Errorf("%w: %q", ErrDetailValue, k)
			}
			if HoldsToken(v) {
				return fmt.Errorf("%w: %q holds a token", ErrSecretDetail, k)
			}
		default:
			return fmt.Errorf("%w: %q is %T", ErrDetailValue, k, v)
		}
	}
	if err := checkStorageMove(ev.Action, ev.Details); err != nil {
		return err
	}
	if err := checkFilesCrypt(ev.Action, ev.Details); err != nil {
		return err
	}
	_, hasOld := ev.Details["old"]
	_, hasNew := ev.Details["new"]
	if (hasOld || hasNew) && ev.Action == AddonAccess {
		// The two sides of a rule of who may use a component (#78): a mode
		// or an entry, never a value someone typed.
		for _, k := range []string{"old", "new"} {
			if !accessSide(ev.Details[k]) {
				return fmt.Errorf("%w: %q of %s is not a side of an access rule", ErrDetailValue, k, AddonAccess)
			}
		}
		return nil
	}
	if (hasOld || hasNew) && ev.Action == ShareUpdate {
		// The two sides of an entry of a share (1.9.0): a level or none,
		// never a value someone typed.
		for _, k := range []string{"old", "new"} {
			if !shareSide(ev.Details[k]) {
				return fmt.Errorf("%w: %q of %s is not a level of a share", ErrDetailValue, k, ShareUpdate)
			}
		}
		return nil
	}
	if hasOld || hasNew {
		setting, ok := ev.Details["setting"].(string)
		switch {
		case !ok || setting == "":
			return fmt.Errorf("%w: old and new go with a setting", ErrDetailKey)
		case SecretSetting(setting):
			return fmt.Errorf("%w: the values of the secret setting %q", ErrSecretDetail, setting)
		}
	}
	return nil
}

// accessSide reports whether v may be the old or new side of an addon.access
// line: absent or null, true or false (the mode), "allowed" (an entry).
func accessSide(v any) bool {
	switch v := v.(type) {
	case nil, bool:
		return true
	case string:
		return v == accessAllowed
	}
	return false
}

// accessAllowed is the side of an addon.access line where the account or
// group is in the rule (#78).
const accessAllowed = "allowed"

// shareSide reports whether v may be the old or new side of a share.update
// line: absent or null (no entry), "read" or "edit". Pure.
func shareSide(v any) bool {
	switch v := v.(type) {
	case nil:
		return true
	case string:
		return v == "read" || v == "edit"
	}
	return false
}

// Clean returns the row Record writes for a checked event: names cut to the
// column limits (on a character boundary), the actor's name emptied when
// nobody signed in, the target emptied when it has no kind, the space name
// when there is no space, the details as a JSON object.
func Clean(ev Event) (store.InsertAuditEventParams, error) {
	details := "{}"
	if len(ev.Details) > 0 {
		b, err := json.Marshal(ev.Details)
		if err != nil {
			return store.InsertAuditEventParams{}, fmt.Errorf("audit: details: %w", err)
		}
		if len(b) > MaxDetailsJSON {
			return store.InsertAuditEventParams{}, ErrDetailsSize
		}
		details = string(b)
	}
	p := store.InsertAuditEventParams{
		At:          ev.At.Unix(),
		ActorName:   cut(ev.Actor.Name, MaxActorName),
		Action:      string(ev.Action),
		TargetKind:  string(ev.Target.Kind),
		TargetID:    cut(ev.Target.ID, MaxTargetID),
		TargetLabel: cut(ev.Target.Label, MaxLabel),
		SpaceName:   cut(ev.SpaceName, MaxLabel),
		Ip:          cut(ev.IP, MaxIP),
		Details:     details,
	}
	if ev.Target.Kind == TargetNone {
		p.TargetID, p.TargetLabel = "", ""
	}
	if ev.Actor.ID != 0 {
		p.ActorID.Int64, p.ActorID.Valid = ev.Actor.ID, true
	} else {
		p.ActorName = ""
	}
	if ev.SpaceID != 0 {
		p.SpaceID.Int64, p.SpaceID.Valid = ev.SpaceID, true
	} else {
		p.SpaceName = ""
	}
	return p, nil
}

// Record writes ev with q, the queries of the caller's transaction (the
// one that makes the change). An event Check refuses is a mistake of the
// caller's code: it fails the transaction, so that tests find it.
func Record(ctx context.Context, q *store.Queries, ev Event) error {
	if err := Check(ev); err != nil {
		return err
	}
	p, err := Clean(ev)
	if err != nil {
		return err
	}
	if _, err := q.InsertAuditEvent(ctx, p); err != nil {
		return fmt.Errorf("audit: write: %w", err)
	}
	return nil
}

// PurgeBatch is how many lines one statement of Purge deletes at most.
const PurgeBatch = 5000

// Purge deletes the lines older than days before now and returns how many
// went. A days outside MinRetentionDays..MaxRetentionDays reads as
// RetentionDays. It deletes PurgeBatch lines at a time, each batch its own
// transaction when q is not one (the database's own queries), so that
// sign-ins, uploads and the log's own lines never wait long for the write
// lock; it stops when ctx ends.
func Purge(ctx context.Context, q *store.Queries, now time.Time, days int) (int64, error) {
	if days < MinRetentionDays || days > MaxRetentionDays {
		days = RetentionDays
	}
	before := now.AddDate(0, 0, -days).Unix()
	var total int64
	for {
		if err := ctx.Err(); err != nil {
			return total, err
		}
		n, err := q.PurgeAuditLogBatch(ctx, store.PurgeAuditLogBatchParams{BeforeAt: before, Batch: PurgeBatch})
		if err != nil {
			return total, fmt.Errorf("audit: purge: %w", err)
		}
		total += n
		if n < PurgeBatch {
			return total, nil
		}
	}
}

// RetentionDelay is how long a lowered retention waits before it takes
// effect (owner's decision, 2026-11-25): an administrator cannot erase the
// recent lines at once. A raised one takes effect at once.
const RetentionDelay = 7 * 24 * time.Hour

// Retention is the log's retention as set: Days, the one asked; while a
// lowering waits, Previous is the one in force before it and LoweredAt
// when it was lowered (zero otherwise).
type Retention struct {
	Days      int
	Previous  int
	LoweredAt time.Time
}

// InForce is the retention, in days, the purge keeps at now: the previous
// one for RetentionDelay after a lowering, then the one asked.
func (r Retention) InForce(now time.Time) int {
	if r.Previous > r.Days && now.Before(r.LoweredAt.Add(RetentionDelay)) {
		return r.Previous
	}
	return r.Days
}

// Pending is when the retention asked takes effect, the zero time when it
// is in force at now.
func (r Retention) Pending(now time.Time) time.Time {
	if r.InForce(now) == r.Days {
		return time.Time{}
	}
	return r.LoweredAt.Add(RetentionDelay)
}

// Change is the retention once days is asked at now: below the one in
// force, a lowering that waits RetentionDelay from now (the one in force
// stays meanwhile); otherwise in force at once.
func (r Retention) Change(days int, now time.Time) Retention {
	if days == r.Days {
		return r // asked again: a waiting lowering keeps its day
	}
	cur := r.InForce(now)
	if days >= cur {
		return Retention{Days: days}
	}
	return Retention{Days: days, Previous: cur, LoweredAt: now}
}

// cut keeps at most n bytes of s, without splitting a character.
func cut(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n]
}

// Filter is a page of the Journal: each filter is off at its zero value.
type Filter struct {
	ActorID int64
	Area    string
	SpaceID int64
	// From and To bound the period [From, To), Unix seconds, 0 for none.
	From, To int64
	// Before is the id the page ends before, 0 for the first page.
	Before int64
	Limit  int64
}

// Query names the query of a page.
type Query int

// The queries of internal/db/queries/audit.sql.
const (
	QueryAll Query = iota
	QueryOfActor
	QueryOfSpace
	QueryOfArea
)

// PickQuery tells which query serves f: the one of its most selective
// filter (a person, then a space, then an area, else the primary key),
// whose index ends with the id the page is sorted by.
func PickQuery(f Filter) Query {
	switch {
	case f.ActorID != 0:
		return QueryOfActor
	case f.SpaceID != 0:
		return QueryOfSpace
	case f.Area != "":
		return QueryOfArea
	}
	return QueryAll
}

// List gives a page of the log, newest first, with the query PickQuery
// chooses.
func List(ctx context.Context, q *store.Queries, f Filter) ([]store.AuditLog, error) {
	n := func(v int64) sql.NullInt64 { return sql.NullInt64{Int64: v, Valid: v != 0} }
	area := sql.NullString{String: f.Area, Valid: f.Area != ""}
	from, to := n(f.From), n(f.To)
	var (
		rows []store.AuditLog
		err  error
	)
	switch PickQuery(f) {
	case QueryOfActor:
		rows, err = q.ListAuditEventsOfActor(ctx, store.ListAuditEventsOfActorParams{
			ActorID: f.ActorID, Before: f.Before, Area: area, SpaceID: n(f.SpaceID),
			FromAt: from, ToAt: to, PageSize: f.Limit})
	case QueryOfSpace:
		rows, err = q.ListAuditEventsOfSpace(ctx, store.ListAuditEventsOfSpaceParams{
			SpaceID: f.SpaceID, Before: f.Before, Area: area, FromAt: from, ToAt: to, PageSize: f.Limit})
	case QueryOfArea:
		rows, err = q.ListAuditEventsOfArea(ctx, store.ListAuditEventsOfAreaParams{
			Area: f.Area, Before: f.Before, FromAt: from, ToAt: to, PageSize: f.Limit})
	default:
		rows, err = q.ListAuditEvents(ctx, store.ListAuditEventsParams{
			Before: f.Before, FromAt: from, ToAt: to, PageSize: f.Limit})
	}
	if err != nil {
		return nil, fmt.Errorf("audit: list: %w", err)
	}
	return rows, nil
}
