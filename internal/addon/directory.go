package addon

import (
	"context"
	"errors"
	"slices"
	"time"

	"github.com/quelquun667/orrby/internal/access"
)

// CapDirectory is the capability of Host.Directory, the core's identity
// layer for directory and SSO accounts (#303).
const CapDirectory = "directory"

// directoryAddons are the only addons the core grants the directory layer
// to (owner's decision, 2026-11-26): the protocols that bring accounts
// (ldap, sso) and the import of Windows rights (ntfsimport). Only the core
// creates, links, disables an account or opens a session; these addons
// hand it what the directory says.
var directoryAddons = map[string]bool{"ldap": true, "sso": true, "ntfsimport": true, "entra": true}

// The kinds of directory a synced account or group comes from
// (users.directory_kind, groups.directory_kind): the AD/LDAP directory addon
// or the Entra ID addon. Both keep source = "ldap", meaning "a directory's".
const (
	DirectoryKindLDAP  = "ldap"
	DirectoryKindEntra = "entra"
)

// DirectoryKindOf is the kind of directory the addon with id id syncs:
// "entra" for the Entra ID addon, "ldap" for any other. Pure.
func DirectoryKindOf(id string) string {
	if id == DirectoryKindEntra {
		return DirectoryKindEntra
	}
	return DirectoryKindLDAP
}

// TwoDirectories reports whether ids, the addons added once a plan is
// applied, hold both "ldap" and "entra" (owner's decision, 2026-12-15:
// one directory at a time). Pure.
func TwoDirectories(ids []string) bool {
	return slices.Contains(ids, "ldap") && slices.Contains(ids, DirectoryKindEntra)
}

// DirectoryAllowed reports whether the core grants Host.Directory to the
// addon with id id and manifest m: m declares CapDirectory and id is in the
// fixed list. What each addon may then do is DirectoryOpAllowed. Pure.
func DirectoryAllowed(id string, m Manifest) bool {
	return directoryAddons[id] && m.ID == id && slices.Contains(m.Capabilities, CapDirectory)
}

// DirectoryOp is one thing the directory layer does for an addon.
type DirectoryOp string

// The operations of the directory layer.
const (
	// OpVerifyPassword: the core asks the addon's PasswordVerifier.
	OpVerifyPassword DirectoryOp = "verify_password"
	// OpExternalLogin: the core asks the addon's ExternalLogin.
	OpExternalLogin DirectoryOp = "external_login"
	// OpApplySync is Directory.ApplySync.
	OpApplySync DirectoryOp = "apply_sync"
	// OpReportPasswordPolicy is Directory.ReportPasswordPolicy.
	OpReportPasswordPolicy DirectoryOp = "report_password_policy"
	// OpResolveSIDs is Directory.ResolveSIDs.
	OpResolveSIDs DirectoryOp = "resolve_sids"
	// OpApplyRights is Directory.ApplyRights.
	OpApplyRights DirectoryOp = "apply_rights"
	// OpRecordAdminAction is Directory.RecordAdminAction.
	OpRecordAdminAction DirectoryOp = "record_admin_action"
	// OpSSOStatus is SSOStatusReader.SSOStatus.
	OpSSOStatus DirectoryOp = "sso_status"
	// OpLinkByObjectID: the core asks the addon's TenantLinker.
	OpLinkByObjectID DirectoryOp = "link_by_object_id"
)

// DirectoryAction is an administrator's action on a directory addon's
// connection that the core writes to the journal (area "directory"). The
// list is closed: the core refuses any other.
type DirectoryAction string

