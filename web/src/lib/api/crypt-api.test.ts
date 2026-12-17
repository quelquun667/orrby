import { afterEach, describe, expect, it, vi } from 'vitest';
import { createHttpApi, onConfirmRequired } from './client.ts';
import { createMockApi } from './mock.ts';
import { CRYPT_RUN_MS } from './mock-crypt.ts';
import type { Api, ApiErrorBody, ConfirmHow } from './types.ts';

/*
 * The routes of the encryption of the files (1.12.0): the verb, the path and
 * the body of each client call; the window for the password on the four
 * routes that ask it; and the mock walking through the contract (the key,
 * the start, the pass, the pause, the problems, the end).
 */
const PASSWORD: ConfirmHow = { method: 'password', needsCode: false };

function json(body: unknown, status = 200): Response {
	return new Response(JSON.stringify(body), {
		status,
		headers: { 'Content-Type': 'application/json' }
	});
}

function scripted(...answers: Response[]) {
	const calls: Array<{ method?: string; path: string; body: unknown }> = [];
	const fetchFn = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
		calls.push({
			method: init?.method,
			path: String(input),
			body: typeof init?.body === 'string' ? JSON.parse(init.body) : undefined
		});
		const answer = answers.shift();
		if (!answer) throw new Error('no answer left');
		return answer;
	});
	return { fetchFn: fetchFn as unknown as typeof fetch, calls };
}

afterEach(() => onConfirmRequired(null));

describe('the client routes', () => {
	const enc = { encryption: { state: 'off' } };
	const cases: Array<
		[
			string,
			(api: ReturnType<typeof createHttpApi>) => Promise<unknown>,
			string,
			string,
			unknown
		]
	> = [
		['check', (a) => a.filesCryptCheck(), 'POST', '/admin/storage/encryption/check', {}],
		['key', (a) => a.filesCryptKey(), 'POST', '/admin/storage/encryption/key', {}],
		[
			'start',
			(a) => a.filesCryptStart({ keyId: 'k1', keyStored: true, acceptPlainCopies: false }),
			'POST',
			'/admin/storage/encryption/start',
			{ keyId: 'k1', keyStored: true, acceptPlainCopies: false }
		],
		[
			'disable',
			(a) => a.filesCryptDisable(),
			'POST',
			'/admin/storage/encryption/disable',
			{ confirm: true }
		],
		['pause', (a) => a.filesCryptPause(), 'POST', '/admin/storage/encryption/pause', {}],
		['resume', (a) => a.filesCryptResume(), 'POST', '/admin/storage/encryption/resume', {}],
		['retry', (a) => a.filesCryptRetry(), 'POST', '/admin/storage/encryption/retry', {}],
		[
			'approve',
			(a) => a.filesCryptApprove(3),
			'POST',
			'/admin/storage/encryption/approve',
			{ problems: 3 }
		],
		[
			'problems',
			(a) => a.filesCryptProblems(),
			'GET',
			'/admin/storage/encryption/problems',
			undefined
		],
		[
			'problems after',
			(a) => a.filesCryptProblems('a b'),
			'GET',
			'/admin/storage/encryption/problems?after=a%20b',
			undefined
		]
	];

	it.each(cases)('%s calls its route', async (_name, call, method, path, body) => {
		const { fetchFn, calls } = scripted(json(enc));
		await call(createHttpApi(fetchFn));
		expect(calls).toHaveLength(1);
		expect(calls[0].method).toBe(method);
		expect(calls[0].path.endsWith(path)).toBe(true);
		expect(calls[0].body).toEqual(body);
	});

	const asked: Array<[string, (api: ReturnType<typeof createHttpApi>) => Promise<unknown>]> = [
		['key', (a) => a.filesCryptKey()],
		[
			'start',
			(a) => a.filesCryptStart({ keyId: 'k1', keyStored: true, acceptPlainCopies: false })
		],
		['disable', (a) => a.filesCryptDisable()],
		['approve', (a) => a.filesCryptApprove(1)]
	];
	it.each(asked)(
		'%s opens the window for the password, then sends the same request',
		async (_n, call) => {
			const refused: ApiErrorBody = {
				error: { code: 'confirm_required', message: 'confirm', confirm: PASSWORD }
			} as never;
			const { fetchFn, calls } = scripted(json(refused, 403), json(enc));
			onConfirmRequired(async () => true);
			await call(createHttpApi(fetchFn));
			expect(calls).toHaveLength(2);
			expect(calls[1].body).toEqual(calls[0].body);
		}
	);
});

