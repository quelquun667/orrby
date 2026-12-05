import { describe, expect, it } from 'vitest';
import { createHttpServerBackup } from './client.ts';
import { mockServerBackup } from './mock.ts';
import {
	restoreErrorText,
	frameErrorCode,
	percentOf,
	scheduleChanges,
	scheduleRequest,
	shouldPoll,
	validateSchedule,
	draftOf,
	confirmationHolds,
	CONFIRM_MARGIN_MS
} from './rules.ts';
import { retryCancel, retryUpload, uploadIdOf, waitForServer } from './restore.ts';

/*
 * The routes and the fields the web uses, against the contract of the
 * server backup (1.4, #23): the answers below are copied from it, field by
 * field. A field renamed on one side fails here.
 */
const CONTRACT_STATE = {
	estimate: { database_bytes: 0, objects: 0, object_bytes: 0 },
	running: {
		kind: 'folder',
		started_at: '2026-12-05T03:00:00Z',
		step: 'objects',
		objects_done: 1,
		objects_total: 2,
		bytes_done: 1,
		bytes_total: 2
	},
	schedule: {
		enabled: false,
		frequency: 'daily',
		weekday: 0,
		time: '03:00',
		time_zone: 'UTC',
		keep: 7,
		passphrase_set: false
	},
	folder: { path: '/data/server-backups', same_disk_as_data: true, free_bytes: 0, problem: '' },
	last: {
		kind: 'folder',
		at: '2026-12-05T03:00:00Z',
		ok: false,
		name: 'x',
		size: 0,
		duration_ms: 0,
		missing: 0,
		error: { code: 'backup_no_space', message: 'm' }
	},
	archives: [
		{ name: 'orrby-backup-20261205T030000Z.orrby', size: 0, created_at: '2026-12-05T03:00:00Z' }
	]
};

const CONTRACT_RESTORE = {
	folder: { path: '/data/server-backups', archives: [{ name: 'a', size: 0, created_at: 'x' }] },
	uploads: [{ id: 'u', size: 2, received: 1, name: 'n.orrby' }],
	job: {
		state: 'running',
		step: 'objects',
		objects_done: 0,
		objects_total: 0,
		bytes_done: 0,
		bytes_total: 0,
		error: { code: 'c', message: 'm' }
	}
};

const CONTRACT_MANIFEST = {
	manifest: {
		format: 1,
		orrby_version: '1.3.0',
		schema: 38,
		created_at: 'x',
		storage: { kind: 's3', endpoint: 'e', bucket: 'b', prefix: 'p' },
		accounts: 1,
		spaces: 1,
		objects: 1,
		object_bytes: 1,
		database_bytes: 1,
		mounts: [{ name: 'n', path: '/mnt/n' }],
		components: ['notes']
	},
	mounts: [{ name: 'n', path: '/mnt/n', present: false }],
	will_migrate: true
};

/** The keys of an object, deeply, as `a.b.c` (arrays by their first item). */
function keys(value: unknown, prefix = ''): string[] {
	if (Array.isArray(value)) return value.length ? keys(value[0], `${prefix}[]`) : [];
	if (value && typeof value === 'object') {
		return Object.entries(value).flatMap(([key, inner]) => [
			`${prefix}.${key}`,
			...keys(inner, `${prefix}.${key}`)
		]);
	}
	return [];
}

const context = {
	delay: async () => {},
	now: () => Date.parse('2026-12-05T12:00:00Z'),
	checkSetupCode: () => {},
	requireAdmin: () => {}
};

