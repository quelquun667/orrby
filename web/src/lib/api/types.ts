import type { MyDataApi } from '#lib/account/data/types.ts';
import type { BackupAlert, OffsiteApi, ServerBackupApi } from '#lib/serverbackup/types.ts';
/*
 * The Orrby HTTP API contract, version 1. The backend implements exactly
 * this; the mock (mock.ts) and the real client (client.ts) both satisfy the
 * `Api` interface at the bottom.
 *
 * Format: JSON under `/api/v1`, same origin. The session is an HTTP-only
 * cookie set by POST /setup and POST /auth/login and cleared by POST
 * /auth/logout. Dates are ISO 8601 strings in UTC.
 *
 * Errors: any non-2xx answer carries a JSON body, see ApiErrorBody.
 *
 * Setup code: until setup is done, every setup route but GET /setup/status
 * needs the code Orrby prints in its logs at startup ("XXXX-XXXX-XXXX"), in
 * the `X-Setup-Code` header. Case, spaces and dashes do not matter; a header
 * longer than 64 characters never matches. The code changes at each restart
 * of a fresh instance and is forgotten once setup is done.
 *
 * Order of the checks on a setup route: for POST /setup only, its own limit
 * of 10 attempts per client in 15 minutes (429 `rate_limited`); then
 * `setup_done` (409); then the code (429 `rate_limited`, then 403
 * `setup_code_invalid`); then the body.
 */

import type { TeamsApi } from './teams/index.ts';

/** Why one field of a request is refused. The rules are in auth/rules.ts. */
export type FieldCode =
	// The directory's service password (PUT /addons/ldap/password, 422) and
	// the SSO client secret (PUT /addons/sso/secret, 422 or 409).
	| 'addon_ldap_password_invalid'
	| 'addon_sso_secret_invalid'
	| 'addon_sso_not_configured'
	// The Entra ID client secret (PUT /addons/entra/secret, 422) and its settings' own field texts.
	| 'addon_entra_secret_invalid'
	| 'required'
	| 'too_short'
	| 'too_long'
	| 'invalid'
	/**
	 * `password` of a link without each kind of character: an upper-case
	 * letter, a lower-case letter, a digit and a special character.
	 */
	| 'weak'
	/**
	 * An account's password (setup, a new user, a reset, one's own change):
	 * it holds the username (`has_username`), it has fewer than 5 different
	 * characters (`repetitive`), or it is one of the most used passwords
	 * (`common`, checked by the server only). In this order, after the codes
	 * of the rule (auth.CheckAccountPassword).
	 */
	| 'has_username'
	| 'repetitive'
	| 'common'
	| 'taken'
	/** 1.8, `parentId` of POST /nodes/copy: the target is one of the sources, or lies inside one. */
	| 'inside_source'
	/**
	 * `name` in a mounted space that does not show hidden files: a name
	 * starting with "." would vanish from Orrby at once.
	 */
	| 'hidden'
	/** `path` of a new mounted space: it holds, or sits inside, the folder of another one. */
	| 'nested'
	/** `repeat` of a reminder without a due date (Reminders component). */
	| 'needs_date'
	/** `end` of an event before its start (Calendar component). */
	| 'before_start'
	/** `repeat` sent for one occurrence of a repeating event (Calendar component). */
	| 'not_for_one'
	/** `path` of a mounted space: why the folder cannot be mounted. */
	| MountProblem
	/**
	 * A setting of a component, refused by `PUT /admin/addons/{id}/settings`:
	 * the i18n message key that says why (`addon_history_settings_*`).
	 */
	// 1.7.0: PUT /admin/addons/{id}/access.
	| 'with_entries'
	| 'too_many'
	| 'unknown'
	| AddonSettingsProblem;

export type AddonSettingsProblem =
	| 'addon_history_settings_retention_range'
	| 'addon_history_settings_cap_range'
	| 'addon_ldap_err_servers'
	| 'addon_ldap_err_secret_required'
	| 'addon_sso_err_secret_required'
	| 'addon_history_settings_unknown'
	| LdapSettingsProblem
	| SsoSettingsProblem;

/** A setting of the directory component (ldap) refused, by field (v0.7, #304). */
export type LdapSettingsProblem =
	| 'addon_ldap_settings_unknown'
	| 'addon_ldap_settings_required'
	| 'addon_ldap_settings_servers_count'
	| 'addon_ldap_settings_server_scheme'
	| 'addon_ldap_settings_server_invalid'
	| 'addon_ldap_settings_ca_invalid'
	| 'addon_ldap_settings_dn_invalid'
	| 'addon_ldap_settings_filter_invalid'
	| 'addon_ldap_settings_attr_invalid'
	| 'addon_ldap_settings_id_attr'
	| 'addon_ldap_settings_kind'
	| 'addon_ldap_settings_groups_count'
	| 'addon_ldap_settings_interval_range';

/**
 * Error codes of the server, with the HTTP status they come with.
 *  - `setup_done` (409): a setup route after the first run.
 *  - `setup_code_invalid` (403): the `X-Setup-Code` header is missing or
 *    wrong. After 10 wrong codes from one client in 15 minutes, the setup
 *    routes answer `rate_limited` (429) for the rest of that window, even
 *    with the right code; right codes do not count.
 *  - `setup_code_expired` (403): the setup code was printed an hour ago or
 *    more. The request that finds it so, right code or not, makes Orrby print
 *    a new one in its logs; the expired code then always gets this answer.
 *  - `invalid_credentials` (401): wrong username or password, or a disabled
 *    account. Never says which one.
 *  - `unauthenticated` (401): no valid session.
 *  - `forbidden` (403): the session user is not an admin.
 *  - `rate_limited` (429): too many wrong setup codes (above), or too many
 *    failed logins. The server allows 5
 *    failures in a window of 15 minutes, counted from the first one, and
 *    answers 429 from the 6th attempt on, even with the right password. It
 *    also allows 30 failures per username from all new places together; a
 *    network or browser (device cookie) the user logged in from in the last
 *    60 days does not count there and is not refused by it. Successful
 *    logins are limited too: 30 per 15 minutes per address and per
 *    username. The
 *    `Retry-After` header is the rest of that window in seconds (1 to 900).
 *    During a flood (more than 10,000 clients with a running window), new
 *    clients are counted approximately: possibly a little earlier than
 *    these limits (never later), and `Retry-After` can reach 1,800.
 *  - `validation` (422): `fields` says which fields are wrong.
 *  - `self_action` (409): an admin cannot disable, demote or delete themselves.
 *  - `last_admin` (409): the change would leave no active administrator.
 *  - `not_found` (404): unknown user id.
 *  - `bad_request` (400): the body is not valid JSON or not the expected shape.
 *  - `method_not_allowed` (405): the path exists but not for this method.
 *  - `not_implemented` (501): the endpoint is announced but not built yet.
 *  - `quota_exceeded` (413): an upload would take the space past its quota.
 *  - `disk_full` (413): an upload or a copy does not fit on the server's disk
 *    (or a mounted space's); a drop link's visitor gets `quota_exceeded`.
 *  - `busy` (503): the server is overloaded; `Retry-After` gives the wait in
 *    seconds.
 *  - `space_offline` (503): reading or changing a file of a mounted space
 *    whose folder is missing or unmounted (`Space.scan.state` offline);
 *    listings still answer, from the index.
 *  - `mount_read_only_fs` (409): the mounted space is writable in Orrby
 *    but the server's disk refused the change (read-only file system).
 *  - `mount_unsafe_fs` (409): the file system of a mounted space can neither
 *    rename without replacing nor make a hard link: Orrby refuses to write
 *    rather than risk overwriting a file.
 *  - `mount_trash_taken` (409): the root of a mounted space holds a folder
 *    named like `.trash` that Orrby did not make; nothing can be put in its
 *    trash until an administrator renames it on the disk (checkup
 *    `mount.<n>.trash`, reason `taken`).
 *  - `file_changed` (409): another program wrote to a file of a mounted
 *    space while Orrby was reading it; ask again.
 *  - `mount_suspect_empty` (409): the folder of a mounted space is empty on
 *    the disk while files were indexed; an admin confirms with a rescan
 *    (`confirmEmpty`).
 *  - `mount_confirm` (409): removing a mounted space without its exact name.
 *  - `storage_unavailable` (503): a file route while the storage cannot
 *    serve (S3 down, or its keys unreadable: see `AdminStorage.state`).
 *    On the upload route (POST, PATCH, HEAD) it carries `Retry-After`; the
 *    upload queue tries a HEAD or PATCH again as it says, with no limit on
 *    the count of tries, until the person cancels.
 *  - `busy` (503) also when 4 S3 tests or checkups already run on the
 *    server (POST /setup with S3, /setup/test-storage, both checkups, the
 *    S3 keys); `Retry-After` gives the wait.
 *  - `storage_test_failed` (422, POST /setup with S3): the S3 test found a
 *    problem; `error.findings` lists the S3 findings, nothing was created.
 *  - `vault_locked` (409): new S3 keys while the secrets store is locked;
 *    reset it first.
 *  - `vault_changed` (409): the reset's `fingerprint` is not the store's
 *    now (keys replaced, or reset by someone else); read GET /admin/storage
 *    again.
 *  - `vault_not_locked` (409): a reset of a store that is open and empty:
 *    there is nothing to erase.
 *  - `storage_changed` (409): the S3 settings changed while new keys were
 *    tested; read GET /admin/storage again.
 *  - `file_changed` (409): the file changed on the disk while it was being
 *    read (a mounted space); try again.
 *  - `storage_test_failed` (422): POST /setup with S3 whose test found a
 *    problem; the body carries `findings` (see `SetupStorageTestFailed`).
 *  - `too_large` (413): an upload over 5 TiB, which S3 cannot store.
 *  - `backend_locked` (409): S3 keys sent while the storage is local (no
 *    switch between local and S3 after setup in v0.1).
 *  - `not_implemented` (501): a route of the contract whose handler is not
 *    written yet (v0.2 routes until their issue lands), or a change in a
 *    mounted space that is not supported yet.
 *  - `addon_not_found` (404): no addon with this id is compiled in, or,
 *    under /addons/{id}/, it is not added.
 *  - `addon_in_error` (503): the addon is added but failed to start, or
 *    stopped after too many failures; GET /admin/addons says why.
 *  - `addon_busy` (409): another addon change (the page or the `orrby`
 *    command) is running; try again when it is done.
 *  - `addon_not_configurable` (409): GET or PUT /admin/addons/{id}/settings
 *    for a component that has no settings.
 *  - `addon_not_added` (409): the same, for a component never added or erased.
 *  - `addon_confirm_mismatch` (422): an erase whose `confirmName` is not
 *    the addon's id; nothing changed.
 *  - `archive_unsupported` (415): GET /nodes/{id}/archive on a file that is
 *    not a ZIP, TAR or TAR.GZ archive, or one too damaged to be read.
 *  - `archive_too_large` (413): the archive's index alone is over the
 *    listing limits (a ZIP central directory over 64 MiB), so not even a
 *    part of it can be listed.
 *  - `search_query_too_short` (400): GET /search with fewer than 2
 *    characters (spaces around do not count).
 *  - `search_query_too_long` (400): GET /search with more than 255
 *    characters (the longest name there is: nothing could match).
 *  - `rate_limited` (429) on GET /search: the account already runs 2
 *    searches, or the server is busy reading its name index for others;
 *    `Retry-After` says when to ask again. Also on POST
 *    /addons/history/restore and /addons/history/count: the account already
 *    runs 2 dry runs or counts, or 1 restore, or the server already runs 2
 *    restores (all accounts together); nothing queues.
 *  - `internal` (500): anything else.
 *
 * The UI has its own text for `last_admin` and `busy`; the other codes show
 * the generic message.
 */
export type ServerErrorCode =
	| 'setup_done'
	/**
	 * 400, POST /account/export (the archive of all one's data encrypted with
	 * a passphrase, sent as a form field `passphrase` or JSON
	 * `{ passphrase }`, never in the address): under 12 characters, counted
	 * once spaces at both ends are trimmed, or only spaces and invisible
	 * characters.
	 */
	| 'passphrase_too_short'
	/**
	 * 400, POST /account/export: the passphrase is not text (invalid UTF-8,
	 * or a control character). A form's text field never sends one.
	 */
	| 'passphrase_invalid'
	// Two-step sign-in (POST /auth/login/2fa, /auth/2fa/*).
	| 'invalid_code'
	| 'challenge_expired'
	| 'code_unavailable'
	| 'wrong_password'
	/** 409, POST /account/password: another change of the password won meanwhile. */
	| 'password_changed'
	| 'already_enabled'
	| 'not_enabled'
	| 'no_setup'
	| 'not_local'
	| 'self_two_factor'
	| 'setup_code_invalid'
	| 'setup_code_expired'
	| 'invalid_credentials'
	| 'unauthenticated'
	| 'forbidden'
	| 'rate_limited'
	| 'validation'
	| 'self_action'
	| 'last_admin'
	// #329: a deletion of this account, or one it makes, is under way (409).
	| 'user_deletion_running'
	// v0.7 (#303): the directory or the provider does not answer (503, not
	// counted by the limits); the last local administrator with a password
	// stays; a conflict that
	// changed meanwhile; an SSO identity is linked by its person; single
	// sign-on needs ORRBY_BASE_URL.
	| 'directory_unavailable'
	// The ldap component (#304): a sync already runs (409), a password refused (422).
	| 'addon_ldap_sync_running'
	| 'addon_ldap_password_invalid'
	// The sso component: a client secret refused (422), or sent before the
	// issuer and the client id are saved (409).
	| 'addon_sso_secret_invalid'
	// 1.11.0: the Entra ID component (internal/addons/entra/routes.go) and the core's refusals about it.
	| 'addon_entra_not_configured'
	| 'addon_entra_sync_running'
	| 'addon_entra_secret_expired'
	| 'addon_entra_search_invalid'
	| 'addon_entra_secret_invalid'
	| 'addon_entra_test_busy'
	| 'addon_one_directory'
	| 'conflict_directory_removed'
	| 'conflict_guest_admin'
	| 'addon_sso_not_configured'
	| 'rescue_admin'
	| 'conflict_stale'
	// 1.8 (#96): 409, PATCH /nodes/{id} with `onConflict: replace` and a
	// `replaceId` that no longer holds the name; `conflict` is the item there now.
	| 'conflict_changed'
	| 'link_from_settings'
	// v0.7, the account's single sign-on (internal/api/sso_link.go).
	| 'sso_off'
	| 'sso_account'
	| 'already_linked'
	| 'not_linked'
	| 'sso_needs_base_url'
	// #325: the sso component's option "linked accounts no longer sign in
	// with a password": POST /auth/login with the right password of a linked
	// account (never a rescue administrator), and POST /account/sso/unlink
	// (403). A wrong password still answers invalid_credentials.
	| 'sso_required'
	// v0.7 (#303): a temporary password from `orrby admin reset-password`
	// must be changed first (403 on every route but /auth/me, /auth/logout
	// and /account/password).
	| 'password_change_required'
	| 'not_found'
	// The task queue (#228): a task whose state does not allow it, too many waiting.
	| 'conflict'
	| 'too_many_tasks'
	| 'bad_request'
	| 'method_not_allowed'
	| 'not_implemented'
	| 'busy'
	// 1.3, "My data" (account/data/types.ts): the archive and the components' imports.
	| 'export_disabled'
	| 'export_running'
	| 'import_running'
	| 'import_invalid'
	| 'import_too_large'
	| 'import_over_limit'
	| 'import_over_quota'
	| 'passphrase_required'
	| 'passphrase_wrong'
	| 'no_room'
	| 'quota_exceeded'
	| 'disk_full'
	| 'storage_unavailable'
	// 1.10.0, the move of the storage.
	| 'storage_move_running'
	| 'move_refused'
	| 'move_history_cap'
	| 'move_bad_state'
	| 'move_problems_changed'
	| 'old_is_current'
	| 'old_unreachable'
	| 'space_offline'
	| 'mount_read_only_fs'
	| 'mount_unsafe_fs'
	| 'mount_trash_taken'
	| 'mount_confirm'
	| 'file_changed'
	| 'mount_suspect_empty'
	| 'vault_locked'
	// 1.4, the server backup (serverbackup/types.ts).
	| 'backup_running'
	| 'backup_no_space'
	| 'passphrase_not_set'
	| 'invalid_keep'
	| 'invalid_schedule'
	| 'backup_folder_unusable'
	// GET /admin/backup/archives/{name} started from another site.
	| 'cross_site'
	| 'restore_running'
	| 'offsite_off'
	| 'offsite_running'
	| 'offsite_overlaps_storage'
	| 'restore_s3_unreachable'
	| 'restore_s3_changed'
	// A restore upload created while another one is still being written.
	| 'upload_busy'
	| 'restore_storage_unreachable'
	| 'backup_passphrase_wrong'
	| 'backup_passphrase_needed'
	| 'backup_invalid'
	| 'backup_too_new'
	| 'backup_not_found'
	| 'vault_changed'
	| 'vault_not_locked'
	| 'storage_changed'
	| 'file_changed'
	| 'storage_test_failed'
	| 'backend_locked'
	| 'too_large'
	| 'zip_too_large'
	| 'thumbnail_unavailable'
	| 'addon_not_found'
	/** 1.7.0: a component that serves the server has no rule of who can use it. */
	| 'addon_for_server'
	| 'addon_in_error'
	| 'addon_busy'
	| 'addon_confirm_mismatch'
	| 'addon_not_configurable'
	| 'addon_not_added'
	/** 409: an erase of a component with nothing to erase (never added, or erased already). */
	| 'addon_no_data'
	/** 409: a component added or removed since its change was chosen (AddonChange.from). */
	| 'addon_changed'
	/** 409: an erase of a component whose name prefixes tables it does not own (nothing changed). */
	| 'addon_unknown_tables'
	| 'archive_unsupported'
	| 'archive_too_large'
	| 'search_query_too_short'
	| 'search_query_too_long'
	| 'notes_body_too_large'
	| 'notes_name_taken'
	| 'notes_too_many_links'
	| 'notes_too_many_notes'
	| 'reminders_too_many'
	| 'reminders_too_much_text'
	| 'reminders_too_many_links'
	| 'reminders_body_too_large'
	| 'reminders_disk_full'
	| 'reminders_foreign_rule'
	| 'reminders_truncated'
	| 'calendar_too_many'
	| 'calendar_too_many_exceptions'
	| 'calendar_too_much_text'
	| 'calendar_too_many_links'
	| 'calendar_body_too_large'
	| 'calendar_disk_full'
	| 'calendar_foreign_rule'
	| 'calendar_truncated'
	// 1.9.0: the calendars and the lists of reminders, and their shares.
	| 'calendar_not_owner'
	| 'calendar_read_only'
	| 'calendar_too_many_calendars'
	| 'calendar_last'
	| 'calendar_too_many_shown'
	| 'calendar_uid_conflict'
	| 'reminders_not_owner'
	| 'reminders_read_only'
	| 'reminders_too_many_lists'
	| 'reminders_list_last'
	| 'reminders_too_many_shown'
	| 'reminders_uid_conflict'
	| 'notes_too_much_text'
	| 'notes_disk_full'
	/** 409: version history asked of a mounted space (it has none). */
	| 'history_unavailable'
	/** 422: a date before the floor of the space's history; the body carries `floor`. */
	| 'before_floor'
	/** 410: the content of that version is no longer kept; nothing changed. */
	| 'version_gone'
	/** 413: a restore past MAX_RESTORE_CHANGES changes; nothing changed. */
	| 'restore_too_large'
	/** 422: the item asked was not there at that date (as the caller may see it). */
	| 'not_then'
	/** 409: an old version of a file in the trash; restore the file from the trash first. */
	| 'in_trash'
	/** 409: the tree changed since the dry run of a restore; ask the plan again. Nothing changed. */
	| 'plan_changed'
	/** 1.8, 422, POST /nodes/copy: more than 20 000 items under the selection; `limit` says how many are allowed. */
	| 'copy_too_large'
	/** 409: another restore of the same space is running (an "Undo" too); try again when it ends. Nothing changed. */
	| 'restore_busy'
	/**
	 * v0.5, share and drop links (#245, #246), public routes: 404 for every
	 * link that does not work, whatever the reason (unknown token, expired,
	 * disabled, item in the trash or deleted, download or file limit reached,
	 * creator without `write` any more, disabled or deleted). The visitor's
	 * page shows one neutral text and nothing else.
	 */
	| 'link_unavailable'
	/** 401: the link has a password and this browser has not given it yet (POST /public/{token}/password). */
	| 'link_password_required'
	/** 403: a wrong link password; `Retry-After` on the 429 that follows too many. */
	| 'link_password_wrong'
	/** 409: the link is disabled (owner routes): it cannot be changed or enabled again. */
	| 'link_disabled'
	| 'link_url_lost'
	/**
	 * 403: the caller lacks the permission "Create links" (`LinkPermission`):
	 * POST /links, whatever the kind. An administrator always holds it. The
	 * interface hides "Share" when `MeResponse.canCreateLinks` is false, so
	 * this answer is for a setting changed since the page was loaded.
	 */
	| 'link_not_allowed'
	/**
	 * 403: PATCH /links/{id} by a creator who could no longer create this
	 * link (`ShareLink.optionsLocked`): no option changes; turning it off
	 * still works (owner's decision, 2026-12-02).
	 */
	| 'link_options_locked'
	/** Devices component (#247). 409: more than DEVICES_MAX devices on the account. */
	| 'devices_too_many'
	/** 410: the send was declined, saved, cancelled or expired meanwhile. */
	| 'devices_send_gone'
	/** 400: the uploaded body is not the size announced at POST /sends. */
	| 'devices_size_mismatch'
	/** 507: the server's disk cannot take the file (Host.RequireRoom). */
	| 'devices_disk_full'
	/**
	 * 408: the PUT of a send received no byte for 2 minutes (StallAfter):
	 * it was cut and its room given back; the send stays "uploading" and the
	 * file may be sent again. Nothing retries it by itself.
	 */
	| 'devices_upload_stalled'
	// Teams (v0.6, see "Teams" below).
	/** 409: a change of the name or the members of a group that comes from the directory (v0.7). */
	| 'group_from_directory'
	/** 409: DELETE /admin/spaces/{id} with a `confirmName` that is not the space's name. */
	| 'space_confirm_mismatch'
	/** 409: POST /admin/spaces/{id}/restore while another team space has its name. */
	| 'space_name_taken'
	/** 415: an upload, a "Replace" or a rename refused by a file type rule (`FileTypeRule`). */
	| 'file_type_blocked'
	/** 403: a route an API token never reaches (/admin/*, /account/*, /auth/*, /setup/*, POST /links, PATCH /links/{id}, PUT /nodes/{id}/access, GET /principals). */
	| 'token_not_allowed'
	/** 403: a `read` API token on a method other than GET, HEAD, OPTIONS and PROPFIND. */
	| 'token_read_only'
	/** 409: POST /account/tokens past 50 active tokens. */
	| 'tokens_too_many'
	/**
	 * 403 (#329): a sensitive action whose session was last confirmed more
	 * than 10 minutes ago. The body carries `confirm` (`ConfirmHow`): open the
	 * confirmation window, then replay the same request. See `ConfirmRequest`.
	 */
	| 'confirm_required'
	/** 403, POST /auth/confirm: this account confirms at its provider (POST /auth/confirm/sso). */
	| 'confirm_by_sso'
	/** 403, POST /auth/confirm/sso: this account confirms with its password (POST /auth/confirm). */
	| 'confirm_by_password'
	/** 409, PUT /admin/base-url: `ORRBY_BASE_URL` is set on the server and wins over the saved address. */
	| 'base_url_from_env'
	/** 1.12.0, the encryption of the files (see `FilesCryptApi`). */
	| 'files_crypt_running'
	| 'recovery_not_stored'
	| 'plain_copies_not_accepted'
	| 'files_key_none'
	| 'local_storage'
	| 'not_allowed'
	| 'files_crypt_off'
	| 'files_encrypted'
	| 'files_key_locked'
	| 'files_key_unknown'
	| 'file_damaged'
	| 'files_key_changed'
	| 'recovery_not_downloaded'
	| 'not_running'
	| 'not_paused'
	| 'problems_left'
	| 'problems_changed'
	| 'writes_running'
	| 'internal';

/** Codes the client makes up when there is no usable server answer. */
export type ClientErrorCode =
	| 'network'
	| 'unknown'
	/** #329: the person closed the confirmation window; the request was never replayed. */
	| 'cancelled';

export type ErrorCode = ServerErrorCode | ClientErrorCode;

/**
 * Field names are dotted paths from the root of the request body, for
 * example `admin.username`, `storage.s3.bucket` or `storage.mounts` for
 * POST /setup, and plain `username` and `password` for /admin/users.
 */
export type FieldErrors = Record<string, FieldCode>;

/** The JSON body of every error answer. */
export interface ApiErrorBody {
	error: {
		code: ServerErrorCode;
		/** A short English message for logs. The UI shows its own text. */
		message: string;
		/** Only with `validation`. */
		fields?: FieldErrors;
		/** 1.8, only with a move's `validation` `name: taken` (PATCH /nodes/{id}): the item already there, when the folder's listing shows it; and with `conflict_changed`: the item there now. */
		conflict?: MoveConflict;
		/** 1.8, only with a copy's `validation` `name: taken` (POST /nodes/copy): every source whose name is taken in the target. */
		conflicts?: CopyConflict[];
		/** Only with `storage_test_failed`: the S3 findings (`s3.*`). */
		findings?: CheckFinding[];
		/** Only with `before_floor`: the oldest instant the space can rebuild, in Unix seconds. */
		floor?: number;
		/** Only with `invalid_code` at the code step of a sign-in: the wrong codes its token still takes. */
		attemptsLeft?: number;
		/** Only with `confirm_required` on a session (never on a token): how to confirm. */
		confirm?: ConfirmHow;
		/** 1.3, `import_invalid` of POST /account/import: why the archive cannot be read. */
		reason?: string;
		/** 1.3, `import_over_quota` (`need`, `used`, `limit`, bytes), `no_room` (`need`), `import_over_limit` (`unit`, `existing`, `adding`, `limit`): flat, next to `code`. */
		need?: number;
		used?: number;
		limit?: number;
		unit?: string;
		existing?: number;
		adding?: number;
		/**
		 * 1.10, with `move_refused`: `refusal`, the rule of `CanStart` that refused the move, and
		 * `name`, the file too large with `object_too_large`. 1.9, `owner` with the limits of someone
		 * else's calendar or list. The server's common path for an error with details.
		 */
		details?: { refusal?: StorageMoveRefusal; name?: string; owner?: string };
	};
}

/**
 * The confirmed mode of a session (#329; owner's decision, 2026-12-02).
 *
 * A sensitive action asks again who you are when the session's last
 * sign-in or confirmation is older than 10 minutes: it answers 403
 * `confirm_required` with `error.confirm` (`ConfirmHow`), and changes
 * nothing. The routes: POST /account/tokens; every write under
 * /admin/users and /admin/directory; PUT /admin/addons/{id}/settings for
 * `ldap` and `sso`; POST /admin/storage/vault/reset; PUT
 * /admin/storage/s3/keys; POST /admin/addons/apply when one of its changes
 * erases data (`data: 'erase'`, the whole request refused). Reads never ask. An API token is always refused
 * there (it never reaches /admin, /account nor /auth: `token_not_allowed`).
 *
 * A sign-in (password, code, single sign-on, the setup's first account), a
 * password change, and two-step sign-in turned on or off confirm the
 * session as they happen: the interface rarely sees the refusal right
 * after one.
 *
 * What the interface does with `confirm_required`:
 * 1. Open a dialog. `method: 'password'`: a password field, and a code field
 *    (or a recovery code) when `needsCode`. A directory account types its
 *    directory password; the account page's wording for "your password"
 *    fits both.
 * 2. `password`: POST /auth/confirm `ConfirmRequest`.
 *    - 204: close the dialog and replay the request that was refused, with
 *      the same body (nothing was written by the refusal);
 *    - 403 `wrong_password`, 403 `invalid_code`, 429 `rate_limited`, 503
 *      `busy`, 503 `directory_unavailable`, 503 `code_unavailable`: show it
 *      in the dialog, as the account page does;
 *    - 401 `unauthenticated`: too many wrong passwords closed the session
 *      (as on the account page), or it ended meanwhile: go to sign-in.
 * 3. `sso`: POST /auth/confirm/sso `ConfirmSSORequest` (the dialog asks the
 *    code first when `needsCode`), answer `{url}` (`ConfirmSSOResponse`);
 *    send the browser there (`location.assign(url)`). The provider asks the
 *    person to sign in again, then the browser comes back to `return` with
 *    `?confirm=<ConfirmReturn>` added (the other parameters kept). On
 *    `ok`, the session is confirmed for 10 minutes: the page shows that it
 *    can now do the action (the request is not replayed by itself: the page
 *    was reloaded; keep what the person typed in `sessionStorage` before
 *    leaving if the form is long), then removes `confirm` from the address
 *    (`history.replaceState`). Any other value: say the confirmation failed,
 *    with the reason below. Errors of the start: 422 `validation`
 *    (fields.return: a `return` that is not a path of Orrby: "/…", never
 *    "//", a scheme or a host), 404 `sso_off`, 409 `not_linked`, 403
 *    `invalid_code`, 401 `unauthenticated` (too many wrong codes: the session
 *    is closed, as on `POST /auth/confirm`: go to sign-in), 429, 503
 *    `sso_needs_base_url`, 503 `directory_unavailable` (the provider cannot be
 *    reached).
 *
 * `MeResponse.confirm` says the method before any refusal, and until when
 * the last confirmation holds (`until`, by the server's clock: a hint
 * only, the 403 stays the rule).
 */
export interface ConfirmHow {
	/** `password`: POST /auth/confirm. `sso`: POST /auth/confirm/sso (an account without a password here). */
	method: 'password' | 'sso';
	/** Two-step sign-in is on: a code (or a recovery code) goes with the confirmation. */
	needsCode: boolean;
}

/** POST /auth/confirm -> 204. Sessions only. */
export interface ConfirmRequest {
	password: string;
	/** Only when `ConfirmHow.needsCode`. */
	code?: string;
}

/** POST /auth/confirm/sso -> 200 `ConfirmSSOResponse`. Sessions only. */
export interface ConfirmSSORequest {
	/** The page of Orrby to come back to, a path such as `/admin/users?tab=new`. */
	return: string;
	/** Only when `ConfirmHow.needsCode`. */
	code?: string;
}

export interface ConfirmSSOResponse {
	/** The provider's page: send the browser there. */
	url: string;
}

/**
 * The `confirm` parameter the browser comes back with from the provider:
 * `ok`; `identity` (the provider signed in another identity than the one
 * linked to this account); `session` (the session that came back is not the
 * one that started: another browser, signed out, or another account);
 * `disabled` (the account was disabled); `password` (its password changed
 * meanwhile); `refused` (the provider's access rule refused the person);
 * `stale_login` (the provider did not ask the person to sign in again);
 * `failed` (anything else, the provider's errors included); `unavailable`
 * (the provider could not be reached). A return the server no longer
 * knows (started more than 5 minutes ago, or its browser cookie lost) or
 * past the callback's per-address limit lands on `/login?sso=failed` or
 * `/login?sso=busy` (`SsoReturn`), as a sign-in's would: the session is
 * still open there, and the person starts again from the page.
 */
export type ConfirmReturn =
	| 'ok'
	| 'identity'
	| 'session'
	| 'disabled'
	| 'password'
	| 'refused'
	| 'stale_login'
	| 'failed'
	| 'unavailable';

