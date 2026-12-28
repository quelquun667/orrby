import { ApiError } from '#lib/api/client.ts';
import type { FieldErrors, ServerZoneMachine } from '#lib/api/types.ts';
import {
	checkZone,
	nextBackupAt,
	zoneLabel,
	zoneName,
	zoneRefused
} from '#lib/api/mock-serverzone.ts';
import { passphraseLength } from '#lib/account/data/rules.ts';
import type {
	BackupAlert,
	BackupArchive,
	BackupState,
	OffsiteApi,
	OffsiteState,
	RestoreJob,
	RestoreManifestResponse,
	RestoreRequest,
	RestoreState,
	RestoreUpload,
	ServerBackupApi
} from './types.ts';

/*
 * The mock of `api.serverBackup` for `npm run dev:mock` and the tests, in
 * memory (a reload starts from the demo). It follows the contract: the
 * passphrase of at least 12 characters, `keep` from 1 to 90, one backup at a
 * time (409 `backup_running`), a folder that cannot be used (409
 * `backup_folder_unusable`), and for the restore the refusals of the
 * summary. `&backup=` opens a state: `set` (a schedule and its files),
 * `failed` (the last automatic backup failed), `running`, `samedisk`,
 * `offsite` (an off-site copy on, its last copy done) and `offsitefailed`
 * (its last copy failed: the overview's alert says so);
 * `&restore=` the restore at setup: `empty` (no file in the folder),
 * `running`, `failed`, `done`, `s3stopped` (a download from a bucket left
 * half-way by a restart: the keys are asked again), `storage_unreachable`
 * (1.10: the archive's own bucket does not answer; "Restore to the local
 * disk instead" then restores it).
 */

export type BackupDemo =
	'set' | 'failed' | 'running' | 'samedisk' | 'offsite' | 'offsitefailed' | 'offsitepaused';
export type RestoreDemo =
	'empty' | 'running' | 'failed' | 'done' | 's3stopped' | 's3failed' | 'storage_unreachable';

export interface MockServerBackupContext {
	delay(): Promise<void>;
	now(): number;
	demo?: BackupDemo;
	restoreDemo?: RestoreDemo;
	/** `ORRBY_BASE_URL` is set on the demo server (`&address=env`): the summary says so. */
	baseUrlFromEnv?: boolean;
	/** Like the server: `setup_done` first, then the setup code. */
	checkSetupCode(code: string): void;
	/** The signed-in administrator; throws 401 or 403 otherwise. */
	requireAdmin(): void;
	/**
	 * 1.15 (#168): the server's time zone setting and its machine (mock-serverzone.ts).
	 * Without it the schedule keeps the zone "UTC" and no next backup.
	 */
	serverZone?(): { value: string; machine: ServerZoneMachine };
}

const MIB = 1024 * 1024;
const GIB = 1024 * MIB;
const HOUR = 3600 * 1000;
const DAY = 24 * HOUR;

/** The words a wrong passphrase of the demo is made of. */
export const MOCK_WRONG_PASSPHRASE = 'wrong passphrase 1';
/** The name of the demo archive that is not a backup of Orrby. */
export const MOCK_INVALID_ARCHIVE = 'orrby-backup-20261101T030000Z.orrby';
/** The name of the demo archive from a newer version. */
export const MOCK_TOO_NEW_ARCHIVE = 'orrby-backup-20261102T030000Z.orrby';
/** The name of the demo archive made without a passphrase (1.8, #94). */
export const MOCK_OPEN_ARCHIVE = 'orrby-backup-20261105T030000Z.orrby';
/** The address the demo's archives keep (their `manifest.base_url`): not the page's. */
export const MOCK_BACKUP_BASE_URL = 'https://files.example.org';
/** The name of the demo archive whose restore fails. */
export const MOCK_FAILING_ARCHIVE = 'orrby-backup-20261103T030000Z.orrby';

