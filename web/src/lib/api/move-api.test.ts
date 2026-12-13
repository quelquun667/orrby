import { afterEach, describe, expect, it, vi } from 'vitest';
import { createHttpApi, onConfirmRequired } from './client.ts';
import type { ApiErrorBody, ConfirmHow } from './types.ts';

/*
 * The client's routes for moving the storage (1.10.0): the verb, the path
 * and the body of each call, and that a refused confirmation opens the
 * window, then sends the same request again (the routes that need it).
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

describe('the routes of a storage move', () => {
	const move = { move: { id: 1 } };
	const cases: Array<
		[
			string,
			(api: ReturnType<typeof createHttpApi>) => Promise<unknown>,
			string,
			string,
			unknown
		]
	> = [
		['storageMove', (a) => a.storageMove(), 'GET', '/admin/storage/move', undefined],
		[
			'checkStorageMove',
			(a) => a.checkStorageMove({ target: { backend: 'local' } }),
			'POST',
			'/admin/storage/move/check',
			{ target: { backend: 'local' } }
		],
		[
			'startStorageMove',
			(a) => a.startStorageMove({ target: { backend: 'local' }, acceptHistoryCap: true }),
			'POST',
			'/admin/storage/move',
			{ target: { backend: 'local' }, acceptHistoryCap: true }
		],
		['pauseStorageMove', (a) => a.pauseStorageMove(), 'POST', '/admin/storage/move/pause', {}],
		[
			'resumeStorageMove',
			(a) => a.resumeStorageMove(),
			'POST',
			'/admin/storage/move/resume',
			{}
		],
		['retryStorageMove', (a) => a.retryStorageMove(), 'POST', '/admin/storage/move/retry', {}],
		[
			'cancelStorageMove',
			(a) => a.cancelStorageMove(),
			'POST',
			'/admin/storage/move/cancel',
			{ confirm: true }
		],
		[
			'approveStorageMove',
			(a) => a.approveStorageMove(3),
			'POST',
			'/admin/storage/move/approve',
			{ problems: 3 }
		],
		[
			'storageMoveProblems',
			(a) => a.storageMoveProblems(),
			'GET',
			'/admin/storage/move/problems',
			undefined
		],
		[
			'storageMoveProblems with a cursor',
			(a) => a.storageMoveProblems('a b'),
			'GET',
			'/admin/storage/move/problems?cursor=a%20b',
			undefined
		],
		[
			'eraseOldStorage',
			(a) => a.eraseOldStorage(),
			'POST',
			'/admin/storage/old/erase',
			{ confirm: true }
		],
		[
			'forgetOldStorage',
			(a) => a.forgetOldStorage(),
			'POST',
			'/admin/storage/old/forget',
			{ confirm: true }
		],
		[
			'remindOldStorageLater',
			(a) => a.remindOldStorageLater(),
			'POST',
			'/admin/storage/old/remind-later',
			{}
		]
	];

	it.each(cases)('%s', async (_name, call, method, path, body) => {
		const { fetchFn, calls } = scripted(json(move));
		await call(createHttpApi(fetchFn));
		expect(calls).toHaveLength(1);
		expect(calls[0].method).toBe(method);
		expect(calls[0].path).toMatch(new RegExp(`${path.replace(/[?]/g, '\\?')}$`));
		expect(calls[0].body).toEqual(body);
	});
});

describe('confirm_required on a storage move', () => {
	it('opens the window, then sends the same start request again with its body', async () => {
		const ask = vi.fn(async () => true);
		onConfirmRequired(ask);
		const refusal = json(
			{ error: { code: 'confirm_required', message: 'Confirm', confirm: PASSWORD } },
			403
		);
		const { fetchFn, calls } = scripted(refusal, json({ move: { id: 1 } }, 202));
		const body = { target: { backend: 'local' as const }, acceptHistoryCap: true };
		await createHttpApi(fetchFn).startStorageMove(body);
		expect(ask).toHaveBeenCalledExactlyOnceWith(PASSWORD);
		expect(calls).toHaveLength(2);
		expect(calls[1]).toEqual(calls[0]);
		expect(calls[0].body).toEqual(body);
	});

	it('reads which rule refused a move', async () => {
		const { fetchFn } = scripted(
			json(
				{
					error: { code: 'move_refused', message: 'no', details: { refusal: 'no_space' } }
				},
				422
			)
		);
		const failure = await createHttpApi(fetchFn)
			.startStorageMove({ target: { backend: 'local' }, acceptHistoryCap: false })
			.catch((error: unknown) => error);
		expect(failure).toMatchObject({ code: 'move_refused', details: { refusal: 'no_space' } });
	});

	it('reads details.refusal and details.name as the server sends them', async () => {
		// The exact body of internal/api (TestMoveRefusedBodyShape writes the same bytes).
		const body: ApiErrorBody = {
			error: {
				code: 'move_refused',
				message: 'The storage cannot be moved there: object_too_large.',
				details: { refusal: 'object_too_large', name: 'film.mkv' }
			}
		};
		const { fetchFn } = scripted(json(body, 422));
		const failure = await createHttpApi(fetchFn)
			.startStorageMove({ target: { backend: 'local' }, acceptHistoryCap: false })
			.catch((error: unknown) => error);
		expect(failure).toMatchObject({
			code: 'move_refused',
			details: { refusal: 'object_too_large', name: 'film.mkv' }
		});
	});
});