/** `MeResponse.confirm`. */
export interface ConfirmState extends ConfirmHow {
	/** ISO time until which the last confirmation holds; null when it no longer does (or never did). */
	until: string | null;
}

export type UserSource = 'local' | 'ldap' | 'oidc';

export interface User {
	id: number;
	username: string;
	isAdmin: boolean;
	source: UserSource;
	/** 1.11.0: present when source is 'ldap'. */
	directoryKind?: DirectoryKind;
	disabled: boolean;
	/** Quota in bytes, or null for no quota. */
	quotaBytes: number | null;
	/** Bytes of the files in the personal space, trash included. */
	usedBytes: number;
	createdAt: string;
	/** Null until the first login. */
	lastLoginAt: string | null;
	/** Two-step sign-in is on (the server always sends it). */
	twoFactor?: boolean;
	/**
	 * v0.5: the permission "Create links" of this person, with its reason
	 * (the server always sends it from v0.5; the Users page of Administration
	 * reads it). On GET /auth/me the same value is the caller's own.
	 */
	linkPermission?: LinkPermission;
	/**
	 * v0.6 (#274): the person's own quota settings (Administration only), and
	 * the quota that applies with its source (Administration, and GET
	 * /auth/me for the caller's own). `quotaBytes` above stays their own limit.
	 */
	quota?: QuotaSettings;
	effectiveQuota?: EffectiveQuota;
	/** v0.6 (#272), Administration only: the ids of the person's groups. */
	groupIds?: number[];
	/**
	 * v0.6 (#275): the password no longer follows the rule and the server asks
	 * for a change (see "password rules"); on GET /auth/me, the caller's own.
	 */
	passwordChangeAsked?: boolean;
	/**
	 * v0.7 (#303): what the directory or the provider says (absent when it
	 * says nothing); who disabled a disabled account (`directory`: the sync,
	 * which enables it again when the directory does; `admin` otherwise);
	 * since when the directory no longer lists it ("Gone from the
	 * directory"); and a temporary password from `orrby admin
	 * reset-password`, to change now.
	 */
	displayName?: string;
	email?: string;
	disabledBy?: 'admin' | 'directory';
	directoryMissingSince?: string;
	mustChangePassword?: boolean;
}

/**
 * v0.7 (#303): one name of the directory (ldap) or of single sign-on
 * (oidc) that is taken in Orrby. Never merged: an administrator decides.
 * GET /admin/directory/conflicts answers { conflicts }.
 *
 * - POST /admin/directory/conflicts/{id}/link { confirmName? }: the local
 *   account (or group) becomes the directory's; its password is erased, its
 *   files and rights stay. 409 rescue_admin for the last local administrator
 *   with a password (the accounts being deleted count as gone), 409
 *   user_deletion_running when the account, or the caller's, is being
 *   deleted (#329), 422 validation (fields.confirmName) for another administrator without
 *   its name in confirmName, 409 link_from_settings for an SSO identity
 *   (its person links it from Settings).
 * - POST /admin/directory/conflicts/{id}/rename { name }: renames the local
 *   one (422 validation when the name is taken or not valid).
 * - POST /admin/directory/conflicts/{id}/ignore: the syncs leave it out.
 *
 * All three answer 204, or 409 conflict_stale when the account changed
 * meanwhile.
 */
export interface DirectoryConflict {
	id: number;
	kind: 'user' | 'group';
	source: 'ldap' | 'oidc';
	/** 1.11.0: the kind of directory of a directory's row; absent for an SSO row. */
	directoryKind?: DirectoryKind;
	/** 1.11.0: an Entra ID guest's row, and the mail its name came from. */
	guest?: boolean;
	origin?: string;
	wantedName: string;
	/**
	 * The local account or group that holds the name (or the SID); null once
	 * it is gone. `directory` (sent since 1.1.0, #9): it already is the
	 * directory's, so Link always answers 409 conflict_stale.
	 */
	local: {
		id: number;
		name: string;
		isAdmin: boolean;
		source?: 'local' | 'oidc' | 'ldap';
		directory?: boolean;
		directoryKind?: DirectoryKind;
	} | null;
	foundAt: string;
	ignored: boolean;
	/**
	 * Sent since 1.1.0 (#9): the directory entry was not created because
	 * `local`, another directory account or group, already carries its SID;
	 * neither Link nor Rename can help.
	 */
	sidTaken?: boolean;
}

export interface DirectoryConflictList {
	conflicts: DirectoryConflict[];
}

/**
 * v0.7 (#303): single sign-on is a full-page redirect, not a JSON call.
 * GET /api/v1/auth/sso/start?return=/path sends the browser to the provider
 * (404 when single sign-on is not set up); the callback then sends it back
 * to the relative path given (or /), signed in, or to:
 * - /login?sso=failed: refused (wrong state, name taken, outside the access
 *   group, disabled account: one message, it tells nothing more);
 * - /login?sso=unavailable: the provider did not answer;
 * - /login?sso=busy: too many sign-ins at once;
 * - /login#sso2fa=<token>: the account has two-step sign-in on; the code
 *   goes to POST /auth/login/2fa with this token, as after a password.
 */
export type SsoReturn = 'failed' | 'unavailable' | 'busy';

/*
 * The settings screens of the directory (`ldap`) and of single sign-on
 * (`sso`) components, Administration > Components (#306). The settings
 * travel by the routes GET and PUT /admin/addons/{id}/settings
 * (AddonSettingsResponse) and never hold a secret: each component has its
 * own write-only route for it, PUT and DELETE /addons/ldap/password and
 * /addons/sso/secret; its status says whether one is saved.
 */

/**
 * v0.7 (#305): the settings of the `sso` addon (OpenID Connect), saved
 * through PUT /api/v1/admin/addons/sso/settings. They hold no secret: the
 * client secret goes through PUT /api/v1/addons/sso/secret, is never
 * returned, and is erased when the issuer changes.
 * - issuer: https:// only, compared byte for byte with the provider's
 *   discovery document and ID tokens (no trailing slash added or removed);
 * - scopes: `openid` is always added; empty gives openid, profile, email;
 * - caCert: a PEM CA certificate trusted on top of the system's roots;
 * - usernameClaim: the name of a new account (`preferred_username` by
 *   default, an "@domain" part dropped; else the verified email's local part);
 * - groupsClaim, accessGroup: when accessGroup is set, the person gets in
 *   only if the claim lists it. It only lets in: Orrby's groups and the
 *   administrator role never come from the provider;
 * - allowedDomains: when set, the person's verified email must be of one
 *   of these domains (compared without case); an "@domain" part of the
 *   name is dropped only for one of them. Closed by default: settings with
 *   a provider need accessGroup or allowedDomains
 *   (addon_sso_settings_open on accessGroup);
 * - buttonLabel: the provider's name ("Entra ID", 40 characters at most, the
 *   server drops control and direction characters): the sign-in page writes
 *   "Sign in with Entra ID" in each person's language. "" for the default text.
 */
export interface SsoSettings {
	issuer: string;
	clientId: string;
	scopes: string[];
	caCert: string;
	usernameClaim: string;
	groupsClaim: string;
	accessGroup: string;
	allowedDomains: string[];
	buttonLabel: string;
	/**
	 * #325: the accounts linked to the provider no longer sign in with a
	 * password (never a rescue administrator: a local administrator with a
	 * password). False by default and when the stored settings lack it.
	 */
	linkedNoPassword: boolean;
}

/** The field errors of SsoSettings (AddonFieldError.key). */
export type SsoSettingsProblem =
	| 'addon_sso_settings_unknown'
	| 'addon_sso_settings_required'
	| 'addon_sso_settings_issuer_https'
	| 'addon_sso_settings_issuer_invalid'
	| 'addon_sso_settings_scope_invalid'
	| 'addon_sso_settings_claim_invalid'
	| 'addon_sso_settings_ca_invalid'
	| 'addon_sso_settings_label_invalid'
	| 'addon_sso_settings_domain_invalid'
	| 'addon_sso_settings_open';

/**
 * Why an SSO sign-in was refused or failed: SsoStatus.lastError.reason and
 * the `reason` detail of the journal's directory.sso_refused. Never a token
 * nor a secret. groups_overage: Entra ID left the groups out of the token
 * (more than 200; use "Groups assigned to the application").
 */
export type SsoRefusal =
	| 'access_group'
	| 'domain'
	| 'groups_overage'
	/** An access group is set, but the token has no groups claim at all. */
	| 'groups_missing'
	| 'claim_type'
	| 'provider_unreachable'
	| 'token_invalid'
	/** v0.7: the name is taken or reserved, left "To link". */
	| 'to_link'
	/** A link from the account page refused (`link_<DecideLink's reason>`). */
	| 'link_session'
	| 'link_disabled'
	| 'link_password'
	| 'link_taken'
	| 'link_issuer'
	/** #329: a confirmation through the provider refused (`confirm_<reason>`, `ConfirmReturn`). */
	| 'confirm_identity'
	| 'confirm_session'
	| 'confirm_disabled'
	| 'confirm_password'
	| 'confirm_stale_login'
	/** 1.11.0: a sign-in refused for an Entra ID account (`entra_<directory.EntraLink* code>`). */
	| 'entra_entra_off'
	| 'entra_issuer'
	| 'entra_tenant'
	| 'entra_no_oid'
	| 'entra_not_synced'
	| 'entra_not_entra'
	| 'entra_disabled'
	| 'entra_gone'
	| 'entra_account_linked'
	| 'entra_oid_mismatch';

/** 1.11.0: the kind of directory of a directory's account or group. */
export type DirectoryKind = 'ldap' | 'entra';

/** The Microsoft cloud the entra addon talks to. */
export type EntraCloud = 'global' | 'usgov' | 'usgovdod' | 'china';

/** The entra addon's settings (PUT /admin/addons/entra/settings); the secret is set apart. */
export interface EntraSettings {
	cloud: EntraCloud;
	tenantId: string;
	clientId: string;
	secretExpiresOn: string;
	groups: string[];
	adminGroup: string;
	includeGuests: boolean;
	intervalMinutes: number;
}

/** Why the entra addon's test or sync failed. */
export type EntraProblem =
	| 'entra_tenant_unknown'
	| 'entra_app_unknown'
	| 'entra_secret_wrong'
	| 'entra_secret_expired'
	| 'entra_no_secret'
	| 'entra_unreachable'
	| 'entra_scope_invalid'
	| 'entra_permission_missing'
	| 'entra_group_not_found'
	| 'entra_group_hidden'
	| 'entra_admin_group_missing'
	| 'entra_admin_group_open'
	| 'entra_sso_missing'
	| 'entra_sso_other_tenant'
	| 'entra_sso_no_profile'
	| 'entra_throttled'
	| 'entra_unavailable'
	| 'entra_bad_next_link'
	| 'entra_too_many_pages'
	| 'entra_page_too_large'
	| 'entra_bad_answer'
	| 'entra_too_many_people'
	| 'entra_timeout'
	// Also read in the status (the sync could not start, or the core refused to apply it).
	| 'addon_entra_not_configured'
	| 'addon_entra_core';

/** A group found by GET /addons/entra/groups?q=. */
export interface EntraGroupHit {
	id: string;
	name: string;
	kind: 'security' | 'microsoft365' | 'other';
}

/** POST /addons/entra/test: the first step that failed (step), or ok. */
export interface EntraTestReport {
	ok: boolean;
	step: 0 | 1 | 2 | 3 | 4;
	key: EntraProblem | '';
	group?: { id: string; name: string };
	permission?: 'User.Read.All' | 'GroupMember.Read.All';
	issuer?: string;
	people: number;
	peopleAtLeast: boolean;
	/** The guests of the synced groups left out, as the sync leaves them: never in `people`. */
	guestsSkipped: number;
	groups: { id: string; name: string; people: number }[];
	warnings: { key: 'entra_group_public'; group: { id: string; name: string } }[];
}

/** GET /addons/entra/status (administrators). */
export interface EntraStatus {
	secretSet: boolean;
	secretExpiresOn: string;
	secretExpiry: '' | 'soon' | 'expired';
	running: boolean;
	lastSync: string | null;
	lastError: EntraProblem | '';
	retryAt?: string;
	failures: number;
	report: EntraSyncReport | null;
	history: EntraSyncRun[];
	groups: { id: string; name: string; people: number; missing: boolean }[];
	/** The administrators group of the last read, apart from `groups`; null without one, or before any read. */
	adminGroup: { id: string; name: string; people: number; missing: boolean } | null;
	guestsSkipped: number;
}

/**
 * GET /api/v1/addons/sso/status (administrators). ready: people can sign in
 * (an issuer, a client id and a client secret).
 *
 * PUT /api/v1/addons/sso/secret {secret} -> 204; 409 addon_sso_not_configured
 * before an issuer is saved; 422 addon_sso_secret_invalid.
 * DELETE /api/v1/addons/sso/secret -> 204.
 */
export interface SsoStatus {
	configured: boolean;
	secretSet: boolean;
	ready: boolean;
	/** A provider without an access group nor accepted domains: nobody gets in. */
	open: boolean;
	/** The saved CA certificate is out of its dates: sign-ins fail. */
	caExpired: boolean;
	/** The last refused or failed sign-in, null before. */
	lastError: { reason: SsoRefusal; at: string } | null;
}

/** What "Test" found, in the order to fix it (SsoTestReport.problems). */
export type SsoTestProblem =
	| 'addon_sso_test_not_configured'
	| 'addon_sso_test_unreachable'
	| 'addon_sso_test_certificate'
	| 'addon_sso_test_discovery'
	| 'addon_sso_test_issuer_mismatch'
	| 'addon_sso_test_not_https'
	| 'addon_sso_test_algorithms'
	| 'addon_sso_test_no_s256'
	| 'addon_sso_test_keys'
	| 'addon_sso_test_no_secret'
	| 'addon_sso_test_open';

/**
 * Doubts of "Test" that leave `ok` true (SsoTestReport.warnings).
 * groups_scope: an access group is set, but the groups scope is not asked
 * for (Dex, Keycloak and Authentik then send no groups).
 */
export type SsoTestWarning = 'addon_sso_test_warn_groups_scope';

/**
 * POST /api/v1/addons/sso/test {settings?, secret?} -> 200 (the saved
 * settings without a body; 422 addon_settings_invalid for invalid ones,
 * addon_sso_secret_invalid for an invalid secret). A typed secret is taken
 * instead of the saved one; it keeps nothing. certificate: what the provider presented when Orrby does not
 * trust it (import its CA in caCert); endpoints: what discovery found.
 */
export interface SsoTestReport {
	ok: boolean;
	problems: SsoTestProblem[];
	warnings: SsoTestWarning[];
	certificate: {
		subject: string;
		issuer: string;
		names: string[] | null;
		notAfter: string;
	} | null;
	endpoints: { authorization: string; token: string; keys: string } | null;
}

/**
 * v0.7 (#303): what one directory sync did, or would have done when held.
 * A sync is held (nothing applied) when, over 24 hours, it would disable or
 * take out of a group the directory no longer lists more than 10 % of the
 * directory's accounts and at least 2 (`disable`), when it lists no valid
 * account (`empty`) or holds an invalid entry (`invalid`: an id bad or
 * repeated, a name that cannot be shown; a name Orrby only refuses goes to
 * "To link" instead, #329), or when it would
 * make more than one account an administrator (`admins`).
 */
export interface DirectorySyncReport {
	held: boolean;
	/** 'first' (1.11.0): the first Entra ID sync of a tenant, always shown first; it comes last in the list. */
	heldFor: ('disable' | 'empty' | 'invalid' | 'admins' | 'first')[];
	wouldDisable: number;
	rejected: number;
	adminsGranted: number;
	adminsRevoked: number;
	membersRemoved: number;
	created: number;
	updated: number;
	disabled: number;
	reenabled: number;
	missing: number;
	conflicts: number;
	groupsCreated: number;
	groupsUpdated: number;
}

/**
 * v0.7 (#303): the sync the brake held, kept by the server (in memory: a
 * restart forgets it, and the next sync holds again).
 * GET /admin/directory/sync/held answers { held: DirectoryHeldSync | null }.
 * POST /admin/directory/sync/held/apply { heldAt } applies it anyway (an
 * administrator's session, never a token; written to the journal) and
 * answers { report: DirectorySyncReport }; 404 not_found without one, 409
 * conflict_stale when heldAt is not the one held (a newer sync replaced it).
 */
export interface DirectoryHeldSync {
	heldAt: string;
	report: DirectorySyncReport;
	/** 1.11.0: the kind of directory whose sync is held (the server always sends it). */
	kind?: DirectoryKind;
}

/**
 * GET /auth/sso, public (internal/directory PublicSSO): whether the sign-in
 * page shows the SSO button, and only then the provider's name, as the
 * settings' buttonLabel ("" for the default text); the page composes the
 * words around it. `enabled` only when a sign-in can
 * succeed: a provider, its secret, and an access group or accepted domains.
 * Never the issuer nor the client id. 429 when asked too often.
 */
export interface SsoPublicInfo {
	enabled: boolean;
	label: string;
}

/** The decision of one name in "To link", sent by "Save". */
export type DirectoryDecision =
	{ kind: 'link'; confirmName?: string } | { kind: 'rename'; name: string } | { kind: 'ignore' };

/** `api.directory`: the routes above and the conflicts of #303. */
export interface DirectoryApi {
	/** GET /admin/directory/conflicts */
	listConflicts(): Promise<DirectoryConflictList>;
	/** POST /admin/directory/conflicts/{id}/link, /rename or /ignore (204). */
	decideConflict(id: number, decision: DirectoryDecision): Promise<void>;
	/** POST /addons/ldap/test { settings, password? } */
	testLdap(settings: Record<string, unknown>, password?: string): Promise<LdapTestReport>;
	/** POST /addons/sso/test { settings, secret? } (200; 422 addon_settings_invalid, addon_sso_secret_invalid) */
	testSso(settings: Record<string, unknown>, secret?: string): Promise<SsoTestReport>;
	/** GET /addons/sso/status */
	ssoStatus(): Promise<SsoStatus>;
	/** PUT /addons/sso/secret { secret } (204; 422 addon_sso_secret_invalid, 409 addon_sso_not_configured) */
	setSsoSecret(secret: string): Promise<void>;
	/** DELETE /addons/sso/secret (204) */
	clearSsoSecret(): Promise<void>;
	/** GET /addons/ldap/status */
	ldapStatus(): Promise<LdapStatus>;
	/** POST /addons/ldap/sync (409 addon_ldap_sync_running, 502 with an LdapProblem code) */
	syncNow(): Promise<LdapSyncReport>;
	/** PUT /addons/ldap/password { password } (204) */
	setLdapPassword(password: string): Promise<void>;
	/** DELETE /addons/ldap/password (204) */
	clearLdapPassword(): Promise<void>;
	/** GET /addons/entra/status (administrators; 503 addon_in_error) */
	entraStatus(): Promise<EntraStatus>;
	/** POST /addons/entra/sync -> 202 { running: true } (409 addon_entra_sync_running, addon_entra_not_configured, addon_entra_secret_expired) */
	entraSync(): Promise<{ running: boolean }>;
	/** POST /addons/entra/test { settings, secret? } (422 addon_settings_invalid, addon_entra_secret_invalid; 429 addon_entra_test_busy) */
	testEntra(settings: Record<string, unknown>, secret?: string): Promise<EntraTestReport>;
	/** GET /addons/entra/groups?q= (422 addon_entra_search_invalid, 409 addon_entra_not_configured, 502 with an EntraProblem code, 429) */
	searchEntraGroups(q: string): Promise<{ groups: EntraGroupHit[] }>;
	/** PUT /addons/entra/secret { secret } (204, confirmed; 422 addon_entra_secret_invalid, 409 addon_entra_not_configured) */
	setEntraSecret(secret: string): Promise<void>;
	/** DELETE /addons/entra/secret (204, confirmed) */
	clearEntraSecret(): Promise<void>;
	/** GET /admin/directory/sync/held (the core's route) */
	heldSync(): Promise<DirectoryHeldSync | null>;
	/** POST /admin/directory/sync/held/apply { heldAt } (the core's route; 409 conflict_stale) */
	applyHeld(heldAt: string): Promise<DirectorySyncReport>;
	/** GET /auth/sso, public */
	ssoInfo(): Promise<SsoPublicInfo>;
	/** GET /account/sso (a session, never a token) */
	accountSso(): Promise<AccountSso>;
	/**
	 * POST /account/sso/link { password, code? } -> { url } at the provider,
	 * which brings the browser back to /account?sso=<code>. 403
	 * wrong_password or invalid_code, 409 sso_account or already_linked, 404
	 * sso_off, 429, 503 directory_unavailable.
	 */
	linkSso(password: string, code?: string): Promise<{ url: string }>;
	/** POST /account/sso/unlink { password } (204; 409 sso_account or not_linked; 403 sso_required) */
	unlinkSso(password: string, code?: string): Promise<void>;
}

/**
 * GET /account/sso: the account's single sign-on (internal/api/sso_link.go).
 * enabled: the section shows; canLink and canUnlink are false for an account
 * the SSO created; needsCode: the link asks the two-step code.
 */
export interface AccountSso {
	enabled: boolean;
	label: string;
	linked: boolean;
	linkedAt?: string;
	/** The name the provider gave the linked identity (absent when none). */
	identity?: string;
	canLink: boolean;
	canUnlink: boolean;
	needsCode: boolean;
	/**
	 * #325: the administrator's option applies to this account once linked:
	 * linked, it signs in through the provider only and cannot unlink
	 * (canUnlink is then false).
	 */
	passwordOff: boolean;
}

/** GET /setup/status. Public. */
export interface SetupStatus {
	done: boolean;
}

/** A folder detected under /mnt. */
export interface Mount {
	path: string;
	/** The folder's own name, shown as the label. */
	name: string;
	/** Why it cannot be mounted; absent when it can. */
	problem?: MountProblem;
	/** Its file system is mounted read-only on the server: offer read-only only. */
	readOnlyFs: boolean;
	/** Administration only: the space already using this folder. */
	mountedSpaceId?: number;
}

/**
 * Why a folder cannot be (or is no longer) a mounted space. The data folder
 * holds the database and secret.key: a mount that is it, contains it or sits
 * inside it is refused, even through links or another path to the same folder.
 */
export type MountProblem =
	/** The server cannot read the folder (its permissions). */
	| 'denied'
	| 'bad_path'
	| 'missing'
	| 'not_dir'
	| 'not_under_mounts'
	| 'is_data'
	| 'contains_data'
	| 'inside_data'
	/** Orrby could not check that the folder holds none of its own data. */
	| 'unverified'
	/** The folder cannot be read: the rights are wrong. */
	| 'denied';

/**
 * Where the index of a mounted space stands. pending: added, scan not
 * started; scanning: what is indexed so far can be browsed; ready; offline:
 * the folder is missing or its disk unmounted (listings from the index, file
 * reads and writes 503 `space_offline`); suspect_empty: the folder is empty
 * while files were indexed, nothing is removed until an admin confirms
 * (rescan with `confirmEmpty`); error: the last scan failed.
 */
export type MountState = 'pending' | 'scanning' | 'ready' | 'offline' | 'suspect_empty' | 'error';

/** How changes made outside Orrby are seen at once; a rescan every hour catches the rest. */
export type WatchState = 'on' | 'partial' | 'unsupported' | 'off';

/** Why the scanner left items out of the index. */
export type SkipReason =
	| 'bad_name'
	| 'reserved'
	| 'hidden'
	| 'symlink'
	| 'special'
	| 'denied'
	| 'data_dir'
	| 'too_deep'
	/** The root of another mounted space, below this one. */
	| 'other_space';

/** The light scan state in GET /spaces and listings (mounted spaces only). */
export interface SpaceScan {
	state: MountState;
	/** Files indexed so far. No total: counting first would double the scan. */
	files: number;
}

export interface MountScan extends SpaceScan {
	dirs: number;
	bytes: number;
	skipped: Partial<Record<SkipReason, number>>;
	/** RFC 3339; null before the first scan. */
	startedAt: string | null;
	/** RFC 3339; null while scanning. */
	finishedAt: string | null;
	watch: WatchState;
	/**
	 * With state error: 'denied' | 'io' | 'root' | 'other'. With state
	 * suspect_empty: 'replaced' (another folder is there) or absent (emptied).
	 */
	error?: string;
	/** With state offline: what is wrong with the folder. */
	problem?: MountProblem;
	/** Subfolders kept as indexed because the disk mounted on them is not. */
	offline?: string[];
}

/** One person's level on a whole mounted space. Admins always have full access. */
export interface MountAccess {
	userId: number;
	level: 'read' | 'write';
}

/** A mounted space in Administration > Storage. */
export interface AdminMount {
	id: number;
	name: string;
	path: string;
	readOnly: boolean;
	/** Index names starting with "." (off by default). */
	showHidden: boolean;
	access: MountAccess[];
	scan: MountScan;
}

/**
 * POST /admin/storage/mounts (admins; sent by the page's "Enregistrer").
 * 201 `{ mount }`. 422 fields: `path` (required, invalid, taken, nested, or
 * a MountProblem), `name` (required, too_long, taken), `access.<i>.userId`,
 * `access.<i>.level` (invalid). The first scan starts in the background.
 */
export interface AddMountRequest {
	path: string;
	/** Empty: the folder's name. */
	name: string;
	readOnly: boolean;
	showHidden: boolean;
	access: MountAccess[];
}

/** PATCH /admin/storage/mounts/{id}: absent fields keep their value; `access` replaces the list. 200 `{ mount }`. */
export interface UpdateMountRequest {
	name?: string;
	readOnly?: boolean;
	showHidden?: boolean;
	access?: MountAccess[];
}

/**
 * DELETE /admin/storage/mounts/{id}: `confirm` is the space's name, typed by
 * the admin (409 `mount_confirm` otherwise). 204. Orrby forgets the space,
 * its access entries and links; the folder and its .trash stay on the disk.
 */
export interface RemoveMountRequest {
	confirm: string;
}

/** POST /admin/storage/mounts/{id}/rescan. 202 `{ mount }`. */
export interface RescanMountRequest {
	confirmEmpty: boolean;
}

export interface MountResponse {
	mount: AdminMount;
}

/** GET /setup/mounts. Needs the setup code, only while setup is not done. */
export interface MountsResponse {
	mounts: Mount[];
}

/**
 * S3 settings as typed in the wizard. Saved by POST /setup: everything but
 * the keys in `settings` (`storage.s3.*`), the keys in the secrets store
 * (`s3.default.access_key`, `s3.default.secret_key`). The keys are never
 * sent back by the server.
 */
export interface S3Config {
	/** Base URL with its scheme, no path: `https://s3.eu-west-3.amazonaws.com`, `http://minio:9000`. */
	endpoint: string;
	/** Empty means `us-east-1` (what MinIO expects). */
	region: string;
	/** 3 to 63 characters: lowercase letters, digits, dots and dashes. */
	bucket: string;
	/** Optional folder inside the bucket (`orrby/`); the server trims slashes and adds the final one. */
	prefix?: string;
	accessKey: string;
	secretKey: string;
	/** Path-style addressing (`endpoint/bucket`), needed by MinIO and most self-hosted S3. */
	pathStyle: boolean;
}

/**
 * POST /setup/test-storage ("Tester la connexion"). Needs the setup code,
 * only while setup is not done. Tests values not saved yet. 422 `fields`:
 * `s3.endpoint`, `s3.region`, `s3.bucket`, `s3.prefix`, `s3.accessKey`,
 * `s3.secretKey`. 429 after 30 tests and checkups per client in 15 minutes.
 */
export interface TestStorageRequest {
	s3: S3Config;
}

/**
 * Answers 200 either way: `ok` is true when no finding is a `problem`.
 * `findings` are the `s3.*` lines of the checkup, in order: reach, clock,
 * credentials, bucket, write, read, delete (a test object is written in
 * `<prefix>.orrby-test/` and deleted).
 */
export interface TestStorageResponse {
	ok: boolean;
	findings: CheckFinding[];
}

/** How a checkup line went. `unchecked`: the check could not run; the UI says how to check by hand. */
export type CheckStatus = 'ok' | 'warning' | 'problem' | 'unchecked';

/** Stable ids of the checkup lines, in the order the server lists them (internal/checkup). */
/**
 * The checks of each mounted space: id `mount.<space id>.<check>`, params
 * always with `spaceId` and `name`; the message key drops the id:
 * `checkup_mount_<check>_<reason>`. Reasons are in internal/checkup/mounts.go.
 */
export type MountCheck =
	'present' | 'readable' | 'writable' | 'trash' | 'indexed' | 'watch' | 'data_dir';

export type CheckId =
	| `mount.${number}.${MountCheck}`
	| 'disk.free'
	| 'disk.size'
	| 'data.writable'
	| 'data.owner'
	| 's3.reach'
	| 's3.clock'
	| 's3.credentials'
	| 's3.bucket'
	| 's3.write'
	| 's3.read'
	| 's3.delete'
	| 's3.keys'
	| 's3.encryption'
	| 's3.versions'
	| 'secrets.key'
	| 'https.certificate'
	| 'proxy.trusted';

/**
 * One line of the checkup. The server sends no sentence: the UI writes the
 * text and what to do from `id` and `reason` (messages
 * `checkup_<id>_<reason>`, dots as underscores; `_ok` for a plain ok), with
 * `params`. Reasons and params by id (internal/checkup/checkup.go):
 *  - `disk.free`: `low` (warning), `very_low` (problem), `measure_failed`
 *    (unchecked); params `freeBytes`, `totalBytes`, `freePercent`, `path`.
 *    Problem under max(2 GiB, min(5 %, 20 GiB)), warning under
 *    max(10 GiB, min(10 %, 50 GiB)).
 *  - `disk.size` (local storage only): `small` (warning, under 32 GiB),
 *    `measure_failed`; params `totalBytes`, `path`.
 *  - `data.writable`: `not_writable` (problem), `measure_failed`; params
 *    `path`, `error`.
 *  - `data.owner`: `other_owner`, `open_to_others` (warnings); params
 *    `path`, `uid`, `gid`, `processUid`, `processGid`, `mode`.
 *  - `s3.reach` ... `s3.delete`: `skipped` (unchecked: an earlier step
 *    failed) or a problem: `dns`, `refused`, `timeout`, `tls`, `not_s3`,
 *    `access_key`, `signature`, `time_skewed`, `no_bucket`, `wrong_region`,
 *    `denied`, `mismatch`, `other`.
 *  - `s3.clock`: `skewed` (warning from 1 minute, problem from 10; S3
 *    refuses at 15), `no_date` (unchecked); params `skewSeconds` (S3 minus
 *    Orrby).
 *  - `s3.keys` (S3 keys unreadable): `vault_locked`, `keys_missing`,
 *    `misconfigured` (problems).
 *  - `s3.encryption` (1.12.0): `ok` (on or running), `off` (ok: nothing
 *    prepared); `pending` (prepared, not started), `key_not_downloaded`,
 *    `paused`, `problems` (warnings).
 *  - `s3.versions` (1.12.0): `ok` (off, or nothing known in the clear), `kept`
 *    (warning: old versions, object lock or replication keep copies in the clear).
 *  - `secrets.key`: `saved` (ok; with the param `remind: 'backup'` once
 *    secrets are stored: a reminder to back secret.key up, not a warning),
 *    `locked` (problem); params `path`, `reason`, `count`, `remind`.
 *  - `https.certificate`: `no_base_url`, `plain_http`, `unreachable`
 *    (unchecked: Orrby could not reach its own URL, check in a browser),
 *    `expires_soon` (warning under 21 days), `expired`, `untrusted`,
 *    `wrong_name` (problems; also under 7 days); params `host`, `notAfter`,
 *    `daysLeft`, `issuer`, `names`.
 *  - `proxy.trusted`: `direct`, `declared` (ok), `undeclared` (warning:
 *    a peer not in ORRBY_TRUSTED_PROXIES sent proxy headers on at least 20
 *    requests); params `peer`, `requests` (number), `lastSeen` (ISO date).
 *    Anyone can send these headers: the text says to check that `peer` is
 *    really the proxy before declaring it.
 *  - `disk.free` also has params `backend` (`local` or `s3`), `lowBytes`
 *    and `veryLowBytes` (the thresholds applied). With S3 they are 8 GiB and
 *    2 GiB whatever the disk's size: the disk keeps only the database and
 *    the uploads in progress, but each upload is written whole on it before
 *    it goes to S3.
 *  - `secrets.key` has param `remind: 'backup'` once secrets are stored, and
 *    also in the wizard's checkup with S3 (the keys are stored by setup).
 * Until builder B fills a check, it answers `unchecked` `not_implemented`.
 */
