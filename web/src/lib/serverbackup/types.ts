/*
 * The server backup (1.4, issue #23): the types of its routes. The fields
 * are the server's own, in snake_case as it writes them; a test copies the
 * answers of the contract field by field (contract.test.ts), so a renamed
 * field fails there. The routes:
 *
 *  GET  /admin/backup                    state          (administrators)
 *  POST /admin/backup                    downloadUrl    (a form, `passphrase`; a recent confirmation)
 *  PUT  /admin/backup/schedule           saveSchedule   (a recent confirmation)
 *  POST /admin/backup/run                run            (202; a recent confirmation)
 *  GET  /admin/backup/archives/{name}    archiveUrl     (a recent confirmation)
 *  GET  /admin/overview                  `backup_alert`
 *  GET  /setup/restore                   restoreState   (X-Setup-Code)
 *  POST /setup/restore/manifest          restoreManifest
 *  POST /setup/restore                   restoreStart   (202)
 *  tus  /setup/restore/upload/           restoreUploadEndpoint
 */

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

export interface BackupSchedule {
	enabled: boolean;
	frequency: BackupFrequency;
	/** 0 (Sunday) to 6; only for `weekly`. */
	weekday: number;
	/** HH:MM in the server's time zone. */
	time: string;
	time_zone: string;
	/** 1 to 90. */
	keep: number;
	passphrase_set: boolean;
}

export type BackupFolderProblem = '' | 'missing' | 'not_writable';

export interface BackupFolder {
	path: string;
	same_disk_as_data: boolean;
	free_bytes: number;
	problem: BackupFolderProblem;
}

export interface BackupArchive {
	name: string;
	size: number;
	created_at: string;
}

/** GET /admin/backup. */
export interface BackupState {
	estimate: BackupEstimate;
	running: BackupRunning | null;
	schedule: BackupSchedule;
	folder: BackupFolder;
	last: BackupLast | null;
	archives: BackupArchive[];
}

/** PUT /admin/backup/schedule. `passphrase` only to set or replace it. */
export interface ScheduleRequest {
	enabled: boolean;
	frequency: BackupFrequency;
	weekday: number;
	time: string;
	keep: number;
	passphrase?: string;
}

/** `backup_alert` of GET /admin/overview: the last automatic backup failed. */
export interface BackupAlert {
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
}

/** GET /setup/restore. */
export interface RestoreState {
	folder: { path: string; archives: BackupArchive[] };
	/** The uploads the server holds (one at a time today); read through `serverUploads`. */
	uploads?: RestoreUpload[];
	/** The same, as a single entry: the form of the first 1.4 servers. */
	upload?: RestoreUpload | null;
	job: RestoreJob | null;
}

/** Where the archive is: a file of the folder, or one just sent. */
export type RestoreSource = { folder: string } | { upload: string };

/** POST /setup/restore/manifest and POST /setup/restore. */
export interface RestoreRequest {
	source: RestoreSource;
	passphrase: string;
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
}

/** A mounted space of the archive: `present` is false when the folder is not on this machine. */
export interface RestoreMount {
	name: string;
	path: string;
	present: boolean;
}

/** 200 of POST /setup/restore/manifest. */
export interface RestoreManifestResponse {
	manifest: BackupManifest;
	mounts: RestoreMount[];
	will_migrate: boolean;
}

export interface ServerBackupApi {
	state(): Promise<BackupState>;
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
