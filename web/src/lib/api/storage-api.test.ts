import { readFileSync } from 'node:fs';
import { describe, expect, it } from 'vitest';
import { KNOWN_REASONS } from '#lib/storage/checkup.ts';
import { ApiError, createHttpApi } from './client.ts';
import { createMockApi, MOCK_SETUP_CODE } from './mock.ts';
import type { S3Config, SetupRequest } from './types.ts';

/*
 * The client and the mock against the Go contract (PR #90): the routes are
 * read from internal/api/server.go, the JSON names from storage_admin.go and
 * internal/checkup/checkup.go, so a renamed field or route on either side
 * fails here instead of in front of a person.
 */

const read = (path: string) =>
	readFileSync(new URL(`../../../../${path}`, import.meta.url), 'utf8');
const SERVER = read('internal/api/server.go');
const STORAGE_ADMIN = read('internal/api/storage_admin.go');
const CHECKUP = read('internal/checkup/checkup.go');

/** `METHOD /path` of every route of the API, with /admin's prefix. */
function goRoutes(): Set<string> {
	const routes = new Set<string>();
	let prefix = '';
	for (const line of SERVER.split('\n')) {
		if (line.includes('r.Route("/admin"')) prefix = '/admin';
		const route = /\br\.(?:With\([^)]*\)\.)?(Get|Post|Put|Patch|Delete)\("([^"]+)"/.exec(line);
		if (route)
			routes.add(
				`${route[1].toUpperCase()} ${route[2].startsWith('/setup') ? '' : prefix}${route[2]}`
			);
	}
	return routes;
}

/** The JSON names of a Go struct, and which are optional (`omitempty`). */
function goFields(source: string, type: string): { all: Set<string>; optional: Set<string> } {
	const start = source.indexOf(`type ${type} struct {`);
	if (start < 0) throw new Error(`no struct ${type}`);
	const body = source.slice(start, source.indexOf('\n}', start));
	const all = new Set<string>();
	const optional = new Set<string>();
	for (const match of body.matchAll(/json:"([A-Za-z0-9]+)(,omitempty)?"/g)) {
		all.add(match[1]);
		if (match[2]) optional.add(match[1]);
	}
	return { all, optional };
}

/**
 * The object has exactly the names of the Go struct (optional ones may be missing).
 * `ahead` names a field the web already has while the server's struct does not
 * (1.12.0: `encryption`): it is only ignored until the struct has it.
 */
function expectShape(value: object, source: string, type: string, ahead: string[] = []) {
	const { all, optional } = goFields(source, type);
	const keys = Object.keys(value).filter((key) => all.has(key) || !ahead.includes(key));
	for (const key of keys) expect(all, `${type}.${key} is not in the Go struct`).toContain(key);
	for (const name of all) {
		if (!optional.has(name)) expect(keys, `${type}.${name} is missing`).toContain(name);
	}
}

const S3: S3Config = {
	endpoint: 'https://s3.example.org',
	region: 'eu-west-3',
	bucket: 'orrby-files',
	prefix: 'orrby/',
	accessKey: 'AKIA-TEST',
	secretKey: 'secret-test',
	pathStyle: false
};