export interface CheckFinding {
	id: CheckId;
	status: CheckStatus;
	reason?: string;
	/**
	 * Values the text shows. `mount.<n>.indexed` `skipped` has `skipped`, an
	 * object (SkipReason -> count); `mount.<n>.writable` has the boolean
	 * `fsReadOnly`.
	 */
	params?: Record<string, number | string | boolean | Record<string, number>>;
}

/**
 * POST /setup/checkup (setup code; the recap step, before POST /setup) and
 * POST /admin/checkup (admins, no body). 429 after 30 tests and checkups
 * per client in 15 minutes.
 */
export interface CheckupReport {
	checkedAt: string;
	findings: CheckFinding[];
}

/**
 * POST /setup/checkup: the storage the wizard is about to save. `s3` with
 * `backend: 's3'`. `mounts`: the folders it is about to mount (64 at most,
 * 422 `mounts: invalid` beyond); each gets the findings `mount.<n>.present`,
 * `readable`, `writable` and `data_dir` (no `indexed` nor `watch` before
 * setup), where `<n>` is its place in this list from 1, with params `spaceId`
 * (that place), `name` and `path`.
 */
export interface SetupCheckupRequest {
	backend: StorageBackend;
	s3?: S3Config;
	/** The folders chosen in the wizard; the report then has the `mount.<n>.*` lines of each. */
	mounts?: { path: string; readOnly: boolean }[];
}

/**
 * Whether the chosen storage serves. `vault_locked`: S3 keys unreadable
 * because the secrets store is locked (reset it, then enter the keys);
 * `keys_missing`: the store was reset, enter the keys again.
 */
export type StorageState = 'ready' | 'vault_locked' | 'keys_missing' | 'misconfigured';

/** Why the secrets store is locked (secrets.LockReason). */
export type VaultLockReason = 'missing' | 'unreadable' | 'invalid' | 'not_regular' | 'wrong_key';

/** One stored secret, without its value. */
export interface VaultEntry {
	name: string;
	updatedAt: string;
}

/** The secrets store, for the "Vault locked" banner and the reset dialog. */
export interface VaultStatus {
	locked: boolean;
	reason: VaultLockReason | '';
	/** Where secret.key is, to back it up or put it back. */
	keyPath: string;
	/** What a reset erases, listed in its confirmation. */
	secrets: VaultEntry[];
	/** Stands for `secrets` (names, dates, versions): send it back with the reset. */
	fingerprint: string;
}

/** The saved S3 settings. The keys are never sent: only whether each is stored ("•••• saved · Replace"). */
export interface AdminS3 {
	endpoint: string;
	region: string;
	bucket: string;
	prefix: string;
	pathStyle: boolean;
	accessKeySet: boolean;
	secretKeySet: boolean;
}

/** 1.10.0: moving the managed storage. */
export type StorageMoveState =
	| 'copying'
	| 'paused'
	| 'catching_up'
	| 'freezing'
	| 'awaiting_approval'
	| 'failed'
	| 'cancelling'
	| 'cancelled'
	| 'switched'
	| 'old_deleting'
	| 'old_deleted'
	| 'old_forgotten';

export type StorageMoveRefusal =
	| 'storage_unavailable'
	| 'vault_locked'
	| 'backup_running'
	| 'move_running'
	| 'old_storage_kept'
	| 'same_storage'
	| 'prefix_required'
	| 'prefix_overlap'
	| 'offsite_overlaps'
	| 'target_unreachable'
	| 'target_not_empty'
	| 'no_space'
	| 'object_too_large'
	| 'files_crypt_running'
	| 'files_encrypted';

export type StorageMoveReason =
	| ''
	| 'admin'
	| 'outage'
	| 'disk_full'
	| 'no_space'
	| 'freeze_timeout'
	| 'vault_locked'
	| 'target_refused'
	| 'target_mismatch'
	| 'source_refused'
	| 'erase_failed'
	| 'current_incomplete'
	| 'old_in_use';

/** Where a storage is: never a key. */
export interface StorageSide {
	backend: StorageBackend;
	/** S3 only. */
	s3?: { endpoint: string; region: string; bucket: string; prefix: string; pathStyle: boolean };
}

export interface StorageMove {
	id: number;
	state: StorageMoveState;
	source: StorageSide;
	target: StorageSide;
	startedAt: string;
	switchedAt?: string;
	endedAt?: string;
	totalObjects: number;
	totalBytes: number;
	doneObjects: number;
	doneBytes: number;
	/** Bytes per second over the last minute; absent until known. */
	bytesPerSec?: number;
	/** Seconds left; absent until known. */
	secondsLeft?: number;
	reason: StorageMoveReason;
	/** The object a failure names: its file name when Orrby knows it. */
	reasonName?: string;
	problems: number;
	/** The number approved; 0 before any approval. */
	problemsAccepted: number;
}

export interface OldStorage {
	side: StorageSide;
	objects: number;
	bytes: number;
	keptSince: string;
	/** Past 30 days (and 30 days after "remind me later"). */
	remind: boolean;
	erasedObjects: number;
	/** 1.12.0: an S3 bucket whose files were encrypted when the move started (keep the recovery key until it is erased). */
	encrypted?: boolean;
}

/** GET /admin/storage/move: the last move (null without any), and the old storage kept. */
export interface StorageMoveResponse {
	move: StorageMove | null;
	old: OldStorage | null;
}

/** POST /admin/storage/move/check. The keys are never sent back. */
export interface StorageMoveTarget {
	target: { backend: StorageBackend; s3?: S3Config };
}

export interface StorageMoveCheck {
	refusal: StorageMoveRefusal | '';
	findings: CheckFinding[];
	estimate: {
		objects: number;
		bytes: number;
		bytesPerSec?: number;
		seconds?: number;
		freeBytes?: number;
		needBytes?: number;
	};
	historyCap?: { from: number; to: number; prunedBytes: number };
	lastBackupAt?: string;
	tooLarge?: { name: string; size: number };
	/** Objects of a target that was this database's erased old storage, which nothing names. */
	orphans?: number;
}

/** POST /admin/storage/move. */
export interface StorageMoveStart extends StorageMoveTarget {
	acceptHistoryCap: boolean;
}

export interface StorageMoveProblem {
	kind: 'source_missing' | 'source_mismatch';
	/** What holds the object: a file, an old version, a thumbnail, a component's object. */
	what: 'file' | 'version' | 'thumbnail' | 'addon' | 'unknown';
	name: string;
}

/**
 * GET /admin/storage (admins). Since 1.10.0 the storage can be moved after
 * setup (local to S3, S3 to local, S3 to another S3): see `move` and `old`;
 * the S3 keys can also be entered again. Mounted folders join this answer
 * in phase 3bis.
 */
export interface AdminStorage {
	backend: StorageBackend;
	mode: StorageMode;
	state: StorageState;
	dataDir: string;
	/** Only with `backend: 's3'`. */
	s3?: AdminS3;
	vault: VaultStatus;
	/** The mounted spaces. */
	mounts: AdminMount[];
	/** The folders under the mounts directory, with their problem or the space using them. */
	availableMounts: Mount[];
	/** The last sweep of the stored objects nothing names; absent until the first, an hour after the start. */
	orphanSweep?: OrphanSweep;
	/** 1.10.0: the last move of the storage (null without any). */
	move: StorageMove | null;
	/** 1.10.0: the old storage a move keeps until it is erased or forgotten. */
	old: OldStorage | null;
	/**
	 * 1.12.0: the encryption of the files in the S3 bucket; null on the
	 * local disk. Optional until the server and the mock send it.
	 */
	encryption?: FilesEncryption | null;
}

/** 1.12.0: the encryption of the files in the S3 bucket. */
export type FilesCryptState = 'off' | 'encrypting' | 'on' | 'decrypting';
export type FilesCryptPauseReason = 'admin' | 'service_down' | 'key_locked' | 'problems';
export type BucketVersioning = 'enabled' | 'suspended' | 'off' | 'unknown';
export type BucketSetting = 'on' | 'off' | 'unknown';
export type FilesCryptWarning =
	| 'versions_kept'
	| 'versions_history'
	| 'versions_unknown'
	| 'object_lock'
	| 'replication'
	| 'old_storage_plain'
	| 'offsite_unprotected';
export type FilesCryptRefusal =
	| 'local_storage'
	| 'storage_move_running'
	| 'restore_running'
	| 'files_crypt_running'
	| 'vault_locked';
export type FilesCryptProblemKind =
	'missing' | 'damaged' | 'unknown_key' | 'mismatch' | 'read_failed' | 'foreign_header';

export interface FilesEncryption {
	state: FilesCryptState;
	paused: boolean;
	reason?: FilesCryptPauseReason;
	/** The pass waits for a server backup to end (not a pause). */
	waitingForBackup: boolean;
	/** The key in use, or made for an activation not started yet. */
	keyId?: string;
	/** Unix seconds: the recovery key was last given out; absent: never. */
	recoveryShownAt?: number;
	objectsTotal: number;
	objectsDone: number;
	bytesTotal: number;
	bytesDone: number;
	/** Bytes per second over the last minute; absent when nothing runs. */
	rate?: number;
	etaSeconds?: number;
	problems: number;
	/** Problems that stop the end: mismatch, read_failed. */
	blockingProblems: number;
	versionsRemoved: number;
	versionsKept: number;
	startedAt?: number;
	finishedAt?: number;
}

/** POST /admin/storage/encryption/check: what the bucket keeps in the clear. */
export interface FilesEncryptionCheck {
	versioning: BucketVersioning;
	objectLock: BucketSetting;
	replication: BucketSetting;
	/** Only probed when versioning is enabled or suspended. */
	canDeleteVersions?: boolean;
	warnings: FilesCryptWarning[];
	refusal?: FilesCryptRefusal;
	objects: number;
	bytes: number;
	/** The old storage's bucket, for old_storage_plain. */
	oldBucket?: string;
}

/** POST /admin/storage/encryption/key: the recovery file to download. */
export interface RecoveryKeyFile {
	keyId: string;
	fileName: string;
	text: string;
}

/** POST /admin/storage/encryption/start. */
export interface FilesEncryptionStart {
	keyId: string;
	keyStored: true;
	acceptPlainCopies: boolean;
}

/** GET /admin/storage/encryption/problems: one object the pass could not handle. */
export interface FilesCryptProblem {
	key: string;
	kind: FilesCryptProblemKind;
	nodeName?: string;
	thumbOf?: string;
	versionOf?: string;
	addonId?: string;
}

/**
 * 1.12.0: the routes of the encryption of the files (admin only). The four
 * marked "confirm" ask for the password again (`confirm_required`).
 */
export interface FilesCryptApi {
	/** POST /admin/storage/encryption/check */
	filesCryptCheck(): Promise<FilesEncryptionCheck>;
	/** POST /admin/storage/encryption/key (confirm): makes the key, or gives the same one again. */
	filesCryptKey(): Promise<RecoveryKeyFile>;
	/** POST /admin/storage/encryption/start (confirm) */
	filesCryptStart(request: FilesEncryptionStart): Promise<{ encryption: FilesEncryption }>;
	/** POST /admin/storage/encryption/disable (confirm), body `{ confirm: true }` */
	filesCryptDisable(): Promise<{ encryption: FilesEncryption }>;
	/** POST /admin/storage/encryption/pause */
	filesCryptPause(): Promise<{ encryption: FilesEncryption }>;
	/** POST /admin/storage/encryption/resume */
	filesCryptResume(): Promise<{ encryption: FilesEncryption }>;
	/** POST /admin/storage/encryption/retry */
	filesCryptRetry(): Promise<{ encryption: FilesEncryption }>;
	/** POST /admin/storage/encryption/approve (confirm): the number of problems seen. */
	filesCryptApprove(problems: number): Promise<{ encryption: FilesEncryption }>;
	/** GET /admin/storage/encryption/problems?after= (100 per page) */
	filesCryptProblems(cursor?: string): Promise<{ problems: FilesCryptProblem[]; next: string }>;
}

/** One sweep of the stored objects nothing names (once a day). */
export interface OrphanSweep {
	/** Unix seconds. */
	at: number;
	seen: number;
	deleted: number;
	kept: number;
	/** Why nothing (more) was deleted, when the sweep stopped early. */
	held?: string;
}

/**
 * PUT /admin/storage/s3/keys (admins; the page's "Enregistrer"). Both keys
 * together. 422 `fields` `accessKey`, `secretKey`; 409 `vault_locked`,
 * `backend_locked`.
 */
export interface S3KeysRequest {
	accessKey: string;
	secretKey: string;
}

/**
 * The keys are tested with the saved settings first, and saved (the storage
 * then serves without a restart) only when no finding is a problem.
 */
export interface S3KeysResponse {
	saved: boolean;
	findings: CheckFinding[];
	storage: AdminStorage;
}

/**
 * POST /admin/storage/vault/reset (admins). Erases every secret listed in
 * `vault.secrets`; `fingerprint` is `vault.fingerprint` from the same page
 * (409 `vault_changed` when the store changed since). 409
 * `vault_not_locked` when the store is open and empty. Answers 200
 * `AdminStorage`; with S3 the state becomes `keys_missing` until the keys
 * are entered again. The server keeps the 3 latest database copies taken
 * before a reset.
 */
export interface VaultResetRequest {
	confirm: true;
	fingerprint: string;
	/** 1.12.0: required while files are encrypted (409 `files_encrypted` without it). */
	recoveryKey?: string;
}

/**
 * The 422 answer of POST /setup when S3 is chosen and its test found a
 * problem: the error body of code `storage_test_failed`, plus the lines of
 * the test. Nothing is created.
 */
export interface SetupStorageTestFailed {
	code: 'storage_test_failed';
	findings: CheckFinding[];
}

export type Audience = 'personal' | 'team';

/** managed: Orrby stores the files; mounted: existing folders; both: the two. */
export type StorageMode = 'managed' | 'mounted' | 'both';

export type StorageBackend = 'local' | 's3';

export interface MountChoice {
	path: string;
	readOnly: boolean;
}

/**
 * POST /setup. Needs the setup code. Answers 201 `{ user }`, logs the admin
 * in (cookie), and answers 409 `setup_done` if setup already ran. `storage.s3` is required
 * when `mode` is managed or both and `backend` is `s3`; `storage.mounts` is
 * required (at least one) when `mode` is mounted or both, and must be empty
 * for managed. For `mounted` the `backend` is ignored.
 */
export interface SetupRequest {
	admin: { username: string; password: string };
	audience: Audience;
	storage: {
		mode: StorageMode;
		backend: StorageBackend;
		s3?: S3Config;
		mounts: MountChoice[];
		/** 1.12.0: S3 only; makes the files key and leaves the state off (422 `fields.encrypt` with local). */
		encrypt?: boolean;
	};
}

/** POST /auth/login. `remember` keeps the session for 30 days instead of the browser session. */
export interface LoginRequest {
	username: string;
	password: string;
	remember: boolean;
}

/**
 * POST /auth/login for an account with two-step sign-in: the right password
 * gives a one-use token for POST /auth/login/2fa (5 minutes, 5 wrong codes),
 * no session.
 */
export interface LoginChallenge {
	twoFactor: { token: string; expiresIn: number };
}

export type LoginResponse = UserResponse | LoginChallenge;

/**
 * POST /auth/login/2fa: the token and a 6-digit code from the app, or a
 * recovery code. Answers `{ user }` with the session cookie. 403
 * `invalid_code` (`attemptsLeft`), 401 `challenge_expired` (password again),
 * 429 `rate_limited`, 503 `code_unavailable` (only recovery codes work).
 */
export interface LoginCodeRequest {
	token: string;
	code: string;
}

/** GET /auth/2fa: the account's two-step sign-in. `available` is false for directory accounts. */
export interface TwoFactorStatus {
	enabled: boolean;
	available: boolean;
	enabledAt?: string;
	recoveryCodesLeft?: number;
}

/**
 * POST /auth/2fa/setup (password): a new secret, shown this once, as text,
 * as an otpauth:// link and as a QR code (an SVG data URI). 403
 * `wrong_password`, 409 `already_enabled`, 503 `vault_locked`.
 */
export interface TwoFactorSetup {
	secret: string;
	uri: string;
	qr: string;
}

/**
 * POST /auth/2fa/enable (the first code) and /auth/2fa/recovery-codes
 * (`{ password, code }`: a code from the app or a recovery code, like
 * disabling): 10 codes, shown this once.
 */
export interface RecoveryCodesResponse {
	recoveryCodes: string[];
}

/** POST /admin/users. Answers 201 `{ user }`. 422 `fields`: `username` (incl. `taken`), `password`. */
export interface CreateUserRequest {
	username: string;
	password: string;
	isAdmin: boolean;
}

/**
 * PATCH /admin/users/{id}. Every field is optional. 409 `self_action` for
 * your own id with `disabled: true` or `isAdmin: false`; 409 `last_admin` if
 * that would leave no active administrator. `password` resets the password
 * (422 `password` if it breaks the rules); the reset ends every session of
 * the target. 403 `forbidden` for `password` on your own id: your own goes
 * through POST /account/password, with the current one (owner's decision,
 * 2026-11-25).
 * v0.6: the reset and `disabled: true` also revoke every API token of the
 * account (#275 and #276, see "password rules").
 */
export interface UpdateUserRequest {
	disabled?: boolean;
	isAdmin?: boolean;
	password?: string;
	/** `false` removes the account's two-step sign-in and ends its sessions; 409 `self_two_factor` for your own. */
	twoFactor?: false;
	/**
	 * v0.5: the person's own setting of "Create links": `default` removes it
	 * (their groups, then the server's default decide), `allowed` and
	 * `forbidden` set it. Allowed for any account, an administrator's and your
	 * own included (an administrator may always create links whatever it says).
	 * 422 `fields.linkPermission` `invalid` for another value. Saved with the
	 * rest of the page (Save button). Losing the permission stops the person's
	 * links, getting it back brings back those still valid (see `ShareLink`).
	 */
	linkPermission?: LinkPermissionSetting;
	/** v0.6 (#274): the person's own quota settings (`QuotaSettings` field rules, `quota.<field>`). */
	quota?: QuotaSettings;
	/** v0.6 (#272): the whole list of the person's local groups (422 `fields.groupIds` `invalid` for one that does not exist). */
	groupIds?: number[];
}

export interface UserResponse {
	user: User;
}

/**
 * GET /auth/me (401 without a session): the user and the addons the admin
 * added, so the web app knows which menus, screens and actions to show
 * (web/src/lib/addons/registry.ts). Login and setup answer UserResponse
 * only: the app reads GET /auth/me right after.
 */
export interface MeResponse extends UserResponse {
	addons: AddedAddon[];
	/**
	 * v0.5: the caller may create share and drop links (the effective
	 * permission "Create links", `user.linkPermission.effective`, repeated
	 * here so that the interface needs one field). When false the interface
	 * hides "Share"; POST /links answers 403 `link_not_allowed` all the same.
	 */
	canCreateLinks: boolean;
	/** 1.3: exports are on (`AdminSettings.personalExport`); the "Export" buttons hide when false. Optional: a server before 1.3 does not send it. */
	canExport?: boolean;
	/**
	 * 1.8: Orrby's address in effect (`AdminSettings.baseUrl`), "" without one.
	 * The screens show it in the CalDAV and WebDAV addresses, and a banner says
	 * so when the page is open at another one. Optional: a server before 1.8
	 * does not send it.
	 */
	baseUrl?: string;
	/** #329: how this session confirms a sensitive action, and until when its last confirmation holds. */
	confirm: ConfirmState;
	/**
	 * 1.2: a newer release is out. Only for administrators, and only when the
	 * check is on and the running build is an older release; absent
	 * otherwise. Decided by the server at each read, so it goes by itself
	 * once Orrby runs the new version.
	 */
	update?: MeUpdate;
}

/** GET /auth/me `update`: the running version and the newer release, "X.Y.Z". */
export interface MeUpdate {
	current: string;
	latest: string;
}

export interface UsersResponse {
	users: User[];
}

/* ---- Files ----
 *
 * Every file and folder lives in a space: the caller's personal space ("My
 * files"), and later shared and mounted spaces. Nodes are addressed by id,
 * never by path. A space or node the caller may not see answers 404
 * `not_found`, exactly like one that does not exist; one they can see but not
 * change answers 403 `forbidden`.
 *
 * Access: a node whose own level is below `read` (a drop box) is unknown to
 * the caller: every route that addresses it by id answers 404, its listing
 * included. Listing a space root with `drop` only answers 403 (the space is
 * visible). Renaming, moving or trashing a node needs `write` in its folder
 * and on the node itself; moving or trashing a folder also needs `write` on
 * everything inside it (403 otherwise), since an entry below can cut
 * inheritance. A read-only space answers 403 to every change. In a mounted
 * space that does not show hidden files, a name starting with "." is 422
 * `name: hidden` (folders, renames, uploads).
 *
 * Mounted spaces (phase 3bis) use the same routes and ids. What differs:
 * no versions and no time machine; the trash is a hidden .trash folder of
 * the mount, still listed by GET /trash; renames and moves made on the
 * server keep the item's id when its file identity is found again; a
 * listing may show an item the disk lost a moment ago (404 on open, the
 * folder is then scanned again); `space_offline` and `mount_read_only_fs`
 * as above.
 *
 * Trash: DELETE /nodes/{id} moves a node, and everything inside a folder, to
 * the trash. Trashed files still count in `usedBytes` until the trash is
 * emptied. Restoring a folder brings back exactly what was trashed with it,
 * not what was trashed on its own before. Each trash item is judged on its
 * own, through the folders it was in: the caller sees it, and may restore it
 * or delete it for good, when they would see it there and have `write` on it
 * and on everything inside it. Emptying the trash deletes those items only.
 * Items trashed more than 30 days ago are deleted for good.
 *
 * Depth: folders go 64 levels deep at most (a folder at the space root is 1
 * deep). Creating, moving or restoring a folder deeper answers 422
 * `parentId: invalid`; what is trashed inside a moved folder counts.
 *
 * Names: the rules are in files/names.ts (validateName), shared with the
 * server. A 422 says which field is wrong: `name` (`required`, `too_long`,
 * `invalid`, `taken`) or `parentId` (`invalid`: not a live folder of the same
 * space, the node itself or one of its subfolders, or too deep). Names are
 * unique per folder, so a name used by a sibling hidden from the caller still
 * answers `name: taken`: a known limit, which tells them that a hidden item
 * has that name.
 */

/** The caller's rights: `drop` can only upload, `read` lists and downloads, `write` also changes. */
export type AccessLevel = 'drop' | 'read' | 'write' | 'full';

/** personal: one person's own files; shared: a managed space for several people; mounted: a folder on the server. */
export type SpaceKind = 'personal' | 'shared' | 'mounted';

export interface Space {
	id: number;
	kind: SpaceKind;
	/** A personal space is named after its owner; the UI shows "My files". */
	name: string;
	readOnly: boolean;
	/**
	 * The caller's level at the space root, `read` at most in a read-only space.
	 * `none` (#321): the root is closed to them, and the space is listed
	 * because a folder below it is open to them. Its root then lists only the
	 * folders on the way to theirs, and nothing can be changed there.
	 */
	access: EntryLevel;
	/**
	 * Bytes of the files in the space, trash included, when the caller reaches
	 * the whole space (the owner, an admin, or nothing narrows their access).
	 * Otherwise the bytes of what they reach, trash left out; null when that
	 * total is not ready or not whole: show no figure.
	 */
	usedBytes: number | null;
	/**
	 * A personal space: its owner's quota (null for none). From v0.6 a team
	 * space (`shared`): its own (null for none). Mounted spaces: null.
	 */
	quotaBytes: number | null;
	/** v0.6 (#274): where the space stands against that quota (personal and team spaces). */
	quotaState?: QuotaState;
	/**
	 * v0.6 (#298): the bytes that quota counts now (the whole space, trash
	 * included), the same for everyone who opens it, whatever part of it they
	 * reach. What `quotaState` is read from, so a banner can say "X of Y".
	 */
	quotaUsedBytes?: number;
	/**
	 * The version history records this space: "Replace" at upload keeps the
	 * file and makes a new version. What the server decides on, so the
	 * dialog reads it here.
	 */
	history: boolean;
	/** Mounted spaces only. */
	scan?: SpaceScan;
}

/** GET /spaces: the spaces the caller can open, the personal one first. */
export interface SpacesResponse {
	spaces: Space[];
}

export interface FileNode {
	id: string;
	spaceId: number;
	/** The folder it is in; null at the space root. */
	parentId: string | null;
	name: string;
	isDir: boolean;
	/** Bytes; 0 for a folder. */
	size: number;
	/**
	 * The media type ("image/jpeg"), read from the content (the first bytes),
	 * never from the name alone: an HTML page named photo.png is "text/html".
	 * "" for a folder. In a mounted space, guessed from the extension until
	 * the preview worker has read the file.
	 */
	mime: string;
	/**
	 * Phase 4 (previews): whether a thumbnail exists. `none` for a folder or a
	 * type that has none, `pending` while it is made, `failed` when it could not
	 * be (the viewer still opens the file). Only `ready` can be fetched.
	 */
	thumbnail: ThumbnailState;
	createdAt: string;
	modifiedAt: string;
	/**
	 * Folders only: the number of live items directly inside that the caller
	 * would see in its listing (0 below `read` on it). In the trash: the number
	 * of items trashed with the folder directly inside it.
	 */
	childCount?: number;
	/**
	 * v0.2: the caller starred it (GET /favorites). The server sends it on
	 * every node; optional here so that nodes built before v0.2 stay valid.
	 * Absent means false.
	 */
	favorite?: boolean;
	/**
	 * v0.2: an addon object the caller owns and can see is linked to it (the
	 * badge on rows). Links made by others never set it, and nothing tells
	 * how many there are. Sent on every node; absent means false.
	 */
	linkedByMe?: boolean;
	/**
	 * v0.5 (#245, #246): a share or drop link the caller created points to it
	 * and still works (the `flag_shared` mark). Links made by others never set
	 * it. Sent on every node; absent means false.
	 */
	shared?: boolean;
}

/**
 * Phase 4 (previews, issues #38 to #41).
 *
 * - none: not an image, no thumbnail is ever made;
 * - pending: queued, or waiting for the storage to come back;
 * - ready: GET /nodes/{id}/thumbnail answers;
 * - failed: an image that could not be read (damaged, too large, or a
 *   format not read yet: HEIC, AVIF, SVG...).
 *
 * A file whose content changes goes back to 'pending'.
 */
export type ThumbnailState = 'none' | 'pending' | 'ready' | 'failed';

/** The sizes of GET /nodes/{id}/thumbnail?size=, the longest side in pixels. */
export type ThumbnailSize = 256 | 1024;

/**
 * GET /nodes/{id}/thumbnail?size=256|1024 (256 when absent): the image,
 * image/jpeg, or image/png when the original has transparency. size=1024 of
 * an image of 256 pixels or less answers its 256 one. Cache-Control
 * `private, max-age=60` with an ETag (304 on If-None-Match); the ETag
 * changes with the content. 404 `not_found` without the right to read the
 * file (or for a folder); 404 `thumbnail_unavailable` when the state is not
 * 'ready' (a file that changed is 'pending' again, and its old thumbnail is
 * not served); 422 `validation` (`size`) for another size. The thumbnails of
 * a mounted space are kept by Orrby: they are still served while its folder
 * is offline, to those with the right to read the file.
 */
export const thumbnailPath = (id: string, size: ThumbnailSize = 256) =>
	`/api/v1/nodes/${encodeURIComponent(id)}/thumbnail?size=${size}`;

/**
 * GET /nodes/{id}/content: the file for the viewer, with Range (pdf.js,
 * text read by parts). Always `X-Content-Type-Options: nosniff` and
 * `Content-Security-Policy: sandbox; default-src 'none'`. Inline only for
 * the types of VIEWER_INLINE_TYPES, as themselves, and for any text (code,
 * Markdown, JSON, HTML and SVG included) as `text/plain; charset=utf-8`:
 * never as a document. Everything else: `attachment`, as the download.
 * `Cache-Control: private, no-cache`, as GET /nodes/{id}/download: the URL
 * stays the same when the file changes.
 * 404 `not_found` for a folder or without the right to read the file.
 *
 * `?as=svg` (the only value): for an SVG shown as a picture. The route
 * accepts it only when the detected type is SVG, and then answers the file as
 * `image/svg+xml` (inline) with `Content-Security-Policy: sandbox;
 * default-src 'none'` and `X-Content-Type-Options: nosniff`, so a script in
 * it cannot run, even in a tab of its own. Any other type, or any other value
 * of `as`: 422 `validation` (`as`).
 */
export const contentPath = (id: string, as?: ContentAs) =>
	`/api/v1/nodes/${encodeURIComponent(id)}/content${as ? `?as=${as}` : ''}`;

/** The one value of GET /nodes/{id}/content?as=: the file as an SVG picture. */
export type ContentAs = 'svg';

/** The types GET /nodes/{id}/content answers inline as themselves. */
export const VIEWER_INLINE_TYPES = [
	'image/png',
	'image/jpeg',
	'image/gif',
	'image/webp',
	'image/avif',
	'application/pdf'
] as const;

/** One folder of a breadcrumb. */
export interface PathItem {
	id: string;
	name: string;
	/**
	 * #321: a passage, a closed folder on the way down from a space root
	 * closed to the caller to a folder open to them. Nothing goes into it:
	 * it is never a target of a move or a drop. Absent means false.
	 */
	passage?: boolean;
}

/**
 * GET /spaces/{id}/children (the space root) and GET /nodes/{id}/children (a
 * folder; 404 for a file or a trashed folder). Children come folders first,
 * then by name; the UI sorts them again as the person chose.
 */
/**
 * #321: a passage, a closed folder on the way down from a space root closed
 * to the caller to a folder open to them, as a listing shows it (a child, or
 * the folder of its own listing). It tells its id, its name and that it is a
 * folder, nothing more than its name in the path of a folder below it
 * already told: no dates, no `childCount`, no marks (`favorite`,
 * `linkedByMe` and `shared` are false). `size` is 0, `mime` "" and
 * `thumbnail` none, as for every folder.
 */
export type PassageNode = Omit<FileNode, 'createdAt' | 'modifiedAt' | 'childCount'> & {
	passage: true;
	isDir: true;
	createdAt?: undefined;
	modifiedAt?: undefined;
	childCount?: undefined;
};

export interface ChildrenResponse {
	space: Space;
	/** The folder listed; null at the space root. */
	/** A passage (#321) when `access` is `none`. */
	folder: FileNode | PassageNode | null;
	/** The folders from the space root down to `folder` included; [] at the root. */
	path: PathItem[];
	/**
	 * The caller's level in this folder. `none` (#321) at the root of a space
	 * whose root is closed to them, and in a folder on the way down from it to
	 * one open to them (a passage): `children` then holds only the folders
	 * that lead to theirs (never a file), and nothing can be changed or sent
	 * there (the server answers 404, as to any folder they cannot open).
	 */
	access: EntryLevel;
	/** The root and a passage (#321) list passages and the folders open to the caller. */
	children: (FileNode | PassageNode)[];
}

