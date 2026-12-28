/*
 * The server backup (1.4, issue #23): the types of its routes. The fields
 * are the server's own, in snake_case as it writes them; a test copies the
 * answers of the contract field by field (contract.test.ts), so a renamed
 * field fails there. The routes:
 *
 *  GET  /admin/backup                    state          (administrators)
 *  POST /admin/backup                    downloadUrl    (a form, `passphrase` or `no_passphrase=1`; a recent confirmation)
 *  PUT  /admin/backup/schedule           saveSchedule   (a recent confirmation)
 *  POST /admin/backup/run                run            (202; a recent confirmation)
 *  GET  /admin/backup/archives/{name}    archiveUrl     (a recent confirmation)
 *  GET  /admin/overview                  `backup_alert`
 *  GET  /setup/restore                   restoreState   (X-Setup-Code)
 *  POST /setup/restore/manifest          restoreManifest
 *  POST /setup/restore                   restoreStart   (202)
 *  tus  /setup/restore/upload/           restoreUploadEndpoint
 *
 * The off-site copy to an S3 bucket (1.5, issue #54), `OffsiteApi`:
 *
 *  PUT  /admin/backup/offsite            saveOffsite    (a recent confirmation)
 *  POST /admin/backup/offsite/run        runOffsite     (202; a recent confirmation)
 *  POST /setup/restore/s3/list           restoreS3List  (X-Setup-Code)
 *  POST /setup/restore/s3/download       restoreS3Download (202; X-Setup-Code)
 */

import type { AdminS3, S3Config } from '#lib/api/types.ts';

/** `folder`: the automatic backup or "Run now"; `command`: `orrby backup`. */
export type BackupKind = 'download' | 'folder' | 'command';

export interface BackupEstimate {
	database_bytes: number;
	objects: number;
	object_bytes: number;
}

export interface BackupProgress {
	step: string;
	objects_done: number;
	objects_total: number;
	bytes_done: number;
	bytes_total: number;
}

export interface BackupRunning extends BackupProgress {
	kind: BackupKind;
	started_at: string;
}

export interface BackupErrorBody {
	code: string;
	message: string;
	/** A download from a bucket that failed with `restore_s3_unreachable`: the S3Reason word, when known. */
	reason?: string;
}

/** The last backup written in the folder (a download does not count). */
export interface BackupLast {
	kind: BackupKind;
	at: string;
	ok: boolean;
	name: string;
	size: number;
	duration_ms: number;
	/** Objects the copy named that the storage did not have. */
	missing: number;
	error: BackupErrorBody | null;
}

export type BackupFrequency = 'daily' | 'weekly';

/**
 * The schedule of the automatic backup.
 *
 * `GET /admin/backup?zone=<value>` (1.15, #168), for the confirmation before a
 * change of the server's time zone: `<value>` is `machine` or a name of
 * `AdminSettings.timeZones`, URL-encoded. The answer is the same as without
 * `zone`, but `time_zone` and `next_at` are told as if the server were in that
 * zone now (`time_zone`: the name, or the label of the machine for its own
 * zone; `next_at`: a UTC instant or null, the backup already announced staying
 * if it comes first). Nothing is saved. Any other value, an empty one too:
 * 422 `validation` with `fields.zone` = `invalid`. A time that does not exist
 * the night the clocks go forward runs just after the jump (02:30 is 03:30).
 */
export interface BackupSchedule {
	enabled: boolean;
	frequency: BackupFrequency;
	/** 0 (Sunday) to 6; only for `weekly`. */
	weekday: number;
	/** HH:MM in the server's time zone (`AdminSettings.timeZone`, 1.15). */
	time: string;
	/**
	 * The server's zone in effect, as shown: its IANA name ("Europe/Paris",
	 * "UTC"), else, for a machine's zone without a known name, its
	 * abbreviation and offset now ("CET (UTC+01:00)"). From 1.15 it follows
	 * `AdminSettings.timeZone`.
	 */
	time_zone: string;
	/**
	 * 1.15 (#168): the instant of the next automatic backup as the server has
	 * planned it, in UTC (RFC 3339, like `BackupLast.at`); null when there is
	 * none (`enabled` false). Always sent by a 1.15 server; optional for the
	 * fixtures written before (absent: not known).
	 */
	next_at?: string | null;
	/** 1 to 90. */
	keep: number;
	passphrase_set: boolean;
	/** 1.8 (#94): the backups of the folder are written without a passphrase. */
	no_passphrase: boolean;
}

