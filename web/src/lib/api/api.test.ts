import { beforeEach, describe, expect, it } from 'vitest';
import { ApiError, createHttpApi, parseError } from './client.ts';
import {
	createMockApi,
	leavesNoActiveAdmin,
	LOGIN_WINDOW_SECONDS,
	MOCK_DEMO_PASSWORD,
	MOCK_SETUP_CODE,
	mockAddFile
} from './mock.ts';
import type { Api, SetupRequest, User } from './types.ts';

/* ---- The real client: ApiError parsing and request shape (fake fetch) ---- */

function json(status: number, body: unknown, headers: Record<string, string> = {}): Response {
	return new Response(JSON.stringify(body), {
		status,
		headers: { 'Content-Type': 'application/json', ...headers }
	});
}

describe('parseError', () => {
	it('reads the documented error body', async () => {
		const error = await parseError(
			json(422, {
				error: { code: 'validation', message: 'bad', fields: { 'admin.username': 'taken' } }
			})
		);
		expect(error).toBeInstanceOf(ApiError);
		expect(error.status).toBe(422);
		expect(error.code).toBe('validation');
		expect(error.message).toBe('bad');
		expect(error.fields).toEqual({ 'admin.username': 'taken' });
		expect(error.retryAfter).toBeUndefined();
	});

	it('reads Retry-After in seconds', async () => {
		const error = await parseError(
			json(429, { error: { code: 'rate_limited', message: 'slow' } }, { 'Retry-After': '30' })
		);
		expect(error.code).toBe('rate_limited');
		expect(error.retryAfter).toBe(30);
	});

	it('ignores a Retry-After that is not a number of seconds', async () => {
		const error = await parseError(
			json(429, { error: { code: 'rate_limited', message: '' } }, { 'Retry-After': 'soon' })
		);
		expect(error.retryAfter).toBeUndefined();
	});

	it('falls back to unknown for a body that is not JSON', async () => {
		const error = await parseError(new Response('<html>Bad gateway</html>', { status: 502 }));
		expect(error.status).toBe(502);
		expect(error.code).toBe('unknown');
	});

	it('falls back to unknown for JSON of another shape', async () => {
		expect((await parseError(json(500, { oops: true }))).code).toBe('unknown');
	});
});