/** GET /nodes/{id}: one live node and the folders it is in, from the space root down. */
export interface NodeResponse {
	node: FileNode;
	path: PathItem[];
}

/**
 * POST /nodes: creates a folder; 201 `{ node }`. A name already used in the
 * folder answers 422 `name: taken`, unless `onConflict` is `rename`, which
 * takes the first free "name (2)", "name (3)"... (used for folder uploads).
 */
export interface CreateFolderRequest {
	spaceId: number;
	parentId: string | null;
	name: string;
	onConflict?: 'error' | 'rename';
}

/**
 * PATCH /nodes/{id}: renames and/or moves within the same space; 200
 * `{ node }`. `parentId: null` moves to the space root; leaving a field out
 * keeps it.
 */
export interface UpdateNodeRequest {
	name?: string;
	parentId?: string | null;
	/**
	 * 1.8, a move only (a new `parentId`): what to do when the name is taken
	 * there. Absent or `error`: 422 `validation` `name: taken`, with the item
	 * there in `conflict`. `replace` puts that item in the trash (a folder
	 * with everything in it) and moves, in one step; `keep_both` moves under
	 * the next free name, "name (2).ext". On a request that does not move:
	 * 422 `onConflict: invalid`.
	 */
	onConflict?: 'error' | 'replace' | 'keep_both';
	/**
	 * 1.8, with `onConflict: replace` only (else 422 `replaceId: invalid`):
	 * the `id` of the `conflict` the refusal named. When another item holds
	 * the name now: 409 `conflict_changed` with that item in `conflict`, and
	 * nothing moves. Absent: whatever holds the name goes to the trash.
	 */
	replaceId?: string;
}

/** The item that already holds a name a move asked for (`ApiErrorBody`). `size` is 0 for a folder. */
export interface MoveConflict {
	id: string;
	name: string;
	isDir: boolean;
	size: number;
}

/**
 * 1.8, POST /nodes/copy (#98): copies the nodes `ids` (1 to 80, no duplicate)
 * with everything under them into the folder `parentId` of `spaceId`
 * (`null`: the space root). `onConflict` answers a name taken in the target,
 * by id of the source: `replace` puts the item there in the trash, `keep_both`
 * takes the next free "name (2)"; a source left out of it is skipped by the
 * caller (its id is not sent). A copy made in the folder of its source never
 * asks: it is "name (2)".
 */
export type CopyChoice = 'replace' | 'keep_both';

export interface CopyRequest {
	ids: string[];
	spaceId: number;
	parentId: string | null;
	onConflict?: Record<string, CopyChoice>;
}

/** 201 `{ nodes }`: a small copy, done. 202 `{ task }`: a large one, followed in Activity (`files.copy`). */
export type CopyResponse = { nodes: FileNode[] } | { task: Task };

/** A source whose name is taken in the target (`ApiErrorBody.conflicts`); a hidden item there has a name only. */
export interface CopyConflict {
	sourceId: string;
	conflict: MoveConflict | { name: string };
}

/** The `result` of a `files.copy` task. */
export interface CopyReport {
	copied: number;
	bytes: number;
	items: { id: string; name: string }[];
	skipped: { name: string; reason: string }[];
	more: number;
	/** The space copied to: a copy to its root has no `output`, "Show" leads there. */
	spaceId?: number;
	/** How many files the copy was to make (1.8: a copy cut keeps `copied` of them). */
	planned?: number;
	/**
	 * A copy cancelled or failed keeps what it made (#98): the names of the
	 * top-level items kept in the target folder (`output`), as they are named now.
	 */
	kept?: string[];
	/** True when the person may not list the target (a drop folder): the report names nothing made there. */
	blind?: boolean;
	/**
	 * From the queue on, the words of the title in Activity: how many top-level items, the
	 * target folder's name (absent for a space root: `spaceId` names it), and the only item's
	 * name (absent for several, and when `blind`).
	 */
	count?: number;
	target?: string;
	source?: string;
}

export interface NodeBody {
	node: FileNode;
}

/** POST /nodes/{id}/restore: the restored node. */
export interface RestoreNodeBody extends NodeBody {
	/**
	 * How many files of a restored folder stayed in the trash, their type refused in the
	 * space now (absent for none). A single file of a refused type is refused whole:
	 * 415 `file_type_blocked`, as is a folder of a mounted space holding one.
	 */
	keptInTrash?: number;
}

/**
 * A top-level item of the trash: trashed by itself, not inside a trashed
 * folder, and the caller's (see "Trash" above).
 */
export interface TrashItem extends FileNode {
	deletedAt: string;
	spaceName: string;
	spaceKind: SpaceKind;
	/** The folders it was in, from the space root down; [] at the root. */
	path: PathItem[];
}

/** GET /trash: the caller's trash across their spaces, newest first. */
export interface TrashResponse {
	items: TrashItem[];
}

/**
 * Phase 5 (home). The layers of the "Space" block, bottom to top. A file's
 * category comes from its `mime` (read from the content): image/*, video/*,
 * audio/*, documents (text/*, PDF, office and OpenDocument files, JSON,
 * YAML...), archives (zip, tar, gzip, 7z, rar...), and `other` for the rest
 * and an unknown type. `trash` holds every trashed file whatever its type:
 * the trash counts in the quota (decision of 15/11/2026).
 */
export type FileCategory = 'image' | 'video' | 'audio' | 'document' | 'archive' | 'other' | 'trash';

export const FILE_CATEGORIES: readonly FileCategory[] = [
	'image',
	'video',
	'audio',
	'document',
	'archive',
	'other',
	'trash'
];

/** The bytes and files of one category. */
export interface CategoryUsage {
	category: FileCategory;
	bytes: number;
	files: number;
}

/**
 * The caller's personal space, the one their quota counts: every category,
 * in FILE_CATEGORIES order (zeros included). `usedBytes` is their sum, the
 * trash included; `quotaBytes` null: no quota.
 */
export interface HomeUsage {
	categories: CategoryUsage[];
	usedBytes: number;
	/** From v0.6 the effective limit (`effectiveQuota.limitBytes`), no longer only the person's own. */
	quotaBytes: number | null;
	/** v0.6 (#274): the quota that applies to the caller, with its source (see "Teams: quotas"). */
	effectiveQuota?: EffectiveQuota;
}

/**
 * The disk the managed files are kept on, rounded so that nobody follows
 * what the others store: `totalBytes` to the nearest GiB, `freeBytes` down
 * to a GiB (0 under 1 GiB free). It is `HomeResponse.disk`'s value, which is
 * null in three cases: S3, a disk that cannot be read, and an account that
 * has a quota (see `HomeResponse`).
 */
export interface HomeDisk {
	totalBytes: number;
	freeBytes: number;
}

/**
 * The instance settings an admin can change in Administration > Storage.
 * Kept in the `settings` table; a key never written is off.
 *
 * `homeDiskForQuotaUsers` (key `home_disk_for_quota_users`, "true"/"false",
 * off by default): show the server's free space on the home page to accounts
 * that have a quota (see `HomeResponse.disk`).
 */
export interface AdminSettings {
	homeDiskForQuotaUsers: boolean;
	/**
	 * v0.5, key `link_creation_default`: the server's default of the
	 * permission "Create links" (`LinkCreationDefault`), for a person whose
	 * own setting is `default` and none of whose groups decides. The setup
	 * fixes it from its audience, `personal` ("For me and my family") gives
	 * `everyone`, `team` gives `allowed_only`; a key never written reads the
	 * same way from `settings.audience`, so an installation that moves to 0.5
	 * keeps `everyone` when its audience is `personal`. 422 `invalid` for
	 * another value. Optional like `User.twoFactor`: the server always sends it
	 * from v0.5, and the pages built before it do not have to name it.
	 */
	linkCreation?: LinkCreationDefault;
	/**
	 * 1.2, key `update_check`: the daily check for a new version
	 * (`AdminUpdates`), on by default. Turned back on, the server asks at
	 * once (`AdminUpdates.checking`). Optional: a server before 1.2 does not
	 * send it.
	 */
	updateCheck?: boolean;
	/**
	 * 1.3, key `personal_export`: each person may export their own data (the
	 * exports of Notes, Calendar and Reminders, and the archive of My account).
	 * Optional: a server before 1.3 does not send it. `MeResponse.canExport` says it
	 * to the screens.
	 */
	personalExport?: boolean;
	/**
	 * 1.8, Orrby's address in effect: `ORRBY_BASE_URL` when it is set, else the
	 * one saved here (`baseUrlSaved`), else "". Always sent by a 1.8 server (the
	 * three address fields are optional here like the fields of 1.2 and 1.3, so
	 * that a screen that builds settings does not have to name them). Changed
	 * with PUT /admin/base-url, never with PATCH /admin/settings.
	 */
	baseUrl?: string;
	/** 1.8, key `base_url`: the address saved in Administration > Security, "" when none. Kept while `baseUrlFromEnv`, without effect. */
	baseUrlSaved?: string;
	/** 1.8: `ORRBY_BASE_URL` is set on the server: it wins, and PUT /admin/base-url answers 409 `base_url_from_env`. */
	baseUrlFromEnv?: boolean;
	/**
	 * 1.15 (#168), key `server_time_zone`: the server's time zone, the one its
	 * logs and the automatic backup (`BackupSchedule.time`, "HH:MM") follow.
	 * Calendar and Reminders never read it: they keep the browser's
	 * zone. `'machine'` follows the machine (`timeZoneMachine`), else a name of
	 * `timeZones`. Priority: this setting, then `TZ`, then `/etc/localtime`,
	 * then UTC.
	 *
	 * The only one of the three time zone fields that PATCH changes: another
	 * value (`""`, `"Local"`, a path, a name not in `timeZones`, not a string)
	 * is 422 `validation` with `fields.timeZone = "invalid"`. Applied at once,
	 * without a restart, and recorded in the audit log like the other
	 * settings; the log lines already written keep their offset. The schedule
	 * keeps its "HH:MM" in the new zone: a backup set at 02:00 stays at 02:00
	 * there (owner's decision, 2026-12-27).
	 *
	 * A new installation writes `'machine'`. A server installed before 1.15
	 * writes, at its first start in 1.15, the zone it ran in: the name `TZ`
	 * gave, else `'UTC'` when the machine was at UTC all year (Docker without
	 * the mount of `/etc/localtime`), else `'machine'`; so it keeps the time it
	 * had until an administrator picks another zone here (owner's decision,
	 * 2026-12-27). A stored name the server no longer accepts runs as, and
	 * reads here as, `'machine'`, with a warning in the logs. Optional: a
	 * server before 1.15 does not send it.
	 */
	timeZone?: 'machine' | string;
	/**
	 * 1.15, read-only (PATCH: 422 `validation`, `fields.timeZoneChosen =
	 * "invalid"`): an administrator has chosen the zone in Orrby, by changing
	 * it or by keeping the one in effect (key `server_time_zone_chosen`, written
	 * by every PATCH of `timeZone` that succeeds, even with the same value).
	 * The notice "the server is at another time than your browser" goes away
	 * then. Neither a start, nor the setup, nor the safety net writes it, so a
	 * server updated from 1.14.0 and a new installation both read `false` until
	 * someone chooses. Optional: a server before 1.15 does not send it.
	 */
	timeZoneChosen?: boolean;
	/** 1.15, read-only (PATCH: 422 `validation`, `fields.timeZoneMachine = "invalid"`): the machine's zone, the one `'machine'` gives. */
	timeZoneMachine?: ServerZoneMachine;
	/**
	 * 1.15, read-only (PATCH: 422 `validation`, `fields.timeZones = "invalid"`):
	 * the IANA names `timeZone` accepts besides `'machine'`, sorted, `UTC`
	 * included (some 440 names, about 7 KB, sent only on this endpoint). They
	 * come from the server's own database, not from the browser's
	 * (`Intl.supportedValuesOf` has other names).
	 */
	timeZones?: string[];
}

/**
 * 1.15 (#168), `AdminSettings.timeZoneMachine`: the machine's zone, as Go
 * reads it when Orrby starts: `TZ` when it is set (empty, or a name Go cannot
 * load, is UTC); else `/etc/localtime`; else UTC. Read once, at the first
 * request, then kept until Orrby restarts.
 */
export interface ServerZoneMachine {
	/**
	 * The IANA name, one of `AdminSettings.timeZones`; null when not known:
	 * several zones of the list match (`candidates`), or none.
	 */
	name: string | null;
	/** `name` when known, else the abbreviation and the offset now, e.g. "CET (UTC+01:00)". */
	label: string;
	source: ServerZoneSource;
	/**
	 * When `name` is null: the zones of `AdminSettings.timeZones` whose
	 * changes of time from 1970 to 2037 are the machine's, sorted (a screen may
	 * show the browser's zone when it is one of them); `[]` otherwise.
	 */
	candidates: string[];
}

/**
 * Where the machine's zone comes from (`ServerZoneMachine.source`): `tz` the
 * variable TZ; `link` `/etc/localtime` is a link that names the zone (a binary
 * on most systems); `localtime` `/etc/localtime` is a file (mounted by the
 * Compose file), compared with the list; `none` neither (Docker without the
 * mount): UTC.
 */
export type ServerZoneSource = 'tz' | 'link' | 'localtime' | 'none';

/**
 * PUT /admin/base-url (administrators; recent confirmation): the body, `""`
 * clears the saved address. 200 with `BaseUrlResponse`. 422 `validation` with
 * `fields.baseUrl = "invalid"` (not http or https, no host, a user, a path
 * other than "/", a query or a fragment); 409 `base_url_from_env`.
 */
export interface BaseUrlUpdate {
	baseUrl: string;
}

/** The answer of PUT /admin/base-url: the address fields of `AdminSettings`. */
export type BaseUrlResponse = Required<
	Pick<AdminSettings, 'baseUrl' | 'baseUrlSaved' | 'baseUrlFromEnv'>
>;

/**
 * PATCH /admin/settings: a partial `AdminSettings`, absent fields keep their
 * value. The address fields, `timeZoneChosen`, `timeZoneMachine` and `timeZones` are read-only
 * here (a 422 `invalid`). Answers 200 with the full `AdminSettings`. 422 `validation` with
 * `fields` naming each unknown field (`invalid`) or field of the wrong type
 * (`invalid`); an empty object is valid and changes nothing. Changing
 * `linkCreation` takes effect at the next request of every link, like any
 * change of the permission (see `LinkPermission`).
 */
export type UpdateAdminSettingsRequest = Partial<
	Omit<
		AdminSettings,
		| 'baseUrl'
		| 'baseUrlSaved'
		| 'baseUrlFromEnv'
		| 'timeZoneChosen'
		| 'timeZoneMachine'
		| 'timeZones'
	>
>;

/**
 * GET /admin/about (admins; 401, 403): what this running Orrby is, for
 * Administration > About and for the upgrade guide ("note the version you
 * run now"). Read from the process, not from a file.
 *
 * `version` is what the build was told with `-ldflags`: the tag for a
 * release, the commit for an image built from source (`make docker`), "dev"
 * when nothing was set. `dataDir` is ORRBY_DATA_DIR as the process sees it
 * (in Docker: /data). `schemaVersion` is the schema version of the database,
 * the number `db.Migrate` returned at the start (the `schema_version` of the
 * `database ready` log line).
 */
export interface AdminAbout {
	version: string;
	dataDir: string;
	schemaVersion: number;
	/** 1.2: the check for a new version. Optional: a server before 1.2 does not send it. */
	updates?: AdminUpdates;
}

/**
 * The check for a new version (GET /admin/about `updates`). Once a day the
 * server asks GitHub for the latest release, sending nothing else; it never
 * updates itself. The switch is `AdminSettings.updateCheck`.
 *
 * `state`: `off` (the switch is off: nothing is asked, and `latest`,
 * `releaseUrl`, the dates and the error are empty), `pending` (on, no answer
 * yet), `available` (`latest` is newer than `current`), `up_to_date`, or
 * `unreleased_build` (the running build is not a release, `dev` or a commit:
 * `latest` is shown, never compared).
 */
export interface AdminUpdates {
	enabled: boolean;
	/** The switch was just turned back on and its request is not done: read again. */
	checking: boolean;
	state: UpdateState;
	current: string;
	/** "X.Y.Z", or "" before the first answer. */
	latest: string;
	/** The release page of `latest`, built by the server ("" when none). */
	releaseUrl: string;
	/** The last request that succeeded, and the last one (ISO dates). */
	checkedAt: string | null;
	attemptAt: string | null;
	/** The last request failed: why ("" when it succeeded); `errorStatus` for `status`. */
	error: '' | UpdateError;
	errorStatus: number;
	/** How Orrby is installed: `docker` or `podman` (the published image, run by that engine), or `binary`. */
	install: 'docker' | 'podman' | 'binary';
	/** The processor (Go's GOARCH: amd64, arm64), for the archive to download. */
	arch: string;
}

export type UpdateState = 'off' | 'pending' | 'available' | 'up_to_date' | 'unreleased_build';
export type UpdateError =
	'network' | 'timeout' | 'redirect' | 'status' | 'too_large' | 'invalid_response';

/** A team space or mounted folder the caller may open, for the "Team spaces" block. */
export interface HomeSpace {
	id: number;
	name: string;
	kind: 'shared' | 'mounted';
	/** Its files, as `Space.usedBytes` says; null: show no figure. */
	usedBytes: number | null;
}

/**
 * A recent file. `modifiedAt` is the date it is sorted by: the last change
 * in Orrby, or the modification time on the disk in a mounted space.
 */
export interface RecentFile extends FileNode {
	spaceName: string;
	spaceKind: SpaceKind;
	/** The folders it is in, from the space root down; [] at the root. */
	path: PathItem[];
}

/**
 * GET /home?recent=N (0 to 50, default 8; 400 `bad_request` otherwise):
 * what the home page shows, in one call. It needs a session (401) and reads
 * the database only (it answers while the storage is down).
 *
 * `recent`: the newest files the caller could reach by browsing and open:
 * every folder from the space root down to the file's lists for them
 * (`read` at least; a `drop` box or a folder without access is a dead end,
 * whatever lies below it) and `read` at least on the file. Across their
 * spaces, newest first; never a folder, a trashed file, a file of an
 * offline mounted folder, or a name starting with a dot in a mounted folder
 * that hides them. `spaces`: the shared spaces and mounted folders the
 * caller may open, in the sidebar's order. `audience` is the setup's
 * choice: it picks the template of an account that never saved a layout
 * (`HOME_TEMPLATES`; personal: Space, Recent and Favorites; team: Team
 * spaces, My quota, Recent and Favorites; the other blocks hidden).
 *
 * `disk` is null on S3, when the disk cannot be read, and (owner's decision, 16/11/2026)
 * for a non-admin account that has a quota: it sees its quota only, never
 * how much room the server has left ("you have room, raise my quota"). The
 * exception is the admin setting `homeDiskForQuotaUsers` (off by default),
 * which makes `disk` come back for those accounts too. An admin, or an
 * account without a quota, always gets `disk` (when the disk can be read).
 * `disk` is also null when the server's disk takes more than 2 s to answer
 * (a data folder on a network share that hangs).
 *
 * The server keeps each answer 2 s per user. A change of the setting, of
 * the account's quota or of its admin flag shows at once, and so do a star
 * and a layout saved with PUT /home/layout (they drop the account's kept
 * answers, in every browser); a file added, or a change of access (access
 * entries, groups), may show up to 2 s late.
 */
export interface HomeResponse {
	audience: Audience;
	usage: HomeUsage;
	disk: HomeDisk | null;
	spaces: HomeSpace[];
	recent: RecentFile[];
	/**
	 * v0.2 (#133, #138): the caller's layout (`HomeLayout`), the one they
	 * saved with PUT /home/layout, else the audience's template. Every block
	 * the server knows is listed, hidden ones included: a block added after
	 * the layout was saved comes at its template's place. The server always
	 * sends it; optional here so that answers built before v0.2 stay valid.
	 * Absent means `HOME_TEMPLATES[audience]`.
	 */
	layout?: HomeLayout;
}

/* ---- v0.2, first contract wave (#113) ----
 *
 * Addons, search, favorites, recent files, links and archive listings. Each
 * route is registered on the server from this wave on, with its final
 * checks (session, admin, same-origin for changes); until its feature issue
 * lands it answers 501 `not_implemented`. The mock (mock-v02.ts) answers
 * them all.
 */

/**
 * An addon's id: `^[a-z][a-z0-9]{1,23}$` ("notes", "videopreviews"). Its
 * screens live under `/a/<id>` in the app and its API under
 * `/api/v1/addons/<id>/`.
 */
export type AddonId = string;

/**
 * - added: running;
 * - error: added, but it failed to start or stopped after repeated failures
 *   (`lastError` says why); its routes answer 503 `addon_in_error`;
 * - waiting_tools: added, but it needs the Tools service, which is not
 *   running (`docker compose --profile outils up -d`);
 * - removed: removed with its data kept; adding it again brings the data
 *   back. Never in GET /auth/me.
 */
export type AddonState = 'added' | 'error' | 'waiting_tools' | 'removed';

/** One sidebar entry an added addon brings. */
export interface AddonMenuEntry {
	/** Unique within the addon ("notes"). */
	id: string;
	/** The i18n message key of the label ("addon_notes_menu"). */
	labelKey: string;
	/** The page it opens in the app, under `/a/<addon id>` ("/a/notes"). */
	path: string;
	/** A Lucide icon name ("notebook-pen"). */
	icon: string;
}

/** An added addon, in GET /auth/me. */
export interface AddedAddon {
	id: AddonId;
	state: Exclude<AddonState, 'removed'>;
	/** Empty for an addon without a page of its own (video previews). */
	menu: AddonMenuEntry[];
}

/** What an addon costs while added and idle, for its card. */
export interface AddonIdleCost {
	/** Memory it keeps, in bytes. */
	memoryBytes: number;
	/** Background tasks it runs. */
	tasks: number;
}

/** One addon in Administration > Components. */
export interface AdminAddon {
	id: AddonId;
	/** i18n message keys ("addon_notes_name", "addon_notes_description"). */
	nameKey: string;
	descriptionKey: string;
	version: string;
	/**
	 * null: never added, or erased with its data. `removed`: removed with its
	 * data kept. Both are listed under "Available", but the screen tells them
	 * apart: adding a `removed` one brings its data back.
	 */
	state: AddonState | null;
	/** The last failure, in English, for `error`; null otherwise. */
	lastError: string | null;
	idleCost: AddonIdleCost;
	/** It needs the Tools service (ffmpeg). */
	needsTools: boolean;
	/** When it was last added; null when it never was. */
	addedAt: string | null;
	/** 1.7.0: whether it serves people (it has a "Who can use it") or the server. */
	audience: AddonAudience;
	/** 1.7.0: who can use it; null when `audience` is `server`. */
	access: AddonAccess | null;
	/**
	 * 1.13.0: for an added component, the ids of the added components that
	 * need it (removing it puts them in error), by the rule of the removal's
	 * impact; `[]` when none and for a component not added. The server always
	 * sends it (never null); optional here so that a list written before 1.13.0
	 * still reads: read it through `requiredByOf`.
	 */
	requiredBy?: AddonId[];
}

/**
 * 1.7.0 (#78): a component that serves people (Notes, Calendar, Reminders,
 * CalDAV, Video previews, Convert, Devices, History, Network drive) or the
 * server (Directory, Single sign-on, Windows rights import), which has no
 * "Who can use it".
 */
export type AddonAudience = 'people' | 'server';

/** An account named by a rule of who can use a component. */
export interface AddonAccessPerson {
	id: number;
	name: string;
	disabled: boolean;
}

/** A group named by a rule of who can use a component. */
export interface AddonAccessGroup {
	id: number;
	name: string;
	source: GroupSource;
	/** 1.11.0: a directory group's kind of directory. */
	directoryKind?: DirectoryKind;
	/** A directory group absent at the last sync: kept in the rule, without effect while empty. */
	directoryMissingSince?: string;
}

/**
 * Who can use a component that serves people (#78): everyone (the default,
 * and the rule of a component never set), or only the accounts and groups
 * listed. A rule that lists nobody lets nobody in, administrators included.
 */
export interface AddonAccess {
	everyone: boolean;
	/** [] when everyone. */
	users: AddonAccessPerson[];
	/** [] when everyone. */
	groups: AddonAccessGroup[];
	/** The enabled accounts let in. */
	people: number;
}

/**
 * PUT /admin/addons/{id}/access (admins). 404 `addon_not_found` for an id
 * this Orrby does not have; 400 `addon_for_server` for a component that
 * serves the server; 422 `validation` with `fields.everyone` `with_entries`,
 * `fields.entries` `too_many` (more than 200), `fields.users` or
 * `fields.groups` `unknown`. Duplicates are dropped.
 */
export interface AddonAccessRequest {
	everyone: boolean;
	users: number[];
	groups: number[];
}

/** GET and PUT /admin/addons/{id}/access. */
export interface AddonAccessResponse {
	id: AddonId;
	access: AddonAccess;
}

/**
 * GET /admin/addons/{id}/access/preview?everyone=false&user=3&group=2: what
 * a draft rule would do, without saving it. `includesYou`: the
 * administrator who asks would still be let in.
 */
export interface AddonAccessPreview {
	people: number;
	includesYou: boolean;
}

/**
 * GET /admin/users/{id}/addons: the components that serve people and are
 * added (running, in error or waiting for Tools), sorted by id, and whether
 * this account may use each. 404 `not_found` for an unknown account.
 */
export interface UserAddonsResponse {
	addons: { id: AddonId; allowed: boolean }[];
}

/**
 * GET /admin/addons (admins): every addon compiled into this Orrby, added
 * or not, sorted by id. `toolsAvailable`: the Tools service answers, as of
 * its last check, which the server never waits for. `toolsChecking`: a check
 * runs, so `toolsAvailable` may change: ask again in a moment.
 * `toolsAnswered`: a check has ended since Orrby started, so
 * `toolsAvailable` is a real answer, kept while the next check runs: the page
 * shows it then, and says "Checking..." only before the first answer (#160).
 * `toolsUnneeded`: the Tools container answers and no added component needs
 * it (Video previews and Convert removed, or never added): it keeps running
 * for nothing, and the page shows the commands that stop it. Never true
 * without a container (ORRBY_FFMPEG).
 */
export interface AdminAddonsResponse {
	addons: AdminAddon[];
	toolsAvailable: boolean;
	toolsChecking: boolean;
	/** Sent by every server from 1.13.1; absent counts as false (no answer yet). */
	toolsAnswered?: boolean;
	toolsUnneeded: boolean;
}

/** GET and PUT /admin/addons/{id}/settings. */
export interface AddonSettingsResponse {
	id: AddonId;
	settings: Record<string, unknown>;
}

/** One count of the removal dialog ("214 notes"). */
export interface AddonImpactCount {
	/** An i18n message key that takes `{count}` ("addon_notes_impact_notes"). */
	labelKey: string;
	count: number;
}

/**
 * GET /admin/addons/{id}/impact (admins; 404 `addon_not_found`): what an
 * erase would delete, for the removal dialog, whether the addon is added or
 * removed with its data kept (its erase from the removed card); empty counts
 * for one never added. `warnings` are i18n message keys
 * ("addon_notes_warning_shared").
 */
export interface AddonImpact {
	id: AddonId;
	counts: AddonImpactCount[];
	warnings: string[];
}

/**
 * One pending change of the Components page. `data` only with `remove`
 * (`keep` when absent); `confirmName` only with `erase`, and it must equal
 * the id.
 */
export interface AddonChange {
	id: AddonId;
	action: 'add' | 'remove';
	data?: 'keep' | 'erase';
	confirmName?: string;
	/**
	 * The component's state when the change was chosen: 'added' (its card
	 * was added, in error or waiting for Tools) or 'removed' (not added: its
	 * data kept). Required with an erase (400 `bad_request` without it),
	 * optional otherwise. When it is not the state any more (another
	 * administrator or the orrby command added or removed the component
	 * since), the whole request is refused: 409 `addon_changed`, nothing
	 * changed nor copied, so an erase never deletes what was added since.
	 */
	from?: 'added' | 'removed';
	/**
	 * With an erase only (400 `bad_request` elsewhere): the card's `addedAt`
	 * when the erase was chosen, as GET /admin/addons gave it, left out when
	 * it had none (no row: only some data left). With `from`, it tells the
	 * state seen from the same state reached again: when the component's
	 * `addedAt` is not this one any more (another administrator added it,
	 * filled it and removed it again since), the whole request is refused
	 * with 409 `addon_changed`, nothing changed nor copied. Not a date in
	 * RFC 3339: 400 `bad_request`.
	 */
	addedAt?: string;
}

/**
 * POST /admin/addons/apply (admins; the page's "Enregistrer"): applies the
 * changes in order, with a copy of the database first, without restart.
 * Answers 200 with the new AdminAddonsResponse. 400 `bad_request` for an
 * empty list, an id listed twice, or `data` / `confirmName` where they do not
 * belong, an erase without `from`, `addedAt` without an erase; 404
 * `addon_not_found`; 409 `addon_busy` when another change runs; 409
 * `addon_changed` when a `from` is not the component's state any more, or an
 * erase's `addedAt` not its `addedAt`; 409 `addon_unknown_tables` when the
 * database holds tables named like a component to erase that it does not own
 * (another version of it, or made by hand: the server log names them);
 * 422 `addon_confirm_mismatch` when an erase's name is wrong (nothing
 * changed). Adding an added addon or removing one that is not added changes
 * nothing. An erase (`remove` with `data: 'erase'`) applies to an addon
 * added or `removed` (its data kept): the same typed name, the same copy of
 * the database first, and the addon is then as never added (state null); for
 * one with nothing to erase (never added, or erased already), 409
 * `addon_no_data` and nothing changed.
 */
export interface ApplyAddonsRequest {
	changes: AddonChange[];
}

/** A file or folder with the space and folders it is in (search, favorites). */
export interface PlacedNode extends FileNode {
	spaceName: string;
	spaceKind: SpaceKind;
	/** The folders it is in, from the space root down; [] at the root. */
	path: PathItem[];
}

/** One object of an addon found by a search ("Notes" group). */
export interface AddonSearchItem {
	/** The object's id within the addon. */
	id: string;
	title: string;
	/** Short context under the title (a notebook's name), or null. */
	detail: string | null;
	/** The page it opens in the app ("/a/notes/42"). */
	path: string;
}

export interface AddonSearchGroup {
	addon: AddonId;
	items: AddonSearchItem[];
}

/**
 * GET /search?q=&cursor=&limit= (session): files and folders whose name
 * contains `q`, case and accents ignored ("ecole" finds "École"), across the
 * caller's spaces. Only what the caller could reach by browsing: never a
 * trashed item, an item of an offline mounted folder, or a hidden dot name.
 * Exact names first, then names that start with `q`, then the others.
 * `limit` 20 by default, 50 at most (400 `bad_request` otherwise); `q`
 * under 2 characters: 400 `search_query_too_short`.
 *
 * `nextCursor` (files and folders only) is set when there may be more:
 * pass it back as `cursor` with the same `q`. `addons`: one group per added
 * addon that searches, on the first page only, each with its own items
 * (possibly none); an addon that took longer than 500 ms is listed in
 * `unavailable` instead.
 */
export interface SearchResponse {
	folders: PlacedNode[];
	files: PlacedNode[];
	addons: AddonSearchGroup[];
	unavailable: AddonId[];
	nextCursor: string | null;
}

/** A favorite, with when the caller starred it. */
export interface FavoriteItem extends PlacedNode {
	favoritedAt: string;
}