export type BackupFolderProblem = '' | 'missing' | 'not_writable';

export interface BackupFolder {
	path: string;
	same_disk_as_data: boolean;
	free_bytes: number;
	problem: BackupFolderProblem;
}

/**
 * How an archive of the folder is protected, read from its header by the
 * server: `none` is the file without a passphrase (the key in the clear),
 * `unknown` a header that cannot be read.
 */
export type BackupProtection = 'passphrase' | 'none' | 'unknown';

export interface BackupArchive {
	name: string;
	size: number;
	created_at: string;
	/**
	 * Always sent by the server (1.8); optional here so the fixtures and the
	 * bucket's listing, which the server does not read, still type (absent: not known).
	 */
	protection?: BackupProtection;
}

/* ---- The off-site copy ---- */

/**
 * Why an off-site copy started: after a backup in the folder, the hourly
 * retry after a failure, the setting turned on (or pointed elsewhere), or
 * "Copy now".
 */
export type OffsiteTrigger = 'after_backup' | 'retry' | 'enabled' | 'now';

/** The codes of a failed copy (`last.error.code`, the overview's alert). */
export type OffsiteErrorCode =
	| 'offsite_unreachable'
	| 'offsite_denied'
	| 'offsite_no_bucket'
	| 'offsite_size_mismatch'
	| 'offsite_overlaps_storage'
	| 'offsite_keys_missing'
	| 'offsite_folder_unreadable'
	// The copy stopped before its end, as Orrby was stopping or a PUT changed
	// its settings: not a failure, no alert; it starts again if it is on.
	| 'offsite_stopped'
	| 'offsite_failed';

/** The copy running now. `name` is the archive being sent, "" while listing or removing. */
export interface OffsiteRunning {
	started_at: string;
	trigger: OffsiteTrigger;
	name: string;
	bytes_done: number;
	bytes_total: number;
	sent: number;
	removed: number;
}

/** An old archive the provider refused to remove: the copy stays `ok`. */
export interface OffsiteWarning {
	name: string;
	code: 'offsite_remove_refused';
}

/** The last copy that ended: done, failed, or stopped by Orrby stopping. */
export interface OffsiteLast {
	at: string;
	trigger: OffsiteTrigger;
	ok: boolean;
	duration_ms: number;
	sent: string[];
	removed: string[];
	warnings: OffsiteWarning[];
	error: BackupErrorBody | null;
}

/** The bucket as the last copy that could list it saw it: newest first, 400 at most. */
export interface OffsiteBucket {
	seen_at: string;
	archives: BackupArchive[];
}

/** `offsite` of GET /admin/backup. `s3` has the form of Administration > Storage. */
export interface OffsiteState {
	enabled: boolean;
	/** 1 to 365, 14 by default. */
	keep: number;
	s3: AdminS3;
	/** Same endpoint and bucket as the server's files, under another prefix: a warning. */
	same_bucket_as_storage: boolean;
	running: OffsiteRunning | null;
	last: OffsiteLast | null;
	/** The next automatic try after a failed copy, while the setting is on. */
	next_retry_at: string | null;
	bucket: OffsiteBucket | null;
	/**
	 * The copy was turned off at the first start of this restored server
	 * (an old server may still send its copies to the same prefix), until
	 * the next PUT /admin/backup/offsite.
	 */
	paused_after_restore?: boolean;
}

/**
 * PUT /admin/backup/offsite. Both keys empty keep the saved ones, only when
 * the endpoint and the bucket do not change. 400 `invalid_keep`,
 * `offsite_overlaps_storage`; 422 `validation` (`s3.*` fields),
 * `storage_test_failed` (with `findings`); 429 `rate_limited`; 503 `busy`,
 * `vault_locked`.
 */
export interface OffsiteRequest {
	enabled: boolean;
	keep: number;
	s3: S3Config;
}

/** GET /admin/backup. */
export interface BackupState {
	estimate: BackupEstimate;
	running: BackupRunning | null;
	schedule: BackupSchedule;
	folder: BackupFolder;
	last: BackupLast | null;
	archives: BackupArchive[];
	/** Always sent by the server; optional for the fixtures written before 1.5 (absent: off). */
	offsite?: OffsiteState;
}

