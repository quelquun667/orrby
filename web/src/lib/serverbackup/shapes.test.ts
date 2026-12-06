import { describe, expect, it } from 'vitest';
import { ApiError } from '#lib/api/client.ts';
import * as m from '#lib/paraglide/messages.js';
import { mockServerBackup, type MockServerBackupContext } from './mock.ts';
import { offsiteProblemText, RESTORE_S3_REASONS, restoreS3ReasonText } from './offsite.ts';

/*
 * testdata/*.json are real answers of the server (TestWebShapes in
 * internal/api/web_shapes_test.go writes them with -update). Each is held
 * here against the mock's answer for the same case: same keys, same JSON
 * kinds, all the way down. An empty array matches any array.
 */
const files = import.meta.glob<unknown>('./testdata/*.json', { eager: true, import: 'default' });
const real = (name: string): unknown => {
	const file = files[`./testdata/${name}.json`];
	if (file === undefined) throw new Error(`testdata/${name}.json is missing`);
	return file;
};

const kind = (v: unknown): string => (v === null ? 'null' : Array.isArray(v) ? 'array' : typeof v);

/** The places where the shapes of a (the server) and b (the mock) differ. */
function differences(a: unknown, b: unknown, path = ''): string[] {
	if (kind(a) !== kind(b)) return [`${path || '.'}: server ${kind(a)}, mock ${kind(b)}`];
	if (Array.isArray(a) && Array.isArray(b)) {
		return a.length === 0 || b.length === 0 ? [] : differences(a[0], b[0], `${path}[0]`);
	}
	if (kind(a) !== 'object') return [];
	const x = a as Record<string, unknown>;
	const y = b as Record<string, unknown>;
	const out: string[] = [];
	for (const key of new Set([...Object.keys(x), ...Object.keys(y)])) {
		if (!(key in y)) out.push(`${path}.${key}: only in the server`);
		else if (!(key in x)) out.push(`${path}.${key}: only in the mock`);
		else out.push(...differences(x[key], y[key], `${path}.${key}`));
	}
	return out;
}

const NOW = Date.parse('2026-12-05T12:00:00Z');
const context: MockServerBackupContext = {
	delay: async () => {},
	now: () => NOW,
	checkSetupCode: () => {},
	requireAdmin: () => {}
};

/** The error body the server sends for a thrown ApiError. */
async function errorBody(call: Promise<unknown>): Promise<unknown> {
	try {
		await call;
	} catch (error) {
		if (!(error instanceof ApiError)) throw error;
		return {
			error: {
				code: error.code,
				message: error.message,
				...(error.fields ? { fields: error.fields } : {})
			}
		};
	}
	throw new Error('no error');
}

const S3 = {
	endpoint: 'https://s3.example.com',
	region: 'eu-west-1',
	bucket: 'copies',
	prefix: 'orrby-backups/',
	pathStyle: true,
	accessKey: 'AKIAEXAMPLE',
	secretKey: 'a-secret'
};

describe('the mock answers as the server', () => {
	it('GET /admin/backup, off-site copy off, on, failed and paused', async () => {
		for (const [file, demo] of [
			['backup-offsite-off', undefined],
			['backup-offsite-on', 'offsite'],
			['backup-offsite-failed', 'offsitefailed'],
			['backup-offsite-paused', 'offsitepaused']
		] as const) {
			const mock = mockServerBackup({ ...context, demo });
			expect(differences(real(file), await mock.state()), file).toEqual([]);
		}
	});

	it('POST /admin/backup/offsite/run, then GET while the copy runs', async () => {
		const mock = mockServerBackup({ ...context, demo: 'offsite' });
		const before = (await mock.state()).offsite?.last;
		expect(differences(real('offsite-run-202'), await mock.runOffsite())).toEqual([]);
		const state = await mock.state();
		expect(differences(real('backup-offsite-running'), state)).toEqual([]);
		expect(state.offsite?.last).toEqual(before);
	});

	it('the 422 of PUT /admin/backup/offsite', async () => {
		const mock = mockServerBackup({ ...context, demo: 'offsite' });
		const body = await errorBody(
			mock.saveOffsite({ enabled: true, keep: 2, s3: { ...S3, prefix: '' } })
		);
		expect(differences(real('offsite-put-422'), body)).toEqual([]);
	});

	it('GET /setup/restore with a download running, stopped and failed', async () => {
		const mock = mockServerBackup({ ...context, restoreDemo: 's3stopped' });
		const list = await mock.restoreS3List('x', { s3: S3 });
		expect(differences(real('restore-s3-list'), list)).toEqual([]);
		const started = await mock.restoreS3Download('x', { s3: S3, name: list.archives[0].name });
		expect(differences(real('restore-s3-download'), started)).toEqual([]);
		expect(differences(real('restore-download-running'), await mock.restoreState('x'))).toEqual(
			[]
		);
		for (const [file, restoreDemo] of [
			['restore-download-stopped', 's3stopped'],
			['restore-download-failed', 's3failed']
		] as const) {
			const state = await mockServerBackup({ ...context, restoreDemo }).restoreState('x');
			expect(differences(real(file), state), file).toEqual([]);
		}
	});
});

describe('the words of a refused field and of a failed download', () => {
	it('says "invalid" for a region the server refuses, not "required"', () => {
		expect(offsiteProblemText('region', 'invalid')).toBe(m.err_invalid());
		expect(offsiteProblemText('region', 'required')).toBe(m.err_required());
	});

	it('has its own words for every reason of a bucket that cannot be read', () => {
		const general = restoreS3ReasonText(undefined);
		for (const reason of RESTORE_S3_REASONS) {
			expect(restoreS3ReasonText(reason), reason).not.toBe(general);
		}
	});
});

describe('the mock refuses a save as the server does', () => {
	const save = (s3: Partial<typeof S3>, keep = 2) =>
		mockServerBackup({ ...context, demo: 'offsite' }).saveOffsite({
			enabled: true,
			keep,
			s3: { ...S3, ...s3 }
		});
	it.each([
		[{}, 0, 'invalid_keep'],
		[{ bucket: 'alex-orrby-files', prefix: 'orrby/backups/' }, 2, 'offsite_overlaps_storage'],
		[{ endpoint: 'https://unreachable.example.org' }, 2, 'storage_test_failed'],
		[{ bucket: 'vault-locked' }, 2, 'vault_locked']
	] as const)('%o keep %d: %s', async (s3, keep, code) => {
		await expect(save(s3, keep)).rejects.toMatchObject({ code });
	});

	it('answers offsite_running to a second "Copy now"', async () => {
		const mock = mockServerBackup({ ...context, demo: 'offsite' });
		await mock.runOffsite();
		await expect(mock.runOffsite()).rejects.toMatchObject({ code: 'offsite_running' });
	});
});