/**
 * GET /favorites (session): the caller's favorites they can still reach,
 * newest star first. One in the trash or out of reach (access removed) is
 * left out without being deleted: it comes back with a restore or the
 * access. One deleted for good is gone.
 *
 * PUT /favorites/{nodeId} stars a node (204, also when it already was);
 * DELETE /favorites/{nodeId} unstars it (204, also when it was not). Both
 * need `read` on the node (404 otherwise, like an unknown id).
 */
/** The state of a task of the queue (#228). */
export type TaskState = 'queued' | 'running' | 'done' | 'failed' | 'cancelled';

/** A file a task works on or made, while the caller may read it and it is not in the trash. */
export interface TaskNode {
	id: string;
	name: string;
	parentId: string | null;
	spaceId: number;
}

/** A task of the queue (GET /tasks): long work such as a conversion, shown in the Activity panel. */
export interface Task {
	id: number;
	/** The registered sort of task, `<addon id>.<name>` ("convert.image"). */
	kind: string;
	state: TaskState;
	/** From 0 to 1. */
	progress: number;
	/** Why it failed, a word the app translates ("too_large"; "failed" when there is none). */
	errorCode: string | null;
	/** Unix milliseconds. */
	createdAt: number;
	startedAt: number | null;
	finishedAt: number | null;
	input: TaskNode | null;
	output: TaskNode | null;
	/** 1.3: what the task reports at its end; for `account.import`, the summary (account/data/types.ts, `ImportReport`). */
	result?: unknown;
}

export interface TasksResponse {
	/** Newest first. */
	tasks: Task[];
	/** Pass it as `since` on the next call. */
	cursor: number;
}

export interface FavoritesResponse {
	favorites: FavoriteItem[];
}

/**
 * GET /recent?cursor=&limit= (session): the caller's recently modified
 * files, with the rules and order of the home page's `recent` (its first
 * items are the same). `limit` 50 by default, 1 to 100 (400 `bad_request`
 * otherwise). `nextCursor` is null on the last page.
 */
export interface RecentResponse {
	items: RecentFile[];
	nextCursor: string | null;
}

/** One addon object linked to a node, that the caller may see. */
export interface LinkedItem {
	/** The object's id within the addon. */
	id: string;
	title: string;
	/** The page it opens in the app ("/a/notes/42"). */
	path: string;
}

export interface LinkGroup {
	addon: AddonId;
	items: LinkedItem[];
}

/**
 * GET /nodes/{id}/links (session; `read` on the node, 404 otherwise): the
 * addon objects linked to the node that the caller may see, one group per
 * added addon that links (possibly empty), in the order of GET /auth/me. A
 * link gives no right: an object the caller cannot see is left out, and
 * nothing tells how many there are or who made them. An addon that took
 * longer than 500 ms is listed in `unavailable` instead of a group.
 */
export interface NodeLinksResponse {
	groups: LinkGroup[];
	unavailable: AddonId[];
}

/** One entry of an archive. */
export interface ArchiveEntry {
	/**
	 * The path inside the archive, "/" between folders, as text: control
	 * characters (U+0000-U+001F, U+007F-U+009F), U+2028, U+2029 and the
	 * invisible format characters Orrby refuses in its own names (Unicode
	 * Cf: bidi controls, U+200B, U+FEFF, the soft hyphen...; not the
	 * joiners U+200C and U+200D) are escaped as a backslash, "u" and
	 * 4 lower-case hexadecimal digits: U+202E becomes the six characters
	 * `\u202e`; one past U+FFFF becomes its two UTF-16 surrogates, each
	 * written so. A literal backslash is not escaped, so a
	 * name that really contains `\u202e` cannot be told from an escaped
	 * character: the text is for display, never parsed. Never used as a path
	 * on the server.
	 */
	name: string;
	/** Bytes once extracted; 0 for a folder. */
	size: number;
	isDir: boolean;
	/** null when the archive does not say. */
	modifiedAt: string | null;
	/** The entry is encrypted (ZIP); it is listed, never read. */
	encrypted: boolean;
}

export type ArchiveFormat = 'zip' | 'tar' | 'tar.gz';

/**
 * GET /nodes/{id}/archive (session; `read` on the file, 404 otherwise;
 * storage needed, 503 `storage_unavailable`): the entries of a ZIP, TAR or
 * TAR.GZ archive, in archive order, without extracting anything. At most
 * 10,000 entries, 4 MiB of names (as this JSON writes them), 2 seconds and 512 MiB read from a TAR
 * (decompressed, for a TAR.GZ): past a limit, or when the rest of the
 * archive is damaged, the entries read so far with `truncated: true`.
 * `encrypted`: at least one entry is. 415 `archive_unsupported`, 413
 * `archive_too_large`, 503 `busy` (Retry-After) when the listings already
 * running (4 at once, 2 per account) keep it waiting past the 2 seconds. A gzip file is a TAR.GZ only
 * when named `.tar.gz` or `.tgz`.
 */
export interface ArchiveListing {
	format: ArchiveFormat;
	entries: ArchiveEntry[];
	truncated: boolean;
	encrypted: boolean;
}

/* ---- v0.2, second contract wave (#133) ----
 *
 * The Storage page (#135, #136, #137) and the customizable home page (#138).
 * Registered on the server with their final checks; 501 `not_implemented`
 * until each issue lands. The mock (mock-v02b.ts) answers them all.
 *
 * Every number of the Storage page counts only what the caller could reach
 * by browsing (the rules of `HomeResponse.recent`: a folder without access
 * or a `drop` box is a dead end, a hidden item is never counted), recursive
 * sizes included, so that a total never betrays a file the caller cannot
 * see. The admin sees no content of another account's personal space.
 *
 * A dead end hides its whole subtree: whatever sits below a hidden folder (a
 * dot name in a mounted space), below a folder the caller has no access to or
 * below a `drop` box is out of every total, category, extension, biggest and
 * old list, duplicate group and folder size, at any depth, even when the item
 * itself looks reachable. So "folders + rootFiles = the live part of
 * totalBytes" always holds, and `GET /storage/folders/{id}` of such a folder
 * or of anything below it is 404 `not_found`.
 */

/** How old a file must be to be listed as old: not modified for 1, 2 or 5 years. */
export type StorageAge = '1y' | '2y' | '5y';

export const STORAGE_AGES: readonly StorageAge[] = ['1y', '2y', '5y'];

/** The files of one extension. */
export interface ExtensionUsage {
	/** Lower case, without the dot ("pdf"); "" for a name without one. */
	extension: string;
	files: number;
	bytes: number;
}

/**
 * A file or folder with what it holds: for a folder, the bytes and the files
 * below it at any depth that the caller can reach (trashed items left out);
 * for a file, its own size and 1.
 */
export interface StorageItem extends FileNode {
	totalBytes: number;
	totalFiles: number;
}

/** The old files of a report. */
export interface OldFiles {
	olderThan: StorageAge;
	files: number;
	bytes: number;
	/** The 50 biggest, biggest first. */
	biggest: PlacedNode[];
}

/**
 * GET /storage/report?space=&olderThan=1y|2y|5y (session; database only):
 * where the room of one space goes. `space` is a space id the caller can
 * open (GET /spaces), their personal space when absent; 404 `not_found` for
 * any other id, 503 `space_offline` for a mounted folder that is offline.
 * `olderThan` is 1y when absent; 400 `bad_request` for anything else.
 *
 * - `categories`: every category in FILE_CATEGORIES order, zeros included.
 *   The `trash` line only counts in the caller's personal space (the quota
 *   counts it); elsewhere it is 0. `totalBytes` and `totalFiles` are the
 *   sums of the lines, trash included.
 * - `extensions`: live files by extension, most bytes first.
 * - `biggestFiles`: the 50 biggest live files, biggest first.
 * - `folders`: the top-level folders with their recursive sizes, biggest
 *   first; `rootFiles` the files directly at the root, so that `folders`
 *   and `rootFiles` add up to the live part of the total.
 * - `old`: the live files not modified for `olderThan`.
 *
 * The server computes the report in one pass and keeps it 60 s per caller
 * and space; a trash action from the Storage page drops it. Past 2 s it
 * answers what it counted so far with `partial: true`. `computedAt` is when
 * it was computed.
 */
export interface StorageReport {
	space: StorageSpace;
	categories: CategoryUsage[];
	totalBytes: number;
	totalFiles: number;
	extensions: ExtensionUsage[];
	biggestFiles: PlacedNode[];
	folders: StorageItem[];
	rootFiles: { files: number; bytes: number };
	old: OldFiles;
	partial: boolean;
	computedAt: string;
}

/** The space a Storage answer is about. */
export interface StorageSpace {
	id: number;
	name: string;
	kind: SpaceKind;
}

/**
 * GET /storage/folders/{id} (session; database only): one folder of the
 * Storage page, to go down into (list and map). `children` are its live
 * folders and files the caller can see, with their recursive sizes, biggest
 * first; a folder the caller cannot go into (a dead end) is not one of them.
 * `path` is the folders from the space root down to it, the folder itself
 * left out, for the breadcrumb. 404 `not_found` for a file, a trashed folder, an unknown id or
 * one the caller cannot read; 503 `space_offline` for an offline mount.
 * Kept and cut at 2 s like the report.
 */
export interface StorageFolderResponse {
	space: StorageSpace;
	folder: StorageItem;
	path: PathItem[];
	children: StorageItem[];
	partial: boolean;
}

/**
 * Files with the same size and the same SHA-256. `copies` are oldest first
 * (the first is likely the original); `wastedBytes` is `size` times the
 * copies past the first. Empty files are never grouped: they waste no room,
 * and the mounted spaces do not hash them.
 */
export interface DuplicateGroup {
	sha256: string;
	size: number;
	wastedBytes: number;
	copies: PlacedNode[];
}

/**
 * GET /storage/duplicates?space=&cursor= (session; database only): the
 * duplicate groups of one space (`space` as in the report), most wasted
 * bytes first, 50 groups a page. Only live files the caller can reach count:
 * a group whose other copies are out of reach is not a group. A file is
 * compared once its hash is known (computed at upload in the managed space,
 * by a background task elsewhere); `hashing` is the number of the space's
 * reachable files still waiting for theirs that another reachable file
 * shares the size of (a file waiting because of a file out of reach is not
 * counted: that would betray it). `wastedBytes` is the total of
 * every group, all pages. `nextCursor` is null on the last page; a bad
 * cursor is 400 `bad_request`.
 *
 * The Storage page never offers to trash every copy of a group in one click.
 */
export interface DuplicatesResponse {
	space: StorageSpace;
	groups: DuplicateGroup[];
	wastedBytes: number;
	hashing: number;
	nextCursor: string | null;
}

/**
 * The blocks of the home page. In v0.2: the "Space" gauge, recent files,
 * favorites, team spaces and the caller's quota. A later version may add
 * more: a client shows only the ids it knows.
 */
export type HomeBlockId = 'space' | 'devices' | 'recent' | 'favorites' | 'teamSpaces' | 'quota';

export const HOME_BLOCKS: readonly HomeBlockId[] = [
	'space',
	'devices',
	'recent',
	'favorites',
	'teamSpaces',
	'quota'
];

/** A home template: the setup's audience picks the default one. */
export type HomeTemplate = Audience;

/** One block of the home page, in display order. */
export interface HomeBlock {
	id: HomeBlockId;
	hidden: boolean;
}

/**
 * The layout of the caller's home page: every block, hidden ones included,
 * in display order, and the template it started from ("Reset to Personal /
 * Team template").
 */
export interface HomeLayout {
	template: HomeTemplate;
	blocks: HomeBlock[];
}

/**
 * The default layout of each template, the server's `homeTemplates`
 * (internal/api/home_layout.go). Personal: Space, Recent, Favorites; Team:
 * Team spaces, My quota, Recent, Favorites; the other blocks follow,
 * hidden). "devices" (v0.5) is drawn, and offered in Customize, only while
 * the Devices component is added; the layout keeps it either way.
 */
export const HOME_TEMPLATES: Readonly<Record<HomeTemplate, readonly HomeBlock[]>> = {
	personal: [
		{ id: 'space', hidden: false },
		{ id: 'devices', hidden: false },
		{ id: 'recent', hidden: false },
		{ id: 'favorites', hidden: false },
		{ id: 'teamSpaces', hidden: true },
		{ id: 'quota', hidden: true }
	],
	team: [
		{ id: 'teamSpaces', hidden: false },
		{ id: 'quota', hidden: false },
		{ id: 'recent', hidden: false },
		{ id: 'favorites', hidden: false },
		{ id: 'space', hidden: true },
		{ id: 'devices', hidden: true }
	]
};

/**
 * PUT /home/layout (session; same origin): saves the caller's layout on the
 * server (`user_prefs`, key `home.layout`), so that it follows the account
 * to another browser. Answers 200 with the `HomeLayout` as stored, which
 * the next GET /home sends at once (the PUT drops that account's `/home`
 * memo).
 *
 * `blocks` may be partial or carry ids this version does not know: unknown
 * ids are ignored, a duplicate id keeps its first place, and every known
 * block left out is put back at its place in the template, hidden or not as
 * the template says. A layout saved by 0.2 thus still loads once a later
 * version adds a block. 422 `validation` with `fields.template` (`required`
 * or `invalid`) or `fields.blocks` (`invalid`: not a list, an item without a
 * string `id` and a boolean `hidden`, or more than 50 items).
 */
export interface HomeLayoutRequest {
	template: HomeTemplate;
	blocks: { id: string; hidden: boolean }[];
}

/**
 * Uploads use tus 1.0 (resumable) at `/api/v1/upload/`, with the session
 * cookie. `Upload-Length` is required. `Upload-Metadata` carries `spaceId`,
 * `parentId` (absent or empty for the space root), `filename`, and
 * optionally `filetype`; only these four keys are kept, 4 KiB at most (400
 * `bad_request` beyond). Creating an upload checks, with the usual JSON
 * error body: the name (422); the folder (404; 403 below `drop` or in a
 * read-only space; 503 `space_offline` in an offline mounted space); the
 * quota and the disk (413 `quota_exceeded` when the file does not fit in the
 * quota, 413 `disk_full` when it does not fit on the server's disk; a drop
 * link's visitor gets `quota_exceeded` for both. The disk always keeps 1 GiB free beyond what
 * the uploads in progress may still write; an upload into a mounted space
 * must also fit, with the others going there, on that space's disk); at most 100
 * unfinished uploads per person (429 `rate_limited`). An upload into a
 * shared space counts in the uploader's own quota. An unfinished upload
 * counts in the quota while it is being created or has received data in the
 * last hour.
 *
 * The final PATCH answers with `Orrby-Node-Id`, the id of the new file; a
 * 0-byte upload is complete when created, so the POST that creates it
 * answers with `Orrby-Node-Id`. A name already used gets "name (2).ext". If
 * the server fails after the last byte, the upload is kept: the next HEAD,
 * or the retried final PATCH, finishes it and answers `Orrby-Node-Id`. Only
 * the person who created an upload can continue or cancel it; an unfinished
 * upload is deleted 24 hours after it last received data (then HEAD answers
 * 404: start again). tusd's own protocol refusals (400, 409 offset mismatch,
 * 412 unsupported version) answer plain text, not the JSON error body.
 */
export const UPLOAD_ENDPOINT = '/api/v1/upload/';
export const UPLOAD_NODE_HEADER = 'Orrby-Node-Id';
/**
 * What a drop link's upload route answers instead of `Orrby-Node-Id` once the
 * file is in the folder (HEAD, and the last PATCH): the value is `1`. The
 * public routes never give a visitor the id of a node. While a big file is
 * still on its way to S3, they answer 503 `busy` with `Retry-After`, as
 * `/upload` does.
 */
export const UPLOAD_COMPLETE_HEADER = 'Orrby-Upload-Complete';

/* ---- Version history (the `history` component, #201 and #202) ----
 *
 * The server answers 404 on these routes until an administrator has added
 * the component (then 503 `addon_in_error` if it fails). Routes live under
 * /api/v1/addons/history/, behind a session, and exist only while the
 * component is added (GET /auth/me lists it): nothing is recorded before that, and the timeline starts at the
 * date it was added.
 *
 * Dates in this section are Unix seconds, not ISO strings: the timeline
 * moves from one instant to the next, and rebuilding at `at` shows every
 * change made at `at` or before. The `createdAt` and `modifiedAt` of a
 * `FileNode` stay ISO strings. A date after now is read as now; a date
 * before `floor` (the oldest instant the space can rebuild) is 422
 * `before_floor` with the floor.
 *
 * Who sees what: no answer gives the name, the size, the number or the
 * existence of an item the caller could not reach today by browsing. They
 * must be able to list the folder now; each item shown at `at` is judged by
 * its folders at `at` with today's access entries, and what it became
 * (`now`) by its folders today: out of reach today, it is `elsewhere`, with
 * no name. The path skips the folders the caller may not see. An item
 * deleted for good whose access had been narrowed is shown only to those who
 * manage the folder. A personal space shows its history to its owner only
 * (an administrator sees nothing of it), a shared space to everyone by their
 * entries, all of it to an administrator. Opening or downloading a version
 * needs `read` on the file today (without it: 404 for the content, 403 for
 * the download, as GET /nodes/{id}/content and /download).
 *
 * Restoring: 403 `forbidden` without `write` on the target (the folder, or
 * the file's folder) or on an item the restore brings back from elsewhere;
 * an item under the target the caller sees but may not change is left as it
 * is (`skipped`, `no_access`); an item they may not see is neither changed
 * nor counted nor listed. A restored item whose name is taken next to it,
 * even by an item the caller may not see, gets "name (2)", and nothing names
 * the other item.
 *
 * Limits (owner's decision, 2026-11-19): old versions are not counted in
 * the quota of the space; the Storage page shows their room apart. They go
 * by age (the retention, 30 days by default) and by room: all the old
 * versions of a space with a quota take at most HISTORY_QUOTA_SHARE_PERCENT
 * of its quota together (1.5 times the quota at most in all), and those of
 * all the spaces without a quota share one cap set by the administrator.
 * Past a cap the oldest go first and the floor moves forward.
 *
 * With the component added, "Replace" in the upload conflict dialog makes a
 * new version of the same file instead of trashing the old one. Every
 * deletion for good erases the old versions of what it deletes: "Delete
 * forever", "Empty trash", the 30-day purge of the trash, and the deletion
 * of an account or of a space. The confirmation text is for the person's
 * own gestures ("Delete forever", "Empty trash"):
 * `addon_history_delete_versions`, or with POST /addons/history/count
 * `addon_history_delete_versions_count`. Owner's decisions, 2026-11-19.
 *
 * Errors, in this order (the first that applies wins, so an answer never
 * tells apart what the caller may not reach): 422 `validation` (a malformed
 * request: `at` not a whole number above 0, `limit` out of 1 to 10,000,
 * `to` before `from`, `nodeId` not an id, `spaceId` below 1), 404
 * `not_found` (as GET /nodes/{id}: what cannot be reached is "not found",
 * and a version id of another file too), 409 `history_unavailable` (a
 * mounted space: its folders are shown as they are on the disk, with no
 * history), 422 `before_floor` (children and restore only; activity starts
 * at the floor instead), 422 `not_then`, 403 `forbidden`, then the errors
 * of the change: 409 `in_trash`, 410 `version_gone`, 409 `restore_busy`,
 * 409 `plan_changed`, 413 `restore_too_large`, 413 `quota_exceeded` as an
 * upload.
 */

/**
 * What an item shown at a past date has become since, from the strongest
 * (moved beats renamed and content), judged by its folders today:
 * `elsewhere` is an item that still exists but that the caller may not reach
 * today (its name, place and content now are not told).
 */
export type HistoryState =
	'same' | 'content' | 'renamed' | 'moved' | 'trashed' | 'gone' | 'elsewhere';

/**
 * A file or folder as it was at `at`: its parent, name, size, type and
 * `modifiedAt` then. `thumbnail` is the current one when the content then is
 * the content now and the caller may reach it now, `none` otherwise. `childCount`, `favorite` and `linked`
 * are not sent.
 */
export interface HistoryItem extends FileNode {
	/** What it has become. */
	now: HistoryState;
	/** Its name now, for `renamed` and `moved` only (never for `elsewhere`). */
	nowName?: string;
	/**
	 * False when it cannot be brought back as it was: a file whose content
	 * at `at` is no longer kept (deleted for good, purged). Shown greyed.
	 */
	restorable: boolean;
}

/**
 * GET /addons/history/spaces/{spaceId}/children?at= (the space root) and GET
 * /addons/history/nodes/{id}/children?at= (a folder; 404 for a file): the
 * folder as it was at `at`, folders first, then by name.
 */
export interface HistoryChildren {
	/** The date asked (a future date read as now), and the floor of the space. */
	at: number;
	floor: number;
	/**
	 * The folder as it was at `at` (name, parent and dates then; `childCount`
	 * the items shown, `thumbnail` none); null for the space root. A folder
	 * that did not exist yet at `at`, or was in the trash, is sent as it is
	 * now, with no items: its current children are all in `addedSince`.
	 */
	folder: FileNode | null;
	/**
	 * Its path at `at`, from the root down, without the folder itself and
	 * without the folders the caller may not see at `at` (the path jumps over
	 * them).
	 */
	path: PathItem[];
	items: HistoryItem[];
	/** The ids of its current children that were not in it at `at` (they fade out on screen). */
	addedSince: string[];
}

/** One content a file had. */
export interface FileVersion {
	/**
	 * Names the version in the routes below. Opaque (sealed by the server):
	 * it tells nothing of how many changes the server records, and names
	 * nothing on another file (404 there).
	 */
	id: string;
	/** When the file got this content; `until` is when it lost it, null for the current version. */
	at: number;
	until: number | null;
	size: number;
	/** Hex digest, null while not computed. */
	sha256: string | null;
	/** Who wrote it, null when unknown (before the component was added, or a deleted account). */
	by: { id: number; name: string } | null;
	current: boolean;
	/** False when the content is no longer kept: shown greyed, "Unavailable", nothing to download or restore. */
	available: boolean;
}

/**
 * GET /addons/history/nodes/{id}/versions: the versions of a file (live or
 * in the trash), newest first; 404 for a folder. The current version is
 * always there; an old one goes once it has been replaced for longer than
 * the retention (30 days by default).
 */
export interface FileVersionsResponse {
	floor: number;
	versions: FileVersion[];
}

/**
 * GET /addons/history/spaces/{spaceId}/activity?folder=&from=&to=&limit=:
 * the instants, oldest first, at which the listing of a folder (`folder`,
 * left out for the space root) changed for the caller: an item in it was
 * created, changed, renamed, moved in or out, trashed, restored or deleted.
 * `from` and `to` default to the floor and now; a `from` before the floor is
 * read as the floor, without error (this route never answers
 * `before_floor`); `to` before `from` is 422 `validation`; `limit` is 1 to
 * 10,000 (422 `validation` otherwise), 10,000 by default. Only the items the
 * caller may see at each instant count. Each instant is a position of the timeline: rebuilding at `at`
 * shows the change, at `at - 1` the state before it. The browser groups them
 * by local day; the server knows no time zone.
 */
export interface HistoryActivity {
	floor: number;
	/** `n`: how many items changed at that instant. */
	changes: { at: number; n: number }[];
	/** The answer was cut at `limit`: ask again with `from` = the last `at` + 1. */
	more: boolean;
}

/** Why a restore left an item as it is. */
export type RestoreSkipReason =
	| 'content_gone'
	| 'no_access'
	| 'holds_target'
	| 'too_deep'
	| 'rights_gone'
	| 'file_type_blocked';

/**
 * What a restore changes. Each item counts once, under the first heading
 * that fits it.
 */
export interface RestorePlan {
	/** Taken out of the trash, or created again after a deletion for good (a folder with its old id; a file only if its content is kept). */
	restored: number;
	/** Content set back to the one it had. */
	changed: number;
	/** Renamed or moved back inside the restored folder. */
	moved: number;
	/** In the folder now but not at `at`: put in the trash in one batch (one trash date, restored together), found there 30 days. A folder counts once with what it holds. */
	trashed: number;
	/** In the folder at `at`, somewhere else now: moved back (403 for the whole restore when the caller may not change it where it is). */
	broughtBack: number;
	/**
	 * Left as they are: `content_gone` (a file whose content is no longer
	 * kept), `no_access` (an item the caller sees but may not change; a folder
	 * added since that holds one, or an item the caller cannot see, stays too
	 * and is listed, as the explorer's trash refuses it), `holds_target` (a
	 * folder of then that now holds the restored folder: it cannot go back
	 * under it), `too_deep` (a folder brought back that would go past 64
	 * levels with what it holds now) or `rights_gone` (an item deleted for
	 * good that had rights of its own: its access entries went with it, so
	 * it comes back closed, inheritance cut and hidden, and only who reaches
	 * it without entries, an administrator in a shared space or the owner of
	 * a personal space, may bring it back) or `file_type_blocked` (a file
	 * that would come back, created again, out of the trash or renamed back,
	 * under a name a file type rule of its space refuses now). Items the caller cannot see are
	 * neither changed nor listed.
	 */
	skipped: { id: string; name: string; reason: RestoreSkipReason }[];
	/** Names this plan (opaque): send it back as `expect` to apply exactly this plan. */
	fingerprint: string;
}

/**
 * POST /addons/history/restore: a file, a folder (`nodeId`) or a space root
 * (`spaceId` alone) back to its state at `at`, in changes that the history
 * records too (restoring `undo` to just before undoes it). `dryRun: true`
 * changes nothing and gives the plan for the confirmation dialog; sending
 * the same request with `dryRun: false` and `expect` set to the plan's
 * `fingerprint` applies that plan, or answers 409 `plan_changed` (nothing
 * changed) when the tree changed since. 422 `validation` without exactly one
 * of `nodeId` and `spaceId`, or without `expect` when `dryRun` is false; 422
 * `not_then` when the item was not there at `at`; 409 `restore_busy` while
 * another restore of the same space runs; 413 `restore_too_large`
 * past MAX_RESTORE_CHANGES (restore the subfolders one by one). A restored
 * item whose parent is gone goes to the space root; a name taken by another
 * item next to the restored folder or file gives "name (2)".
 */
export interface HistoryRestoreRequest {
	nodeId?: string;
	spaceId?: number;
	at: number;
	dryRun: boolean;
	/** Required with `dryRun: false`: the `fingerprint` of the plan the dry run gave. */
	expect?: string;
}

/**
 * The answer of POST /addons/history/restore: `node` is the restored file or
 * folder as it is now (left out for a dry run and for a space root).
 *
 * The server applies the plan in short steps of at most 500 changes, so the
 * rest of Orrby keeps working during a large restore. A restore can be run
 * again without harm: the same request (a new dry run, then the restore)
 * puts back what is left and leaves alone what is already as it was.
 */
export interface HistoryRestoreResponse {
	plan: RestorePlan;
	node?: FileNode;
	/**
	 * The instant of the first change the restore made (left out for a dry
	 * run, or when nothing changed): restoring `undo` to `at - 1` undoes it
	 * ("Undo"). It also undoes what others changed there during the restore.
	 */
	at?: number;
	/** How many changes were made (left out for a dry run). */
	done?: number;
	/**
	 * How many changes of the plan were not made (left out for a dry run):
	 * the restore stopped (an error, Orrby stopping) or an item changed
	 * under it in a way it could not apply. Above 0, show "Restore
	 * incomplete: run it again".
	 */
	remaining?: number;
	/**
	 * What "Undo" restores to `at - 1`, as a request: the restored item, or,
	 * when items were brought back from other folders, the folder that holds
	 * the target and those folders (`spaceId`: the space root). Set with `at`
	 * when the caller may restore that folder; left out otherwise (no
	 * "Undo" is offered rather than one that would answer 403).
	 */
	undo?: { nodeId: string } | { spaceId: number };
}

/**
 * POST /addons/history/nodes/{id}/versions/{versionId}/restore: makes an old
 * version the file's content again (the current one becomes an old version;
 * restoring the current version changes nothing). The file keeps its id,
 * name, place, favorites, links and access. 403 `forbidden` without `write`
 * on the file, 409 `in_trash` for a file in the trash (restore it from the
 * trash first), 410 `version_gone`, 413 `quota_exceeded` when the old
 * content would take the space past its quota.
 */
export interface VersionRestoreResponse {
	node: FileNode;
	/**
	 * The instant of the change it made, null when it changed nothing (the
	 * current version): restoring the file to `at - 1` undoes it ("Undo").
	 */
	at: number | null;
}

/** The most changes one restore makes (413 `restore_too_large` past it). */
export const MAX_RESTORE_CHANGES = 20000;

/** The cap of the old versions of a space with a quota, in percent of its quota (all of them together). */
export const HISTORY_QUOTA_SHARE_PERCENT = 50;

/**
 * POST /addons/history/count `{ nodeIds }` (1 to 1,000 ids, from any of the
 * caller's spaces; 422 `validation` otherwise) or `{ trash: true }` (the
 * whole of the caller's trash, as GET /trash lists it): the old versions
 * that deleting these items for good would erase with them (theirs and
 * those of everything inside), for the confirmation of "Delete forever" and
 * "Empty trash". Only what the caller may see counts; unknown ids, and items
 * of a mounted space, count nothing.
 */
export interface HistoryCount {
	versions: number;
	bytes: number;
}

/**
 * The settings of the `history` component (Administration > Components):
 * `retentionDays` 1 to 365 (30 by default), `unquotedMaxBytes` the cap of
 * the old versions of all the spaces without a quota together, null for the
 * default (10% of the size of the disk that holds the files; 50 GB on S3),
 * otherwise HISTORY_UNQUOTED_MIN_BYTES to HISTORY_UNQUOTED_MAX_BYTES. Within
 * that shared cap the purge takes first from the space that holds the most
 * old versions; a quota or a cap lowered applies at the next hourly purge.
 */
export interface HistorySettings {
	retentionDays: number;
	unquotedMaxBytes: number | null;
}

/**
 * Settings of the directory component (ldap, v0.7 #304), in
 * GET and PUT /admin/addons/ldap/settings. Empty fields take the defaults of
 * the kind (AD: sAMAccountName, objectGUID, "(&(objectCategory=person)
 * (objectClass=user))"; LDAP: uid, entryUUID, "(objectClass=inetOrgPerson)").
 * `servers`: 1 to 3, `ldaps://host[:port]` or `ldap://host[:port]` (always
 * upgraded by StartTLS; plain LDAP is refused, with no setting to allow it).
 * Saving other servers erases the service account's password, which must
 * then be given again (PUT /addons/ldap/password). No secret is in here.
 */
export interface LdapSettings {
	kind: 'ad' | 'ldap';
	servers: string[];
	/** PEM CA certificate(s) trusted on top of the system's roots; '' for none. */
	caCert: string;
	bindDn: string;
	userBase: string;
	userFilter: string;
	usernameAttr: string;
	displayNameAttr: string;
	emailAttr: string;
	idAttr: 'objectGUID' | 'entryUUID';
	/** LDAP only: an attribute that marks a disabled account (nsAccountLock); '' for none. */
	disabledAttr: string;
	/** DNs of the synced groups (at most 100), nested groups included. */
	groups: string[];
	/** DN of the "Orrby administrators" group; '' for none. */
	adminGroup: string;
	/** 15 to 1,440; 60 by default. */
	intervalMinutes: number;
}

/**
 * Why a test, a sync or a group search of the directory failed (message
 * keys), in `LdapTestReport.key`, `LdapStatus.lastError` and in the error
 * code of a 502 from POST /addons/ldap/sync or GET /addons/ldap/groups.
 */