// The directory actions an addon may record (owner's decision, 2026-11-26):
// "Test" of the ldap settings, and its service password set or cleared.
const (
	DirectoryLDAPTested        DirectoryAction = "directory.ldap_tested"
	DirectoryLDAPSecretSet     DirectoryAction = "directory.ldap_secret_set"     //nolint:gosec // an action name, not a credential
	DirectoryLDAPSecretCleared DirectoryAction = "directory.ldap_secret_cleared" //nolint:gosec // an action name, not a credential
	// DirectorySyncRun is a sync an administrator launched by hand
	// ("Sync now"), with the report's counts.
	DirectorySyncRun DirectoryAction = "directory.sync_run"

	// The Entra ID addon's (owner's decision, 2026-12-15): "Test the
	// connection" (Target: the cloud; Reason: "ok" or the key), its client
	// secret set (Target: the cloud) or cleared (Reason: "by_hand",
	// "settings_changed"), and a secret that expires soon or expired, once a
	// day at most (Target: the date YYYY-MM-DD; Reason: "soon", "expired").
	DirectoryEntraTested         DirectoryAction = "directory.entra_tested"
	DirectoryEntraSecretSet      DirectoryAction = "directory.entra_secret_set"      //nolint:gosec // an action name, not a credential
	DirectoryEntraSecretCleared  DirectoryAction = "directory.entra_secret_cleared"  //nolint:gosec // an action name, not a credential
	DirectoryEntraSecretExpiring DirectoryAction = "directory.entra_secret_expiring" //nolint:gosec // an action name, not a credential
)

// DirectoryEvent is one line an addon hands the journal. It never holds a
// secret: only small facts.
type DirectoryEvent struct {
	Action DirectoryAction
	// Target is what the action aimed at: the servers tested (at most 256
	// characters), "" for none.
	Target string
	// Reason is a short key: a test's result ("ok" or the message key of
	// its failure), why a secret was cleared ("by_hand",
	// "settings_changed"); "" for none.
	Reason string
	// Report is a sync's report, for DirectorySyncRun (the journal keeps
	// its counts, never the lists), nil for any other action. A pointer
	// keeps the event comparable.
	Report *SyncReport
}

// Counts is the report's numbers for a directory.sync_run line: created,
// updated, disabled, reenabled, missing, conflicts, groups_created,
// groups_updated, and held (1 or 0). A held sync changed nothing: its
// line says only that, never what applying it would have done.
func (r SyncReport) Counts() map[string]int {
	held := 0
	if r.Held {
		held = 1
		r = SyncReport{}
	}
	return map[string]int{"created": r.Created, "updated": r.Updated, "disabled": r.Disabled,
		"reenabled": r.Reenabled, "missing": r.Missing, "conflicts": r.Conflicts,
		"groups_created": r.GroupsCreated, "groups_updated": r.GroupsUpdated, "held": held}
}

// directoryOps is what each addon granted the directory layer may do
// (owner's decision, 2026-11-26): ldap checks passwords and syncs, sso only
// signs in at a provider, ntfsimport reads the SIDs and applies imported
// rights (#308). The core checks it by the addon's id, never by the interfaces
// the addon happens to implement.
var directoryOps = map[string][]DirectoryOp{
	"ldap":       {OpVerifyPassword, OpApplySync, OpReportPasswordPolicy, OpResolveSIDs, OpRecordAdminAction},
	"sso":        {OpExternalLogin},
	"ntfsimport": {OpResolveSIDs, OpApplyRights},
	// entra syncs and reads what the sso addon is set to; it never checks a
	// password nor signs anyone in (owner's decision, 2026-12-15).
	"entra": {OpApplySync, OpRecordAdminAction, OpSSOStatus, OpLinkByObjectID},
}

// SSOStatus is what the sso addon is set to, for the entra addon's test.
type SSOStatus struct {
	// Added: the sso addon is added and running.
	Added bool
	// Issuer is ExternalLogin.Issuer() ("" while not set).
	Issuer string
	// Profile: its scopes ask "profile" (oid comes with it).
	Profile bool
}

// SSOStatusReader is an optional part of the Directory the core gives
// (OpSSOStatus): what the sso addon is set to, for the entra addon's test.
type SSOStatusReader interface {
	// SSOStatus is what the sso addon is set to now.
	SSOStatus(ctx context.Context) (SSOStatus, error)
}

// ScopeReporter is an optional part of an ExternalLogin (sso): whether its
// settings ask the provider for scope.
type ScopeReporter interface {
	// HasScope reports whether the settings ask for scope.
	HasScope(scope string) bool
}

// TenantLinker is what the core asks the entra addon (OpLinkByObjectID)
// before linking an SSO identity by its oid: the tenant id (lower case)
// and the issuer of that tenant on its cloud; both "" while the addon is
// not set up (no tenant, no client id). Never blocks.
type TenantLinker interface {
	// LinkTenant is the tenant id and its issuer, both "" while not set up.
	LinkTenant() (tenantID, issuer string)
}