describe('the routes of the server backup', () => {
	it('calls the routes of the contract, with the setup code where it asks one', async () => {
		const calls: string[] = [];
		const api = createHttpServerBackup({
			base: '/api/v1',
			request: async (method, path, body, headers) => {
				calls.push(
					`${method} ${path} ${JSON.stringify(body ?? null)} ${JSON.stringify(headers ?? {})}`
				);
				return (
					path === '/auth/me'
						? { confirm: { method: 'password', needsCode: false, until: null } }
						: undefined
				) as never;
			},
			confirmNow: async () => {
				calls.push('confirm window');
			}
		});
		const schedule = {
			enabled: true,
			frequency: 'daily' as const,
			weekday: 0,
			time: '03:00',
			keep: 7
		};
		const request = { source: { folder: 'a' }, passphrase: 'p' };
		await api.state();
		await api.saveSchedule(schedule);
		await api.run();
		await api.restoreState('CODE');
		await api.restoreManifest('CODE', request);
		await api.restoreStart('CODE', request);
		await api.confirmArchive('orrby-backup-1.orrby');
		await api.confirmDownload();
		expect(calls).toEqual([
			'GET /admin/backup null {}',
			`PUT /admin/backup/schedule ${JSON.stringify(schedule)} {}`,
			'POST /admin/backup/run null {}',
			'GET /setup/restore null {"X-Setup-Code":"CODE"}',
			`POST /setup/restore/manifest ${JSON.stringify(request)} {"X-Setup-Code":"CODE"}`,
			`POST /setup/restore ${JSON.stringify(request)} {"X-Setup-Code":"CODE"}`,
			// The confirmation is read from the session, never probed on the
			// backup routes: an archive is never started or read to learn it.
			'GET /auth/me null {}',
			'confirm window',
			'GET /auth/me null {}',
			'confirm window'
		]);
		expect(api.downloadUrl()).toBe('/api/v1/admin/backup');
		expect(api.archiveUrl('orrby-backup-1.orrby')).toBe(
			'/api/v1/admin/backup/archives/orrby-backup-1.orrby'
		);
		expect(api.restoreUploadEndpoint()).toBe('/api/v1/setup/restore/upload/');
	});

	it('opens no window while the confirmation still holds, and one when it is about to end', async () => {
		let until: string | null = new Date(Date.now() + 5 * 60_000).toISOString();
		let windows = 0;
		const api = createHttpServerBackup({
			base: '/api/v1',
			request: async () =>
				({ confirm: { method: 'password', needsCode: false, until } }) as never,
			confirmNow: async () => {
				windows++;
			}
		});
		await api.confirmDownload();
		await api.confirmArchive('orrby-backup-1.orrby');
		expect(windows).toBe(0);
		until = new Date(Date.now() + 10_000).toISOString();
		await api.confirmDownload();
		expect(windows).toBe(1);
	});

	it('says the confirmation holds only with the margin left', () => {
		const now = Date.parse('2026-12-05T12:00:00Z');
		expect(confirmationHolds(null, now)).toBe(false);
		expect(confirmationHolds('not a date', now)).toBe(false);
		expect(confirmationHolds(new Date(now + CONFIRM_MARGIN_MS).toISOString(), now)).toBe(false);
		expect(confirmationHolds(new Date(now + CONFIRM_MARGIN_MS + 1000).toISOString(), now)).toBe(
			true
		);
	});

	it('has, in the mock, every field of the answers of the contract', async () => {
		const mock = mockServerBackup({ ...context, demo: 'failed', restoreDemo: 'running' });
		const state = await mock.state();
		// The mock's `running` is null unless a backup runs: look at it while one runs.
		const running = mockServerBackup({ ...context, demo: 'running' });
		const withRunning = await running.state();
		const stateKeys = new Set([...keys(state), ...keys(withRunning)]);
		for (const key of keys(CONTRACT_STATE)) expect(stateKeys, key).toContain(key);
		const restore = await mock.restoreState('x');
		for (const key of keys(CONTRACT_RESTORE)) {
			// `uploads` is empty in the mock (no upload under way).
			if (key.startsWith('.uploads[]')) continue;
			if (key.startsWith('.job.error')) continue;
			expect(new Set(keys(restore)), key).toContain(key);
		}
		const failed = await mockServerBackup({ ...context, restoreDemo: 'failed' }).restoreState(
			'x'
		);
		expect(Object.keys(failed.job?.error ?? {}).sort()).toEqual(['code', 'message']);
		const opened = await mock.restoreManifest('x', {
			source: { folder: restore.folder.archives[0].name },
			passphrase: 'correct horse battery'
		});
		for (const key of keys(CONTRACT_MANIFEST)) {
			if (key.includes('endpoint') || key.includes('bucket') || key.includes('prefix'))
				continue;
			expect(new Set(keys(opened)), key).toContain(key);
		}
	});
});

