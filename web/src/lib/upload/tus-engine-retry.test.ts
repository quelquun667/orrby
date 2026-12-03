import { describe, expect, it, vi } from 'vitest';
import type { Failure } from './failure.ts';
import { RETRY_DELAYS_MS } from './failure.ts';
import type { FinalizeDeps } from './finalize.ts';

// A stand-in for tus.Upload: it records the options, has the upload's URL
// once created, and lets the test fail it.
type Options = {
	onError(error: unknown): void;
	onShouldRetry(error: unknown, attempt: number, options: unknown): boolean;
};
const fake = vi.hoisted(() => ({
	options: null as null | Options,
	url: null as string | null,
	starts: 0
}));

vi.mock('tus-js-client', () => ({
	Upload: class {
		options: Options;
		constructor(_file: unknown, options: Options) {
			this.options = options;
			fake.options = options;
		}
		get url() {
			return fake.url;
		}
		findPreviousUploads = async () => [];
		resumeFromPreviousUpload() {}
		start() {
			fake.starts++;
		}
		abort = async () => {};
	}
}));

const { createTusEngine } = await import('./tus-engine.ts');

const job = {
	file: new File(['x'], 'a.txt', { type: 'text/plain' }),
	filename: 'a.txt',
	spaceId: 3,
	parentId: 'f1'
};

/** A 503 of the upload route: `code` in the JSON body (a PATCH), and `Retry-After`. */
const unavailable = (code: string | undefined, retryAfter: string | null) => ({
	originalResponse: {
		getStatus: () => 503,
		getBody: () => (code ? JSON.stringify({ error: { code } }) : ''),
		getHeader: (name: string) =>
			name === 'Retry-After' ? (retryAfter ?? undefined) : undefined
	}
});

/** HEAD answers in order, a clock that jumps by each wait, and the waits. */
function headServer(answers: Response[]) {
	const clock = { now: 0 };
	const waits: number[] = [];
	let heads = 0;
	const deps: FinalizeDeps = {
		now: () => clock.now,
		sleep: (ms, signal) => {
			if (signal.aborted) return Promise.resolve(false);
			waits.push(ms);
			clock.now += ms;
			return Promise.resolve(true);
		},
		fetchFn: (() => {
			heads++;
			const next = answers.shift();
			return next ? Promise.resolve(next) : new Promise<Response>(() => {});
		}) as typeof fetch
	};
	return { deps, waits, heads: () => heads };
}

const headBusy = (retryAfter: string) =>
	new Response(null, { status: 503, headers: { 'Retry-After': retryAfter } });
const headDone = () =>
	new Response(null, {
		status: 200,
		headers: { 'Orrby-Node-Id': 'node-9', 'Upload-Offset': '1', 'Upload-Length': '1' }
	});

async function begin(deps: FinalizeDeps, url: string | null = '/api/v1/upload/abc') {
	fake.url = url;
	const seen = { done: null as string | null, failure: null as Failure | null, retrying: 0 };
	const handle = createTusEngine(deps).create(job, {
		onProgress() {},
		onDone: (id) => (seen.done = id),
		onError: (f) => (seen.failure = f),
		onRetrying: () => seen.retrying++
	});
	handle.start();
	await new Promise((resolve) => setTimeout(resolve, 0));
	return { handle, seen, options: fake.options as Options };
}

const headDropDone = () =>
	new Response(null, {
		status: 200,
		headers: { 'Orrby-Upload-Complete': '1', 'Upload-Offset': '1', 'Upload-Length': '1' }
	});

const settle = () => new Promise((resolve) => setTimeout(resolve, 0));

describe('tus engine, a 503 with Retry-After', () => {
	for (const code of ['storage_unavailable', 'busy', undefined]) {
		it(`is tried again with no limit on the count, as Retry-After says (${code ?? 'a HEAD'})`, async () => {
			const tries = RETRY_DELAYS_MS.length * 3;
			const server = headServer([
				...Array.from({ length: tries }, () => headBusy('30')),
				headDone()
			]);
			const { seen, options } = await begin(server.deps);
			const error = unavailable(code, '30');
			// tus-js-client's own retries (a handful) are not used: the wait below has no count.
			expect(options.onShouldRetry(error, 0, {})).toBe(false);
			options.onError(error);
			await settle();
			expect(server.heads()).toBe(tries + 1);
			expect(server.waits.slice(1)).toEqual(Array(tries).fill(30_000));
			expect(seen.failure).toBeNull();
			expect(seen.done).toBe('node-9');
		});
	}

	it('keeps Retry-After within 1 and 60 seconds', async () => {
		const server = headServer([headBusy('600'), headBusy('0'), headDone()]);
		const { seen, options } = await begin(server.deps);
		options.onError(unavailable('storage_unavailable', '30'));
		await settle();
		expect(server.waits.slice(1)).toEqual([60_000, 1000]);
		expect(seen.done).toBe('node-9');
	});

	it('stops when the person cancels, without a failure', async () => {
		const server = headServer([headBusy('30'), headBusy('30')]);
		const { handle, seen, options } = await begin(server.deps);
		options.onError(unavailable('storage_unavailable', '30'));
		await settle();
		await handle.cancel();
		await settle();
		expect(seen.failure).toBeNull();
		expect(seen.done).toBeNull();
	});

	it('before the upload exists (its creation), is left to tus-js-client to retry', async () => {
		const server = headServer([]);
		const { seen, options } = await begin(server.deps, null);
		expect(options.onShouldRetry(unavailable('storage_unavailable', '30'), 0, {})).toBe(true);
		expect(seen.retrying).toBe(1);
		expect(server.heads()).toBe(0);
	});
});

describe('tus engine, a drop link upload finishing', () => {
	it('is done with no node id once the HEAD says the file is complete', async () => {
		const server = headServer([headBusy('5'), headDropDone()]);
		fake.url = '/api/v1/public/tok/upload/abc';
		const seen = { done: 'unset' as string | null, failure: null as Failure | null };
		const dropJob = {
			...job,
			drop: { endpoint: '/api/v1/public/tok/upload', uploaderName: '' }
		};
		const handle = createTusEngine(server.deps).create(dropJob, {
			onProgress() {},
			onDone: (id) => (seen.done = id),
			onError: (f) => (seen.failure = f),
			onRetrying() {}
		});
		handle.start();
		await settle();
		(fake.options as Options).onError(unavailable('busy', '5'));
		await settle();
		expect(seen.failure).toBeNull();
		expect(seen.done).toBeNull();
		expect(server.heads()).toBe(2);
	});
});