// DirectoryOpAllowed reports whether the addon with id id and manifest m
// may do op: it is granted the directory layer (DirectoryAllowed) and op is
// one of its id's. Pure.
func DirectoryOpAllowed(id string, m Manifest, op DirectoryOp) bool {
	return DirectoryAllowed(id, m) && slices.Contains(directoryOps[id], op)
}

// ErrNoDirectory is the error of Host.Directory for an addon that is not
// granted the directory layer, or of a core without one, and of each method
// of Directory the addon may not call (DirectoryOpAllowed).
var ErrNoDirectory = errors.New("addon: the directory layer is not available to this addon")

// ErrDirectoryUnavailable is what a PasswordVerifier or an ExternalLogin
// returns (wrapped, or as VerifyUnavailable) when the directory or the
// provider does not answer. It is never read as "the account is gone".
var ErrDirectoryUnavailable = errors.New("addon: the directory does not answer")

// Directory is the core's identity layer, as Host.Directory gives it.
type Directory interface {
	// ApplySync hands the core one full read of the directory. The core
	// plans the changes (internal/directory.PlanSync) and holds them
	// (internal/directory.HoldReasons) when, over the last 24 hours, they
	// would disable more than 10 % of the directory's accounts and at least
	// 2 of them, when the snapshot lists no valid account or holds an
	// invalid entry, or when they would make more than one account an
	// administrator. Otherwise it applies them in one transaction.
	//
	// A held sync changes nothing and says so in the report. The core
	// keeps it, with its date and summary, and only an administrator
	// applies it anyway, by the core's route
	// POST /api/v1/admin/directory/sync/held/apply (a session, never a
	// token, written to the journal): the addon never decides it. A later
	// sync replaces the held one. Accounts of other sources are never
	// touched.
	//
	// A group the snapshot no longer lists loses its members in Orrby (it
	// is marked missing, never deleted): its rights and quota stay, with no
	// effect while it is empty, until an administrator deletes it or the
	// directory lists it again. Each membership removed counts in the
	// brake like an account disabled.
	ApplySync(ctx context.Context, s Snapshot) (SyncReport, error)
	// ReportPasswordPolicy hands the core the directory's password rule
	// (the "follow the directory" setting reads it, #305).
	ReportPasswordPolicy(ctx context.Context, p PasswordPolicy) error
	// ResolveSIDs maps Windows SIDs (objectSid) to the accounts and groups
	// the sync brought; an unknown SID is absent from the map, a disabled
	// or missing one carries Principal.Inactive.
	ResolveSIDs(ctx context.Context, sids []string) (map[string]Principal, error)
	// ApplyRights previews (DryRun) or applies the access entries of an
	// import of Windows rights (#308) to a mounted or team space, for the
	// administrator by. It goes through the rules of
	// PUT /api/v1/nodes/{id}/access: by must be an enabled administrator
	// who may manage each folder, every principal must exist, a mounted
	// space must be online. On each folder it finds, the folder's own
	// entries become exactly the imported ones, at their level or lower,
	// never higher (a principal named twice keeps the lower level, and a
	// cut inheritance copies nothing from above); its inheritance is cut or
	// not as the import says. The folders of the space the import does not
	// name are left as they are.
	//
	// The folders are found by path, name by name from the space root
	// ("" is the root itself): exactly, otherwise by a case-insensitive
	// match when only one sibling has it. A path not found is listed in
	// RightsReport.Missing and skipped.
	//
	// A preview changes nothing and returns the Fingerprint of the space's
	// folders and access entries together with the import. Applying needs
	// that Fingerprint: when the space's rights, its folders or the import
	// changed since, it answers ErrRightsChanged and changes nothing.
	// Otherwise it applies everything in one transaction, or nothing, and
	// writes directory.rights_imported to the journal.
	//
	// Never above Windows: a folder whose RightsFolder.Manual is set, or
	// where a capped user (RightsFolder.Caps) would get more than the cap
	// once everything is applied, is locked instead (inheritance cut, no
	// entry) and listed in RightsReport.Manual. Two paths that name one
	// folder (Conflicts), or a Deny at the root of the share it cannot
	// express (RootManual), make applying answer ErrRightsBlocked. With
	// ReplaceRoot, a root of the share without any entry leaves the space
	// root as it is (RootEmpty).
	ApplyRights(ctx context.Context, by UserID, imp RightsImport) (RightsReport, error)
	// RecordAdminAction writes e to the journal in a transaction of its
	// own, with the signed-in person and the client's address of ctx (the
	// request the addon serves; none for the addon's own work).
	RecordAdminAction(ctx context.Context, e DirectoryEvent) error
}