const stamp = (ms: number): string => new Date(ms).toISOString().replace(/[-:]|\.\d+/g, '');
const nameAt = (ms: number): string => `orrby-backup-${stamp(ms)}.orrby`;

/** How long the demo's backup and restore take to run. */
const DEMO_RUN_MS = 12_000;
/** How long the demo's off-site copy takes ("Copy now"). */
const OFFSITE_RUN_MS = 6_000;

/** saveOffsite of the demo: this bucket answers 503 `vault_locked`. */
export const MOCK_VAULT_LOCKED_BUCKET = 'vault-locked';
/** saveOffsite of the demo: the bucket of the server's files (`offsite_overlaps_storage` under `orrby/`). */
export const MOCK_STORAGE_BUCKET = 'alex-orrby-files';
/** saveOffsite of the demo: an endpoint whose probe fails (`storage_test_failed`). */
export const MOCK_UNREACHABLE_ENDPOINT = 'https://unreachable.example.org';

export function mockServerBackup(context: MockServerBackupContext): ServerBackupApi &
	OffsiteApi & {
		/** `backup_alert` of the overview. */
		alert(): BackupAlert | null;
		/** The restore ended: the server answers setup as done. */
		restored(): boolean;
	} {
	const { demo, restoreDemo } = context;
	const at = (ms: number) => new Date(context.now() - ms).toISOString();
	const set = demo !== undefined;

	const archives: BackupArchive[] = set
		? [3, 2, 1].map((n) => ({
				name: nameAt(context.now() - n * DAY),
				size: 1.4 * GIB + n * 12 * MIB,
				created_at: at(n * DAY),
				// 1.8: the oldest file of the demo was made without a passphrase.
				protection: n === 3 ? ('none' as const) : ('passphrase' as const)
			}))
		: [];
	archives.reverse();

	const state: BackupState & { offsite: OffsiteState } = {
		estimate: { database_bytes: 38 * MIB, objects: 41_230, object_bytes: 1.4 * GIB },
		running: null,
		schedule: {
			enabled: set,
			frequency: 'weekly',
			weekday: 0,
			time: '03:00',
			time_zone: 'UTC',
			next_at: null,
			keep: 7,
			passphrase_set: set,
			no_passphrase: false
		},
		folder: {
			path: '/data/server-backups',
			same_disk_as_data: demo === 'samedisk' || demo === 'set' || demo === 'failed',
			free_bytes: 84 * GIB,
			problem: ''
		},
		last: null,
		archives,
		offsite: offsiteDemo()
	};
	if (demo === 'set' || demo === 'samedisk' || demo === 'running') {
		state.last = {
			kind: 'folder',
			at: at(DAY),
			ok: true,
			name: archives[0].name,
			size: archives[0].size,
			duration_ms: 94_000,
			missing: 0,
			error: null
		};
	}
	if (demo === 'failed') {
		state.last = {
			kind: 'folder',
			at: at(3 * HOUR),
			ok: false,
			name: '',
			size: 0,
			duration_ms: 12_000,
			missing: 0,
			error: {
				code: 'backup_no_space',
				message: 'There is not enough room in the backup folder'
			}
		};
	}
	/**
	 * The off-site copy of the demo: off, on with its last copy done or
	 * failed, or paused by the restore of this server.
	 */
	function offsiteDemo(): OffsiteState {
		const paused = demo === 'offsitepaused';
		const on = demo === 'offsite' || demo === 'offsitefailed' || paused;
		const offsite: OffsiteState = {
			enabled: on && !paused,
			keep: 14,
			s3: {
				endpoint: on ? 'https://s3.eu-west-3.amazonaws.com' : '',
				region: on ? 'eu-west-3' : '',
				bucket: on ? 'alex-orrby-copies' : '',
				prefix: 'orrby-backups/',
				pathStyle: false,
				accessKeySet: on,
				secretKeySet: on
			},
			same_bucket_as_storage: false,
			running: null,
			last: null,
			next_retry_at: null,
			bucket: null,
			paused_after_restore: paused
		};
		// The pause drops the old server's last copy and bucket list.
		if (!on || paused) return offsite;
		offsite.bucket = {
			seen_at: at(DAY),
			archives: archives.map(({ name, size, created_at, protection }) => ({
				name,
				size,
				created_at,
				protection: protection ?? 'unknown'
			}))
		};
		offsite.last = {
			at: at(DAY),
			trigger: 'after_backup',
			ok: true,
			duration_ms: 41_000,
			sent: archives.length ? [archives[archives.length - 1].name] : [],
			removed: [],
			warnings: [],
			error: null
		};
		if (demo === 'offsitefailed') {
			offsite.last = {
				...offsite.last,
				at: at(2 * HOUR),
				ok: false,
				// Unreachable: nothing went, nothing was removed.
				sent: [],
				removed: [],
				warnings: [],
				error: { code: 'offsite_unreachable', message: 'The bucket cannot be reached' }
			};
			offsite.next_retry_at = new Date(
				context.now() - 2 * HOUR + HOUR + 60_000
			).toISOString();
		}
		return offsite;
	}
	let runStartedAt: number | null = demo === 'running' ? context.now() - 3_000 : null;

	/** The demo's progress, from the time the run started. */
	function running(): BackupState['running'] {
		if (runStartedAt === null) return null;
		const done = Math.min(1, (context.now() - runStartedAt) / DEMO_RUN_MS);
		if (done >= 1) {
			runStartedAt = null;
			return null;
		}
		const objects = state.estimate.objects;
		return {
			kind: 'folder',
			started_at: new Date(runStartedAt).toISOString(),
			step: done < 0.1 ? 'database' : 'objects',
			objects_done: Math.round(objects * done),
			objects_total: objects,
			bytes_done: Math.round(state.estimate.object_bytes * done),
			bytes_total: state.estimate.object_bytes
		};
	}

	/** The demo's off-site copy under way ("Copy now"), or null. */
	let offsiteRunAt: number | null = null;
	/** The copy of the demo ends after OFFSITE_RUN_MS: only then does `last` change, as on the server. */
	function finishOffsite(): void {
		if (offsiteRunAt === null) return;
		const startedAt = offsiteRunAt;
		if (context.now() - startedAt < OFFSITE_RUN_MS) {
			state.offsite.running = {
				started_at: new Date(startedAt).toISOString(),
				trigger: 'now',
				name: '',
				bytes_done: 0,
				bytes_total: 0,
				sent: 0,
				removed: 0
			};
			// No retry is planned while a copy runs.
			state.offsite.next_retry_at = null;
			return;
		}
		offsiteRunAt = null;
		state.offsite.running = null;
		state.offsite.last = {
			at: new Date(context.now()).toISOString(),
			trigger: 'now',
			ok: true,
			duration_ms: context.now() - startedAt,
			sent: [],
			removed: [],
			warnings: [],
			error: null
		};
		state.offsite.next_retry_at = null;
		state.offsite.bucket = {
			seen_at: new Date(context.now()).toISOString(),
			// The listing keeps the protection read when each copy was sent ('unknown' for one listed by an older version).
			archives: state.archives
				.slice(0, state.offsite.keep)
				.map(({ name, size, created_at, protection }) => ({
					name,
					size,
					created_at,
					protection: protection ?? 'unknown'
				}))
		};
	}
	/** `zone` is a value of the setting (`machine` or a name): the zone the schedule is read in. */
	const snapshot = (zone?: string): BackupState => {
		finishOffsite();
		const copy = { ...structuredClone(state), running: running() };
		const server = context.serverZone?.();
		if (!server) return copy;
		const value = zone ?? server.value;
		copy.schedule.time_zone = zoneLabel(value, server.machine);
		copy.schedule.next_at = nextBackupAt(
			copy.schedule,
			zoneName(value, server.machine),
			context.now()
		);
		return copy;
	};

	function finishRun(): void {
		if (runStartedAt === null || context.now() - runStartedAt < DEMO_RUN_MS) return;
		const created = nameAt(context.now());
		state.archives.unshift({
			name: created,
			size: 1.4 * GIB,
			created_at: new Date(context.now()).toISOString(),
			protection: state.schedule.no_passphrase ? 'none' : 'passphrase'
		});
		state.archives.splice(state.schedule.keep);
		state.last = {
			kind: 'folder',
			at: new Date(context.now()).toISOString(),
			ok: true,
			name: created,
			size: 1.4 * GIB,
			duration_ms: DEMO_RUN_MS,
			missing: 0,
			error: null
		};
	}

	/* ---- The restore ---- */
	const folderArchives: BackupArchive[] =
		restoreDemo === 'empty'
			? []
			: [
					{ name: nameAt(context.now() - DAY), size: 1.4 * GIB, created_at: at(DAY) },
					{ name: MOCK_OPEN_ARCHIVE, size: 1.3 * GIB, created_at: at(2 * DAY) },
					{ name: MOCK_FAILING_ARCHIVE, size: 410 * MIB, created_at: at(33 * DAY) },
					{ name: MOCK_TOO_NEW_ARCHIVE, size: 2.1 * GIB, created_at: at(32 * DAY) },
					{ name: MOCK_INVALID_ARCHIVE, size: 9 * MIB, created_at: at(34 * DAY) }
				];
	let restoreStartedAt: number | null = restoreDemo === 'running' ? context.now() - 4_000 : null;
	let restoreFails = restoreDemo === 'failed';

	function job(): RestoreJob | null {
		if (restoreDemo === 'done') return doneJob();
		if (restoreStartedAt === null) {
			return restoreFails ? failedJob() : null;
		}
		const done = Math.min(1, (context.now() - restoreStartedAt) / DEMO_RUN_MS);
		if (done >= 1) {
			if (restoreFails) return failedJob();
			return doneJob();
		}
		return {
			state: 'running',
			step: done < 0.1 ? 'database' : 'objects',
			objects_done: Math.round(41_230 * done),
			objects_total: 41_230,
			bytes_done: Math.round(1.4 * GIB * done),
			bytes_total: 1.4 * GIB,
			error: null
		};
	}
	const doneJob = (): RestoreJob => ({
		state: 'done',
		step: 'install',
		objects_done: 41_230,
		objects_total: 41_230,
		bytes_done: 1.4 * GIB,
		bytes_total: 1.4 * GIB,
		error: null
	});
	const failedJob = (): RestoreJob => ({
		state: 'failed',
		step: 'objects',
		objects_done: 12_004,
		objects_total: 41_230,
		bytes_done: 410 * MIB,
		bytes_total: 1.4 * GIB,
		error: { code: 'backup_no_space', message: 'There is not enough room on this machine' }
	});

	/** Reads the source and the passphrase like the server: the refusals of the summary. */
	function open(request: RestoreRequest): RestoreManifestResponse {
		const source = request.source;
		const name = 'folder' in source ? source.folder : source.upload;
		if ('folder' in source && !folderArchives.some((a) => a.name === name)) {
			throw new ApiError(404, 'backup_not_found', 'That backup is not in the folder');
		}
		const protection = name === MOCK_OPEN_ARCHIVE ? 'none' : 'passphrase';
		// An archive without a passphrase ignores the one sent; the others ask for it.
		if (protection === 'passphrase' && request.passphrase === '') {
			throw new ApiError(400, 'backup_passphrase_needed', 'This backup needs its passphrase');
		}
		if (protection === 'passphrase' && request.passphrase === MOCK_WRONG_PASSPHRASE) {
			throw new ApiError(400, 'backup_passphrase_wrong', 'Wrong passphrase');
		}
		if (name === MOCK_INVALID_ARCHIVE) {
			throw new ApiError(400, 'backup_invalid', 'This is not a backup of Orrby');
		}
		if (name === MOCK_TOO_NEW_ARCHIVE) {
			throw new ApiError(409, 'backup_too_new', 'This backup comes from a newer version');
		}
		return {
			protection,
			manifest: {
				format: 1,
				protection,
				base_url: MOCK_BACKUP_BASE_URL,
				orrby_version: '1.3.0',
				schema: 38,
				created_at: at(DAY),
				// `storage_unreachable` (1.10): an archive of an S3 server whose bucket does not answer.
				storage:
					restoreDemo === 'storage_unreachable'
						? {
								kind: 's3',
								endpoint: 'https://s3.example.org',
								bucket: 'orrby-files',
								prefix: 'orrby/'
							}
						: { kind: 'local' },
				accounts: 6,
				spaces: 9,
				objects: 41_230,
				object_bytes: 1.4 * GIB,
				database_bytes: 38 * MIB,
				mounts: [
					{ name: 'photos', path: '/mnt/photos' },
					{ name: 'archive', path: '/mnt/archive' }
				],
				components: ['notes', 'calendar', 'reminders']
			},
			mounts: [
				{ name: 'photos', path: '/mnt/photos', present: true },
				{ name: 'archive', path: '/mnt/archive', present: false }
			],
			will_migrate: true,
			...(context.baseUrlFromEnv ? { base_url_from_env: true } : {})
		};
	}

	/* ---- The download from a bucket: 8 s for the whole archive, from where it was ---- */
	const BUCKET_MS = 8_000;
	const stoppedUpload = (): RestoreUpload => ({
		id: 'mock-s3-download',
		size: 1.4 * GIB,
		received: Math.round(0.42 * 1.4 * GIB),
		name: folderArchives[0]?.name ?? nameAt(context.now() - DAY),
		source: 's3',
		s3: {
			endpoint: 'https://s3.eu-west-3.amazonaws.com',
			region: 'eu-west-3',
			bucket: 'alex-orrby-copies',
			prefix: 'orrby-backups/',
			pathStyle: false
		}
	});
	let bucketDownload: { startedAt: number; from: number; upload: RestoreUpload } | null = null;
	function bucketState(): Pick<RestoreState, 'upload' | 'download'> {
		if (!bucketDownload) {
			if (restoreDemo === 's3failed') {
				return {
					upload: stoppedUpload(),
					download: {
						upload_id: 'mock-s3-download',
						state: 'failed',
						error: {
							code: 'restore_s3_unreachable',
							message: 'The bucket cannot be read.',
							reason: 'refused'
						}
					}
				};
			}
			return restoreDemo === 's3stopped'
				? {
						upload: stoppedUpload(),
						download: { upload_id: 'mock-s3-download', state: 'stopped', error: null }
					}
				: { upload: null, download: null };
		}
		const { upload, startedAt, from } = bucketDownload;
		const share = Math.min(1, (context.now() - startedAt) / BUCKET_MS);
		const received = Math.round(from + (upload.size - from) * share);
		return {
			upload: { ...upload, received },
			download: share < 1 ? { upload_id: upload.id, state: 'running', error: null } : null
		};
	}

	const validTime = (time: string) => /^([01]\d|2[0-3]):[0-5]\d$/.test(time);

	return {
		alert() {
			if (state.last && !state.last.ok && state.last.error) {
				return { kind: 'backup', at: state.last.at, error: state.last.error };
			}
			const copy = state.offsite.last;
			if (state.offsite.enabled && copy && !copy.ok && copy.error) {
				return { kind: 'offsite', at: copy.at, error: copy.error };
			}
			return null;
		},
		restored: () => restoreDemo === 'done' || (job()?.state === 'done' && !restoreFails),
		async state(options) {
			await context.delay();
			context.requireAdmin();
			if (options?.zone !== undefined && !checkZone(options.zone)) throw zoneRefused();
			finishRun();
			return snapshot(options?.zone);
		},
		async saveSchedule(request) {
			await context.delay();
			context.requireAdmin();
			if (request.keep < 1 || request.keep > 90 || !Number.isInteger(request.keep)) {
				throw new ApiError(400, 'invalid_keep', 'Keep between 1 and 90 backups');
			}
			if (
				!validTime(request.time) ||
				(request.frequency !== 'daily' && request.frequency !== 'weekly') ||
				request.weekday < 0 ||
				request.weekday > 6
			) {
				throw new ApiError(400, 'invalid_schedule', 'The schedule is not valid');
			}
			if (request.passphrase !== undefined && passphraseLength(request.passphrase) < 12) {
				throw new ApiError(400, 'passphrase_too_short', 'The passphrase is too short');
			}
			if (request.no_passphrase && request.passphrase) {
				throw new ApiError(400, 'bad_request', 'A passphrase and no passphrase at once');
			}
			if (
				request.enabled &&
				!request.no_passphrase &&
				!state.schedule.passphrase_set &&
				!request.passphrase
			) {
				throw new ApiError(400, 'passphrase_required', 'A passphrase is needed');
			}
			if (request.enabled && state.folder.problem) {
				throw new ApiError(409, 'backup_folder_unusable', 'The folder cannot be used');
			}
			state.schedule = {
				...state.schedule,
				enabled: request.enabled,
				frequency: request.frequency,
				weekday: request.weekday,
				time: request.time,
				keep: request.keep,
				// Without a passphrase erases the saved one; a new one is needed to go back.
				passphrase_set: request.no_passphrase
					? false
					: state.schedule.passphrase_set || Boolean(request.passphrase),
				no_passphrase: request.no_passphrase === true
			};
			return snapshot();
		},
		async run() {
			await context.delay();
			context.requireAdmin();
			if (running()) throw new ApiError(409, 'backup_running', 'A backup is running');
			if (!state.schedule.passphrase_set && !state.schedule.no_passphrase) {
				throw new ApiError(409, 'passphrase_not_set', 'No passphrase is saved');
			}
			runStartedAt = context.now();
			return snapshot();
		},
		async confirmDownload() {
			await context.delay();
			context.requireAdmin();
		},
		async confirmArchive(name) {
			await context.delay();
			context.requireAdmin();
			if (!state.archives.some((a) => a.name === name)) {
				throw new ApiError(404, 'not_found', 'Not found');
			}
		},
		downloadUrl: () => '/api/v1/admin/backup',
		archiveUrl: (name) => `/api/v1/admin/backup/archives/${encodeURIComponent(name)}`,
		async restoreState(code): Promise<RestoreState> {
			await context.delay();
			context.checkSetupCode(code);
			return {
				folder: { path: '/data/server-backups', archives: folderArchives },
				...bucketState(),
				job: job(),
				base_url_from_env: context.baseUrlFromEnv ?? false
			};
		},
		async restoreManifest(code, request) {
			await context.delay();
			context.checkSetupCode(code);
			return open(request);
		},
		async restoreStart(code, request) {
			await context.delay();
			context.checkSetupCode(code);
			if (job()?.state === 'running') {
				throw new ApiError(409, 'restore_running', 'A restore is running');
			}
			open(request);
			if (restoreDemo === 'storage_unreachable' && request.storageFallback !== 'local') {
				throw new ApiError(
					502,
					'restore_storage_unreachable',
					'The bucket does not answer'
				);
			}
			const name = 'folder' in request.source ? request.source.folder : request.source.upload;
			restoreFails = name === MOCK_FAILING_ARCHIVE;
			restoreStartedAt = context.now();
		},
		restoreUploadEndpoint: () => '/api/v1/setup/restore/upload/',
		async saveOffsite(request) {
			await context.delay();
			context.requireAdmin();
			if (!Number.isInteger(request.keep) || request.keep < 1 || request.keep > 365) {
				throw new ApiError(
					400,
					'invalid_keep',
					'Keep between 1 and 365 archives in the bucket.'
				);
			}
			const s3 = request.s3;
			const prefix = (s3.prefix ?? '').trim().replace(/^\/+|\/+$/g, '');
			const keys = Boolean(s3.accessKey) || Boolean(s3.secretKey);
			const sameTarget =
				s3.endpoint === state.offsite.s3.endpoint && s3.bucket === state.offsite.s3.bucket;
			const fields: FieldErrors = {};
			if (!s3.endpoint) fields['s3.endpoint'] = 'required';
			if (!s3.bucket) fields['s3.bucket'] = 'required';
			if (!prefix) fields['s3.prefix'] = 'required';
			if (
				keys
					? !s3.accessKey || !s3.secretKey
					: !(state.offsite.s3.accessKeySet && sameTarget)
			) {
				if (!s3.accessKey) fields['s3.accessKey'] = 'required';
				if (!s3.secretKey) fields['s3.secretKey'] = 'required';
			}
			if (Object.keys(fields).length > 0) {
				throw new ApiError(422, 'validation', 'Some S3 settings are invalid.', { fields });
			}
			if (s3.bucket === MOCK_STORAGE_BUCKET && `${prefix}/`.startsWith('orrby/')) {
				throw new ApiError(
					400,
					'offsite_overlaps_storage',
					"The copies must go elsewhere than the server's files: choose another bucket, or a prefix outside theirs."
				);
			}
			if (s3.bucket === MOCK_VAULT_LOCKED_BUCKET) {
				throw new ApiError(503, 'vault_locked', 'The secrets vault is locked.');
			}
			if (request.enabled && s3.endpoint === MOCK_UNREACHABLE_ENDPOINT) {
				throw new ApiError(422, 'storage_test_failed', 'The storage test failed.', {
					findings: [{ id: 's3.reach', status: 'problem', reason: 'dns' }]
				});
			}
			state.offsite = {
				...state.offsite,
				// Saved again: the pause of a restore is over.
				paused_after_restore: false,
				enabled: request.enabled,
				keep: request.keep,
				s3: {
					endpoint: s3.endpoint,
					region: s3.region,
					bucket: s3.bucket,
					prefix: `${prefix}/`,
					pathStyle: s3.pathStyle,
					accessKeySet: true,
					secretKeySet: true
				},
				next_retry_at: request.enabled ? state.offsite.next_retry_at : null
			};
			return snapshot();
		},
		/** 202 with the copy `running`; `last` changes only when it ends, as on the server. */
		async runOffsite() {
			await context.delay();
			context.requireAdmin();
			finishOffsite();
			if (!state.offsite.enabled) throw new ApiError(409, 'offsite_off', 'The copy is off');
			if (offsiteRunAt !== null) {
				throw new ApiError(409, 'offsite_running', 'An off-site copy is running.');
			}
			if (running()) throw new ApiError(409, 'backup_running', 'A backup is running');
			offsiteRunAt = context.now();
			return snapshot();
		},
		async restoreS3List(code, request) {
			await context.delay();
			context.checkSetupCode(code);
			if (!request.s3.endpoint || !request.s3.bucket) {
				throw new ApiError(422, 'validation', 'Some fields are not valid');
			}
			return { archives: folderArchives.slice(0, 3), truncated: false };
		},
		async restoreS3Download(code, request) {
			await context.delay();
			context.checkSetupCode(code);
			const archive = folderArchives.find((a) => a.name === request.name);
			if (!archive)
				throw new ApiError(404, 'backup_not_found', 'That backup is not in the bucket');
			const resumed = restoreDemo === 's3stopped' && archive.name === stoppedUpload().name;
			const upload: RestoreUpload = {
				id: 'mock-s3-download',
				size: archive.size,
				received: resumed ? stoppedUpload().received : 0,
				name: archive.name,
				source: 's3',
				s3: {
					endpoint: request.s3.endpoint,
					region: request.s3.region,
					bucket: request.s3.bucket,
					prefix: request.s3.prefix ?? '',
					pathStyle: request.s3.pathStyle
				}
			};
			bucketDownload = { startedAt: context.now(), from: upload.received, upload };
			return { upload };
		}
	};
}