/**
 * PUT /admin/backup/schedule. `passphrase` only to set or replace it.
 * `no_passphrase` (1.8, #94): without a passphrase; absent is `false`. It
 * erases the saved passphrase, and it cannot go with `passphrase` (400
 * `bad_request`). Going back to a passphrase needs a new one (400
 * `passphrase_required`).
 */
export interface ScheduleRequest {
	enabled: boolean;
	frequency: BackupFrequency;
	weekday: number;
	time: string;
	keep: number;
	passphrase?: string;
	no_passphrase?: boolean;
}

/**
 * `backup_alert` of GET /admin/overview: the last automatic backup failed
 * (`backup`), or, with no such failure, the last off-site copy (`offsite`,
 * its code an `OffsiteErrorCode`).
 */
export interface BackupAlert {
	kind: 'backup' | 'offsite';
	at: string;
	error: BackupErrorBody;
}

/* ---- Restore at setup ---- */

export interface RestoreJob extends BackupProgress {
	state: 'running' | 'failed' | 'done';
	error: BackupErrorBody | null;
}

export interface RestoreUpload {
	id: string;
	size: number;
	received: number;
	/** The tus metadata `filename` sent at the creation, cleaned by the server; "" when it had none. */
	name: string;
	/**
	 * `s3`: downloaded from a bucket by the server (POST /setup/restore/s3/download).
	 * The server always sends `source`, `s3` and `download`; they are optional
	 * here so the fixtures written before 1.5 still type (absent: `file`, null).
	 */
	source?: 'file' | 's3';
	/** Where the object is, for `s3`: never a key. */
	s3?: RestoreUploadS3 | null;
}

export interface RestoreUploadS3 {
	endpoint: string;
	region: string;
	bucket: string;
	prefix: string;
	pathStyle: boolean;
}

/**
 * The download from a bucket into the upload. `stopped`: Orrby restarted,
 * the keys are gone; type them again and POST /setup/restore/s3/download
 * resumes at `upload.received`.
 */
export interface RestoreDownload {
	upload_id: string;
	state: 'running' | 'stopped' | 'failed';
	error: BackupErrorBody | null;
}

/** GET /setup/restore. */
export interface RestoreState {
	folder: { path: string; archives: BackupArchive[] };
	/** The upload the server holds (one at a time), or null. */
	upload: RestoreUpload | null;
	/** null for an upload from a file, or a finished one. */
	download?: RestoreDownload | null;
	job: RestoreJob | null;
	/**
	 * ORRBY_BASE_URL is set on the server, so a restore keeps no address of
	 * its own. The page reads it from the manifest (RestoreManifestResponse).
	 */
	base_url_from_env?: boolean;
}

/**
 * The S3Reason words of a bucket that cannot be read
 * (`restore_s3_unreachable`, `error.reason`).
 */
export type RestoreS3Reason =
	| 'dns'
	| 'refused'
	| 'timeout'
	| 'tls'
	| 'not_s3'
	| 'access_key'
	| 'signature'
	| 'time_skewed'
	| 'no_bucket'
	| 'wrong_region'
	| 'denied'
	| 'other';

/** POST /setup/restore/s3/list: an empty prefix is accepted here. 422 `validation`; 502 `restore_s3_unreachable`. */
export interface RestoreS3ListRequest {
	s3: S3Config;
}

/** 200 of POST /setup/restore/s3/list: newest first, 100 at most. */
export interface RestoreS3ListResponse {
	archives: BackupArchive[];
	truncated: boolean;
}

/**
 * POST /setup/restore/s3/download. 404 `backup_not_found`; 409
 * `restore_running`, `upload_busy`; 502 `restore_s3_unreachable`; 507
 * `backup_no_space`.
 */
export interface RestoreS3DownloadRequest {
	s3: S3Config;
	name: string;
}

/** 202 of POST /setup/restore/s3/download. */
export interface RestoreS3DownloadResponse {
	upload: RestoreUpload;
}

/** Where the archive is: a file of the folder, or one just sent. */
export type RestoreSource = { folder: string } | { upload: string };