describe('the rules of the server backup screens', () => {
	const saved = CONTRACT_STATE.schedule as Parameters<typeof draftOf>[0];

	it('counts the changed fields, the weekday only for a weekly backup', () => {
		const draft = draftOf(saved);
		expect(scheduleChanges(draft, saved)).toBe(0);
		expect(scheduleChanges({ ...draft, weekday: 3 }, saved)).toBe(0);
		expect(scheduleChanges({ ...draft, frequency: 'weekly', weekday: 3 }, saved)).toBe(2);
		expect(
			scheduleChanges({ ...draft, enabled: true, keep: '8', passphrase: 'x' }, saved)
		).toBe(3);
	});

	it('refuses a keep out of 1 to 90, a bad time, a short or missing passphrase', () => {
		const draft = draftOf(saved);
		expect(validateSchedule({ ...draft, keep: '0' }, saved).keep).toBe('keep');
		expect(validateSchedule({ ...draft, keep: '91' }, saved).keep).toBe('keep');
		expect(validateSchedule({ ...draft, keep: '90' }, saved).keep).toBeUndefined();
		expect(validateSchedule({ ...draft, time: '25:00' }, saved).time).toBe('time');
		expect(validateSchedule({ ...draft, passphrase: 'short' }, saved).passphrase).toBe(
			'too_short'
		);
		expect(validateSchedule({ ...draft, enabled: true }, saved).passphrase).toBe('required');
		expect(
			validateSchedule({ ...draft, enabled: true }, { ...saved, passphrase_set: true })
				.passphrase
		).toBeUndefined();
	});

	it('sends the passphrase only when a new one was typed', () => {
		const draft = draftOf(saved);
		expect('passphrase' in scheduleRequest(draft)).toBe(false);
		expect(scheduleRequest({ ...draft, passphrase: 'a passphrase of 12+' }).passphrase).toBe(
			'a passphrase of 12+'
		);
	});

	it('asks the server again only while something runs', () => {
		expect(shouldPoll(null)).toBe(false);
		expect(shouldPoll({ running: null })).toBe(false);
		expect(shouldPoll({ running: CONTRACT_STATE.running as never })).toBe(true);
		expect(percentOf(1, 4)).toBe(25);
		expect(percentOf(1, 0)).toBe(0);
	});

	it('reads the refusal the hidden frame shows', () => {
		const frame = (text: string) => ({ body: { textContent: text } }) as unknown as Document;
		expect(frameErrorCode(frame('{"error":{"code":"backup_running","message":"m"}}'))).toBe(
			'backup_running'
		);
		expect(frameErrorCode(frame('<html>'))).toBeNull();
		expect(frameErrorCode(null)).toBeNull();
	});

	it('takes the id of an upload from its address', () => {
		expect(uploadIdOf('http://x/api/v1/setup/restore/upload/abc123')).toBe('abc123');
		expect(uploadIdOf('/api/v1/setup/restore/upload/abc123/?x=1')).toBe('abc123');
	});

	it("tries an upload again only for the network and the server's trouble, never a refused code or a full disk", () => {
		// The setup code of the contract is refused with 403 only (setup_code_invalid).
		expect(retryUpload(403)).toBe(false);
		expect(retryUpload(507)).toBe(false);
		expect(retryUpload(404)).toBe(false);
		expect(retryUpload(413)).toBe(false);
		expect(retryUpload(0)).toBe(true);
		expect(retryUpload(500)).toBe(true);
		expect(retryUpload(409)).toBe(true);
	});

	it('tries a give-up again only while a PATCH writes, or without an answer', () => {
		expect(retryCancel(409, 'upload_busy')).toBe(true);
		expect(retryCancel(409, 'restore_running')).toBe(false);
		expect(retryCancel(403, 'setup_code_invalid')).toBe(false);
		expect(retryCancel(404, undefined)).toBe(false);
		expect(retryCancel(0, undefined)).toBe(true);
		expect(retryCancel(503, undefined)).toBe(true);
	});

	it('waits for /healthz, then for the setup to be done, and gives up', async () => {
		let now = 0;
		const log: string[] = [];
		const deps = (healthz: boolean[], done: (boolean | null)[]) => ({
			healthz: async () => {
				log.push('healthz');
				return healthz.shift() ?? true;
			},
			setupDone: async () => {
				log.push('status');
				return done.shift() ?? true;
			},
			sleep: async (ms: number) => void (now += ms),
			now: () => now,
			cancelled: () => false
		});
		expect(await waitForServer(deps([false, true], [false, true]), { pollMs: 10 })).toBe(
			'ready'
		);
		// The status is read only once the server answers, and "not done" is not ready.
		expect(log).toEqual(['healthz', 'healthz', 'status', 'healthz', 'status']);
		now = 0;
		expect(
			await waitForServer(deps(Array(50).fill(false), []), { pollMs: 10, limitMs: 100 })
		).toBe('timeout');
	});

	it('says an unexpected failure of the restore in its own words', () => {
		expect(restoreErrorText('internal')).toBe(
			'The restore failed unexpectedly. Try again; if it keeps happening, look at the server’s log.'
		);
		expect(restoreErrorText('backup_too_new')).not.toBe(restoreErrorText('internal'));
		expect(restoreErrorText('whatever')).not.toBe(restoreErrorText('internal'));
	});

	it('says an upload still being written in its own words', () => {
		expect(restoreErrorText('upload_busy')).toBe(
			'Another upload is still being written. Wait for it to finish, or try again in a minute.'
		);
	});
});