export type LdapProblem =
	| 'addon_ldap_not_configured'
	| 'addon_ldap_no_password'
	| 'addon_ldap_password_again'
	| 'addon_ldap_unreachable'
	| 'addon_ldap_tls'
	| 'addon_ldap_bind'
	| 'addon_ldap_search'
	| 'addon_ldap_group_missing'
	| 'addon_ldap_too_many'
	| 'addon_ldap_core'
	| 'addon_ldap_settings_ca_invalid';

/**
 * GET /addons/ldap/status (admins): the service password is never sent,
 * only whether it is set. A banner shows from 3 `failures` in a row.
 */
export interface LdapStatus {
	passwordSet: boolean;
	lastSync: string | null;
	lastError: LdapProblem | '';
	failures: number;
	/** The last applied or held sync, as the core reported it; null before any. */
	report: LdapSyncReport | null;
	/** The latest syncs, the newest first, at most 8 (empty before any; kept until the server restarts). */
	history: LdapSyncRun[];
}

/**
 * What one Entra ID sync did, as the component sends it: an `LdapSyncReport`
 * plus `heldFor`, always an array (empty when the sync was not held).
 */
export interface EntraSyncReport extends LdapSyncReport {
	heldFor: DirectorySyncReport['heldFor'];
}

/** One sync of `EntraStatus.history`. */
export interface EntraSyncRun {
	/** ISO 8601, when it ended. */
	at: string;
	/** Why it failed ("" when it worked). */
	error: EntraProblem | '';
	/** What it did, or would have done when `held`; null when it failed. */
	report: EntraSyncReport | null;
}

/** One sync of `LdapStatus.history`. */
export interface LdapSyncRun {
	/** ISO 8601, when it ended. */
	at: string;
	/** Why it failed ("" when it worked). */
	error: LdapProblem | '';
	/** What it did, or would have done when `held`; null when it failed. */
	report: LdapSyncReport | null;
}

/** What a sync did, or would have done when `held` (POST /addons/ldap/sync answers it too). */
export interface LdapSyncReport {
	held: boolean;
	wouldDisable: number;
	created: number;
	updated: number;
	disabled: number;
	reenabled: number;
	missing: number;
	conflicts: number;
	groupsCreated: number;
	groupsUpdated: number;
}

/**
 * POST /addons/ldap/test { settings?: LdapSettings, password?: string }
 * (admins): tries the sent settings (the saved ones without) for real, with
 * the sent service password or, for the same servers only, the stored one.
 * 422 `validation` with `fields` (LdapSettingsProblem) for settings that do
 * not pass. `step` is where it stopped; `certificate` is the one the server
 * presented when TLS failed (ldaps:// only). `lockoutWarning`: the domain
 * locks an account after as many failed sign-ins as Orrby lets through for
 * one name (30 in 15 minutes) or fewer.
 *
 * Other routes (admins): PUT /addons/ldap/password { password } -> 204
 * (422 `addon_ldap_password_invalid`, 409 `addon_ldap_not_configured`),
 * DELETE /addons/ldap/password -> 204, POST /addons/ldap/sync -> 200 report
 * (409 `addon_ldap_sync_running`, 502 with an LdapProblem code), GET
 * /addons/ldap/groups?q= -> { groups: LdapGroupHit[] } (50 at most).
 */
export interface LdapTestReport {
	ok: boolean;
	step: '' | 'settings' | 'tls' | 'bind' | 'search' | 'groups';
	key: LdapProblem | '';
	certificate?: { subject: string; issuer: string; names: string[]; notAfter: string };
	usersFound: number;
	lockoutThreshold: number;
	lockoutWarning: boolean;
	caExpired: boolean;
}

/** One group found by GET /addons/ldap/groups?q= (name starts with q). */
export interface LdapGroupHit {
	dn: string;
	name: string;
}

/** Bounds of `HistorySettings.unquotedMaxBytes` when set: 1 GB to 1 PB. */
export const HISTORY_UNQUOTED_MIN_BYTES = 1_000_000_000;
export const HISTORY_UNQUOTED_MAX_BYTES = 1_000_000_000_000_000;

/**
 * GET /addons/history/usage: the room the old versions take, for the
 * Storage page. An administrator gets every managed space; another person
 * their personal space and the shared spaces where they may reach the root
 * and everything under it. For an administrator looking at another
 * person's personal space only `bytes` is told (as `User.usedBytes`):
 * `versions` and `floor` are null. `capBytes` is HISTORY_QUOTA_SHARE_PERCENT
 * of the space's quota, null for a space without one (it is under
 * `unquotedMaxBytes`).
 */
export interface HistoryUsage {
	spaces: {
		spaceId: number;
		bytes: number;
		versions: number | null;
		floor: number | null;
		capBytes: number | null;
	}[];
	/**
	 * All the spaces without a quota together, and their cap in force (the
	 * default resolved); null for a caller who is not an administrator.
	 */
	unquotedBytes: number | null;
	unquotedMaxBytes: number | null;
}

/**
 * POST /zip: the selection to zip (issue #230), 1 to 1,000 ids; more, or
 * none, is refused (422 `validation`, `fields.ids`).
 */
export interface ZipRequest {
	ids: string[];
}

/**
 * The answer of POST /zip: the zip of a selection, as GET /zip/{token} will
 * send it. Only what the caller may read is in it: items without access and
 * hidden folders are left out, never named. Over 50,000 entries or 100 GB the
 * selection is refused (422 `zip_too_large`), before anything is sent.
 */
export interface ZipPlan {
	/** The archive's name: the folder's name for one folder, else "Orrby-<date>.zip". */
	name: string;
	files: number;
	folders: number;
	/** The files' total size, before compression. */
	bytes: number;
	/**
	 * The link's token: it serves once, within 2 minutes, to the session that
	 * asked (any other gets 404), and sends this plan.
	 */
	token: string;
}

/*
 * v0.5: share links and drop links (#245, #246), in the core.
 *
 * One family of links: a `share` link shows a file or a folder to anyone who
 * has it, without an account; a `drop` link lets anyone upload files into a
 * folder without seeing what it holds. Same table, same token, same password
 * and expiration rules.
 *
 * Storage (the server's migration, not this contract):
 *  - the token is 128 random bits (crypto/rand), sent as 22 base64url
 *    characters; the table keeps its SHA-256 (the lookup key, like a
 *    session's) and the token itself encrypted in the secret store
 *    (`internal/secrets`, field `link.<id>`), so that the owner can copy the
 *    link again (GET /links/{id}/url). A locked vault refuses a creation and
 *    a copy (409 `vault_locked`); the links already made keep working;
 *  - the password is hashed like account passwords (argon2id, auth.Hash);
 *  - the row keeps its creator, the node id (not a path: a move keeps the
 *    link working), its options, its counters and `disabled_at`. A node
 *    deleted for good leaves the row; the link answers `link_unavailable`.
 *
 * The link acts with its creator's rights, checked at every request through
 * `internal/access` (never a copy): the creator must exist, be enabled and
 * still hold `write` on the item. What a visitor sees in a shared folder is
 * what the creator may read, hidden folders left out and never named.
 *
 * Pure functions (package `internal/sharing`, tested without database or
 * HTTP; the handlers only wire them):
 *  - `MayCreate(kind Kind, level access.Level, item Item) error`: `write` on
 *    the item, a folder for `drop`, an item that is not in the trash;
 *    `ErrForbidden` (403) or a field error (422 `nodeId`).
 *  - `CreateLinkPermission(isAdmin bool, own Setting, groups []Setting,
 *    serverDefault Default) (allowed bool, source Source)`: the permission
 *    "Create links", see `LinkPermission` below. POST /links checks it
 *    before `MayCreate` (403 `link_not_allowed`); `Usable` gets its answer
 *    in `CreatorState.MayCreateLinks`.
 *  - `Usable(link Link, item ItemState, creator CreatorState, now time.Time)
 *    State`: the first state that applies, in this order: `disabled`,
 *    `broken` (creator gone, disabled, without `write` or without the
 *    permission "Create links"), `deleted`,
 *    `trashed`, `expired`, `exhausted` (maxDownloads or maxFiles reached),
 *    else `active`. Public routes answer 404 `link_unavailable` for any
 *    state but `active`; the owner's list shows the state.
 *  - `VisitorSees(link Link, node Child, creatorLevel access.Level) bool`:
 *    the link's item or below it, not hidden, readable by the creator.
 *  - `CountsDownload(link Link, req DownloadRequest) bool`: a zip counts
 *    once; a file's download or preview counts unless the visitor holds the
 *    download ticket of that file, whatever its Range, If-Range or
 *    conditional headers; a thumbnail never counts. The count is taken once
 *    the file is open, before the first byte is sent, in the transaction
 *    that checks the limit, and gives the ticket: a cookie `orrby_dl_<opaque>`
 *    scoped to `/api/v1/public/{token}`, bound to the link and the file,
 *    signed with a key derived from the server's secret key, valid 6 hours.
 *    With it, the same visitor previews, downloads, resumes and seeks that
 *    file without counting, even once the limit is reached (`exhausted`,
 *    `TicketServes`), never once the link is disabled, expired, broken, or
 *    its item trashed or deleted.
 *  - `MayDrop(link Link, received int, size int64) error`: `maxFiles`
 *    (`link_unavailable`) and `maxFileBytes` (413 `too_large`); the quota of
 *    the space's owner is the upload path's own check (413 `quota_exceeded`).
 *  - `ValidateOptions(kind Kind, req Options, now time.Time) FieldErrors`:
 *    the field rules of CreateLinkRequest and UpdateLinkRequest below.
 *
 * Public answers (every route under /public/) carry `Referrer-Policy:
 * no-referrer`, `X-Robots-Tag: noindex, nofollow` and `Cache-Control:
 * no-store` (the `linkHeaders` middleware), and so does the page shell at
 * /s/{token}. A signed-in visitor is a visitor like any other: the public
 * routes never use the session.
 */

/** What a link does: show an item, or receive files into a folder. */
export type LinkKind = 'share' | 'drop';

/**
 * A link's state as its owner sees it (`Usable` above). Only `active`
 * answers on the public routes.
 *
 * - `disabled`: its owner or an administrator disabled it (for good);
 * - `broken`: its creator no longer holds `write` on the item, no longer holds
 *   the permission "Create links" (`LinkPermission`), or the account is
 *   disabled or deleted. Like a loss of `write`, it is checked at every
 *   request: the link stops at once, and works again, if it is still valid,
 *   when the creator gets the permission back;
 * - `deleted`: the item was deleted for good;
 * - `trashed`: the item is in the trash (restoring it makes the link work
 *   again while it has not expired);
 * - `expired`: `expiresAt` is past;
 * - `exhausted`: `maxDownloads` (share) or `maxFiles` (drop) is reached.
 *
 * A state ends what starts after it, never what is already running: a
 * download or a zip under way when a link is disabled, expires, breaks or
 * reaches its limit goes to the end (the state is read when a request
 * starts, not while it is sent). A visitor who holds the download ticket of
 * a file keeps its ranges and resumes for 6 hours at the limit, but not once the
 * link is disabled, expired or broken.
 */
export type LinkState =
	'active' | 'disabled' | 'broken' | 'deleted' | 'trashed' | 'expired' | 'exhausted';

/** The item a link points to, as its owner sees it. */
export interface LinkItem {
	id: string;
	spaceId: number;
	parentId: string | null;
	name: string;
	isDir: boolean;
	size: number;
	mime: string;
}

/**
 * One link, on the owner's side (GET /links) and the administrator's (GET
 * /admin/links). A link whose creator loses the permission "Create links"
 * has the state `broken` (see `LinkState`); nothing is deleted, and the link
 * comes back when the permission does.
 */
export interface ShareLink {
	id: number;
	kind: LinkKind;
	state: LinkState;
	/**
	 * Null once the item is deleted for good or in the trash, or when the
	 * caller does not see it now (an administrator, or its creator who lost
	 * access to it): the name, size and place of what one no longer sees are
	 * never told.
	 */
	item: LinkItem | null;
	/** Who made it: the caller on GET /links; anyone on GET /admin/links. */
	createdBy: { id: number; username: string };
	createdAt: string;
	/** Null: never expires. */
	expiresAt: string | null;
	disabledAt: string | null;
	hasPassword: boolean;
	/**
	 * share: the limit of downloads (null: none) and the downloads counted so
	 * far. A download counts once per visitor and per file for 6 hours: the
	 * first download or preview of a file gives a ticket that covers its
	 * preview, ranges and resumes (see `CountsDownload`); a zip counts once.
	 */
	maxDownloads: number | null;
	downloads: number;
	/** drop: the limit of files (null: none) and of bytes per file (null: none). */
	maxFiles: number | null;
	maxFileBytes: number | null;
	/** drop: the files received so far, and when the last one arrived. */
	filesReceived: number;
	lastReceivedAt: string | null;
	/**
	 * Its creator could no longer create this link now (owner's decision,
	 * 2026-12-02): the permission "Create links" lost, less than `write` on
	 * the item, the item in the trash or deleted. Its options no longer
	 * change (PATCH answers 403 `link_options_locked`); turning it off still
	 * works. Decided by `sharing.MayEditLink`, the same function that guards
	 * the PATCH, with the rights read again in its transaction.
	 */
	optionsLocked: boolean;
}

/**
 * POST /links. Field rules (422 `validation`, field names as here):
 *  - `nodeId`: `invalid` for a file with `kind: 'drop'` or an item in the
 *    trash; 404 `not_found` for an item the caller may not see; 403
 *    `forbidden` below `write`;
 *  - `expiresAt`: omitted means 7 days from now (both kinds); null means
 *    never; a date must be in the future (`invalid`) and at most 10 years
 *    away (`too_long`). The dialog offers 1 day, 7 days, 30 days, a date, or
 *    never;
 *  - `password`: omitted or null for none; else 8 to 256 characters
 *    (`too_short`, `too_long`) with an upper-case letter, a lower-case
 *    letter, a digit and a special character (`weak`);
 *  - `maxDownloads`: share only (`invalid` on a drop link), 1 to 1,000,000;
 *  - `maxFiles` and `maxFileBytes`: drop only (`invalid` on a share link),
 *    1 to 1,000,000 files, 1 byte to 1 TiB.
 * 403 `link_not_allowed` when the caller lacks the permission "Create links"
 * (`LinkPermission`), checked before the fields. 409 `vault_locked` when the
 * secret store cannot keep the token.
 */
export interface CreateLinkRequest {
	kind: LinkKind;
	nodeId: string;
	expiresAt?: string | null;
	password?: string | null;
	maxDownloads?: number | null;
	maxFiles?: number | null;
	maxFileBytes?: number | null;
}

/** The answer of POST /links (201): the link and its address, to copy at once. */
export interface CreateLinkResponse {
	link: ShareLink;
	url: string;
}

/**
 * PATCH /links/{id}: the fields sent change, the others stay. `password`:
 * a string sets a new one (the cookies of browsers that gave the old one stop
 * working), null removes it. Same field rules as CreateLinkRequest; 409
 * `link_disabled` on a disabled link; 404 for a link that is not the
 * caller's; 403 `link_options_locked`, after the field checks, when its
 * creator could no longer create it (`ShareLink.optionsLocked`). Lowering a limit under the count already reached makes the link
 * `exhausted`; it is not refused.
 */
export interface UpdateLinkRequest {
	expiresAt?: string | null;
	password?: string | null;
	maxDownloads?: number | null;
	maxFiles?: number | null;
	maxFileBytes?: number | null;
}

/**
 * v0.5, the permission "Create links" (owner's decision, 2026-11-22): besides
 * `write` on the item, creating a share link or a drop link needs it, so that
 * an administrator can stop someone from publishing what should not leave the
 * server.
 *
 * A person's own setting, `default` when none. Stored per principal, a
 * person or a group, so that the groups page of v0.6 reuses it: table
 * `link_permissions` (`principal_kind` 'user' or 'group', `principal_id`,
 * `setting` 'allowed' or 'forbidden', primary key on the first two); no row
 * means `default`. The migration only adds. There is no route for groups
 * yet: their switch comes with the groups page (v0.6).
 */
export type LinkPermissionSetting = 'default' | 'allowed' | 'forbidden';

/** The server's default (`AdminSettings.linkCreation`): everyone, or only the people and groups allowed. */
export type LinkCreationDefault = 'everyone' | 'allowed_only';

/**
 * Why a person has, or lacks, the permission, as the Users page tells it:
 * `admin` (an administrator always may), `own` (their own setting),
 * `group` (one of their groups decides), `default` (the server's default).
 */
export type LinkPermissionSource = 'admin' | 'own' | 'group' | 'default';

/**
 * A person's permission "Create links": their `setting`, the `effective`
 * answer, and its `source`. Read on `User.linkPermission` (GET /admin/users,
 * and the caller's own on GET /auth/me), changed by PATCH /admin/users/{id}
 * with `linkPermission` (`UpdateUserRequest`). The server's default is read
 * and changed on GET and PATCH /admin/settings (`linkCreation`).
 *
 * The decision is a pure function of `internal/sharing`, tested without
 * database or HTTP: `CreateLinkPermission(isAdmin, own, groups,
 * serverDefault) (allowed, source)`, in this order:
 *  1. an administrator: allowed, source `admin`;
 *  2. the person's own setting when it is `allowed` or `forbidden`: source
 *     `own`;
 *  3. else their groups: forbidden when one of them is `forbidden`, else
 *     allowed when one is `allowed` (a forbidding group wins, as a deny entry
 *     does; the person's own setting can still allow): source `group`. No
 *     group exists before v0.6, so the list is empty;
 *  4. else the server's default: `everyone` allows, `allowed_only` forbids:
 *     source `default`.
 * A disabled account has no session, so the question never reaches it.
 * Creating a link without the permission is 403 `link_not_allowed`. Losing it
 * stops the person's links at the next request (state `broken`, like a loss
 * of `write`); getting it back brings back those still valid.
 */
export interface LinkPermission {
	setting: LinkPermissionSetting;
	effective: boolean;
	source: LinkPermissionSource;
}

/** GET /links and GET /admin/links: newest first, 100 a page; `cursor` null on the last page. */
export interface LinksResponse {
	links: ShareLink[];
	cursor: string | null;
}

/**
 * GET /links/{id}/url: the address to copy, `ORRBY_BASE_URL` + `/s/<token>`
 * when it is set, else the origin of the request. The owner only (404 for
 * anyone else, an administrator too: they disable a link, they never read
 * its token). 409 `link_disabled`: a disabled link keeps no address (its token is
 * forgotten when it is disabled); 409 `link_url_lost`: the secret store was reset and
 * forgot the token, the link still works for those who have it; 409 `vault_locked`
 * while the secret store is locked.
 */
export interface LinkUrlResponse {
	url: string;
}

/** One file a drop link received (GET /links/{id}/received), as its owner sees it. */
export interface ReceivedFile {
	/** The file in the folder; null once it is deleted for good or out of the owner's sight. */
	node: LinkItem | null;
	/** What the visitor typed in "Your name", trimmed, at most 80 characters; null when empty. */
	uploaderName: string | null;
	receivedAt: string;
	size: number;
}

/** GET /links/{id}/received: newest first, 100 a page. */
export interface ReceivedFilesResponse {
	files: ReceivedFile[];
	cursor: string | null;
}

/** An item of a shared folder, as a visitor sees it: no owner, no path above the shared item. */
export interface PublicItem {
	id: string;
	name: string;
	isDir: boolean;
	size: number;
	mime: string;
	thumbnail: ThumbnailState;
	modifiedAt: string;
}

/**
 * GET /public/{token}: what the visitor's page needs first. 404
 * `link_unavailable` for any link that does not work. With a password not
 * yet given: `passwordRequired: true` and the kind, nothing else (no name)
 * until POST /public/{token}/password.
 */
export type PublicLink =
	| { passwordRequired: true; kind: LinkKind }
	| {
			passwordRequired: false;
			kind: 'share';
			/** The shared file or folder. */
			item: PublicItem;
			expiresAt: string | null;
			/** true when the link has a limit of downloads: a preview of the file counts as one. */
			downloadsLimited: boolean;
	  }
	| {
			passwordRequired: false;
			kind: 'drop';
			/** The folder's name only: never its content nor what others sent. */
			folderName: string;
			maxFileBytes: number | null;
			/** Files the link may still receive; null without a limit. */
			filesLeft: number | null;
			expiresAt: string | null;
	  };

/**
 * POST /public/{token}/password. 204 and a cookie `orrby_link_<opaque>`
 * (HttpOnly, Secure behind HTTPS, SameSite=Strict, Path=/api/v1/public/<token>,
 * for 24 hours or until the link expires, whichever comes first), bound to
 * the password's hash: a new password ends it. 403 `link_password_wrong`;
 * 429 `rate_limited` with `Retry-After` past 10 tries in 15 minutes per link,
 * or per address (the existing limiter, keys of its own).
 */
export interface LinkPasswordRequest {
	password: string;
}

/**
 * GET /public/{token}/children?folder=: a folder of a shared folder (the
 * shared folder itself without `folder`). 404 `link_unavailable` for a
 * folder outside the shared one, hidden, or that the creator may not read:
 * the same answer as a link that does not work.
 */
export interface PublicChildren {
	folder: PublicItem;
	/** From the shared folder down to this one (the shared folder first). */
	path: { id: string; name: string }[];
	items: PublicItem[];
	/** true when the folder holds more than 5,000 items for the visitor and the list stops there. */
	truncated: boolean;
}

/* ---- Teams (v0.6) ----
 *
 * The shared contract of v0.6 "Team" (issue #271), written before the
 * issues that build it: groups and team spaces (#272), per-folder
 * permissions and effective access (#273), quotas and file type filtering
 * (#274), password rules and one's own password change (#275), personal API
 * tokens (#276), the audit log (#277), the overview of the server (#278),
 * and what WebDAV (#279) takes from the tokens.
 *
 * Client methods: `Api.teams` holds one part per issue, each in its own
 * file, wired once for all into `Api`, client.ts and mock.ts by #271, so
 * that the issues never edit the same lines:
 *  - api.teams.groups    web/src/lib/api/teams/groups.ts, mock-teams/groups.ts (#272);
 *  - api.teams.access    teams/access.ts, mock-teams/access.ts (#273);
 *  - api.teams.quotas    teams/quotas.ts, mock-teams/quotas.ts (#274);
 *  - api.teams.passwords teams/passwords.ts, mock-teams/passwords.ts (#275);
 *  - api.teams.tokens    teams/tokens.ts, mock-teams/tokens.ts (#276);
 *  - api.teams.audit     teams/audit.ts, mock-teams/audit.ts (#277);
 *  - api.teams.overview  teams/overview.ts, mock-teams/overview.ts (#278).
 * An issue adds its methods to its own interface, its HTTP calls and its
 * mock in those files only. PATCH /admin/users/{id} stays `updateUser`: its
 * new fields (`groupIds`, `quota`) are handled on the server by one hook per
 * issue (internal/api/admin_user_{groups,quota,password,tokens}.go), and on
 * the Users page by one section per issue (web/src/lib/admin/user-sections.ts).
 *
 * Storage: migration 00032 (internal/db/migrations/00032_teams.sql), its
 * queries in internal/db/queries/{groups,quotas,file_types,audit,
 * api_tokens,passwords}.sql. The settings keys named here are in the
 * `settings` table; none is written by 00032 (a key not there reads as its
 * default, given here with each key), and its triggers refuse a value outside
 * the rule, whoever writes it.
 *
 * Every route under /admin/ is for administrators (401 without a session,
 * 403 `forbidden` for anyone else, and 403 `token_not_allowed` with an API
 * token). Every change of a setting, a group, a space or a permission is
 * sent once, by the page's Save button (owner's decision, 2026-11-15): a
 * PATCH carries the whole new state of what the page shows, never one click.
 * Each change writes its line of the audit log in the transaction of the
 * change itself (`internal/audit.Record`, see `AuditEvent`): both are kept,
 * or neither.
 *
 * Administrators are people signed in with a session: a request made with
 * an API token is never an administrator's, whoever owns the token (see
 * "personal API tokens").
 *
 * Owner's decisions (2026-11-25):
 *  - quotas per department: each department ("HR", "Accounting") has its
 *    team space with its own quota; a file of a team space counts in the
 *    space's quota, never in the uploader's; a group's quota is the default
 *    of each of its members, not a pool they share;
 *  - the audit log is for administrators only, kept 180 days by default;
 *  - API tokens last 90 days by default, one year at most, never reach the
 *    administration;
 *  - the password rule applies when a password is set or changed; an older
 *    password outside it is flagged at sign-in with a change asked, never
 *    blocked.
 */

/* ---- Teams: quotas (#274) ----
 *
 * What counts: the files of a space, trash and kept versions included, as
 * today. A personal space counts in its owner's quota (and the objects the
 * components keep for them, as `usedBytes` does), a team space (`SpaceKind`
 * `shared`) in its own, a mounted space in none.
 *
 * The effective quota of a person is a pure function of `internal/quota`
 * (tested without database or HTTP), `Effective(own QuotaSettings, groups
 * []QuotaSettings, server QuotaDefaults) EffectiveQuota`, in this order:
 *  1. their own setting: `unlimited` gives no limit, `bytes` gives that
 *     limit (source `own`);
 *  2. else their groups: one with `unlimited` gives no limit, else the
 *     largest `bytes` among them (the most generous wins; source `group`,
 *     `groupId` that group). Ties between groups with the same `bytes`
 *     (owner's decision, 2026-11-25): the softer mode wins (`warn` before
 *     `block`), then the higher alert threshold, then the smallest group id,
 *     so the answer never depends on the order of a list;
 *  3. else the server's default, settings key `quota_default_bytes` (no key:
 *     none; source `server`);
 *  4. else no limit (source `none`).
 * The alert threshold and the mode at 100 % come from the same place as the
 * limit when it sets them (own, then the group that gave the limit), else
 * from the server (keys `quota_alert_percent`, default 90, and
 * `quota_full_mode`, default `block`). A team space has its own `bytes` (no
 * key: no limit of its own, source `none`; it stays bounded by the disk,
 * and the Spaces page says "no limit"), and its own alert and mode or the
 * server's.
 *
 * The effective quota is the one shown and the one applied (owner's
 * decision, 2026-11-25): the gauge of the Home page (`HomeUsage.
 * effectiveQuota`), GET /auth/me (`User.effectiveQuota`, the caller's own)
 * and the Users page show it with its source, and every check of room
 * (today `quotaUserFor` and `users.quota_bytes`, internal/api/upload.go)
 * goes through `quota.Effective`. A person without a quota of their own
 * whose group gives 50 GB sees 50 GB, and is refused at 50 GB.
 *
 * At 100 %: `block` refuses what would go past the limit (413
 * `quota_exceeded`, as today; reading, downloading and deleting still
 * work), `warn` lets it through and the space goes `over`. Both check at
 * every place that checks room today: upload creation and its end, drop
 * links, "Replace", the components' objects, derived files, restoring from
 * the trash. Two uploads near the limit are decided one after the other
 * (the room is reserved under the same lock as today, internal/reserve).
 *
 * There is no move between spaces in v0.6 (owner's decision, 2026-11-25):
 * a move to a folder of another space stays refused as today (422
 * `fields.parentId` `invalid`), WebDAV MOVE and COPY across spaces answer
 * 502 (RFC 4918). To take a file to another space: copy it (download, then
 * upload it there), then delete it. A move between spaces added later
 * checks the quota and the file type rules of the space it goes to.
 */

/** What happens when a quota is full: refuse uploads, or only warn. */
export type QuotaFullMode = 'block' | 'warn';

/**
 * The quota settings of a person, a group or a team space, as stored
 * (columns `quota_bytes`, `quota_unlimited`, `quota_alert_percent`,
 * `quota_full_mode`). Null means "not set here": inherited as `EffectiveQuota`
 * says.
 *
 * Field rules (422 `validation`, under the field's name in the request,
 * `quota.bytes` and so on):
 *  - `bytes`: null, or 0 to 2^53 - 1 (`invalid`); the page enters gigabytes;
 *  - `unlimited`: a person or a group only (`invalid` on a space); true
 *    requires `bytes: null` (`invalid`);
 *  - `alertPercent`: null or 1 to 100 (`invalid`);
 *  - `fullMode`: null or a `QuotaFullMode` (`invalid`).
 */
export interface QuotaSettings {
	bytes: number | null;
	unlimited: boolean;
	alertPercent: number | null;
	fullMode: QuotaFullMode | null;
}

/** Where the effective limit comes from (see the order above). */
export type QuotaSource = 'own' | 'group' | 'server' | 'none';

/**
 * Where a person or a team space stands: `ok`; `alert` at or past the alert
 * threshold; `full` at or past 100 % with `block` (uploads refused); `over`
 * past 100 % with `warn` (uploads go on). Without a limit: always `ok`.
 */
export type QuotaState = 'ok' | 'alert' | 'full' | 'over';

/** The quota that applies, and where its owner stands. */
export interface EffectiveQuota {
	/** Null: no limit. */
	limitBytes: number | null;
	source: QuotaSource;
	/** Source `group`: the group that gives the limit. */
	groupId?: number;
	alertPercent: number;
	fullMode: QuotaFullMode;
	usedBytes: number;
	state: QuotaState;
}

/**
 * The server's defaults (Administration > Quotas and filtering), read and
 * changed with GET and PATCH /admin/quotas (a partial object, absent fields
 * keep their value; answers the whole object). Keys `quota_default_bytes`
 * (absent: none), `quota_alert_percent` (1 to 100, default 90) and
 * `quota_full_mode` (default `block`). 422 `validation` with `fields`.
 */
export interface QuotaDefaults {
	defaultBytes: number | null;
	alertPercent: number;
	fullMode: QuotaFullMode;
}

/* ---- Teams: file type filtering (#274) ----
 *
 * A rule names an extension (lower case, without the dot: `exe`, `tar.gz`;
 * 1 to 32 characters, no `/`, no dot at either end) or a MIME type (lower
 * case, `application/x-msdownload`, or a family `video/*`; at most 127
 * characters), allowed or denied, for the whole server, a group or a team
 * space. One rule per pattern and place (422 `fields.pattern` `taken`).
 *
 * Where each place's rules apply (owner's decisions, 2026-11-25):
 *  - the server's: everywhere, for everyone, administrators included;
 *  - a team space's: in that space only;
 *  - a group's: only in the personal spaces of its members, never in a team
 *    space nor a mounted space (the groups of the person who owns the
 *    personal space the file lands in);
 *  - a drop link: the server's and those of the space it drops into; the
 *    groups of the link's creator count when that space is their own
 *    personal space (the visitor has no group);
 *  - a mounted space (writable): the server's only.
 *
 * The decision is a pure function of `internal/quota` (or a sibling), tested
 * without database or HTTP: `FileTypeAllowed(rules []FileTypeRule, name,
 * mime string, place FileTypePlace) (allowed bool, rule *FileTypeRule)`,
 * where `place` says the space id, whether it is a team space, and the group
 * ids that count there (none in a team space). An extension matches when the
 * name, in lower case, ends with "." and the pattern; a MIME type when it
 * equals the file's type or its family for `x/*`. The name is the one kept
 * after internal/files cleans it (a final dot or space removed).
 *
 * A MIME rule is judged on the type Orrby deduces from the name
 * (`FileNode.mime`), never on the content: renaming `a.exe` to `a.txt`
 * gets past a rule on `application/x-msdownload`. The page of the rules
 * says so in its help, next to the MIME choice.
 *
 * In this order:
 *  1. the narrow place is the team space's rules, or the groups' rules
 *     (all the groups that count, together); at that place a matching
 *     `deny` refuses, even when another of its rules allows (`deny` wins at
 *     one place);
 *  2. a matching `deny` of the server refuses, unless the narrow place has
 *     an `allow` for the same kind and exactly the same pattern (`exe`
 *     lifts `exe`; a MIME family never lifts an extension, nor `video/*`
 *     lifts `video/mp4`); the server's own `allow` never lifts its `deny`;
 *  3. else allowed: no match anywhere is allowed.
 * So "blocked everywhere but in the IT space" is a `deny exe` of the server
 * and an `allow exe` of the IT space; "everywhere but for IT's people" is
 * the same with the IT group, and works in their personal spaces only.
 *
 * Checked at upload creation (before any byte: 415 `file_type_blocked`), on
 * "Replace", on a rename (`a.txt` to `a.exe`), on drop links and on writable
 * mounted spaces. There is no move between spaces (see "Teams: quotas").
 * The files a component saves or derives into a space (`checkFileTypeIn`, in
 * `addon_blobs.go` and `derived.go`) follow the same rules; the component is
 * told "forbidden" (not a 415). Its own data and the thumbnails and previews
 * are not filtered. Files already there are not touched by a new rule.
 */