describe('the HTTP client and the Go routes', () => {
	function recorder() {
		const calls: { method: string; path: string; body: unknown; code: string | null }[] = [];
		const fetchFn = ((url: string, init: RequestInit) => {
			calls.push({
				method: String(init.method),
				path: url.replace('/api/v1', ''),
				body: init.body === undefined ? undefined : JSON.parse(String(init.body)),
				code: (init.headers as Record<string, string>)['X-Setup-Code'] ?? null
			});
			return Promise.resolve(
				new Response('{}', { status: 200, headers: { 'Content-Type': 'application/json' } })
			);
		}) as unknown as typeof fetch;
		return { calls, api: createHttpApi(fetchFn) };
	}

	it('calls the five new routes the server serves, with their method', async () => {
		const { calls, api } = recorder();
		await api.setupCheckup('K7QM4XJ2PR8T', { backend: 's3', s3: S3 });
		await api.adminCheckup();
		await api.adminStorage();
		await api.saveS3Keys({ accessKey: 'a', secretKey: 'b' });
		await api.resetVault({ confirm: true, fingerprint: 'fp-2-1' });
		const routes = goRoutes();
		expect(calls.map((c) => `${c.method} ${c.path}`)).toEqual([
			'POST /setup/checkup',
			'POST /admin/checkup',
			'GET /admin/storage',
			'PUT /admin/storage/s3/keys',
			'POST /admin/storage/vault/reset'
		]);
		for (const call of calls)
			expect(routes, `${call.method} ${call.path}`).toContain(`${call.method} ${call.path}`);
	});

	it('sends the setup code on the setup routes only', async () => {
		const { calls, api } = recorder();
		await api.setupCheckup('K7QM4XJ2PR8T', { backend: 'local' });
		await api.adminCheckup();
		expect(calls.map((c) => c.code)).toEqual(['K7QM4XJ2PR8T', null]);
	});

	it('sends the field names the server reads', async () => {
		const { calls, api } = recorder();
		await api.setupCheckup('K7QM4XJ2PR8T', { backend: 's3', s3: S3 });
		await api.testStorage('K7QM4XJ2PR8T', { s3: S3 });
		await api.saveS3Keys({ accessKey: 'a', secretKey: 'b' });
		await api.resetVault({ confirm: true, fingerprint: 'fp-2-1' });
		const [checkup, test, keys, reset] = calls.map((c) => c.body as Record<string, object>);
		expectShape(checkup, STORAGE_ADMIN, 'setupCheckupRequest');
		expectShape(checkup.s3, STORAGE_ADMIN, 's3Input');
		expectShape(test, STORAGE_ADMIN, 'testStorageRequest');
		expectShape(keys, STORAGE_ADMIN, 's3KeysRequest');
		expectShape(reset, STORAGE_ADMIN, 'vaultResetRequest');
	});

	it('does not send a body to the checkup of Administration', async () => {
		const { calls, api } = recorder();
		await api.adminCheckup();
		expect(calls[0].body).toBeUndefined();
	});
});