describe('createHttpApi', () => {
	function recorder(respond: () => Response) {
		const calls: { url: string; init: RequestInit }[] = [];
		const fetchFn = ((url: string, init: RequestInit) => {
			calls.push({ url, init });
			return Promise.resolve(respond());
		}) as unknown as typeof fetch;
		return { calls, api: createHttpApi(fetchFn) };
	}

	it('sends JSON with the session cookie and parses the answer', async () => {
		const { calls, api } = recorder(() => json(200, { user: { id: 1 } }));
		const result = await api.login({ username: 'alex', password: 'x', remember: true });
		expect(result).toEqual({ user: { id: 1 } });
		expect(calls[0].url).toBe('/api/v1/auth/login');
		expect(calls[0].init.method).toBe('POST');
		expect(calls[0].init.credentials).toBe('same-origin');
		expect(calls[0].init.body).toBe('{"username":"alex","password":"x","remember":true}');
		expect(calls[0].init.headers).toHaveProperty('Content-Type', 'application/json');
	});

	it('sends no body and no content type for a GET', async () => {
		const { calls, api } = recorder(() => json(200, { done: false }));
		await api.setupStatus();
		expect(calls[0].init.body).toBeUndefined();
		expect(calls[0].init.headers).not.toHaveProperty('Content-Type');
	});

	it('sends the setup code in X-Setup-Code on every setup route but the status', async () => {
		const { calls, api } = recorder(() => json(200, {}));
		await api.setupStatus();
		await api.verifySetupCode('K7QM4XJ2PR8T');
		await api.setupMounts('K7QM4XJ2PR8T');
		await api.testStorage('K7QM4XJ2PR8T', { s3: {} as never });
		await api.setup('K7QM4XJ2PR8T', SETUP);
		expect(calls.map((c) => `${c.init.method} ${c.url}`)).toEqual([
			'GET /api/v1/setup/status',
			'POST /api/v1/setup/verify-code',
			'GET /api/v1/setup/mounts',
			'POST /api/v1/setup/test-storage',
			'POST /api/v1/setup'
		]);
		expect(calls[0].init.headers).not.toHaveProperty('X-Setup-Code');
		for (const call of calls.slice(1)) {
			expect(call.init.headers).toHaveProperty('X-Setup-Code', 'K7QM4XJ2PR8T');
		}
		expect(calls[1].init.body).toBeUndefined();
		expect(JSON.parse(calls[4].init.body as string)).toEqual(SETUP);
	});

	it('builds the DELETE path and accepts a 204', async () => {
		const { calls, api } = recorder(() => new Response(null, { status: 204 }));
		await expect(api.deleteUser(7)).resolves.toBeUndefined();
		expect(calls[0].url).toBe('/api/v1/admin/users/7');
		expect(calls[0].init.method).toBe('DELETE');
	});

	it('rejects with an ApiError on an error answer', async () => {
		const { api } = recorder(() =>
			json(401, { error: { code: 'invalid_credentials', message: '' } })
		);
		await expect(
			api.login({ username: 'a', password: 'b', remember: false })
		).rejects.toMatchObject({ status: 401, code: 'invalid_credentials' });
	});

	describe('two-step sign-in', () => {
		const sent = (call: { init: RequestInit }) => JSON.parse(call.init.body as string);

		it('POST /auth/login/2fa sends the token and the code, and answers the user', async () => {
			const { calls, api } = recorder(() => json(200, { user: { id: 1 } }));
			await expect(api.loginCode({ token: 'tok', code: '123456' })).resolves.toEqual({
				user: { id: 1 }
			});
			expect(calls[0].url).toBe('/api/v1/auth/login/2fa');
			expect(calls[0].init.method).toBe('POST');
			expect(sent(calls[0])).toEqual({ token: 'tok', code: '123456' });
		});

		it('GET /auth/2fa sends no body and answers the status', async () => {
			const status = { enabled: true, available: true, recoveryCodesLeft: 7 };
			const { calls, api } = recorder(() => json(200, status));
			await expect(api.twoFactorStatus()).resolves.toEqual(status);
			expect(calls[0].url).toBe('/api/v1/auth/2fa');
			expect(calls[0].init.method).toBe('GET');
			expect(calls[0].init.body).toBeUndefined();
		});

		it('POST /auth/2fa/setup sends the password and answers the secret', async () => {
			const setup = { secret: 'JBSW', uri: 'otpauth://totp/x', qr: 'data:,' };
			const { calls, api } = recorder(() => json(200, setup));
			await expect(api.twoFactorSetup('pass-word-1')).resolves.toEqual(setup);
			expect(calls[0].url).toBe('/api/v1/auth/2fa/setup');
			expect(calls[0].init.method).toBe('POST');
			expect(sent(calls[0])).toEqual({ password: 'pass-word-1' });
		});

		it('POST /auth/2fa/enable sends the code and answers the recovery codes', async () => {
			const { calls, api } = recorder(() => json(200, { recoveryCodes: ['AAAA-BBBB-CCCC'] }));
			await expect(api.twoFactorEnable('123456')).resolves.toEqual({
				recoveryCodes: ['AAAA-BBBB-CCCC']
			});
			expect(calls[0].url).toBe('/api/v1/auth/2fa/enable');
			expect(calls[0].init.method).toBe('POST');
			expect(sent(calls[0])).toEqual({ code: '123456' });
		});

		it('POST /auth/2fa/recovery-codes sends the password and a code', async () => {
			const { calls, api } = recorder(() => json(200, { recoveryCodes: ['DDDD-EEEE-FFFF'] }));
			await expect(api.twoFactorRecoveryCodes('pass-word-1', '123456')).resolves.toEqual({
				recoveryCodes: ['DDDD-EEEE-FFFF']
			});
			expect(calls[0].url).toBe('/api/v1/auth/2fa/recovery-codes');
			expect(calls[0].init.method).toBe('POST');
			expect(sent(calls[0])).toEqual({ password: 'pass-word-1', code: '123456' });
		});

		it('POST /auth/2fa/disable sends the password and a code, and accepts a 204', async () => {
			const { calls, api } = recorder(() => new Response(null, { status: 204 }));
			await expect(
				api.twoFactorDisable('pass-word-1', 'AAAA-BBBB-CCCC')
			).resolves.toBeUndefined();
			expect(calls[0].url).toBe('/api/v1/auth/2fa/disable');
			expect(calls[0].init.method).toBe('POST');
			expect(sent(calls[0])).toEqual({ password: 'pass-word-1', code: 'AAAA-BBBB-CCCC' });
		});

		it.each([
			[
				'loginCode',
				(api: Api) => api.loginCode({ token: 't', code: 'c' }),
				403,
				'invalid_code'
			],
			[
				'loginCode',
				(api: Api) => api.loginCode({ token: 't', code: 'c' }),
				401,
				'challenge_expired'
			],
			[
				'loginCode',
				(api: Api) => api.loginCode({ token: 't', code: 'c' }),
				503,
				'code_unavailable'
			],
			['twoFactorSetup', (api: Api) => api.twoFactorSetup('p'), 403, 'wrong_password'],
			['twoFactorSetup', (api: Api) => api.twoFactorSetup('p'), 409, 'already_enabled'],
			['twoFactorSetup', (api: Api) => api.twoFactorSetup('p'), 503, 'vault_locked'],
			['twoFactorEnable', (api: Api) => api.twoFactorEnable('c'), 403, 'invalid_code'],
			[
				'twoFactorRecoveryCodes',
				(api: Api) => api.twoFactorRecoveryCodes('p', 'c'),
				403,
				'invalid_code'
			],
			[
				'twoFactorDisable',
				(api: Api) => api.twoFactorDisable('p', 'c'),
				403,
				'wrong_password'
			],
			['twoFactorStatus', (api: Api) => api.twoFactorStatus(), 401, 'unauthorized']
		])('%s rejects with the code of the answer (%i %s)', async (_name, call, status, code) => {
			const { api } = recorder(() => json(status, { error: { code, message: '' } }));
			await expect(call(api)).rejects.toMatchObject({ status, code });
		});
	});

	it('rejects with a network error when fetch fails', async () => {
		const api = createHttpApi((() => Promise.reject(new TypeError('offline'))) as typeof fetch);
		await expect(api.me()).rejects.toMatchObject({ status: 0, code: 'network' });
	});
});

/* ---- The mock API: the behaviours the screens rely on ---- */

function memoryStorage() {
	const data = new Map<string, string>();
	return {
		getItem: (key: string) => data.get(key) ?? null,
		setItem: (key: string, value: string) => void data.set(key, value)
	};
}

const SETUP: SetupRequest = {
	admin: { username: 'alex', password: 'correct-horse-9' },
	audience: 'personal',
	storage: { mode: 'managed', backend: 'local', mounts: [] }
};

