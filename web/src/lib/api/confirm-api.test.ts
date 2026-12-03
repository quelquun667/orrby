import { afterEach, describe, expect, it, vi } from 'vitest';
import { ApiError, createHttpApi, isCancelled, onConfirmRequired } from './client.ts';
import type { ConfirmHow } from './types.ts';

/*
 * The confirmed mode in the client (#329): one place turns a 403
 * `confirm_required` into the window, then replays the refused request once.
 */

const PASSWORD_HOW: ConfirmHow = { method: 'password', needsCode: false };

function refusal(how: ConfirmHow | null = PASSWORD_HOW): Response {
	return new Response(
		JSON.stringify({
			error: {
				code: 'confirm_required',
				message: 'Confirm',
				...(how ? { confirm: how } : {})
			}
		}),
		{ status: 403, headers: { 'Content-Type': 'application/json' } }
	);
}

function json(body: unknown, status = 200): Response {
	return new Response(JSON.stringify(body), {
		status,
		headers: { 'Content-Type': 'application/json' }
	});
}

/** A fetch that gives its answers in turn and keeps what it was asked. */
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

describe('confirm_required in the client', () => {
	it('opens the window, then replays the same request once, with the same body', async () => {
		const ask = vi.fn(async () => true);
		onConfirmRequired(ask);
		const { fetchFn, calls } = scripted(refusal(), json({ user: { id: 7 } }, 201));
		const api = createHttpApi(fetchFn);
		const body = { username: 'jules', password: 'Tr0ub4dor&3xyz', isAdmin: false };
		const result = await api.createUser(body);
		expect(result).toEqual({ user: { id: 7 } });
		expect(ask).toHaveBeenCalledExactlyOnceWith(PASSWORD_HOW);
		expect(calls).toHaveLength(2);
		expect(calls[1]).toEqual(calls[0]);
		expect(calls[0].method).toBe('POST');
		expect(calls[0].body).toEqual(body);
	});

	it('fails as a cancellation when the window is closed, without a second call', async () => {
		onConfirmRequired(async () => false);
		const { fetchFn, calls } = scripted(refusal());
		const failure = await createHttpApi(fetchFn)
			.deleteUser(3)
			.catch((error: unknown) => error);
		expect(failure).toBeInstanceOf(ApiError);
		expect(isCancelled(failure)).toBe(true);
		expect(calls).toHaveLength(1);
	});

	it('does not open the window again when the replay is refused too', async () => {
		const ask = vi.fn(async () => true);
		onConfirmRequired(ask);
		const { fetchFn, calls } = scripted(refusal(), refusal());
		const failure = await createHttpApi(fetchFn)
			.deleteUser(3)
			.catch((error: unknown) => error);
		expect(failure).toMatchObject({ status: 403, code: 'confirm_required' });
		expect(isCancelled(failure)).toBe(false);
		expect(ask).toHaveBeenCalledTimes(1);
		expect(calls).toHaveLength(2);
	});

	it('gives the replay its own answer, an error included', async () => {
		onConfirmRequired(async () => true);
		const { fetchFn } = scripted(
			refusal(),
			json({ error: { code: 'last_admin', message: 'no' } }, 409)
		);
		await expect(createHttpApi(fetchFn).deleteUser(3)).rejects.toMatchObject({
			code: 'last_admin'
		});
	});

	it('carries the how of a provider account to the window', async () => {
		const ask = vi.fn(async () => true);
		onConfirmRequired(ask);
		const how: ConfirmHow = { method: 'sso', needsCode: true };
		const { fetchFn } = scripted(refusal(how), new Response(null, { status: 204 }));
		await createHttpApi(fetchFn).deleteUser(3);
		expect(ask).toHaveBeenCalledWith(how);
	});

	it('leaves a refusal without how as it is (a token, a broken body)', async () => {
		const ask = vi.fn(async () => true);
		onConfirmRequired(ask);
		const { fetchFn } = scripted(refusal(null));
		await expect(createHttpApi(fetchFn).deleteUser(3)).rejects.toMatchObject({
			code: 'confirm_required'
		});
		expect(ask).not.toHaveBeenCalled();
	});

	it('does not touch other 403 answers', async () => {
		const ask = vi.fn(async () => true);
		onConfirmRequired(ask);
		const { fetchFn, calls } = scripted(
			json({ error: { code: 'forbidden', message: 'no' } }, 403)
		);
		await expect(createHttpApi(fetchFn).deleteUser(3)).rejects.toMatchObject({
			code: 'forbidden'
		});
		expect(ask).not.toHaveBeenCalled();
		expect(calls).toHaveLength(1);
	});

	it('sends the confirmation itself to the contract routes', async () => {
		const { fetchFn, calls } = scripted(
			new Response(null, { status: 204 }),
			json({ url: 'https://idp.example/auth' })
		);
		const api = createHttpApi(fetchFn);
		await api.confirm({ password: 'secret', code: '123456' });
		expect(await api.confirmSso({ return: '/admin/users?tab=new' })).toEqual({
			url: 'https://idp.example/auth'
		});
		expect(calls).toEqual([
			{
				method: 'POST',
				path: '/api/v1/auth/confirm',
				body: { password: 'secret', code: '123456' }
			},
			{
				method: 'POST',
				path: '/api/v1/auth/confirm/sso',
				body: { return: '/admin/users?tab=new' }
			}
		]);
	});

	it('replays a request refused after the confirmation without asking a second time', async () => {
		// B is sent before the confirmation but its refusal arrives after it.
		const ask = vi.fn(async () => true);
		onConfirmRequired(ask);
		let releaseB: (response: Response) => void = () => {};
		const calls: string[] = [];
		const fetchFn = vi.fn(async (input: RequestInfo | URL) => {
			const path = String(input);
			calls.push(path);
			if (path.endsWith('/admin/users/3') && calls.filter((c) => c === path).length === 1)
				return refusal();
			if (path.endsWith('/admin/users/4') && calls.filter((c) => c === path).length === 1)
				return new Promise<Response>((resolve) => (releaseB = resolve));
			return json({});
		}) as unknown as typeof fetch;
		const api = createHttpApi(fetchFn);
		const a = api.deleteUser(3);
		const b = api.deleteUser(4);
		await a;
		expect(ask).toHaveBeenCalledTimes(1);
		releaseB(refusal());
		await b;
		expect(ask).toHaveBeenCalledTimes(1);
		expect(calls.filter((c) => c.endsWith('/admin/users/4'))).toHaveLength(2);
	});

	it('gives up on a request cancelled while the window was open, as a cancellation', async () => {
		let answer: (confirmed: boolean) => void = () => {};
		onConfirmRequired(() => new Promise<boolean>((resolve) => (answer = resolve)));
		const { fetchFn, calls } = scripted(refusal());
		const controller = new AbortController();
		const failure = createHttpApi(fetchFn)
			.search('a', { signal: controller.signal })
			.catch((error: unknown) => error);
		await new Promise((resolve) => setTimeout(resolve, 5));
		controller.abort();
		answer(true);
		const error = await failure;
		expect(error).toBeInstanceOf(ApiError);
		expect(isCancelled(error)).toBe(true);
		expect(calls).toHaveLength(1);
	});
});