describe('the mock follows the Go answers', () => {
	const setup = (storage: SetupRequest['storage']): SetupRequest => ({
		admin: { username: 'alex', password: 'Tr0ub4dor&3xyz' },
		audience: 'personal',
		storage
	});

	/** A mock that keeps its state between calls, like sessionStorage. */
	function fresh() {
		let saved: string | null = null;
		return createMockApi({
			latencyMs: 0,
			storage: { getItem: () => saved, setItem: (_key, value) => (saved = value) }
		});
	}

	async function onS3() {
		const mock = fresh();
		await mock.setup(
			MOCK_SETUP_CODE,
			setup({ mode: 'managed', backend: 's3', s3: S3, mounts: [] })
		);
		return mock;
	}

	it('answers GET /admin/storage with the fields of adminStorageResponse', async () => {
		const mock = await onS3();
		const storage = await mock.adminStorage();
		expectShape(storage, STORAGE_ADMIN, 'adminStorageResponse', ['encryption']);
		expectShape(storage.s3!, STORAGE_ADMIN, 'adminS3JSON');
		expectShape(storage.vault, STORAGE_ADMIN, 'vaultJSON');
		expectShape(storage.vault.secrets[0], STORAGE_ADMIN, 'vaultEntryJSON');
		expect(storage.s3).toMatchObject({
			accessKeySet: true,
			secretKeySet: true,
			prefix: 'orrby/'
		});
		// The keys are never sent back.
		expect(JSON.stringify(storage)).not.toContain('secret-test');
		expect(JSON.stringify(storage)).not.toContain('AKIA-TEST');
	});

	it('leaves out `s3` for a local storage', async () => {
		const mock = fresh();
		await mock.setup(MOCK_SETUP_CODE, setup({ mode: 'managed', backend: 'local', mounts: [] }));
		const storage = await mock.adminStorage();
		expectShape(storage, STORAGE_ADMIN, 'adminStorageResponse', ['encryption']);
		expect(storage.s3).toBeUndefined();
		expect(storage.state).toBe('ready');
	});

	it('answers a checkup with findings of the Go shape and known ids and reasons', async () => {
		const mock = await onS3();
		const report = await mock.adminCheckup();
		expectShape(report, CHECKUP, 'Report');
		for (const finding of report.findings) {
			expectShape(finding, CHECKUP, 'Finding');
			expect(KNOWN_REASONS, finding.id).toHaveProperty(finding.id);
			if (finding.reason && finding.reason !== 'skipped') {
				expect(KNOWN_REASONS[finding.id], `${finding.id} ${finding.reason}`).toContain(
					finding.reason
				);
			}
		}
	});

	it('knows every reason the Go storage layer can give for a failing S3 step', () => {
		const goReasons = [
			...read('internal/storage/s3.go').matchAll(/S3Reason\w+\s*=\s*"(\w+)"/g)
		].map((match) => match[1]);
		expect(goReasons.length).toBeGreaterThan(8);
		const known = new Set(
			Object.entries(KNOWN_REASONS)
				.filter(([id]) => id.startsWith('s3.'))
				.flatMap(([, reasons]) => reasons)
		);
		for (const reason of goReasons) expect(known, reason).toContain(reason);
	});

	it('knows every id the Go checkup can give', () => {
		const ids = new Set(
			[...CHECKUP.matchAll(/ID:\s*"([a-z0-9]+\.[a-z0-9]+)"/g)].map((match) => match[1])
		);
		for (const id of ids) expect(KNOWN_REASONS, id).toHaveProperty(id);
	});

	it('refuses the S3 keys when the storage is local (backend_locked)', async () => {
		const mock = fresh();
		await mock.setup(MOCK_SETUP_CODE, setup({ mode: 'managed', backend: 'local', mounts: [] }));
		await expect(mock.saveS3Keys({ accessKey: 'a', secretKey: 'b' })).rejects.toMatchObject({
			status: 409,
			code: 'backend_locked'
		});
	});

	it('refuses an empty key (422 on the field)', async () => {
		const mock = await onS3();
		await expect(mock.saveS3Keys({ accessKey: 'a', secretKey: ' ' })).rejects.toMatchObject({
			status: 422,
			fields: { secretKey: 'required' }
		});
	});

	it('saves keys that pass the test, and answers the new storage', async () => {
		const mock = await onS3();
		const result = await mock.saveS3Keys({ accessKey: 'NEW', secretKey: 'new-secret' });
		expectShape(result, STORAGE_ADMIN, 's3KeysResponse');
		expect(result.saved).toBe(true);
		expect(result.storage.state).toBe('ready');
	});

	it('does not save keys that fail the test, and says where', async () => {
		const mock = await onS3();
		const result = await mock.saveS3Keys({ accessKey: 'NEW', secretKey: 'wrong' });
		expect(result.saved).toBe(false);
		expect(result.findings.find((f) => f.status === 'problem')).toMatchObject({
			id: 's3.credentials',
			reason: 'signature'
		});
	});

	it('refuses keys while the vault is locked (vault_locked), and unlocks it on reset', async () => {
		let saved: string | null = null;
		const mock = createMockApi({
			latencyMs: 0,
			preset: 'ready',
			demoStorage: 's3-locked',
			storage: { getItem: () => saved, setItem: (_key, value) => (saved = value) }
		});
		const locked = await mock.adminStorage();
		expect(locked.state).toBe('vault_locked');
		expect(locked.vault).toMatchObject({ locked: true, reason: 'missing' });
		await expect(mock.saveS3Keys({ accessKey: 'a', secretKey: 'b' })).rejects.toMatchObject({
			status: 409,
			code: 'vault_locked'
		});
		const after = await mock.resetVault({
			confirm: true,
			fingerprint: locked.vault.fingerprint
		});
		expect(after.vault.locked).toBe(false);
		expect(after.vault.secrets).toEqual([]);
		expect(after.state).toBe('keys_missing');
		expect(after.s3).toMatchObject({ accessKeySet: false, secretKeySet: false });
		// Now the keys can be entered again.
		const keys = await mock.saveS3Keys({ accessKey: 'a', secretKey: 'b' });
		expect(keys.saved).toBe(true);
		expect(keys.storage.state).toBe('ready');
	});

	it('refuses a reset whose fingerprint is out of date (vault_changed)', async () => {
		let saved: string | null = null;
		const mock = createMockApi({
			latencyMs: 0,
			preset: 'ready',
			demoStorage: 's3-locked',
			storage: { getItem: () => saved, setItem: (_key, value) => (saved = value) }
		});
		const secrets = (await mock.adminStorage()).vault.secrets.length;
		await expect(
			mock.resetVault({ confirm: true, fingerprint: 'fp-stale' })
		).rejects.toMatchObject({ status: 409, code: 'vault_changed' });
		// Nothing was erased.
		expect((await mock.adminStorage()).vault.secrets).toHaveLength(secrets);
	});

	it('refuses a reset while the vault is not locked (vault_not_locked)', async () => {
		const mock = await onS3();
		const { vault } = await mock.adminStorage();
		await expect(
			mock.resetVault({ confirm: true, fingerprint: vault.fingerprint })
		).rejects.toMatchObject({ status: 409, code: 'vault_not_locked' });
		expect((await mock.adminStorage()).vault.secrets).toHaveLength(vault.secrets.length);
	});

	it('reserves the storage routes to an administrator', async () => {
		const mock = await onS3();
		await mock.logout();
		await expect(mock.adminStorage()).rejects.toBeInstanceOf(ApiError);
		await expect(mock.adminCheckup()).rejects.toMatchObject({ status: 401 });
		await mock.login({ username: 'camille', password: 'orrby-demo-1234', remember: false });
		await expect(mock.adminStorage()).rejects.toMatchObject({ status: 403 });
		await expect(mock.saveS3Keys({ accessKey: 'a', secretKey: 'b' })).rejects.toMatchObject({
			status: 403
		});
		await expect(
			mock.resetVault({ confirm: true, fingerprint: 'fp-2-1' })
		).rejects.toMatchObject({
			status: 403
		});
	});

	it('wants the setup code for the setup checkup, and the S3 fields when S3 is chosen', async () => {
		const mock = fresh();
		await expect(
			mock.setupCheckup('WRONG-CODE-0000', { backend: 'local' })
		).rejects.toMatchObject({
			code: 'setup_code_invalid'
		});
		await expect(
			mock.setupCheckup(MOCK_SETUP_CODE, { backend: 's3', s3: { ...S3, bucket: '' } })
		).rejects.toMatchObject({ status: 422, fields: { 's3.bucket': 'required' } });
		const report = await mock.setupCheckup(MOCK_SETUP_CODE, { backend: 's3', s3: S3 });
		expect(report.findings.some((f) => f.id.startsWith('s3.'))).toBe(true);
		expect(
			(await mock.setupCheckup(MOCK_SETUP_CODE, { backend: 'local' })).findings.some((f) =>
				f.id.startsWith('s3.')
			)
		).toBe(false);
	});

	it('finds the problem of a wrong secret key in the setup checkup and the test alike', async () => {
		const mock = fresh();
		const wrong = { ...S3, secretKey: 'wrong' };
		const test = await mock.testStorage(MOCK_SETUP_CODE, { s3: wrong });
		expect(test.ok).toBe(false);
		const report = await mock.setupCheckup(MOCK_SETUP_CODE, { backend: 's3', s3: wrong });
		expect(report.findings.find((f) => f.id === 's3.credentials')).toMatchObject({
			status: 'problem'
		});
	});

	it('refuses a bucket name S3 would refuse, as the server does (422)', async () => {
		const mock = fresh();
		await expect(
			mock.testStorage(MOCK_SETUP_CODE, { s3: { ...S3, bucket: 'Bad_Name' } })
		).rejects.toMatchObject({ status: 422, fields: { 's3.bucket': 'invalid' } });
	});
});