describe('the mock follows the contract', () => {
	function make(
		demo?: 'off' | 'warnings' | 'encrypting' | 'paused_problems' | 'decrypt_problems' | 'on'
	) {
		let clock = Date.UTC(2026, 11, 17, 10, 0, 0);
		const api: Api = createMockApi({
			preset: 'ready',
			demoStorage: 's3',
			demoCrypt: demo,
			latencyMs: 0,
			now: () => clock,
			storage: memory()
		});
		return { api, tick: (ms: number) => (clock += ms) };
	}
	function memory() {
		const data = new Map<string, string>();
		return {
			getItem: (k: string) => data.get(k) ?? null,
			setItem: (k: string, v: string) => void data.set(k, v)
		};
	}
	const code = async (promise: Promise<unknown>) =>
		promise.then(
			() => 'ok',
			(e: { code?: string }) => e.code
		);

	it('has no encryption on the local disk', async () => {
		const api = createMockApi({ preset: 'ready', latencyMs: 0, storage: memory() });
		expect((await api.adminStorage()).encryption).toBeNull();
		expect((await api.filesCryptCheck()).refusal).toBe('local_storage');
		expect(await code(api.filesCryptKey())).toBe('local_storage');
	});

	it('refuses to start before the key was given and before it was downloaded', async () => {
		const { api } = make();
		const request = { keyId: 'x', keyStored: true as const, acceptPlainCopies: false };
		expect(await code(api.filesCryptStart(request))).toBe('files_key_none');
		const file = await api.filesCryptKey();
		expect(file.fileName).toContain(file.keyId);
		expect(await code(api.filesCryptStart({ ...request, keyId: 'other' }))).toBe(
			'files_key_changed'
		);
		const ok = await api.filesCryptStart({ ...request, keyId: file.keyId });
		expect(ok.encryption.state).toBe('encrypting');
	});

	it('asks to accept the copies in the clear when the bucket has warnings', async () => {
		const { api } = make('warnings');
		const check = await api.filesCryptCheck();
		expect(check.warnings.length).toBeGreaterThan(0);
		const file = await api.filesCryptKey();
		const body = { keyId: file.keyId, keyStored: true as const, acceptPlainCopies: false };
		expect(await code(api.filesCryptStart(body))).toBe('plain_copies_not_accepted');
		expect(await code(api.filesCryptStart({ ...body, acceptPlainCopies: true }))).toBe('ok');
	});

	it('runs the pass by the clock, pauses it and ends in on', async () => {
		const { api, tick } = make('encrypting');
		let enc = (await api.adminStorage()).encryption!;
		expect(enc.state).toBe('encrypting');
		expect(enc.rate).toBeGreaterThan(0);
		await api.filesCryptPause();
		enc = (await api.adminStorage()).encryption!;
		expect(enc.paused).toBe(true);
		expect(enc.reason).toBe('admin');
		expect(enc.rate).toBeUndefined();
		expect(await code(api.filesCryptPause())).toBe('not_running');
		tick(CRYPT_RUN_MS * 2);
		expect((await api.adminStorage()).encryption!.state).toBe('encrypting');
		await api.filesCryptResume();
		expect(await code(api.filesCryptResume())).toBe('not_paused');
		tick(CRYPT_RUN_MS * 2);
		enc = (await api.adminStorage()).encryption!;
		expect(enc.state).toBe('on');
		expect(enc.finishedAt).toBeGreaterThan(0);
	});

	it('keeps a pause for problems until they are tried again, or turned off', async () => {
		const { api } = make('paused_problems');
		expect(await code(api.filesCryptResume())).toBe('problems_left');
		const list = await api.filesCryptProblems();
		expect(list.problems.length).toBe(3);
		await api.filesCryptRetry();
		const enc = (await api.adminStorage()).encryption!;
		expect(enc.paused).toBe(false);
		expect(enc.blockingProblems).toBe(0);
	});

	it('turns off from a pause for problems, and approves the files of a decryption', async () => {
		const first = make('paused_problems');
		const off = await first.api.filesCryptDisable();
		expect(off.encryption.state).toBe('decrypting');
		const second = make('decrypt_problems');
		expect(await code(second.api.filesCryptApprove(99))).toBe('problems_changed');
		const seen = (await second.api.adminStorage()).encryption!.problems;
		const done = await second.api.filesCryptApprove(seen);
		expect(done.encryption.state).toBe('off');
	});

	it('turns off from on, and refuses a second turning off', async () => {
		const { api } = make('on');
		expect(
			await code(
				api.filesCryptStart({ keyId: 'k', keyStored: true, acceptPlainCopies: true })
			)
		).not.toBe('ok');
		const started = await api.filesCryptDisable();
		expect(started.encryption.state).toBe('decrypting');
		expect(await code(api.filesCryptDisable())).toBe('files_crypt_running');
	});

	it('refuses a storage move during a pass and while encrypted', async () => {
		const target = { target: { backend: 'local' as const } };
		expect((await make('encrypting').api.checkStorageMove(target)).refusal).toBe(
			'files_crypt_running'
		);
		expect((await make('on').api.checkStorageMove(target)).refusal).toBe('files_encrypted');
	});
});
