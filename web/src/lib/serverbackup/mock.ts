import { ApiError } from '#lib/api/client.ts';
import { passphraseLength } from '#lib/account/data/rules.ts';
import type {
	BackupAlert,
	BackupArchive,
	BackupState,
	RestoreJob,
	RestoreManifestResponse,
	RestoreRequest,
	RestoreState,
	ServerBackupApi
} from './types.ts';

/*
 * The mock of `api.serverBackup` for `npm run dev:mock` and the tests, in
 * memory (a reload starts from the demo). It follows the contract: the
 * passphrase of at least 12 characters, `keep` from 1 to 90, one backup at a
 * time (409 `backup_running`), a folder that cannot be used (409
 * `backup_folder_unusable`), and for the restore the refusals of the
 * summary. `&backup=` opens a state: `set` (a schedule and its files),
 * `failed` (the last automatic backup failed), `running`, `samedisk`;
 * `&restore=` the restore at setup: `empty` (no file in the folder),
 * `running`, `failed`, `done`.
 */

export type BackupDemo = 'set' | 'failed' | 'running' | 'samedisk';
export type RestoreDemo = 'empty' | 'running' | 'failed' | 'done';

export interface MockServerBackupContext {
	delay(): Promise<void>;
	now(): number;
	demo?: BackupDemo;
	restoreDemo?: RestoreDemo;
	/** Like the server: `setup_done` first, then the setup code. */
	checkSetupCode(code: string): void;
	/** The signed-in administrator; throws 401 or 403 otherwise. */
	requireAdmin(): void;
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
/** The name of the demo archive whose restore fails. */
export const MOCK_FAILING_ARCHIVE = 'orrby-backup-20261103T030000Z.orrby';

const stamp = (ms: number): string => new Date(ms).toISOString().replace(/[-:]|\.\d+/g, '');
const nameAt = (ms: number): string => `orrby-backup-${stamp(ms)}.orrby`;

/** How long the demo's backup and restore take to run. */
const DEMO_RUN_MS = 12_000;

export function mockServerBackup(context: MockServerBackupContext): ServerBackupApi & {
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
				created_at: at(n * DAY)
			}))
		: [];
	archives.reverse();

	const state: BackupState = {
		estimate: { database_bytes: 38 * MIB, objects: 41_230, object_bytes: 1.4 * GIB },
		running: null,
		schedule: {
			enabled: set,
			frequency: 'weekly',
			weekday: 0,
			time: '03:00',
			time_zone: 'UTC',
			keep: 7,
			passphrase_set: set
		},
		folder: {
			path: '/data/server-backups',
			same_disk_as_data: demo === 'samedisk' || demo === 'set' || demo === 'failed',
			free_bytes: 84 * GIB,
			problem: ''
		},
		last: null,
		archives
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

	const snapshot = (): BackupState => ({ ...structuredClone(state), running: running() });

	function finishRun(): void {
		if (runStartedAt === null || context.now() - runStartedAt < DEMO_RUN_MS) return;
		const created = nameAt(context.now());
		state.archives.unshift({
			name: created,
			size: 1.4 * GIB,
			created_at: new Date(context.now()).toISOString()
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
		if (request.passphrase === MOCK_WRONG_PASSPHRASE) {
			throw new ApiError(400, 'backup_passphrase_wrong', 'Wrong passphrase');
		}
		if (name === MOCK_INVALID_ARCHIVE) {
			throw new ApiError(400, 'backup_invalid', 'This is not a backup of Orrby');
		}
		if (name === MOCK_TOO_NEW_ARCHIVE) {
			throw new ApiError(409, 'backup_too_new', 'This backup comes from a newer version');
		}
		return {
			manifest: {
				format: 1,
				orrby_version: '1.3.0',
				schema: 38,
				created_at: at(DAY),
				storage: { kind: 'local' },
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
			will_migrate: true
		};
	}

	const validTime = (time: string) => /^([01]\d|2[0-3]):[0-5]\d$/.test(time);

	return {
		alert() {
			if (state.last && !state.last.ok && state.last.error) {
				return { at: state.last.at, error: state.last.error };
			}
			return null;
		},
		restored: () => restoreDemo === 'done' || (job()?.state === 'done' && !restoreFails),
		async state() {
			await context.delay();
			context.requireAdmin();
			finishRun();
			return snapshot();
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
			if (request.enabled && !state.schedule.passphrase_set && !request.passphrase) {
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
				passphrase_set: state.schedule.passphrase_set || Boolean(request.passphrase)
			};
			return snapshot();
		},
		async run() {
			await context.delay();
			context.requireAdmin();
			if (running()) throw new ApiError(409, 'backup_running', 'A backup is running');
			if (!state.schedule.passphrase_set) {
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
				upload: null,
				job: job()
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
			const name = 'folder' in request.source ? request.source.folder : request.source.upload;
			restoreFails = name === MOCK_FAILING_ARCHIVE;
			restoreStartedAt = context.now();
		},
		restoreUploadEndpoint: () => '/api/v1/setup/restore/upload/'
	};
}