export type FileTypeRuleScope = 'server' | 'group' | 'space';
export type FileTypeMatch = 'extension' | 'mime';
export type FileTypeEffect = 'allow' | 'deny';

export interface FileTypeRule {
	id: number;
	scope: FileTypeRuleScope;
	/** Scope `group` only, else null. */
	groupId: number | null;
	/** Scope `space` only (a team space), else null. */
	spaceId: number | null;
	kind: FileTypeMatch;
	pattern: string;
	effect: FileTypeEffect;
	createdAt: string;
}

/**
 * PUT /admin/file-types: the whole list of rules, as the page shows it after
 * its changes (Save button); rules missing from it are deleted, new ones
 * (without `id`) created. Answers `FileTypeRulesResponse`. 422 `validation`
 * with `fields` named `rules.<index>.<field>` (`pattern`: `invalid`,
 * `too_long`, `taken`; `groupId`, `spaceId`: `invalid` for one that does not
 * exist, or a space that is not a team space).
 */
export interface FileTypeRulesRequest {
	rules: Omit<FileTypeRule, 'id' | 'createdAt'>[];
}

/** GET /admin/file-types: every rule, and how many uploads they refused these 30 days (from the audit log). */
export interface FileTypeRulesResponse {
	rules: FileTypeRule[];
	refused30d: number;
}

/* ---- Teams: groups (#272) ----
 *
 * A group gathers people: its access entries (team spaces, folders), its
 * quota as the default of its members, its setting of "Create links". Local
 * groups only until v0.7 (directory groups come from Active Directory and
 * are read-only here: 409 `group_from_directory` on a change of their name
 * or members, and on their deletion: the directory sync owns them).
 * Deleting a local group takes its memberships (foreign key), its access
 * entries (the trigger of migration 00001), its setting of "Create links"
 * (trigger `groups_delete_link_permissions`, 00032) and its file type rules
 * (foreign key, 00032); its members lose at once what it gave them. A group
 * id can be given again, and the new group finds none of the old one's rows
 * (trigger `groups_insert_forget_old_id`).
 *
 * Routes:
 *  GET    /admin/groups       GroupsResponse
 *  GET    /admin/groups/{id}  GroupDetail
 *  POST   /admin/groups       CreateGroupRequest, 201 GroupDetail
 *  PATCH  /admin/groups/{id}  UpdateGroupRequest, GroupDetail
 *  DELETE /admin/groups/{id}  204
 * Field rules: `name` trimmed, 1 to 64 characters (`required`, `too_long`),
 * no control character (`invalid`), unique whatever the case (`taken`).
 * Order of the checks on PATCH: the fields first (422 on the name), then
 * the group (404 `not_found`), then 409 `group_from_directory`, then
 * `taken`, then `memberIds`, then `quota`. `quota` is a `QuotaSettings`
 * (#274, "Teams: quotas"): 422 `fields.quota.<field>` `invalid` for a field
 * outside its rules, `fields.quota` `invalid` for a value that is not one;
 * nothing of the request is written then. A group's quota is the default
 * of each of its members, not a pool they share; it may be `unlimited`.
 * `linkPermission` other than the three settings: 422
 * `fields.linkPermission` `invalid`.
 */

export type GroupSource = 'local' | 'ldap';

export interface Group {
	id: number;
	name: string;
	source: GroupSource;
	/** 1.11.0: present when source is 'ldap'. */
	directoryKind?: DirectoryKind;
	memberCount: number;
	quota: QuotaSettings;
	linkPermission: LinkPermissionSetting;
	createdAt: string;
	/** A synced group the directory no longer lists: since when (#306). */
	directoryMissingSince?: string;
}

/** A member as the group page lists it. */
export interface GroupMember {
	id: number;
	username: string;
	disabled: boolean;
	source: UserSource;
}

/** Where a group has access: a team space's root or a folder of it. */
export interface GroupAccess {
	spaceId: number;
	spaceName: string;
	/** Null: the space's root. */
	nodeId: string | null;
	/** The folder's path from the space root, "" for the root. */
	path: string;
	level: EntryLevel;
}

export interface GroupDetail extends Group {
	members: GroupMember[];
	access: GroupAccess[];
}

export interface GroupsResponse {
	groups: Group[];
}

export interface CreateGroupRequest {
	name: string;
	memberIds?: number[];
	quota?: QuotaSettings;
	linkPermission?: LinkPermissionSetting;
}

/**
 * The fields sent change, the others stay. `memberIds` is the whole new
 * list (422 `fields.memberIds` `invalid` for an account that does not exist).
 */
export interface UpdateGroupRequest {
	name?: string;
	memberIds?: number[];
	quota?: QuotaSettings;
	linkPermission?: LinkPermissionSetting;
}

/* ---- Teams: team spaces (#272) ----
 *
 * A team space is a managed space without an owner (`SpaceKind` `shared`):
 * one per department, with its own quota and the access of its root for
 * people and groups. Creating, renaming and deleting one is for
 * administrators; the people with access see it in the sidebar (GET /spaces).
 *
 * Routes:
 *  GET    /admin/spaces       TeamSpacesResponse
 *  POST   /admin/spaces       CreateTeamSpaceRequest, 201 TeamSpace
 *  PATCH  /admin/spaces/{id}  UpdateTeamSpaceRequest, TeamSpace
 *  DELETE /admin/spaces/{id}  DeleteTeamSpaceRequest, 204
 *  POST   /admin/spaces/{id}/restore   TeamSpace (a deleted space, within its 30 days)
 * 404 `not_found` for a personal or a mounted space, and for PATCH and
 * DELETE of a deleted team space (restore it first). Field rules: `name`
 * trimmed, 1 to 64 characters, no `/` nor control character, unique among
 * the team spaces not deleted, whatever the case (`taken`). On PATCH the
 * name is checked first (422), then the space (404). An entry's level is
 * one of the five `EntryLevel` (422 `fields.access` `invalid` otherwise).
 * `quota` is a `QuotaSettings` (#274, "Teams: quotas") without
 * `unlimited` (422 `fields.quota.unlimited` `invalid`): no `bytes` is no
 * limit, never the server's default for a person; the alert and the mode
 * left out are the server's. Other refused fields as for a group, checked
 * after the space (404). `effectiveQuota.source` is `own` or `none`.
 *
 * Deleting is soft (owner's decision, 2026-11-25), never through anyone's
 * trash. It asks for the space's name typed again (409
 * `space_confirm_mismatch`), then sets `spaces.deleted_at` (migration
 * 00032) and nothing else: files, versions, access entries and quota
 * settings stay as they are. From that moment the space is gone from
 * everywhere but Administration > Team spaces: the sidebar (GET /spaces),
 * the explorer and every node route (404 `not_found`), search, recents,
 * favorites, the history, the links into it (404 `link_unavailable`, as a
 * stopped link), WebDAV, and the overview's figures of people. It counts in
 * nobody's quota (it never did: a team space counts in its own). GET
 * /admin/spaces lists it with `deletedAt` and `purgeAt`; an administrator
 * restores it within 30 days, as it was, access included (409
 * `space_name_taken` when a space of the same name was created since:
 * rename that one first). During the 30 days its trash does not expire and
 * the background jobs (thumbnails, hashes, video previews) leave it alone;
 * a restore brings it all back. After 30 days the hourly sweep purges it:
 * files, blobs, versions, entries, rules, its links and addon saves, then
 * the row, as the trash does. Administrators have Full control in every
 * team space, whatever its entries.
 */

/**
 * The five levels of an effective access. `none` gives nothing and takes
 * nothing away: rights add up and there is no deny, so a person keeps what
 * another entry, a group or the inheritance gives them. A PUT refuses an
 * entry at `none` (422 `fields.entries` `invalid`); an inherited access goes
 * by cutting the inheritance.
 */
export type EntryLevel = 'none' | AccessLevel;

/** A person or a group, as an access entry names it. */
export interface Principal {
	kind: 'user' | 'group';
	id: number;
	/** The username or the group's name, as it is now. */
	name: string;
}

export interface AccessEntry {
	principal: Principal;
	level: EntryLevel;
}

/** An entry as a request sends it (the name is the server's to give). */
export interface AccessEntryRequest {
	principal: { kind: 'user' | 'group'; id: number };
	/** Never `none` (422 `fields.entries` `invalid`). */
	level: AccessLevel;
}

export interface TeamSpace {
	id: number;
	name: string;
	createdAt: string;
	/** Its files, trash and versions included. */
	usedBytes: number;
	/** Its own quota settings (`unlimited` is always false). */
	quota: QuotaSettings;
	effectiveQuota: EffectiveQuota;
	/** The access of its root. */
	access: AccessEntry[];
	/** Null while it is in use; set once deleted (soft deletion, restorable until `purgeAt`). */
	deletedAt: string | null;
	/** `deletedAt` plus 30 days; null while in use. */
	purgeAt: string | null;
}

export interface TeamSpacesResponse {
	spaces: TeamSpace[];
}

/** 422 `fields.access` `invalid` for a person or a group that does not exist, or one named twice. */
export interface CreateTeamSpaceRequest {
	name: string;
	access: AccessEntryRequest[];
	quota?: QuotaSettings;
}

export interface UpdateTeamSpaceRequest {
	name?: string;
	/** The whole new list of the root's entries. */
	access?: AccessEntryRequest[];
	quota?: QuotaSettings;
}

export interface DeleteTeamSpaceRequest {
	/** The space's name, typed again (compared after trimming, whatever the case). */
	confirmName: string;
}

/* ---- Teams: per-folder permissions and effective access (#273) ----
 *
 * Five levels (`EntryLevel`); rights add up as on NTFS: a person gets the
 * highest level among their own entry and their groups', and there is no
 * deny: to take away an inherited access, cut the inheritance. A folder may
 * be hidden from the people without access. Changing a folder's
 * permissions needs `full` ("Full control") on it, or an administrator
 * signed in with a session: with an API token the request is never an
 * administrator's, and the source `admin` of `access.Effective` never
 * applies, whoever owns the token (owner's decision, 2026-11-25). The
 * levels are computed by `internal/access` (Effective, CanSee, Allows),
 * never by a copy.
 *
 * Routes:
 *  GET  /nodes/{id}/access            NodeAccess
 *  PUT  /nodes/{id}/access            UpdateNodeAccessRequest, NodeAccess
 *  GET  /nodes/{id}/access/explain?user={id}   EffectiveAccess (`full` or an administrator)
 *  GET  /principals?q=                PrincipalsResponse (see below)
 *  GET  /admin/users/{id}/access?space={id}    UserAccessResponse
 * 403 `token_not_allowed` with an API token on the four first routes
 * (owner's decision, 2026-11-25; the last one is refused to tokens with
 * every /admin route). 404 `not_found` for a node the caller may not see;
 * 403 `forbidden` below `full` (PUT, explain); 409 `in_trash` for a node in
 * the trash; 503 `space_offline` for the PUT in an offline mounted space
 * (the reads answer from the database).
 *
 * GET /nodes/{id}/access gives the entries (names of people and groups) only
 * to whoever may change them (`NodeAccessManaged`); anyone else who reaches
 * the node gets `NodeAccessOwn`: their own level and no name (owner's
 * decision, 2026-11-25: the entries tell who has access and the groups'
 * names, which GET /principals keeps to `full`).
 *
 * PUT checks, in this order: the node (404, 409), the caller's right (403),
 * the space online (503), then the body (422): a node one may not see
 * answers 404 whatever the body holds.
 *
 * Mounted spaces: a folder's permissions follow its path. A folder deleted
 * on the disk and created again at the same path between two scans keeps
 * its entries and both flags; with a scan in between it is a new node and
 * takes its parent's. A folder found again by its inode only, on a file
 * system without birth times, loses its entries but keeps both flags: it
 * ends closed, never opened to its parent's readers.
 *
 * Hidden folders: hiding takes the name out of every listing, search and
 * count, but someone who may create items in the parent folder can still
 * guess an exact name, since creating or renaming to a name already taken
 * answers 422 `fields.name` `taken` (as NTFS with access-based enumeration;
 * owner's decision, 2026-11-25). Only the existence of the name leaks.
 *
 * `explain?user=` names, in `EffectiveAccess.groups`, only the person's
 * groups that have an entry on the node or on the folders it inherits from
 * (the groups that play on this folder), never all their groups: someone
 * with `full` on one folder must not read everyone's memberships (owner's
 * decision, 2026-11-25). 404 `not_found` for an account that does not exist.
 *
 * GET /principals?q= (owner's decision, 2026-11-25) lets the Permissions
 * window (#273) and the Administration pages (#272) pick a person or a
 * group: at most 20, people (enabled accounts) and groups whose name
 * contains `q` (whatever the case; `q` empty:
 * the first 20 by name), groups first, then by name. Each one: id, name,
 * kind (`Principal`); nothing else (no quota, no member, no address). For
 * whoever has `full` on at least one node, or an administrator; 403
 * `forbidden` for anyone else, 403 `token_not_allowed` with a token;
 * `q` over 64 characters: 422 `fields.q` `too_long`. Its query is written
 * by #273 (internal/db/queries).
 *
 * `access.Explain` is a pure function (tested without database or HTTP): the
 * level, the entry that gives it, and the node where inheritance stops.
 */

export interface InheritedEntry extends AccessEntry {
	/** Where it is set: null for the space's root. */
	fromNodeId: string | null;
	fromName: string;
}

/** GET /nodes/{id}/access for whoever may change the permissions: `full`, or an administrator by session. */
export interface NodeAccessManaged {
	nodeId: string;
	spaceId: number;
	/** Follows the permissions of its parent (column `inherit_acl`). */
	inherit: boolean;
	/** Hidden from the people without access (column `hidden_without_access`). */
	hidden: boolean;
	/** Its own entries; never at `none`. */
	entries: AccessEntry[];
	/** What it inherits while `inherit` is true, nearest first. */
	inherited: InheritedEntry[];
	canChange: true;
	/** The caller's own effective level. */
	level: EntryLevel;
	/** In a mounted space: the permissions follow the folders' paths (see above). */
	mounted: boolean;
}

/** GET /nodes/{id}/access for anyone else who reaches the node: their own level, no name of anyone. */
export interface NodeAccessOwn {
	nodeId: string;
	spaceId: number;
	canChange: false;
	/** `none` only in the answer of a PUT that cut the caller's own access. */
	level: EntryLevel;
}

export type NodeAccess = NodeAccessManaged | NodeAccessOwn;

/**
 * PUT /nodes/{id}/access, the whole new state (Save button). Cutting the
 * inheritance (`inherit` true to false) needs `onCut`: `copy` makes the
 * inherited entries its own, `empty` keeps only its own (422 `fields.onCut`
 * `required`). 422 `fields.entries` `invalid` for a person or a group that
 * does not exist, or one named twice. A change that would leave nobody with
 * `full` is allowed: administrators keep it.
 */
export interface UpdateNodeAccessRequest {
	inherit: boolean;
	hidden: boolean;
	entries: AccessEntryRequest[];
	onCut?: 'copy' | 'empty';
}

/** GET /principals?q=: at most 20 people and groups for a picker. */
export interface PrincipalsResponse {
	principals: Principal[];
}

/**
 * Why a person has a level: an entry (theirs or a group's), the space's
 * owner, an administrator (by session only: never for a request with an API
 * token), or nothing.
 */
export type EffectiveAccessSource =
	| { kind: 'entry'; principal: Principal; fromNodeId: string | null; fromName: string }
	| { kind: 'owner' }
	| { kind: 'admin' }
	| { kind: 'none' };

export interface EffectiveAccess {
	userId: number;
	nodeId: string;
	level: EntryLevel;
	source: EffectiveAccessSource;
	/** The folder where inheritance stops on the way up, null when it reaches the root. */
	stopsAt: { nodeId: string; name: string } | null;
	/** The person's groups that have an entry on this node or above it, for the sentence "member of …"; never their other groups. */
	groups: { id: number; name: string }[];
	/** The node is hidden from this person. */
	hidden: boolean;
}

/** "On the other folders": the folders of a space with their own entries, and the person's level on each. */
export interface UserAccessResponse {
	items: {
		spaceId: number;
		nodeId: string | null;
		name: string;
		path: string;
		level: EntryLevel;
	}[];
}

/* ---- Teams: password rules and one's own password (#275) ----
 *
 * Two rules, one for the accounts and one for the links' passwords, set in
 * Administration > Security. Defaults unchanged from 0.5.0: accounts at
 * least 10 characters of any kind, links at least 8 with the four kinds.
 * Keys `password_accounts_min_length`, `password_accounts_upper`, `_lower`,
 * `_digit`, `_special`, and the same with `password_links_`; minimum
 * length 8 to 128 (both), `1` required and `0` not; the longest password
 * stays 256 characters.
 *
 * One pure function for both (`internal/auth`, replacing ValidatePassword
 * and sharing.PasswordStrong; tested without database or HTTP), with its
 * mirror in the browser for the setup, the Users page, the Account page and
 * the links: `CheckPassword(rule PasswordRule, pw string) FieldCode | ""`,
 * in this order: `required`, `too_short`, `too_long`, `weak` (a required
 * kind is missing). The kinds: an upper-case letter (Lu), a lower-case
 * letter (Ll), a decimal digit (Nd), and a special character (anything
 * neither a letter nor a number, a space included).
 *
 * The rule applies when a password is set or changed (setup, an
 * administrator's reset, the person's own change, a link's password). An
 * older password that no longer follows it is never refused: at sign-in
 * the server checks it (the only moment it sees it), records the date in
 * `users.password_outside_rule_at`, and while key `password_flag_outside_rule`
 * is `1` (default) the person is asked to change it (`User.passwordChangeAsked`);
 * the next change clears the date. Relaxing the rule clears it at the next
 * sign-in.
 *
 * Routes:
 *  GET   /auth/password-rules      PasswordRules (no session needed: the setup and the sign-in read it)
 *  GET   /admin/password-rules     AdminPasswordRules
 *  PATCH /admin/password-rules     Partial<PasswordRules> & { followDirectory? } (nested objects whole), AdminPasswordRules
 *  POST  /account/password         ChangePasswordRequest, 204
 */

export interface PasswordRule {
	/** 8 to 128 (422 `invalid`). */
	minLength: number;
	/**
	 * At least this many kinds of character out of the four (upper, lower,
	 * digit, special), 0 to 4 (422 `invalid` on `<rule>.minKinds`); it adds up
	 * with the kinds required one by one. A rule sent without it keeps its own
	 * (key `password_<rule>_min_kinds`, default 0).
	 */
	minKinds: number;
	upper: boolean;
	lower: boolean;
	digit: boolean;
	special: boolean;
}

export interface PasswordRules {
	accounts: PasswordRule;
	links: PasswordRule;
	/** Ask a person whose password no longer follows the rule to change it (key `password_flag_outside_rule`). */
	flagOutsideRule: boolean;
}

/**
 * The accounts' rule and the directory (#307). Only the rule of the local
 * accounts can follow the directory's (a directory account's password is
 * judged by the directory itself), never the links' one.
 *
 * `followDirectory` (key `password_follow_directory`, default false): while
 * true, each synchronisation that reads the domain's rule makes it the
 * accounts' rule, and an `accounts` rule sent in a PATCH is ignored. The
 * mapping is a pure function (`auth.RuleFromDirectory`): the domain's
 * `minPwdLength` bounded to 8 to 128, `minKinds` 3 when the domain asks for
 * complexity (DOMAIN_PASSWORD_COMPLEX, bit 1 of `pwdProperties`) and 0
 * otherwise, no kind required by name. Turning it on takes the last reading
 * at once and needs a directory component to be added (422
 * `fields.followDirectory` `invalid` otherwise; turning it off is always
 * possible). Not following, the reading is only kept (`directory`). Each
 * change the directory makes to the rule is a journal line,
 * `directory.password_rule` (details `setting` "accounts_rule", `old` and `new`, as
 * `min_length=12 min_kinds=3`).
 */
export interface DirectoryPasswordRule {
	/** The domain's minimum length as read, before the bounds of 8 to 128. */
	minLength: number;
	/** The domain asks for complexity. */
	complex: boolean;
	/** ISO 8601, when it was read. */
	readAt: string;
}

/** GET and PATCH /admin/password-rules (GET /auth/password-rules gives `PasswordRules` alone). */
export interface AdminPasswordRules extends PasswordRules {
	followDirectory: boolean;
	/** The last rule read from the directory, null until one was. */
	directory: DirectoryPasswordRule | null;
	/** A directory component (LDAP) is added: the case can be turned on. */
	directoryAvailable: boolean;
}

/**
 * POST /account/password: a person changes their own password (local
 * accounts; 409 `not_local` for a directory account). 422
 * `fields.newPassword` with the account rule's code, before the current
 * password is checked. 403 `wrong_password` for a wrong `currentPassword`.
 * Wrong current passwords are counted like the other re-checks of the
 * password (`reauth`, as for turning on two-step sign-in), not by the
 * sign-in's limiter (owner's decision, 2026-11-25):
 *  - per session, 5 over 15 minutes: the wrong one that uses the last try
 *    closes the session, 401 `unauthenticated` (the cookie is cleared, back
 *    to the sign-in). A stolen session thus never blocks the owner's others;
 *  - per account, a wide cap of 50 an hour against a swarm of sessions:
 *    429 `rate_limited` with Retry-After, even with the right password.
 * The change is written only while the password checked is still the one
 * in force and the session still exists: of two changes at once, one wins,
 * the other gets 409 `password_changed` (or 401 if the winner ended its
 * session). Ends every other session of the account (the current one
 * stays), revokes every API token of the account, and clears
 * `passwordChangeAsked`. Never reachable with an API token.
 *
 * Tokens and passwords (owner's decision, 2026-11-25): three changes revoke
 * every API token of the account, always, with no box to tick, in the
 * transaction of the change: this change of one's own password, an
 * administrator's reset (PATCH /admin/users/{id} with `password`) and the
 * disabling of the account (`disabled: true`).
 */
export interface ChangePasswordRequest {
	currentPassword: string;
	newPassword: string;
}

/* ---- Teams: personal API tokens (#276) ----
 *
 * A token lets a script, a sync tool or a WebDAV client act as its person
 * without their password. It is shown once at its creation: `orrby_`
 * followed by 43 base64url characters (32 random bytes); the server keeps
 * its SHA-256 only (column `token_hash`). 90 days by default, one year at
 * most, never "never" (owner's decision, 2026-11-25).
 *
 * Use: `Authorization: Bearer <token>` on /api/v1/, read without a cookie.
 * The checks, in this order, before the route's own (owner's decision,
 * 2026-11-25):
 *  1. a session cookie and an `Authorization` header in the same request:
 *     400 `bad_request`, before anything else;
 *  2. `Authorization: Bearer orrby_…` without a cookie: the same-origin
 *     check of cookie sessions (`checkOrigin`) is skipped, and only then;
 *     any other `Authorization` (`Basic` included) on /api: 401
 *     `unauthenticated`;
 *  3. a token unknown, expired or revoked, or whose account is disabled:
 *     401 `unauthenticated`, never a fall back on a cookie (the failures
 *     are rate limited per address: 429 `rate_limited` for an unknown
 *     token once an address made 30 failures in 15 minutes; a good token
 *     is looked up first and never blocked by them);
 *  4. a route a token never reaches: 403 `token_not_allowed` (below);
 *  5. the method: a `read` token is accepted on GET, HEAD, OPTIONS and
 *     PROPFIND only, a list of what is allowed, never of what is not: any
 *     other method (POST, PUT, PATCH, DELETE, and WebDAV's MKCOL, MOVE,
 *     COPY, PROPPATCH, LOCK, UNLOCK…) is 403 `token_read_only`;
 *  6. the route's own checks, as the token's person who is never an
 *     administrator.
 *
 * A request made with a token is never an administrator's, even with an
 * administrator's token: `sess.user.IsAdmin` is false for the whole
 * request, and the source `admin` of `access.Effective` never applies (so
 * a stolen token of an administrator reaches no team space they have no
 * entry on). Administration is done with a session only.
 *
 * Routes a token never reaches (403 `token_not_allowed`): /admin/*,
 * /account/*, /auth/*, /setup/*; POST /links and PATCH /links/{id} (a
 * stolen token must not leave links behind that outlive its revocation);
 * PUT /nodes/{id}/access and GET /principals (permissions are changed by a
 * person, never a script); the devices' WebSocket
 * (/addons/devices/ws, which checks a cookie session again and again). A lost token never reaches the administration,
 * nor turns into a password, another token, a link or a permission.
 *
 * Two-step sign-in does not apply to a token: it was needed to create it.
 * `last_used_at` is written at most once a minute. An administrator's
 * reset, the disabling of the account and the person's own change of
 * password revoke every token of the account (see "password rules").
 *
 * WebDAV (#279) takes a token, never the account's password: Basic
 * authentication with the username and the token as the password (401
 * when the username is not the token's person); a `read` token mounts
 * read-only (the methods above).
 *
 * Routes:
 *  GET    /account/tokens        ApiTokensResponse (the caller's)
 *  POST   /account/tokens        CreateApiTokenRequest, 201 CreateApiTokenResponse
 *                                (`Cache-Control: no-store`: the secret is in it)
 *  DELETE /account/tokens/{id}   204 (revokes; 404 for another person's)
 *  GET    /admin/tokens          AdminApiTokensResponse (everyone's)
 *  DELETE /admin/tokens/{id}     204 (revokes anyone's)
 * A revoked or expired token stays listed 30 days, then goes.
 */

/** `read`: GET, HEAD, OPTIONS and PROPFIND only; `read_write` also uploads, changes and deletes. Never the administration nor an administrator's powers. */
export type ApiTokenScope = 'read' | 'read_write';

export type ApiTokenState = 'active' | 'expired' | 'revoked';

export interface ApiToken {
	id: number;
	name: string;
	scope: ApiTokenScope;
	state: ApiTokenState;
	createdAt: string;
	expiresAt: string;
	lastUsedAt: string | null;
	revokedAt: string | null;
}

export interface AdminApiToken extends ApiToken {
	user: { id: number; username: string };
}

export interface ApiTokensResponse {
	tokens: ApiToken[];
}

export interface AdminApiTokensResponse {
	tokens: AdminApiToken[];
}

/**
 * Field rules (422 `validation`): `name` trimmed, 1 to 80 characters
 * (`required`, `too_long`), no control character (`invalid`); `scope` a
 * `ApiTokenScope` (`invalid`); `expiresInDays` 1 to 366, default 90
 * (`invalid`, `too_long`). 409 `tokens_too_many` past 50 active tokens for
 * one account.
 */
export interface CreateApiTokenRequest {
	name: string;
	scope: ApiTokenScope;
	expiresInDays?: number;
}

/** The token itself, in `secret`, this once; never again. */
export interface CreateApiTokenResponse {
	token: ApiToken;
	secret: string;
}

/* ---- Teams: the audit log (#277) ----
 *
 * Who did what, to what, from where, when: sign-ins and their failures,
 * accounts, groups, team spaces, permissions, quotas, file type rules,
 * settings, storage, mounted spaces, components, links, tokens. Written in
 * the same transaction as the action (`internal/audit.Record`), never with
 * a file's content nor a secret. Administrators only; kept 180 days by
 * default (key `audit_retention_days`, 30 to 3650), purged once a day.
 * Names are kept as they were (a deleted account, group or space stays
 * readable); a group is told by its name, never joined to the groups of
 * today (a group id can be given again).
 *
 * Routes:
 *  GET   /admin/audit?actor=&area=&space=&from=&to=&before=   AuditResponse (100 lines a page)
 *  GET   /admin/audit.csv?<same filters>                       text/csv, the whole selection (at most 100,000 lines)
 *  GET   /admin/audit/settings                                 AuditSettings
 *  PATCH /admin/audit/settings                                 AuditSettings (422 `fields.retentionDays` `invalid`)
 * `actor` a person's id, `area` an `AuditArea`, `space` a space id, `from`
 * and `to` ISO dates (to excluded), `before` the `nextBefore` of the page
 * before. 422 `validation` for a filter that does not parse.
 */

/** The actions, as internal/audit lists them (TestActionsMatchTheWebContract). */
export type AuditAction =
	| 'auth.login'
	| 'auth.login_failed'
	| 'auth.logout'
	| 'auth.password_change'
	| 'auth.two_factor_on'
	| 'auth.two_factor_off'
	| 'user.create'
	| 'user.update'
	| 'user.password_reset'
	| 'user.disable'
	| 'user.enable'
	| 'user.delete'
	| 'user.delete_started'
	| 'user.quota'
	| 'group.create'
	| 'group.rename'
	| 'group.delete'
	| 'group.member_add'
	| 'group.member_remove'
	| 'group.quota'
	| 'group.update'
	| 'space.create'
	| 'space.rename'
	| 'space.delete'
	| 'space.quota'
	| 'space.access'
	| 'space.restore'
	| 'space.purge'
	| 'node.access'
	| 'link.create'
	| 'link.update'
	| 'link.disable'
	| 'token.create'
	| 'token.revoke'
	| 'account.export'
	| 'account.import'
	| 'setting.update'
	| 'setting.file_type_add'
	| 'setting.file_type_remove'
	| 'setting.setup'
	| 'storage.update'
	| 'mount.add'
	| 'mount.update'
	| 'mount.remove'
	| 'addon.add'
	| 'addon.remove'
	| 'addon.update'
	| 'addon.access'
	| 'share.update'
	| 'share.forget'
	| 'directory.admin_granted'
	| 'directory.admin_revoked'
	| 'directory.conflict_ignored'
	| 'directory.sync_held'
	| 'directory.sync_forced'
	| 'directory.conflict_linked'
	| 'directory.sync_run'
	| 'directory.rights_imported'
	| 'directory.sso_refused'
	| 'directory.sso_linked'
	| 'directory.sso_unlinked'
	| 'directory.ldap_tested'
	| 'directory.ldap_secret_set'
	| 'directory.ldap_secret_cleared'
	| 'directory.sso_linked_auto'
	| 'directory.sso_relinked_auto'
	| 'directory.entra_tested'
	| 'directory.entra_secret_set'
	| 'directory.entra_secret_cleared'
	| 'directory.entra_secret_expiring'
	| 'directory.password_rule'
	| 'upload.refused'
	| 'backup.download'
	| 'backup.folder'
	| 'backup.schedule'
	| 'backup.archive_download'
	| 'backup.restore'
	| 'backup.offsite_settings'
	| 'backup.offsite_copy'
	| 'storage.move_started'
	| 'storage.move_paused'
	| 'storage.move_resumed'
	| 'storage.move_problems_approved'
	| 'storage.move_cancelled'
	| 'storage.move_failed'
	| 'storage.move_switched'
	| 'storage.old_erased'
	| 'storage.old_forgotten'
	| 'storage.files_encryption_started'
	| 'storage.files_decryption_started'
	| 'storage.files_crypt_paused'
	| 'storage.files_crypt_resumed'
	| 'storage.files_encryption_finished'
	| 'storage.files_decryption_finished'
	| 'storage.files_crypt_problems_approved'
	| 'storage.files_key_exported'
	| 'storage.files_key_imported'
	| 'storage.files_key_refused';