// RightsImport is an import of Windows rights for Directory.ApplyRights.
type RightsImport struct {
	SpaceID int64
	Folders []RightsFolder
	// DryRun previews: nothing is written.
	DryRun bool
	// Fingerprint is the preview's, required to apply.
	Fingerprint string
	// ReplaceRoot: the entries of the folder named "" (the root of the
	// share) replace the entries of the space root, which are the members
	// of a team space. Off, the root folder is found and reported but
	// never written, and counts for nothing in the report (owner's
	// decision, 2026-11-26). It is part of the Fingerprint.
	ReplaceRoot bool
}

// RightsFolder is one folder of an import, by its path in the space.
type RightsFolder struct {
	// Path is relative to the space root, "/" separated, "" for the root.
	Path string
	// CutInheritance: the folder no longer inherits (ignored at the root).
	CutInheritance bool
	Entries        []RightsEntry
	// Caps are users a Windows Deny names here, with the most they may
	// get on this folder once the import is applied. Orrby gives a person
	// the highest level of all their entries (own, groups, parents), so a
	// cap cannot be written: the core computes what each capped user would
	// get and, above the cap, locks the folder (ManualDenyViaGroup).
	Caps []RightsEntry
	// Manual is why the import cannot describe this folder (a Deny on a
	// group), "" otherwise. A manual folder found in the space is locked:
	// inheritance cut, no entry (administrators only), and reported in
	// RightsReport.Manual to be set by hand.
	Manual string
}

// ManualDenyViaGroup is the reason of a folder locked by the core: a user
// capped by a Deny would get more than the cap through a group or a parent.
const ManualDenyViaGroup = "deny_via_group"

// ManualFolder is a folder found in the space and locked for an
// administrator to set by hand.
type ManualFolder struct {
	Path   string
	Reason string
}

// RightsEntry is one access entry of an imported folder.
type RightsEntry struct {
	Principal Principal
	Level     access.Level
}

// RightsReport is what ApplyRights did, or would do for a preview.
type RightsReport struct {
	Fingerprint string
	// Found maps each path found to its folder's node id ("" for the root).
	Found map[string]string
	// Missing are the paths of the import the space does not hold.
	Missing []string
	// Folders and Entries count the folders found and their entries.
	Folders, Entries int
	// Manual are the folders found that are locked instead of imported.
	Manual []ManualFolder
	// Conflicts are groups of paths of the import that name one folder of
	// the space (after case folding and NFC): applying is refused.
	Conflicts [][]string
	// RootManual: the root of the share holds a Deny Orrby cannot express
	// (on a group, or on a user its root entries would exceed). The space
	// root cannot be locked, so applying is refused.
	RootManual bool
	// RootEmpty: ReplaceRoot was asked but the root of the share gives no
	// entry Orrby knows; the space root is left as it is.
	RootEmpty bool
}

// The errors of ApplyRights.
var (
	// ErrRightsChanged: the space's rights, its folders or the import
	// changed since the preview (HTTP 409).
	ErrRightsChanged = errors.New("addon: the rights changed since the preview")
	// ErrRightsRefused: the caller is not an enabled administrator, or may
	// not manage a folder (HTTP 403).
	ErrRightsRefused = errors.New("addon: not allowed to change these rights")
	// ErrRightsSpace: the space is unknown, personal or offline (HTTP 422).
	ErrRightsSpace = errors.New("addon: the space cannot take imported rights")
	// ErrRightsBlocked: the preview reports Conflicts or RootManual
	// (HTTP 422).
	ErrRightsBlocked = errors.New("addon: the import names one folder twice or denies at the root")
	// ErrRightsInvalid: an entry names a principal that does not exist, or
	// a level that is not one (HTTP 422).
	ErrRightsInvalid = errors.New("addon: an imported entry is invalid")
)