/** POST /setup/restore/manifest and POST /setup/restore. */
export interface RestoreRequest {
	source: RestoreSource;
	/** "" for the first look at an archive: one without a passphrase opens, the others answer `backup_passphrase_needed`. */
	passphrase: string;
	/**
	 * POST /setup/restore only (1.8): the address to keep in `base_url`,
	 * when the person chose the one of the page rather than the backup's.
	 * Absent: the backup's address is kept. 400 `validation` (`field: baseUrl`)
	 * when it is not an address; ignored when ORRBY_BASE_URL is set.
	 */
	baseUrl?: string;
	/**
	 * POST /setup/restore only (1.10): `local` restores the files to this
	 * machine's disk when the archive's S3 bucket does not answer. Only for
	 * an archive that says `storage.kind = "s3"` (400 otherwise).
	 */
	storageFallback?: 'local';
}

export interface BackupStorageInfo {
	kind: 'local' | 's3';
	endpoint?: string;
	bucket?: string;
	prefix?: string;
}

export interface BackupManifestMount {
	name: string;
	path: string;
}

/** The manifest of an archive (internal/serverbackup, `Manifest`). */
export interface BackupManifest {
	format: number;
	orrby_version: string;
	schema: number;
	created_at: string;
	storage: BackupStorageInfo;
	accounts: number;
	spaces: number;
	objects: number;
	object_bytes: number;
	database_bytes: number;
	mounts: BackupManifestMount[];
	components: string[];
	/** 1.8: how the archive is protected (an archive of 1.4 to 1.7 reads as `passphrase`). */
	protection: 'passphrase' | 'none';
	/** 1.8: Orrby's address on the server that made it; "" when it had none. */
	base_url: string;
}

/** A mounted space of the archive: `present` is false when the folder is not on this machine. */
export interface RestoreMount {
	name: string;
	path: string;
	present: boolean;
}

/** 200 of POST /setup/restore/manifest. */
export interface RestoreManifestResponse {
	/** 1.8: how the archive is protected, the same as `manifest.protection`. */
	protection: 'passphrase' | 'none';
	manifest: BackupManifest;
	mounts: RestoreMount[];
	will_migrate: boolean;
	/**
	 * 1.8: `ORRBY_BASE_URL` is set on this server, so it wins over the address
	 * of the backup: the restore does not ask which one to keep.
	 */
	base_url_from_env?: boolean;
}

export interface ServerBackupApi {
	/**
	 * GET /admin/backup. With `zone` (1.15, #168: `machine` or a name of
	 * `AdminSettings.timeZones`) the answer's `time_zone` and `next_at` are
	 * those of that zone, with nothing changed: the confirmation window shows
	 * the next backup in the zone about to be saved. A name the server does not
	 * accept is 422 `validation` with `fields.zone`.
	 */
	state(options?: { zone?: string }): Promise<BackupState>;
	saveSchedule(request: ScheduleRequest): Promise<BackupState>;
	/** POST /admin/backup/run: starts a backup in the folder; 202 with the state. */
	run(): Promise<BackupState>;
	/**
	 * Makes the recent confirmation happen before a download that goes by a
	 * form (the answer of a form cannot be read): GET /auth/me says until when
	 * the session's confirmation holds (`confirm.until`); with less than a
	 * minute left, the confirmation window opens. Nothing is sent to the
	 * backup routes. Fails as `cancelled` when the window is closed.
	 */
	confirmDownload(): Promise<void>;
	/** The same before a file of the folder is downloaded by a link. */
	confirmArchive(name: string): Promise<void>;
	/** The address a form posts the passphrase to. */
	downloadUrl(): string;
	archiveUrl(name: string): string;
	restoreState(code: string): Promise<RestoreState>;
	restoreManifest(code: string, request: RestoreRequest): Promise<RestoreManifestResponse>;
	restoreStart(code: string, request: RestoreRequest): Promise<void>;
	/** The tus endpoint of the archive's upload. */
	restoreUploadEndpoint(): string;
}

/** The routes of the off-site copy; `ServerBackupApi & OffsiteApi` once the client has them. */
export interface OffsiteApi {
	saveOffsite(request: OffsiteRequest): Promise<BackupState>;
	/** POST /admin/backup/offsite/run: 409 `offsite_off`, `offsite_running`, `backup_running`. */
	runOffsite(): Promise<BackupState>;
	restoreS3List(code: string, request: RestoreS3ListRequest): Promise<RestoreS3ListResponse>;
	restoreS3Download(
		code: string,
		request: RestoreS3DownloadRequest
	): Promise<RestoreS3DownloadResponse>;
}