/** The "Kind of action" filter: the part of the action before the dot. */
/** GET /admin/users/{id}/shares (1.9.0, administrators): what the account shares before it is deleted, the calendars and lists, and the distinct enabled accounts they reach, the account left out. */
export interface UserSharesSummary {
	objects: number;
	people: number;
}

export type AuditArea =
	| 'auth'
	| 'user'
	| 'group'
	| 'space'
	| 'node'
	| 'link'
	| 'token'
	| 'account'
	| 'setting'
	| 'storage'
	| 'mount'
	| 'addon'
	| 'share'
	| 'directory'
	| 'upload'
	| 'backup';

/** What an action was done to (internal/audit.TargetKind). */
export type AuditTargetKind =
	| 'user'
	| 'group'
	| 'space'
	| 'node'
	| 'link'
	| 'token'
	| 'setting'
	| 'addon'
	| 'storage'
	| 'mount';

export interface AuditEvent {
	id: number;
	at: string;
	/** Null: nobody signed in (a failed sign-in for an unknown name, a link's visitor, the server). */
	actor: { id: number; name: string } | null;
	action: AuditAction;
	target: { kind: AuditTargetKind; id: string; label: string } | null;
	space: { id: number; name: string } | null;
	/** The client's address as the server sees it. */
	ip: string;
	/** Small facts (an old and a new value); never a content nor a secret. */
	details: Partial<Record<AuditDetailKey, string | number | boolean | null>>;
}

/**
 * The keys `details` may use, a closed list (internal/audit.DetailKeys,
 * TestDetailKeysMatchTheWebContract): the server refuses any other key, so
 * that no line holds a secret under a name nobody thought of. A name that
 * changes (a setting's, a component's) is a value, under `setting`. The
 * server also refuses a value that starts with `orrby_` (a token), and
 * keeps the values of a setting only when it is not a secret (`smtp_pass`
 * is logged with its name only). `old` and `new` go with `setting` only.
 * A failed sign-in under a name no account has keeps no name at all (it
 * may be a password typed in the wrong field): `actor` and `target` are
 * null, `details.reason` is `unknown_name`, and the address stays.
 */
export type AuditDetailKey =
	| 'name'
	| 'old_name'
	| 'new_name'
	| 'level'
	| 'old_level'
	| 'new_level'
	| 'bytes'
	| 'old_bytes'
	| 'new_bytes'
	| 'unlimited'
	| 'percent'
	| 'mode'
	| 'scope'
	| 'kind'
	| 'pattern'
	| 'effect'
	| 'setting'
	| 'old'
	| 'new'
	| 'count'
	| 'days'
	| 'reason'
	| 'ip_kind'
	| 'target'
	| 'member'
	| 'group'
	| 'enabled'
	| 'read_only'
	| 'created'
	| 'updated'
	| 'disabled'
	| 'reenabled'
	| 'missing'
	| 'conflicts'
	| 'groups_created'
	| 'groups_updated'
	| 'held'
	| 'folders'
	| 'files'
	| 'addons'
	| 'items'
	| 'encrypted'
	| 'added'
	| 'unchanged'
	| 'skipped'
	| 'trashed'
	| 'cancelled'
	| 'replaced'
	| 'objects'
	| 'frequency'
	| 'weekday'
	| 'time'
	| 'keep'
	| 'passphrase_changed'
	| 'endpoint'
	| 'bucket'
	| 'prefix'
	| 'path_style'
	| 'keys_changed'
	| 'trigger'
	| 'ok'
	| 'sent'
	| 'removed'
	| 'warnings'
	| 'protection'
	| 'unprotected'
	| 'no_passphrase'
	| 'passphrase_removed'
	| 'from'
	| 'to'
	| 'toBucket'
	| 'by'
	| 'key'
	| 'seconds'
	| 'problems'
	| 'issuer'
	| 'versioning'
	| 'direction'
	| 'versionsRemoved'
	| 'versionsKept'
	| 'approved'
	| 'keyId';

export interface AuditResponse {
	events: AuditEvent[];
	/** The `before` of the next page, null at the end. */
	nextBefore: number | null;
}

export interface AuditSettings {
	/** The retention asked, in days. */
	retentionDays: number;
	/**
	 * The retention the hourly clean-up keeps now (answers only): a lowered
	 * retention takes effect 7 days after the change, a raised one at once.
	 */
	inForceDays?: number;
	/** While a lowering waits, the day it takes effect; null otherwise (answers only). */
	pendingFrom?: string | null;
}

/* ---- Teams: the overview of the server (#278) ----
 *
 * GET /admin/overview (read only): the disk, what takes the room, who takes
 * the most, the quotas past their threshold, and the alerts of the storage
 * report (`CheckFinding`).
 */

export interface OverviewEntry {
	/** A person (`user`), a group (`group`, the sum of its members' personal spaces) or a team space (`space`). */
	kind: 'user' | 'group' | 'space';
	id: number;
	name: string;
	usedBytes: number;
	/** Null: no limit (always null for a group). */
	limitBytes: number | null;
	state: QuotaState;
}

export interface AdminOverview {
	disk: {
		totalBytes: number;
		usedBytes: number;
		freeBytes: number;
		/** Growth of the files these 30 days, null until 30 days of history exist. */
		growth30dBytes: number | null;
	};
	/** Where the room goes: personal spaces, team spaces, old versions and trash. */
	split: { personalBytes: number; teamBytes: number; versionsAndTrashBytes: number };
	/** The 10 largest of each kind. */
	topUsers: OverviewEntry[];
	topGroups: OverviewEntry[];
	teamSpaces: OverviewEntry[];
	/**
	 * What all the team spaces count, trash included: the sum of their lines
	 * and of their quotas (`split.teamBytes` leaves the trash out, the split
	 * counting it apart). The total of the card of the team spaces (#298).
	 */
	teamSpacesBytes: number;
	/** People and team spaces at `alert`, `full` or `over`. */
	watch: OverviewEntry[];
	/** Uploads refused these 30 days: by a quota, by a file type rule. */
	refused30d: { quota: number; fileType: number };
	findings: CheckFinding[];
	/** 1.4: the last automatic backup failed; null when it did not. Absent in older answers. */
	backup_alert?: BackupAlert | null;
}

/* ---- Teams: the pages of Administration ----
 *
 * The tabs of v0.6 are listed once, in web/src/lib/admin/tabs.ts, each
 * with `shown: false` until its issue turns it on: Overview (#278), Groups
 * and Team spaces (#272), Quotas and filtering (#274), Security (#275,
 * #276), Journal (#277). A hidden tab's page answers 404.
 *
 * Hiding a tab is a comfort of display, never a protection: the browser
 * hides a page that is not finished, nothing more. Every route a tab calls
 * refuses by itself on the server (`requireAdmin` under /admin, the checks
 * of each route elsewhere), shown tab or not; no issue relies on `shown:
 * false` to keep anyone out.
 *
 * The Security tab has two panels, each in its own file: the password
 * rules (`SecurityPasswords.svelte`, #275) and everyone's API tokens
 * (`SecurityTokens.svelte`, #276), under web/src/lib/components/admin/
 * security/. Only #275 turns the tab on; the tokens panel shows nothing
 * until #276 fills it.
 */

/**
 * The operations of the API, one method per endpoint. Methods reject with an
 * ApiError (client.ts) on any error answer.
 *
 *  GET    /setup/status        setupStatus
 *  POST   /setup/verify-code   verifySetupCode (204; setup code)
 *  GET    /setup/mounts        setupMounts     (setup code)
 *  POST   /setup/test-storage  testStorage     (setup code)
 *  POST   /setup/checkup       setupCheckup    (setup code; the recap step)
 *  POST   /setup               setup           (201; setup code)
 *  POST   /auth/login          login
 *  POST   /auth/login/2fa      loginCode       (two-step sign-in: the code step)
 *  GET    /auth/2fa            twoFactorStatus
 *  POST   /auth/2fa/setup      twoFactorSetup  (password)
 *  POST   /auth/2fa/enable     twoFactorEnable (first code; ends the other sessions)
 *  POST   /auth/2fa/recovery-codes twoFactorRecoveryCodes (password and code, like disable)
 *  POST   /auth/2fa/disable    twoFactorDisable (204; password and code; ends the other sessions)
 *  POST   /auth/confirm        confirm         (204; #329, password and code)
 *  POST   /auth/confirm/sso    confirmSso      (200 { url }; #329)
 *  POST   /auth/logout         logout          (204)
 *  GET    /auth/me             me              (401 without a session; v0.2: `addons`)
 *  GET    /home?recent=N       home            (Phase 5: the home page)
 *  POST   /admin/checkup       adminCheckup    (admin only)
 *  GET    /admin/about         adminAbout      (admin only; 401, 403)
 *  GET    /admin/settings      adminSettings   (admin only; 401, 403)
 *  PATCH  /admin/settings      updateAdminSettings (admin only; 422 homeDiskForQuotaUsers, timeZone, and the read-only fields)
 *  PUT    /admin/base-url      setBaseUrl          (admin only, recent confirmation; 409 base_url_from_env, 422 baseUrl)
 *  GET    /admin/storage       adminStorage    (admin only)
 *  PUT    /admin/storage/s3/keys saveS3Keys    (admin only; 409 vault_locked, backend_locked)
 *  POST   /admin/storage/vault/reset resetVault (admin only; 409 vault_changed)
 *  GET    /admin/storage/move  storageMove     (1.10.0, admin only; the move and the old storage)
 *  POST   /admin/storage/move/check checkStorageMove (admin only; 422 validation)
 *  POST   /admin/storage/move  startStorageMove (202, admin only, confirmed; 409 storage_move_running, 422 move_refused)
 *  POST   /admin/storage/move/{pause,resume,retry} (admin only; 409 move_bad_state)
 *  POST   /admin/storage/move/{cancel,approve} (admin only, confirmed)
 *  GET    /admin/storage/move/problems storageMoveProblems (admin only; 100 per page)
 *  POST   /admin/storage/old/{erase,forget} (admin only, confirmed), /old/remind-later
 *  POST   /admin/storage/mounts addMount       (201, admin only; 422 path, name, access.<i>.*)
 *  PATCH  /admin/storage/mounts/{id} updateMount (admin only)
 *  DELETE /admin/storage/mounts/{id} removeMount (204, admin only; 409 mount_confirm)
 *  POST   /admin/storage/mounts/{id}/rescan rescanMount (202, admin only)
 *  GET    /admin/users         listUsers       (admin only)
 *  POST   /admin/users         createUser      (201, admin only)
 *  PATCH  /admin/users/{id}    updateUser      (admin only)
 *  DELETE /admin/users/{id}    deleteUser      (204, admin only; 409 self_action, last_admin, user_deletion_running)
 *  GET    /spaces              listSpaces
 *  GET    /spaces/{id}/children listRoot
 *  GET    /nodes/{id}          getNode
 *  GET    /nodes/{id}/children listFolder
 *  POST   /nodes               createFolder    (201)
 *  PATCH  /nodes/{id}          updateNode
 *  POST   /nodes/copy          copyNodes       (201 `{ nodes }`, or 202 `{ task }` for a large copy)
 *  DELETE /nodes/{id}          trashNode       (204)
 *  GET    /trash               listTrash
 *  POST   /nodes/{id}/restore  restoreNode     (may take "name (2)" if the name is used again)
 *  DELETE /trash/{id}          deleteForever   (204; a top-level trash item only)
 *  DELETE /trash               emptyTrash      (204)
 *  GET    /nodes/{id}/download downloadUrl     (not a JSON call: a link; Range supported)
 *  POST   /zip                 prepareZip      (body ZipRequest; what the zip holds and its token;
 *                                              422 `zip_too_large` over the limits)
 *  GET    /zip/{token}         zipUrl          (not a JSON call: a link; a zip made while it is sent)
 *  GET    /nodes/{id}/thumbnail?size=256|1024 thumbnailUrl (Phase 4; a link to a JPEG or PNG;
 *                                              404 `thumbnail_unavailable` when there is none)
 *  GET    /nodes/{id}/content  contentUrl      (Phase 4; a link, Range supported; `?as=svg` for an
 *                                              SVG as a picture; `inline` only
 *                                              for PNG, JPEG, GIF, WebP, AVIF and PDF, and
 *                                              `text/plain; charset=utf-8` for any text: code,
 *                                              Markdown, JSON, HTML and SVG are always served as
 *                                              text; anything else is an attachment)
 *
 * v0.2, first wave (501 `not_implemented` on the server until each issue lands):
 *  GET    /admin/addons        adminAddons     (admin only; #118)
 *  GET    /admin/addons/{id}/impact addonImpact (admin only; 404 addon_not_found; #118)
 *  GET    /admin/addons/{id}/settings addonSettings (admin only; 404 addon_not_found, 409 addon_not_configurable, 409 addon_not_added)
 *  PUT    /admin/addons/{id}/settings saveAddonSettings (the whole object; the same refusals, 400 bad_request, 422 validation)
 *  POST   /admin/addons/apply  applyAddons     (admin only; 409 addon_busy, 422 addon_confirm_mismatch; 403 confirm_required with an erase; #118)
 *  GET    /search?q=&cursor=&limit= search     (400 search_query_too_short; #121)
 *  GET    /favorites           listFavorites   (#131)
 *  GET    /tasks?since=        listTasks       (the caller's own tasks; 422 since; #228)
 *  POST   /tasks/{id}/cancel   cancelTask      (204; 404, 409 conflict; #228)
 *  POST   /tasks/{id}/retry    retryTask       (404, 409 conflict, 429 too_many_tasks; #228)
 *  PUT    /favorites/{nodeId}  addFavorite     (204; #131)
 *  DELETE /favorites/{nodeId}  removeFavorite  (204; #131)
 *  GET    /recent?cursor=&limit= listRecent    (#131)
 *  GET    /nodes/{id}/links    nodeLinks       (#123)
 *  GET    /nodes/{id}/archive  listArchive     (415 archive_unsupported, 413 archive_too_large; #130)
 *
 * v0.2, second wave (#133; 501 `not_implemented` until each issue lands):
 *  GET    /storage/report?space=&olderThan= storageReport (404, 503 space_offline; #135)
 *  GET    /storage/folders/{id} storageFolder  (404, 503 space_offline; #135)
 *  GET    /storage/duplicates?space=&cursor= storageDuplicates (#135)
 *  PUT    /home/layout         saveHomeLayout  (422 template, blocks; #138)
 *
 * Version history (the `history` component):
 *  GET    /addons/history/spaces/{id}/children?at= historyChildren (folderId null)
 *  GET    /addons/history/nodes/{id}/children?at= historyChildren
 *  GET    /addons/history/nodes/{id}/versions historyVersions (404 for a folder)
 *  GET    /addons/history/nodes/{id}/versions/{v}/content and /download historyVersionUrl
 *                                              (links; Range, Last-Modified and the headers of
 *                                              /nodes/{id}/content and /download, ?as=svg on content;
 *                                              without read: 404 content, 403 download; 410 version_gone)
 *  GET    /addons/history/spaces/{id}/activity?folder=&from=&to=&limit= historyActivity
 *  POST   /addons/history/nodes/{id}/versions/{v}/restore restoreVersion (403, 409 in_trash,
 *                                              410 version_gone, 413 quota_exceeded)
 *  POST   /addons/history/restore restoreToDate (403, 409 plan_changed, restore_busy, 422 not_then,
 *                                              413 restore_too_large, quota_exceeded)
 *  POST   /addons/history/count historyCount ({ nodeIds }), historyCountTrash ({ trash: true })
 *  restore and count: 429 rate_limited with Retry-After past 2 dry runs or counts, or 1 restore,
 *                                              at once per account, or 2 restores at once on the server
 *  GET    /addons/history/usage historyUsage
 *  Every one: 422 validation, 404, 409 history_unavailable (mounted space), in that order;
 *  children and restore: 422 before_floor (with `floor`).
 *
 * v0.5, share and drop links (#245, #246; 501 `not_implemented` until each issue lands).
 * The owner's side, behind a session (requireUser; the admin routes requireAdmin):
 *  POST   /links               createLink      (201; 403, 404, 409 vault_locked, 422)
 *  GET    /links?kind=&node=&cursor= listLinks (the caller's own links, every state)
 *  PATCH  /links/{id}          updateLink      (404, 409 link_disabled, 422)
 *  POST   /links/{id}/disable  disableLink     (204, for good; 204 again on a disabled link)
 *  GET    /links/{id}/url      linkUrl         (the owner only; 404, 409 link_disabled, link_url_lost or vault_locked)
 *  GET    /links/{id}/received?cursor= linkReceived (drop links; 404; 422 on a share link)
 *  GET    /admin/links?kind=&cursor= adminListLinks (admin only; every account's links)
 *  POST   /admin/links/{id}/disable adminDisableLink (204; admin only)
 * The visitor's side, without a session (linkHeaders, then requireLink: 404 link_unavailable,
 * then 401 link_password_required, before anything else):
 *  GET    /public/{token}      publicLink      (answers before the password is given)
 *  POST   /public/{token}/password publicLinkPassword (204 and the cookie; 403; 429 past 10
 *                                              wrong tries per address or 50 per link, or 30
 *                                              right ones per address, in 15 minutes)
 *  GET    /public/{token}/children?folder= publicChildren (share of a folder; 429 past 600 per
 *                                              address in 15 minutes; cut at 5,000 items)
 *  GET    /public/{token}/download?node= publicDownloadUrl (a link; Range; `node` omitted:
 *                                              the shared file; counts once per visitor and
 *                                              file, then its ticket, see CountsDownload)
 *  GET    /public/{token}/zip?folder= publicZipUrl (a link; the shared folder or one below it;
 *                                              counts once; 422 zip_too_large as POST /zip;
 *                                              503 busy past 1 zip per link or 2 for all
 *                                              links; 429 past 10 per address in 15 minutes)
 *  GET    /public/{token}/thumbnail?node=&size= publicThumbnailUrl (a link; never counts)
 *  GET    /nodes/{id}/related?path= relatedUrl (1.5.0; a file next to a .gltf, or, for an .obj, only a .mtl of its own folder of 1 MiB at most, 404 otherwise)
 *  GET    /public/{token}/related?node=&path= publicRelatedUrl (1.5.0; inside the link; never counts)
 *  GET    /public/{token}/content?node=&as= publicContentUrl (a link; the rules of
 *                                              /nodes/{id}/content; counts as the download
 *                                              does, with the same ticket)
 *  POST, HEAD, PATCH, DELETE /public/{token}/upload[/{id}] publicUploadEndpoint (drop links: tus
 *                                              1.0 as /upload, metadata `filename` and
 *                                              `uploaderName`; "name (2).ext"; 413 too_large,
 *                                              quota_exceeded; 429 past 60 creations an hour per
 *                                              link; a visitor resumes only the uploads it made;
 *                                              a complete file: HEAD and last PATCH answer
 *                                              `Orrby-Upload-Complete: 1` (UPLOAD_COMPLETE_HEADER),
 *                                              never `Orrby-Node-Id`; 503 `busy` + `Retry-After`
 *                                              while a big file reaches S3, as /upload)
 * The drop links' upload route (#246, owner's decision, 2026-11-23):
 *  - its refusals carry the same JSON error body as /upload (`{"error":{"code":…}}`), so that
 *    the client tells `too_large` (the link's maxFileBytes, checked at the creation; the
 *    storage's largest object) from `quota_exceeded` (the quota of the space's owner, or the
 *    server's disk, told as the quota); `Upload-Length` is required (no deferred length);
 *  - the link is checked at every request (POST, HEAD, PATCH, DELETE): any state but `active`
 *    is 404 `link_unavailable`; an upload made under a link is continued, read or cancelled
 *    only through that link, never through another one nor through /upload, and an upload
 *    of /upload never through a link; 429 `rate_limited` with `Retry-After` past 60
 *    creations an hour per link or 120 per address;
 *  - `uploaderName` is trimmed, its control and invisible characters removed, cut at 80
 *    characters, never written in a log; the file counts in the quota of the space's owner.
 * The public routes that read or write content (download, zip, thumbnail, content, upload) also
 * need the storage (requireStorage, 503 storage_unavailable).
 */
export interface Api extends FilesCryptApi {
	setupStatus(): Promise<SetupStatus>;
	verifySetupCode(code: string): Promise<void>;
	setupMounts(code: string): Promise<MountsResponse>;
	testStorage(code: string, request: TestStorageRequest): Promise<TestStorageResponse>;
	setupCheckup(code: string, request: SetupCheckupRequest): Promise<CheckupReport>;
	adminCheckup(): Promise<CheckupReport>;
	adminAbout(): Promise<AdminAbout>;
	adminSettings(): Promise<AdminSettings>;
	updateAdminSettings(request: UpdateAdminSettingsRequest): Promise<AdminSettings>;
	/** PUT /admin/base-url: saves Orrby's address, "" clears it (see `BaseUrlUpdate`). */
	setBaseUrl(request: BaseUrlUpdate): Promise<BaseUrlResponse>;
	adminStorage(): Promise<AdminStorage>;
	saveS3Keys(request: S3KeysRequest): Promise<S3KeysResponse>;
	resetVault(request: VaultResetRequest): Promise<AdminStorage>;
	/** 1.10.0: moving the managed storage (admin only; see `StorageMove`). */
	storageMove(): Promise<StorageMoveResponse>;
	checkStorageMove(request: StorageMoveTarget): Promise<StorageMoveCheck>;
	startStorageMove(request: StorageMoveStart): Promise<{ move: StorageMove }>;
	pauseStorageMove(): Promise<{ move: StorageMove }>;
	resumeStorageMove(): Promise<{ move: StorageMove }>;
	retryStorageMove(): Promise<{ move: StorageMove }>;
	cancelStorageMove(): Promise<{ move: StorageMove }>;
	approveStorageMove(problems: number): Promise<{ move: StorageMove }>;
	storageMoveProblems(
		cursor?: string
	): Promise<{ problems: StorageMoveProblem[]; next?: string }>;
	eraseOldStorage(): Promise<{ move: StorageMove }>;
	forgetOldStorage(): Promise<StorageMoveResponse>;
	remindOldStorageLater(): Promise<{ old: OldStorage | null }>;
	addMount(request: AddMountRequest): Promise<MountResponse>;
	updateMount(id: number, request: UpdateMountRequest): Promise<MountResponse>;
	removeMount(id: number, request: RemoveMountRequest): Promise<void>;
	rescanMount(id: number, request: RescanMountRequest): Promise<MountResponse>;
	setup(code: string, request: SetupRequest): Promise<UserResponse>;
	login(request: LoginRequest): Promise<LoginResponse>;
	loginCode(request: LoginCodeRequest): Promise<UserResponse>;
	twoFactorStatus(): Promise<TwoFactorStatus>;
	twoFactorSetup(password: string): Promise<TwoFactorSetup>;
	twoFactorEnable(code: string): Promise<RecoveryCodesResponse>;
	twoFactorRecoveryCodes(password: string, code: string): Promise<RecoveryCodesResponse>;
	twoFactorDisable(password: string, code: string): Promise<void>;
	/** #329: confirms the session with the password (204); the refused request is then replayed. */
	confirm(body: ConfirmRequest): Promise<void>;
	/** #329: starts a confirmation at the single sign-on provider; the answer's address is where to send the browser. */
	confirmSso(body: ConfirmSSORequest): Promise<ConfirmSSOResponse>;
	logout(): Promise<void>;
	me(): Promise<MeResponse>;
	home(recent?: number): Promise<HomeResponse>;
	listUsers(): Promise<UsersResponse>;
	createUser(request: CreateUserRequest): Promise<UserResponse>;
	updateUser(id: number, request: UpdateUserRequest): Promise<UserResponse>;
	deleteUser(id: number): Promise<void>;
	listSpaces(): Promise<SpacesResponse>;
	listRoot(spaceId: number): Promise<ChildrenResponse>;
	getNode(id: string): Promise<NodeResponse>;
	listFolder(id: string): Promise<ChildrenResponse>;
	createFolder(request: CreateFolderRequest): Promise<NodeBody>;
	updateNode(id: string, request: UpdateNodeRequest): Promise<NodeBody>;
	copyNodes(request: CopyRequest): Promise<CopyResponse>;
	trashNode(id: string): Promise<void>;
	listTrash(): Promise<TrashResponse>;
	restoreNode(id: string): Promise<RestoreNodeBody>;
	deleteForever(id: string): Promise<void>;
	emptyTrash(): Promise<void>;
	/** The download link of a file: GET, with `Content-Disposition: attachment`. */
	downloadUrl(id: string): string;
	/**
	 * Plans the zip of several items (1 to 1,000 ids): POST /zip, what it
	 * holds and the token of its link. A link cannot show a refusal, so the
	 * app asks first; the ids go in the body, as 1,000 of them would make too
	 * long an address.
	 */
	prepareZip(ids: string[]): Promise<ZipPlan>;
	/** The download link of a planned zip: GET /zip/{token}, made while it is sent. */
	zipUrl(token: string): string;
	/** Phase 4: the link of a file's thumbnail (GET; 404 `thumbnail_unavailable` when it has none). */
	thumbnailUrl(id: string, size: ThumbnailSize): string;
	/** Phase 4: the link of a file's content to show in the page (GET, Range supported). */
	contentUrl(id: string, as?: ContentAs): string;
	/**
	 * 1.5.0: the link of a file next to a .gltf, or of the .mtl next to an .obj (GET /nodes/{id}/related?path=): a
	 * relative path of 1 to 4 segments from the folder of `id` (for an .obj: one name ending in .mtl, in any case, in
	 * its own folder, 1 MiB at most); 404 for anything
	 * the person cannot see, as for a path that does not exist.
	 */
	relatedUrl(id: string, path: string): string;
	adminAddons(): Promise<AdminAddonsResponse>;
	addonImpact(id: AddonId): Promise<AddonImpact>;
	/** The settings of a configurable component; `{}` while never set. */
	addonSettings(id: AddonId): Promise<AddonSettingsResponse>;
	/** Saves the whole settings object; the component applies it at once. */
	saveAddonSettings(
		id: AddonId,
		settings: Record<string, unknown>
	): Promise<AddonSettingsResponse>;
	applyAddons(request: ApplyAddonsRequest): Promise<AdminAddonsResponse>;
	/** 1.7.0: who can use a component that serves people. */
	addonAccess(id: AddonId): Promise<AddonAccessResponse>;
	/** 1.7.0: saves who can use a component; it holds from the next request. */
	saveAddonAccess(id: AddonId, request: AddonAccessRequest): Promise<AddonAccessResponse>;
	/** 1.7.0: what a draft rule would do, nothing saved. */
	previewAddonAccess(id: AddonId, request: AddonAccessRequest): Promise<AddonAccessPreview>;
	/** 1.7.0: the components an account may use, for the Users page. */
	userAddons(userId: number): Promise<UserAddonsResponse>;
	/** 1.9.0: what an account shares (calendars and lists) and with how many people, for the delete dialog. */
	userShares(userId: number): Promise<UserSharesSummary>;
	/** `signal` cancels the request (the palette drops the one a newer keystroke replaces). */
	search(
		q: string,
		options?: { cursor?: string; limit?: number; signal?: AbortSignal }
	): Promise<SearchResponse>;
	listFavorites(): Promise<FavoritesResponse>;
	/** The caller's tasks changed since `since` (the `cursor` of the last answer), and those still queued or running. */
	listTasks(since?: number): Promise<TasksResponse>;
	cancelTask(id: number): Promise<void>;
	retryTask(id: number): Promise<Task>;
	addFavorite(nodeId: string): Promise<void>;
	removeFavorite(nodeId: string): Promise<void>;
	listRecent(options?: { cursor?: string; limit?: number }): Promise<RecentResponse>;
	nodeLinks(id: string): Promise<NodeLinksResponse>;
	listArchive(id: string): Promise<ArchiveListing>;
	storageReport(options?: { space?: number; olderThan?: StorageAge }): Promise<StorageReport>;
	storageFolder(id: string): Promise<StorageFolderResponse>;
	storageDuplicates(options?: { space?: number; cursor?: string }): Promise<DuplicatesResponse>;
	saveHomeLayout(request: HomeLayoutRequest): Promise<HomeLayout>;
	/** `folderId` null: the space root. */
	historyChildren(spaceId: number, folderId: string | null, at: number): Promise<HistoryChildren>;
	historyVersions(nodeId: string): Promise<FileVersionsResponse>;
	/** A link to a version's content, served as GET /nodes/{id}/content would, or as a download. */
	historyVersionUrl(nodeId: string, versionId: string, download?: boolean): string;
	historyActivity(
		spaceId: number,
		options?: { folder?: string; from?: number; to?: number; limit?: number }
	): Promise<HistoryActivity>;
	restoreVersion(nodeId: string, versionId: string): Promise<VersionRestoreResponse>;
	restoreToDate(request: HistoryRestoreRequest): Promise<HistoryRestoreResponse>;
	historyCount(nodeIds: string[]): Promise<HistoryCount>;
	/** The whole of the caller's trash: the confirmation of "Empty trash". */
	historyCountTrash(): Promise<HistoryCount>;
	historyUsage(): Promise<HistoryUsage>;
	/** v0.5: share and drop links, the owner's side. */
	createLink(request: CreateLinkRequest): Promise<CreateLinkResponse>;
	/** `node`: the links of one item only (the Share dialog of an item already shared). */
	listLinks(options?: {
		kind?: LinkKind;
		node?: string;
		cursor?: string;
	}): Promise<LinksResponse>;
	updateLink(id: number, request: UpdateLinkRequest): Promise<ShareLink>;
	disableLink(id: number): Promise<void>;
	linkUrl(id: number): Promise<LinkUrlResponse>;
	linkReceived(id: number, cursor?: string): Promise<ReceivedFilesResponse>;
	adminListLinks(options?: { kind?: LinkKind; cursor?: string }): Promise<LinksResponse>;
	adminDisableLink(id: number): Promise<void>;
	/** v0.5: the visitor's side, without a session; `token` is the last segment of /s/{token}. */
	publicLink(token: string): Promise<PublicLink>;
	publicLinkPassword(token: string, password: string): Promise<void>;
	publicChildren(token: string, folder?: string): Promise<PublicChildren>;
	/** Links (GET), not JSON calls. `node` omitted: the shared file. */
	publicDownloadUrl(token: string, node?: string): string;
	publicZipUrl(token: string, folder?: string): string;
	publicThumbnailUrl(token: string, node: string, size: ThumbnailSize): string;
	publicContentUrl(token: string, node: string, as?: ContentAs): string;
	/**
	 * 1.5.0: a file next to the shared .gltf `node`, inside the link (GET
	 * /public/{token}/related?node=&path=); never counts as an opening.
	 */
	publicRelatedUrl(token: string, node: string, path: string): string;
	/** The tus endpoint of a drop link (web/src/lib/upload: the same client as /upload). */
	publicUploadEndpoint(token: string): string;
	/** v0.6 "Team": one part per issue, each in its own file (see "Teams (v0.6)" and teams/index.ts). */
	teams: TeamsApi;
	/** v0.7 (#306): the directory and single sign-on, see "The settings screens of the directory". */
	directory: DirectoryApi;
	/** 1.3 (#8, #22): the section "My data" of My account, see account/data/types.ts. */
	myData: MyDataApi;
	/** 1.4 (#23): the backup of the whole server and its restore at setup, see serverbackup/types.ts. */
	serverBackup: ServerBackupApi & OffsiteApi;
}