// Snapshot is one full read of the directory.
type Snapshot struct {
	// Users are the members of the synced groups, nested ones included.
	Users []DirectoryUser
	// Groups are the synced groups, with their members' ExternalID.
	Groups []DirectoryGroup
	// AdminGroupSet: the setting "Orrby administrators group" is set.
	// Without it the core never reads DirectoryUser.Admin: the sync leaves
	// every account's role as it is.
	AdminGroupSet bool
	// TenantID is the Entra ID tenant the read came from (lower case), ""
	// for LDAP. The core keeps it with the first applied sync.
	TenantID string
}

// DirectoryUser is one account as the directory says it. What the
// directory says is data, never an instruction: the core bounds and checks
// every field.
type DirectoryUser struct {
	// ExternalID is the stable id (objectGUID, entryUUID), never the DN
	// nor the name.
	ExternalID  string
	Username    string
	DisplayName string
	Email       string
	// SID is objectSid in its S-1-5-… form, "" when the directory has none.
	SID string
	// Disabled: disabled or expired in the directory.
	Disabled bool
	// Admin: member of the setting "Orrby administrators group", read only
	// with Snapshot.AdminGroupSet (VerifyResult.AdminGroupSet for an account
	// created on the fly). Every change of role is written to the journal
	// (directory.admin_granted, directory.admin_revoked).
	Admin bool
	// Guest is an Entra ID guest; Origin the userPrincipalName or mail its
	// name came from ("" for LDAP). Both go to the "To link" row
	// (directory_conflicts.guest, .origin): a guest picks its own mail.
	Guest  bool
	Origin string
}

// DirectoryGroup is one synced group.
type DirectoryGroup struct {
	ExternalID string
	Name       string
	SID        string
	// Members are the ExternalID of its users.
	Members []string
}

// The reasons a sync is held (SyncReport.HeldFor), in this order.
const (
	// HoldDisable: over the last 24 hours it would disable, or take out of
	// a group the directory no longer lists, too many accounts.
	HoldDisable = "disable"
	// HoldEmpty: the snapshot lists no valid account.
	HoldEmpty = "empty"
	// HoldInvalid: the snapshot holds an invalid entry (an id bad or
	// repeated, a name that cannot even be shown). A name Orrby only
	// refuses as a username is listed "To link" and does not hold (#329).
	HoldInvalid = "invalid"
	// HoldAdmins: it would make more than one account an administrator.
	HoldAdmins = "admins"
	// HoldFirst: the first sync of the Entra ID addon (or the first of
	// another tenant), held as a preview.
	HoldFirst = "first"
)

// SyncReport is what a sync did, or would have done when Held.
type SyncReport struct {
	Held bool
	// HeldFor are the reasons of a held sync (HoldDisable…).
	HeldFor []string
	// WouldDisable is the count of accounts a held sync would disable.
	WouldDisable int
	// Rejected counts the invalid entries of the snapshot.
	Rejected int
	// AdminsGranted and AdminsRevoked count the accounts the sync made (or
	// would make) administrators, or no longer.
	AdminsGranted, AdminsRevoked int
	// MembersRemoved counts the memberships removed (or that a held sync
	// would remove) from the groups the directory no longer lists.
	MembersRemoved                                 int
	Created, Updated, Disabled, Reenabled, Missing int
	Conflicts                                      int
	GroupsCreated, GroupsUpdated                   int
}

// PasswordPolicy is the directory's password rule.
type PasswordPolicy struct {
	MinLength int
	// Complex: the domain's DOMAIN_PASSWORD_COMPLEX (3 kinds out of 4).
	Complex bool
}

// Principal is an account or a group of Orrby.
type Principal struct {
	// Kind is "user" or "group".
	Kind string
	ID   int64
	Name string
	// Inactive is set by ResolveSIDs only: "disabled" for a disabled
	// account, "missing" for an account or group the last sync no longer
	// found, "" otherwise. Such a principal gets no imported rights.
	Inactive string
}

// VerifyStatus is the answer of a PasswordVerifier.
type VerifyStatus string

// The answers of a PasswordVerifier. Only VerifyOK signs in; every other is
// a failed attempt, except VerifyUnavailable and VerifyBusy for an account
// the directory brought, which are not counted.
//
// VerifyUnavailable and VerifyBusy are allowed only when the password was
// NOT submitted to the directory: it could not be reached, or too many
// binds run at once. Once the person's bind was tried, every failure (a
// refused bind, a time-out, a failed read of the account's state) is
// VerifyWrong: otherwise each such attempt would be free for Orrby but
// counted by the directory's lockout. The core cannot check it; the ldap
// addon tests it.
const (
	VerifyOK          VerifyStatus = "ok"
	VerifyWrong       VerifyStatus = "wrong"
	VerifyUnavailable VerifyStatus = "unavailable"
	VerifyLocked      VerifyStatus = "locked"
	VerifyExpired     VerifyStatus = "expired"
	VerifyMustChange  VerifyStatus = "must_change"
	// VerifyBusy: too many binds at once; like auth.ErrBusy.
	VerifyBusy VerifyStatus = "busy"
)