async function rejection(promise: Promise<unknown>): Promise<ApiError> {
	try {
		await promise;
	} catch (error) {
		expect(error).toBeInstanceOf(ApiError);
		return error as ApiError;
	}
	throw new Error('expected the call to fail');
}

describe('mock API', () => {
	let storage: ReturnType<typeof memoryStorage>;
	let time: number;
	let api: Api;

	const fresh = () => createMockApi({ storage, latencyMs: 0, now: () => time });

	beforeEach(() => {
		storage = memoryStorage();
		time = Date.UTC(2026, 10, 14, 12);
		api = fresh();
	});

	describe('setup', () => {
		it('runs once: a second call is 409 setup_done', async () => {
			expect(await api.setupStatus()).toEqual({ done: false });
			const { user } = await api.setup(MOCK_SETUP_CODE, SETUP);
			expect(user).toMatchObject({ username: 'alex', isAdmin: true, source: 'local' });
			expect(user).not.toHaveProperty('password');
			expect(await api.setupStatus()).toEqual({ done: true });
			const error = await rejection(api.setup(MOCK_SETUP_CODE, SETUP));
			expect([error.status, error.code]).toEqual([409, 'setup_done']);
		});

		it('logs the admin in', async () => {
			await expect(api.me()).rejects.toMatchObject({ status: 401, code: 'unauthenticated' });
			await api.setup(MOCK_SETUP_CODE, SETUP);
			expect((await api.me()).user.username).toBe('alex');
		});

		it('keeps its state across a reload (same storage)', async () => {
			await api.setup(MOCK_SETUP_CODE, SETUP);
			const reloaded = fresh();
			expect(await reloaded.setupStatus()).toEqual({ done: true });
			expect((await reloaded.me()).user.username).toBe('alex');
		});

		it('refuses bad fields with 422 and the shared field codes', async () => {
			const error = await rejection(
				api.setup(MOCK_SETUP_CODE, {
					...SETUP,
					admin: { username: 'Al', password: 'short' },
					storage: { mode: 'both', backend: 's3', s3: undefined, mounts: [] }
				})
			);
			expect(error.status).toBe(422);
			expect(error.fields).toMatchObject({
				'admin.username': 'too_short',
				'admin.password': 'too_short',
				'storage.s3.endpoint': 'required',
				'storage.s3.bucket': 'required',
				'storage.mounts': 'required'
			});
			expect(await api.setupStatus()).toEqual({ done: false });
		});

		it('checks the setup code like the server', async () => {
			await expect(api.verifySetupCode(' k7qm 4xj2 pr8t ')).resolves.toBeUndefined();
			for (const call of [
				() => api.verifySetupCode('AAAA-AAAA-AAAA'),
				() => api.setupMounts(''),
				() => api.testStorage('AAAA-AAAA-AAAA', { s3: {} as never }),
				() => api.setup('AAAA-AAAA-AAAA', SETUP)
			]) {
				const error = await rejection(call());
				expect([error.status, error.code]).toEqual([403, 'setup_code_invalid']);
			}
			expect(await api.setupStatus()).toEqual({ done: false });
			await api.setup(MOCK_SETUP_CODE, SETUP);
			const done = await rejection(api.verifySetupCode(MOCK_SETUP_CODE));
			expect([done.status, done.code]).toEqual([409, 'setup_done']);
		});

		it('lists mounts and tests S3', async () => {
			expect((await api.setupMounts(MOCK_SETUP_CODE)).mounts.length).toBeGreaterThan(0);
			const s3 = {
				endpoint: 'https://s3.example.org',
				region: 'eu-west-1',
				bucket: 'orrby',
				accessKey: 'key',
				secretKey: 'secret',
				pathStyle: true
			};
			expect((await api.testStorage(MOCK_SETUP_CODE, { s3 })).ok).toBe(true);
			// Like the server: an address that is not a URL is a 422 on the field, not a test result.
			const notUrl = await rejection(
				api.testStorage(MOCK_SETUP_CODE, { s3: { ...s3, endpoint: 'not a url' } })
			);
			expect([notUrl.status, notUrl.fields]).toEqual([422, { 's3.endpoint': 'invalid' }]);
			expect(
				(await api.testStorage(MOCK_SETUP_CODE, { s3: { ...s3, bucket: 'missing' } })).ok
			).toBe(false);
		});

		it('answers required for a missing audience and invalid for an unknown one', async () => {
			const missing = await rejection(
				api.setup(MOCK_SETUP_CODE, {
					...SETUP,
					audience: undefined as unknown as 'personal'
				})
			);
			expect(missing.fields).toEqual({ audience: 'required' });
			const empty = await rejection(
				api.setup(MOCK_SETUP_CODE, { ...SETUP, audience: '' as 'personal' })
			);
			expect(empty.fields).toEqual({ audience: 'required' });
			const unknown = await rejection(
				api.setup(MOCK_SETUP_CODE, { ...SETUP, audience: 'family' as 'team' })
			);
			expect(unknown.fields).toEqual({ audience: 'invalid' });
		});

		it('gives nobody a personal space when only existing folders are used', async () => {
			await api.setup(MOCK_SETUP_CODE, {
				...SETUP,
				storage: {
					mode: 'mounted',
					backend: 'local',
					mounts: [{ path: '/mnt/photos', readOnly: true }]
				}
			});
			const { users } = await api.listUsers();
			expect(users.map((u) => u.usedBytes)).toEqual([0, 0, 0]);
			const { user } = await api.createUser({
				username: 'lea',
				password: 'long-enough-1',
				isAdmin: false
			});
			expect(user.usedBytes).toBe(0);
		});

		it('seeds the admin, Camille and Sami with usage figures', async () => {
			await api.setup(MOCK_SETUP_CODE, SETUP);
			const { users } = await api.listUsers();
			expect(users.map((u) => u.username)).toEqual(['alex', 'camille', 'sami']);
			expect(users.every((u) => u.usedBytes > 0)).toBe(true);
			expect(users.find((u) => u.username === 'camille')?.quotaBytes).not.toBeNull();
		});
	});

	describe('login', () => {
		beforeEach(async () => {
			await api.setup(MOCK_SETUP_CODE, SETUP);
			await api.logout();
		});

		it('logs in with the credentials of setup and records the time', async () => {
			const answer = await api.login({
				username: 'alex',
				password: SETUP.admin.password,
				remember: false
			});
			// Without two-step sign-in, the answer is the user (no code step).
			if (!('user' in answer)) throw new Error('unexpected code step');
			const { user } = answer;
			expect(user.lastLoginAt).toBe(new Date(time).toISOString());
			expect((await api.me()).user.id).toBe(user.id);
		});

		it('does not say which field was wrong', async () => {
			const wrongPassword = await rejection(
				api.login({ username: 'alex', password: 'nope-nope-nope', remember: false })
			);
			const wrongUser = await rejection(
				api.login({ username: 'ghost', password: SETUP.admin.password, remember: false })
			);
			expect([wrongPassword.status, wrongPassword.code]).toEqual([
				401,
				'invalid_credentials'
			]);
			expect(wrongUser.message).toBe(wrongPassword.message);
		});

		// Spec change (matches the server): 5 failures are allowed in a 15 min
		// window and the 6th attempt answers 429, with the rest of the window.
		it('answers 429 from the 6th attempt, with the rest of the 15 min window', async () => {
			const bad = { username: 'alex', password: 'wrong-wrong-1', remember: false };
			const good = { username: 'alex', password: SETUP.admin.password, remember: false };
			for (let i = 0; i < 5; i++) {
				expect((await rejection(api.login(bad))).status).toBe(401);
				time += 60_000;
			}
			// 5 minutes after the first failure the window has 10 minutes left.
			const locked = await rejection(api.login(good));
			expect([locked.status, locked.code, locked.retryAfter]).toEqual([
				429,
				'rate_limited',
				600
			]);

			time += 100_000;
			expect((await rejection(api.login(good))).retryAfter).toBe(500);
			expect(LOGIN_WINDOW_SECONDS).toBe(900);

			time += 500_000;
			await expect(api.login(good)).resolves.toHaveProperty('user');
		});

		it('counts the window from the first failure and forgets old failures', async () => {
			const bad = { username: 'alex', password: 'wrong-wrong-1', remember: false };
			for (let i = 0; i < 4; i++) await rejection(api.login(bad));
			time += 15 * 60_000;
			// A new window: 5 more failures are allowed before the 429.
			for (let i = 0; i < 5; i++) expect((await rejection(api.login(bad))).status).toBe(401);
			const locked = await rejection(api.login(bad));
			expect([locked.status, locked.retryAfter]).toEqual([429, 900]);
			// The last second of the window still answers at least 1.
			time += 899_500;
			expect((await rejection(api.login(bad))).retryAfter).toBe(1);
		});

		it('resets the failure count after a success', async () => {
			const bad = { username: 'alex', password: 'wrong-wrong-1', remember: false };
			for (let i = 0; i < 4; i++) await rejection(api.login(bad));
			await api.login({ username: 'alex', password: SETUP.admin.password, remember: false });
			for (let i = 0; i < 4; i++) expect((await rejection(api.login(bad))).status).toBe(401);
		});

		it('logout ends the session', async () => {
			await api.login({ username: 'alex', password: SETUP.admin.password, remember: false });
			await api.logout();
			await expect(api.me()).rejects.toMatchObject({ status: 401 });
		});
	});

	describe('users', () => {
		let adminId: number;

		beforeEach(async () => {
			adminId = (await api.setup(MOCK_SETUP_CODE, SETUP)).user.id;
		});

		it('requires a session and the admin role', async () => {
			await api.logout();
			await expect(api.listUsers()).rejects.toMatchObject({ status: 401 });
			await api.login({ username: 'camille', password: MOCK_DEMO_PASSWORD, remember: false });
			await expect(api.listUsers()).rejects.toMatchObject({ status: 403, code: 'forbidden' });
		});

		it('creates a user and refuses a taken or invalid one', async () => {
			const { user } = await api.createUser({
				username: 'lea',
				password: 'long-enough-1',
				isAdmin: false
			});
			expect(user).toMatchObject({
				username: 'lea',
				isAdmin: false,
				usedBytes: 0,
				lastLoginAt: null
			});
			const taken = await rejection(
				api.createUser({ username: 'lea', password: 'long-enough-1', isAdmin: false })
			);
			expect(taken.fields).toEqual({ username: 'taken' });
			const invalid = await rejection(
				api.createUser({ username: 'Bad Name', password: 'short', isAdmin: false })
			);
			expect(invalid.fields).toEqual({ username: 'invalid', password: 'too_short' });
		});

		it('disables and re-enables a user, who then cannot sign in', async () => {
			const camille = (await api.listUsers()).users.find((u) => u.username === 'camille')!;
			expect((await api.updateUser(camille.id, { disabled: true })).user.disabled).toBe(true);
			await api.logout();
			await expect(
				api.login({ username: 'camille', password: MOCK_DEMO_PASSWORD, remember: false })
			).rejects.toMatchObject({ code: 'invalid_credentials' });
			await api.login({ username: 'alex', password: SETUP.admin.password, remember: false });
			expect((await api.updateUser(camille.id, { disabled: false })).user.disabled).toBe(
				false
			);
		});

		it('resets a password, validating it', async () => {
			const sami = (await api.listUsers()).users.find((u) => u.username === 'sami')!;
			const error = await rejection(api.updateUser(sami.id, { password: 'short' }));
			expect(error.fields).toEqual({ password: 'too_short' });
			await api.updateUser(sami.id, { password: 'brand-new-pass-1' });
			await api.logout();
			await expect(
				api.login({ username: 'sami', password: 'brand-new-pass-1', remember: false })
			).resolves.toHaveProperty('user');
		});

		it("refuses an admin's own password: it goes through Account", async () => {
			const error = await rejection(
				api.updateUser(adminId, { password: 'another-pass-123' })
			);
			expect([error.status, error.code]).toEqual([403, 'forbidden']);
			expect((await api.me()).user.id).toBe(adminId);
			// The password in force has not changed.
			await api.logout();
			await expect(
				api.login({ username: 'alex', password: SETUP.admin.password, remember: false })
			).resolves.toHaveProperty('user');
		});

		it('promotes another user to admin', async () => {
			const sami = (await api.listUsers()).users.find((u) => u.username === 'sami')!;
			expect((await api.updateUser(sami.id, { isAdmin: true })).user.isAdmin).toBe(true);
			expect((await api.updateUser(sami.id, { isAdmin: false })).user.isAdmin).toBe(false);
		});

		it('refuses self actions with 409 self_action', async () => {
			for (const patch of [{ disabled: true }, { isAdmin: false }]) {
				const error = await rejection(api.updateUser(adminId, patch));
				expect([error.status, error.code]).toEqual([409, 'self_action']);
			}
			const removal = await rejection(api.deleteUser(adminId));
			expect([removal.status, removal.code]).toEqual([409, 'self_action']);
			// Your own password goes through Account (owner's decision, 2026-11-25).
			const reset = await rejection(
				api.updateUser(adminId, { password: 'another-pass-123' })
			);
			expect([reset.status, reset.code]).toEqual([403, 'forbidden']);
		});

		it('keeps self_action first and lets an admin act on another admin', async () => {
			const sami = (await api.listUsers()).users.find((u) => u.username === 'sami')!;
			await api.updateUser(sami.id, { isAdmin: true });
			// Two active admins: demoting, disabling or deleting the other one is fine.
			await api.updateUser(sami.id, { isAdmin: false });
			await api.updateUser(sami.id, { isAdmin: true });
			await api.updateUser(sami.id, { disabled: true });
			await api.deleteUser(sami.id);
			// Alone again: your own account still answers self_action, not last_admin.
			const error = await rejection(api.updateUser(adminId, { isAdmin: false }));
			expect(error.code).toBe('self_action');
		});

		it('deletes another user and answers 404 for an unknown one', async () => {
			const sami = (await api.listUsers()).users.find((u) => u.username === 'sami')!;
			await api.deleteUser(sami.id);
			expect((await api.listUsers()).users.map((u) => u.username)).toEqual([
				'alex',
				'camille'
			]);
			expect((await rejection(api.deleteUser(sami.id))).status).toBe(404);
			expect((await rejection(api.updateUser(999, { disabled: true }))).status).toBe(404);
		});
	});

	describe('files', () => {
		let spaceId: number;

		/** The id of a node of the root, found by name. */
		async function rootId(name: string): Promise<string> {
			const node = (await api.listRoot(spaceId)).children.find((n) => n.name === name);
			if (!node) throw new Error(`no ${name} at the root`);
			return node.id;
		}

		async function folder(name: string, parentId: string | null = null): Promise<string> {
			return (await api.createFolder({ spaceId, parentId, name })).node.id;
		}

		const fieldsOf = async (promise: Promise<unknown>) => (await rejection(promise)).fields;

		beforeEach(async () => {
			await api.setup(MOCK_SETUP_CODE, SETUP);
			spaceId = (await api.listSpaces()).spaces[0].id;
		});

		it('needs a session', async () => {
			await api.logout();
			await expect(api.listSpaces()).rejects.toMatchObject({ status: 401 });
			await expect(api.listRoot(spaceId)).rejects.toMatchObject({ status: 401 });
		});

		it('lists the personal space with its demo files, folders first', async () => {
			const { spaces } = await api.listSpaces();
			// The demo's administrator also reaches the team spaces of the mock (#277).
			expect(spaces.filter((s) => s.kind === 'personal')).toHaveLength(1);
			expect(spaces.filter((s) => s.kind === 'shared').length).toBeGreaterThan(0);
			expect(spaces[0]).toMatchObject({ kind: 'personal', access: 'full', quotaBytes: null });
			expect(spaces[0].usedBytes).toBeGreaterThan(0);
			const root = await api.listRoot(spaceId);
			expect(root.folder).toBeNull();
			expect(root.path).toEqual([]);
			const dirs = root.children.map((n) => n.isDir);
			expect(dirs).toEqual([...dirs].sort((a, b) => Number(b) - Number(a)));
			expect(root.children.find((n) => n.name === 'Projets')?.childCount).toBe(2);
		});

		it('lists a folder with its path, and 404s for a file, a trashed or an unknown id', async () => {
			const projects = await rootId('Projets');
			const inside = await api.listFolder(projects);
			expect(inside.path).toEqual([{ id: projects, name: 'Projets' }]);
			expect(inside.folder?.id).toBe(projects);
			const mockups = inside.children.find((n) => n.name === 'Maquettes')!;
			expect((await api.listFolder(mockups.id)).path.map((p) => p.name)).toEqual([
				'Projets',
				'Maquettes'
			]);
			const file = (await api.listFolder(mockups.id)).children[0];
			expect((await rejection(api.listFolder(file.id))).status).toBe(404);
			expect((await rejection(api.listFolder('nope'))).code).toBe('not_found');
			await api.trashNode(mockups.id);
			expect((await rejection(api.listFolder(mockups.id))).status).toBe(404);
			expect((await rejection(api.getNode(mockups.id))).status).toBe(404);
		});

		it('gives a node with the folders it is in', async () => {
			const projects = await rootId('Projets');
			const mockups = (await api.listFolder(projects)).children.find(
				(n) => n.name === 'Maquettes'
			)!;
			const { node, path } = await api.getNode(mockups.id);
			expect(node.name).toBe('Maquettes');
			expect(path).toEqual([{ id: projects, name: 'Projets' }]);
		});

		it('hides the files of other people: 404, never 403', async () => {
			const mine = await rootId('Projets');
			await api.createUser({ username: 'lea', password: 'long-enough-1', isAdmin: false });
			await api.logout();
			await api.login({ username: 'lea', password: 'long-enough-1', remember: false });
			const leaSpace = (await api.listSpaces()).spaces[0];
			expect(leaSpace.id).not.toBe(spaceId);
			expect((await api.listRoot(leaSpace.id)).children).toEqual([]);
			expect((await rejection(api.listRoot(spaceId))).status).toBe(404);
			expect((await rejection(api.listFolder(mine))).status).toBe(404);
			expect((await rejection(api.getNode(mine))).status).toBe(404);
			expect((await rejection(api.updateNode(mine, { name: 'x' }))).status).toBe(404);
			expect((await rejection(api.trashNode(mine))).status).toBe(404);
			expect(
				(await rejection(api.createFolder({ spaceId, parentId: null, name: 'x' }))).status
			).toBe(404);
		});

		it('creates a folder and checks the name', async () => {
			const { node } = await api.createFolder({ spaceId, parentId: null, name: 'Archives' });
			expect(node).toMatchObject({ isDir: true, parentId: null, size: 0, childCount: 0 });
			expect(
				await fieldsOf(api.createFolder({ spaceId, parentId: null, name: 'Archives' }))
			).toEqual({
				name: 'taken'
			});
			expect(await fieldsOf(api.createFolder({ spaceId, parentId: null, name: '' }))).toEqual(
				{
					name: 'required'
				}
			);
			expect(
				await fieldsOf(api.createFolder({ spaceId, parentId: null, name: 'a/b' }))
			).toEqual({
				name: 'invalid'
			});
			expect(
				await fieldsOf(api.createFolder({ spaceId, parentId: null, name: ' x' }))
			).toEqual({
				name: 'invalid'
			});
			const same = await rejection(
				api.createFolder({ spaceId, parentId: null, name: 'Archives' })
			);
			expect([same.status, same.code]).toEqual([422, 'validation']);
		});

		it('takes the first free "name (2)" with onConflict rename', async () => {
			const request = {
				spaceId,
				parentId: null,
				name: 'Photos',
				onConflict: 'rename'
			} as const;
			expect((await api.createFolder(request)).node.name).toBe('Photos');
			expect((await api.createFolder(request)).node.name).toBe('Photos (2)');
			expect((await api.createFolder(request)).node.name).toBe('Photos (3)');
		});

		it('refuses a folder in a file, a trashed folder or another space', async () => {
			const projects = await rootId('Projets');
			const file = (await api.listFolder(projects)).children.find((n) => !n.isDir)!;
			for (const parentId of [file.id, 'nope']) {
				expect(
					(await rejection(api.createFolder({ spaceId, parentId, name: 'x' }))).status
				).toBe(404);
			}
			expect(
				(
					await rejection(
						api.createFolder({ spaceId: spaceId + 50, parentId: null, name: 'x' })
					)
				).status
			).toBe(404);
		});

		it('renames, and refuses a taken or invalid name', async () => {
			const id = await rootId('Vide');
			expect((await api.updateNode(id, { name: 'Vide 2' })).node.name).toBe('Vide 2');
			expect(await fieldsOf(api.updateNode(id, { name: 'Projets' }))).toEqual({
				name: 'taken'
			});
			expect(await fieldsOf(api.updateNode(id, { name: '..' }))).toEqual({ name: 'invalid' });
			// Renaming to its own name is not a conflict.
			expect((await api.updateNode(id, { name: 'Vide 2' })).node.name).toBe('Vide 2');
		});

		it('moves into a folder, to the root, and refuses a name already there', async () => {
			const projects = await rootId('Projets');
			const notes = await rootId('notes-reunion.md');
			const moved = await api.updateNode(notes, { parentId: projects });
			expect(moved.node.parentId).toBe(projects);
			expect((await api.listRoot(spaceId)).children.some((n) => n.id === notes)).toBe(false);
			expect((await api.updateNode(notes, { parentId: null })).node.parentId).toBeNull();
			// "planning-2026.xlsx" exists in Projets: a root file of the same name cannot join it.
			const root = await api.createFolder({
				spaceId,
				parentId: null,
				name: 'planning-2026.xlsx'
			});
			expect(await fieldsOf(api.updateNode(root.node.id, { parentId: projects }))).toEqual({
				name: 'taken'
			});
		});

		it('refuses to move a folder into itself or one of its subfolders', async () => {
			const projects = await rootId('Projets');
			const mockups = (await api.listFolder(projects)).children.find(
				(n) => n.name === 'Maquettes'
			)!;
			expect(await fieldsOf(api.updateNode(projects, { parentId: projects }))).toEqual({
				parentId: 'invalid'
			});
			expect(await fieldsOf(api.updateNode(projects, { parentId: mockups.id }))).toEqual({
				parentId: 'invalid'
			});
			// A file is not a folder, an unknown id is not either.
			const file = (await api.listFolder(mockups.id)).children[0];
			expect(await fieldsOf(api.updateNode(projects, { parentId: file.id }))).toEqual({
				parentId: 'invalid'
			});
			expect(await fieldsOf(api.updateNode(projects, { parentId: 'nope' }))).toEqual({
				parentId: 'invalid'
			});
		});

		it('stamps a whole subtree when trashing, and keeps it counted in usedBytes', async () => {
			const before = (await api.listSpaces()).spaces[0].usedBytes!;
			const photos = await rootId('Photos Lisbonne');
			await api.trashNode(photos);
			expect((await api.listRoot(spaceId)).children.some((n) => n.id === photos)).toBe(false);
			const item = (await api.listTrash()).items.find((i) => i.id === photos)!;
			expect(item).toMatchObject({
				name: 'Photos Lisbonne',
				path: [],
				spaceKind: 'personal'
			});
			expect(item.deletedAt).toBe(new Date(time).toISOString());
			expect(item.childCount).toBe(3);
			// Its files are not top-level items of the trash, and cannot be restored alone.
			expect((await api.listTrash()).items.filter((i) => i.name.startsWith('IMG_'))).toEqual(
				[]
			);
			expect((await api.listSpaces()).spaces[0].usedBytes).toBe(before);
			expect((await rejection(api.trashNode(photos))).status).toBe(404);
		});

		it('hides everything inside a trashed folder, and brings it back with the folder', async () => {
			const projects = await rootId('Projets');
			const mockups = (await api.listFolder(projects)).children.find(
				(n) => n.name === 'Maquettes'
			)!;
			const screenshot = (await api.listFolder(mockups.id)).children[0];
			await api.trashNode(projects);
			// Two levels down: the stamp reaches every descendant.
			for (const id of [mockups.id, screenshot.id]) {
				expect((await rejection(api.getNode(id))).status).toBe(404);
			}
			expect((await rejection(api.listFolder(mockups.id))).status).toBe(404);
			expect((await rejection(api.trashNode(screenshot.id))).status).toBe(404);
			await api.restoreNode(projects);
			expect((await api.getNode(screenshot.id)).node.name).toBe(screenshot.name);
		});

		it('lists the trash newest first, with where each item was', async () => {
			const projects = await rootId('Projets');
			const planning = (await api.listFolder(projects)).children.find(
				(n) => n.name === 'planning-2026.xlsx'
			)!;
			await api.trashNode(planning.id);
			const { items } = await api.listTrash();
			expect(items.map((i) => i.name)).toEqual([
				'planning-2026.xlsx',
				'ancien-devis.pdf',
				'Brouillons'
			]);
			expect(items[0].path).toEqual([{ id: projects, name: 'Projets' }]);
		});

		it('restores a folder with what was trashed with it', async () => {
			const photos = await rootId('Photos Lisbonne');
			await api.trashNode(photos);
			const { node } = await api.restoreNode(photos);
			expect(node).toMatchObject({ parentId: null, name: 'Photos Lisbonne', childCount: 3 });
			expect((await api.listFolder(photos)).children).toHaveLength(3);
			expect((await api.listTrash()).items.some((i) => i.id === photos)).toBe(false);
		});

		it('restores to the root when the folder it was in is gone', async () => {
			const projects = await rootId('Projets');
			const planning = (await api.listFolder(projects)).children.find(
				(n) => n.name === 'planning-2026.xlsx'
			)!;
			await api.trashNode(planning.id);
			await api.trashNode(projects);
			const { node } = await api.restoreNode(planning.id);
			expect(node.parentId).toBeNull();
			expect((await api.listRoot(spaceId)).children.some((n) => n.id === planning.id)).toBe(
				true
			);
		});

		it('restores into its folder when it is still there, with "name (2)" if the name is used', async () => {
			const invoices = await rootId('Factures');
			const quote = (await api.listTrash()).items.find((i) => i.name === 'ancien-devis.pdf')!;
			expect(quote.path).toEqual([{ id: invoices, name: 'Factures' }]);
			// Take the name in the folder first.
			await api.updateNode((await api.listFolder(invoices)).children[0].id, {
				name: 'ancien-devis.pdf'
			});
			const { node } = await api.restoreNode(quote.id);
			expect(node).toMatchObject({ parentId: invoices, name: 'ancien-devis (2).pdf' });
		});

		it('only restores or deletes top-level items of the trash', async () => {
			expect((await rejection(api.restoreNode('nope'))).status).toBe(404);
			// A live node is not in the trash.
			expect((await rejection(api.restoreNode(await rootId('Vide')))).status).toBe(404);
			expect((await rejection(api.deleteForever(await rootId('Vide')))).status).toBe(404);
		});

		it('deletes forever and empties the trash', async () => {
			const before = (await api.listSpaces()).spaces[0].usedBytes!;
			const quote = (await api.listTrash()).items.find((i) => i.name === 'ancien-devis.pdf')!;
			await api.deleteForever(quote.id);
			expect((await api.listSpaces()).spaces[0].usedBytes).toBe(before - quote.size);
			expect((await rejection(api.restoreNode(quote.id))).status).toBe(404);
			await api.emptyTrash();
			expect((await api.listTrash()).items).toEqual([]);
			expect((await api.listSpaces()).spaces[0].usedBytes).toBe(
				before - quote.size - 2 * 1024
			);
		});

		it('keeps the files across a reload of the page (same storage)', async () => {
			await folder('Archives');
			const again = fresh();
			expect(
				(await again.listRoot(spaceId)).children.some((n) => n.name === 'Archives')
			).toBe(true);
		});

		it('serves a download link per file', () => {
			expect(api.downloadUrl('n3')).toContain('n3');
		});

		describe('mockAddFile', () => {
			const options = () => ({ storage, now: () => time });

			it('adds a file and gives a used name a counter before the extension', async () => {
				const target = { spaceId, parentId: null };
				const file = { name: 'rapport-annuel-2026.pdf', size: 10, type: 'application/pdf' };
				const added = await mockAddFile(target, file, options());
				expect(added).toMatchObject({
					name: 'rapport-annuel-2026 (2).pdf',
					size: 10,
					mime: 'application/pdf',
					isDir: false
				});
				expect((await mockAddFile(target, file, options())).name).toBe(
					'rapport-annuel-2026 (3).pdf'
				);
				expect((await api.listRoot(spaceId)).children.some((n) => n.id === added.id)).toBe(
					true
				);
			});

			it('replaces the named file in place when the history is added, and makes a new one otherwise', async () => {
				const target = { spaceId, parentId: null };
				const old = await mockAddFile(
					target,
					{ name: 'v.txt', size: 5, type: 'text/plain' },
					options()
				);
				const again = { name: old.name, size: 7, type: 'text/plain', replaceId: old.id };
				// The demo has the history added by default: store a state without it.
				const stored = JSON.parse(storage.getItem('orrby.mock.v1') as string);
				stored.v02 = { addons: [], favorites: [], toolsAvailable: false };
				storage.setItem('orrby.mock.v1', JSON.stringify(stored));
				expect((await api.listSpaces()).spaces[0].history).toBe(false);
				const copy = await mockAddFile(target, again, options());
				expect(copy.id).not.toBe(old.id);
				// The mock's catalogue has no history addon yet: add its row to the stored state.
				const withRow = JSON.parse(storage.getItem('orrby.mock.v1') as string);
				withRow.v02.addons.push({
					id: 'history',
					state: 'added',
					lastError: null,
					addedAt: new Date(time).toISOString()
				});
				storage.setItem('orrby.mock.v1', JSON.stringify(withRow));
				expect((await api.listSpaces()).spaces[0].history).toBe(true);
				const replaced = await mockAddFile(target, { ...again, size: 9 }, options());
				expect(replaced).toMatchObject({ id: old.id, name: old.name, size: 9 });
				const names = (await api.listRoot(spaceId)).children.filter(
					(n) => n.name === old.name
				);
				expect(names.map((n) => n.id)).toEqual([old.id]);
				// Not the file of that name in that folder: a new file.
				const projects = await rootId('Projets');
				const other = await mockAddFile(
					{ spaceId, parentId: projects },
					{ ...again, size: 3 },
					options()
				);
				expect(other.id).not.toBe(old.id);
			});

			it('adds into a folder, and refuses a missing folder or another space', async () => {
				const projects = await rootId('Projets');
				const file = { name: 'a.txt', size: 1, type: 'text/plain' };
				const added = await mockAddFile({ spaceId, parentId: projects }, file, options());
				expect(added.parentId).toBe(projects);
				const bad = await rejection(
					mockAddFile({ spaceId, parentId: 'nope' }, file, options())
				);
				expect(bad.status).toBe(404);
				const other = await rejection(
					mockAddFile({ spaceId: spaceId + 9, parentId: null }, file, options())
				);
				expect(other.status).toBe(404);
				const invalid = await rejection(
					mockAddFile({ spaceId, parentId: null }, { ...file, name: 'a/b' }, options())
				);
				expect(invalid.fields).toEqual({ name: 'invalid' });
			});

			it('answers 413 when the quota would be passed', async () => {
				await api.logout();
				await api.login({
					username: 'sami',
					password: MOCK_DEMO_PASSWORD,
					remember: false
				});
				const sami = (await api.listSpaces()).spaces[0];
				expect(sami.quotaBytes).not.toBeNull();
				const error = await rejection(
					mockAddFile(
						{ spaceId: sami.id, parentId: null },
						{ name: 'big.bin', size: sami.quotaBytes! + 1, type: '' },
						options()
					)
				);
				expect([error.status, error.code]).toEqual([413, 'quota_exceeded']);
			});
		});
	});
});

describe('leavesNoActiveAdmin', () => {
	const user = (id: number, patch: Partial<User> = {}): User => ({
		id,
		username: `u${id}`,
		isAdmin: false,
		source: 'local',
		disabled: false,
		quotaBytes: null,
		usedBytes: 0,
		createdAt: '2026-11-14T12:00:00.000Z',
		lastLoginAt: null,
		...patch
	});

	it('is true for the only active admin', () => {
		const admin = user(1, { isAdmin: true });
		expect(leavesNoActiveAdmin([admin, user(2)], admin)).toBe(true);
		// A disabled admin does not count as active.
		expect(
			leavesNoActiveAdmin([admin, user(2, { isAdmin: true, disabled: true })], admin)
		).toBe(true);
	});

	it('is false when another active admin remains, or the target is no active admin', () => {
		const admin = user(1, { isAdmin: true });
		expect(leavesNoActiveAdmin([admin, user(2, { isAdmin: true })], admin)).toBe(false);
		expect(leavesNoActiveAdmin([admin, user(2)], user(2))).toBe(false);
		const disabled = user(3, { isAdmin: true, disabled: true });
		expect(leavesNoActiveAdmin([admin, disabled], disabled)).toBe(false);
	});
});