// VerifyRequest is one sign-in with a directory password. The core asks
// only once its limiters let the attempt through, and never with an empty
// password.
type VerifyRequest struct {
	Username string
	Password Secret
}

// VerifyResult is the directory's answer. VerifyOK means all of: the right
// password, an account enabled in the directory (Active), a member of a
// synced group (Member), whose stable id is User.ExternalID. The core
// checks it again (internal/directory.Verified) and refuses, as a wrong
// password, a VerifyOK without User or ExternalID, with User.Disabled,
// without Active or Member, whose ExternalID is not the account's, or for
// an account disabled in Orrby.
type VerifyResult struct {
	Status VerifyStatus
	// User is the person as the directory says it now: the core updates
	// the account, or creates it on the fly.
	User *DirectoryUser
	// Active: the account is enabled, and not expired, in the directory.
	Active bool
	// Member: the person is in a synced group.
	Member bool
	// AdminGroupSet: as Snapshot.AdminGroupSet, for an account created on
	// the fly.
	AdminGroupSet bool
}

// PasswordVerifier is an addon that checks directory passwords (ldap).
type PasswordVerifier interface {
	// VerifyPassword checks req against the directory.
	VerifyPassword(ctx context.Context, req VerifyRequest) (VerifyResult, error)
}

// SyncRecorder is an optional part of a PasswordVerifier that keeps a history
// of its syncs (ldap): the core calls it once a sync it had held is applied
// anyway by an administrator, so that the history shows that sync too. at is
// when it was applied. It never fails and changes nothing in the directory.
type SyncRecorder interface {
	// RecordAppliedSync adds the held sync applied at at, with its report
	// rep, to the addon's history of syncs.
	RecordAppliedSync(at time.Time, rep SyncReport)
}

// LoginStart is what the core drew for one SSO sign-in: it keeps State,
// Nonce and the PKCE verifier itself, in memory, used once (#303); the
// addon only builds the provider's address from them.
type LoginStart struct {
	State string
	Nonce string
	// Challenge is the S256 PKCE challenge of the core's verifier.
	Challenge string
	// RedirectURL is the callback, from ORRBY_BASE_URL, never from Host.
	RedirectURL string
	// ForceLogin asks the provider to sign the person in again
	// (prompt=login, max_age=0): the link of an identity from the account
	// page uses it, a sign-in does not (owner's decision, 2026-11-27).
	ForceLogin bool
}

// LoginFinish is the provider's answer to the callback, with what the core
// kept for it.
type LoginFinish struct {
	Code        string
	Verifier    string
	Nonce       string
	RedirectURL string
}

// Identity is a person the provider vouched for, after the addon checked
// the ID token (issuer, audience, azp, algorithms, expiry, nonce). The core
// compares Nonce and Issuer (ExternalLogin.Issuer) again and finds the
// account by (Issuer, Subject) only, never by email nor name.
type Identity struct {
	Issuer, Subject string
	Nonce           string
	Username        string
	DisplayName     string
	Email           string
	// AMR is the token's amr claim, for "trust the provider's two-step
	// sign-in".
	AMR []string
	// AuthTime is when the provider signed the person in (the token's
	// auth_time claim); the zero value when the token has none or it is not
	// a number.
	AuthTime time.Time
	// Allowed: the person passed the addon's gate (access group, accepted
	// domains); the zero value refuses the sign-in.
	Allowed bool
	// Refusal is why Allowed is false: one of the SSORefusal* codes.
	Refusal string
	// TenantID is the token's tid claim, "" when absent or not a string.
	TenantID string
	// ObjectID is the token's oid claim, "" when absent or not a string.
	ObjectID string
	// Claimed is the name as the provider gives it (the name claim, else
	// the email claim, verified or not), at most 128 bytes and without a
	// control character, "" otherwise: only for the journal to say who was
	// refused when Username and Email say nothing (a guest's UPN). Never
	// used to find, name or link an account.
	Claimed string
}

// The reasons an SSO sign-in is refused, as short codes for the core's
// journal (directory.sso_refused) and the addon's status. Never a token
// nor a secret.
const (
	// SSORefusalAccessGroup: not in the access group, or no gate is set.
	SSORefusalAccessGroup = "access_group"
	// SSORefusalDomain: no verified email, or one of another domain.
	SSORefusalDomain = "domain"
	// SSORefusalGroupsOverage: the provider left the groups out of the
	// token because there are too many (Entra ID's "_claim_names").
	SSORefusalGroupsOverage = "groups_overage"
	// SSORefusalGroupsMissing: an access group is set, but the token has no
	// groups claim at all (the provider was not asked for it, or does not
	// send it). Not the same as a claim that does not list the group.
	SSORefusalGroupsMissing = "groups_missing"
	// SSORefusalClaimType: a claim of the token has an unexpected type.
	SSORefusalClaimType = "claim_type"
	// SSORefusalProviderUnreachable: the provider did not answer, or not
	// over a trusted TLS connection.
	SSORefusalProviderUnreachable = "provider_unreachable"
	// SSORefusalTokenInvalid: the code or the ID token was refused.
	SSORefusalTokenInvalid = "token_invalid"
)

// LoginRefused is a refusal of ExternalLogin.Finish that names its reason
// (an SSORefusal* code).
type LoginRefused struct {
	Reason string
	Err    error
}

// Error is the refusal's error, without the reason.
func (e *LoginRefused) Error() string { return e.Err.Error() }

// Unwrap is the refusal's error.
func (e *LoginRefused) Unwrap() error { return e.Err }

// SSORefusalOf is the reason code of an error of ExternalLogin.Begin or
// Finish: provider_unreachable for ErrDirectoryUnavailable, the reason a
// *LoginRefused names, token_invalid otherwise. Pure.
func SSORefusalOf(err error) string {
	var lr *LoginRefused
	switch {
	case errors.Is(err, ErrDirectoryUnavailable):
		return SSORefusalProviderUnreachable
	case errors.As(err, &lr) && lr.Reason != "":
		return lr.Reason
	}
	return SSORefusalTokenInvalid
}

// ExternalLogin is an addon that signs people in at a provider (sso). The
// public routes /api/v1/auth/sso/start and /callback are the core's.
//
// The core counts the starts per address (60 per 15 minutes; IPv6 by its
// /64), keeps at most 20 sign-ins in flight per address and 10 000 in all;
// once the table is full, the oldest sign-in in flight is dropped, never a
// new one refused.
type ExternalLogin interface {
	// Issuer is the provider's issuer exactly as the addon's settings hold
	// it ("" while it is not set: the core refuses every sign-in). The core
	// keeps it at the start and refuses an Identity whose Issuer is not this
	// one, byte for byte, in addition to the addon's own check of the ID
	// token.
	Issuer() string
	// Begin returns the provider's authorization address for s.
	Begin(ctx context.Context, s LoginStart) (authURL string, err error)
	// Finish exchanges the code and checks the ID token.
	Finish(ctx context.Context, f LoginFinish) (Identity, error)
}

// SignInButton is what an ExternalLogin may tell the public sign-in page
// (GET /api/v1/auth/sso): whether a sign-in can succeed, and the text of
// its button. An ExternalLogin without it shows no button.
type SignInButton interface {
	// SignInOpen reports whether people can sign in: a provider, its client
	// secret, and an access group or accepted domains.
	SignInOpen() bool
	// ButtonLabel is the provider's name ("Entra ID"): the sign-in page
	// writes the words around it in the person's language. "" for the web
	// app's default text.
	ButtonLabel() string
}

// LinkedPasswordPolicy is what an ExternalLogin may tell the core's sign-in
// with a password (#325): whether the accounts linked to the provider no
// longer sign in with a password. An ExternalLogin without it never stops a
// password; the core asks it only while the addon runs and its sign-in is
// open (directory.LinkedNoPasswordOf), so that nobody is locked out.
type LinkedPasswordPolicy interface {
	// LinkedNoPassword reports whether the administrator turned the option
	// on (off by default).
	LinkedNoPassword() bool
}
