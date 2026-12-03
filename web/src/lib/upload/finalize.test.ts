import { describe, expect, it } from 'vitest';
import { canRetry, classifyFailure } from './failure.ts';
import {
	FINALIZE_DEFAULT_WAIT_MS,
	FINALIZE_MAX_WAIT_MS,
	FINALIZE_TIMEOUT_MS,
	isComplete,
	isFinalizing,
	waitFrom,
	waitForFinalize,
	type FinalizeDeps
} from './finalize.ts';

/** A clock and a fetch driven by the test: `answers` are the HEAD responses, in order. */
function harness(answers: (Response | Error)[]) {
	const clock = { now: 0 };
	const waits: number[] = [];
	const heads: string[] = [];
	const deps: FinalizeDeps = {
		now: () => clock.now,
		sleep: (ms, signal) => {
			if (signal.aborted) return Promise.resolve(false);
			waits.push(ms);
			clock.now += ms;
			return Promise.resolve(true);
		},
		fetchFn: ((url: string, init: RequestInit) => {
			heads.push(`${init.method} ${url}`);
			const next = answers.shift();
			if (!next) throw new Error('no more answers');
			return next instanceof Error ? Promise.reject(next) : Promise.resolve(next);
		}) as typeof fetch
	};
	return { deps, clock, waits, heads };
}

const busy = (retryAfter?: string) =>
	new Response(null, {
		status: 503,
		headers: retryAfter ? { 'Retry-After': retryAfter } : {}
	});
const finished = (id = 'node-9') =>
	new Response(null, {
		status: 200,
		headers: { 'Orrby-Node-Id': id, 'Upload-Offset': '100', 'Upload-Length': '100' }
	});
const open = () => new AbortController().signal;

describe('what a 503 means', () => {
	it('is "finishing the file" for busy, or with Retry-After, never for storage_unavailable', () => {
		expect(isFinalizing(503, 'busy', null)).toBe(true);
		expect(isFinalizing(503, undefined, '5')).toBe(true);
		expect(isFinalizing(503, 'storage_unavailable', null)).toBe(false);
		expect(isFinalizing(500, 'busy', '5')).toBe(false);
	});

	it('reads the wait from Retry-After, within bounds', () => {
		expect(waitFrom('10')).toBe(10_000);
		expect(waitFrom('0')).toBeGreaterThanOrEqual(1000);
		expect(waitFrom('99999')).toBe(FINALIZE_MAX_WAIT_MS);
		expect(waitFrom(null)).toBe(FINALIZE_DEFAULT_WAIT_MS);
		expect(waitFrom('soon')).toBe(FINALIZE_DEFAULT_WAIT_MS);
	});

	it('knows a complete upload: a node id and the whole length', () => {
		expect(isComplete(finished().headers)).toBe(true);
		const half = new Headers({
			'Orrby-Node-Id': 'n',
			'Upload-Offset': '50',
			'Upload-Length': '100'
		});
		expect(isComplete(half)).toBe(false);
		const noNode = new Headers({ 'Upload-Offset': '100', 'Upload-Length': '100' });
		expect(isComplete(noNode)).toBe(false);
	});
});

const droppedComplete = () =>
	new Response(null, {
		status: 200,
		headers: { 'Orrby-Upload-Complete': '1', 'Upload-Offset': '100', 'Upload-Length': '100' }
	});

describe('the end of a drop link upload', () => {
	it('is complete on Orrby-Upload-Complete, which /upload does not accept', () => {
		expect(isComplete(droppedComplete().headers, true)).toBe(true);
		expect(isComplete(droppedComplete().headers)).toBe(false);
		// A node id alone does not finish a drop upload: the route would never send one.
		expect(isComplete(finished().headers, true)).toBe(false);
		const half = new Response(null, {
			headers: { 'Orrby-Upload-Complete': '1', 'Upload-Offset': '40', 'Upload-Length': '100' }
		}).headers;
		expect(isComplete(half, true)).toBe(false);
	});

	it('waits through 503 busy, then is done without a node id', async () => {
		const { deps } = harness([busy('3'), droppedComplete()]);
		expect(await waitForFinalize('/u', open(), deps, () => {}, true)).toEqual({
			kind: 'done',
			nodeId: ''
		});
		// The same answer on /upload is not a finished file: the engine sends on.
		const app = harness([droppedComplete()]);
		expect(await waitForFinalize('/u', open(), app.deps)).toEqual({ kind: 'resume' });
	});
});

describe('waiting for the server to finish', () => {
	it('keeps waiting through 503 busy, respects Retry-After, then succeeds on a finished 200', async () => {
		const { deps, waits, heads } = harness([busy('7'), busy('20'), finished('node-1')]);
		let signals = 0;
		const result = await waitForFinalize('/api/v1/upload/abc', open(), deps, () => signals++);
		expect(result).toEqual({ kind: 'done', nodeId: 'node-1' });
		expect(waits).toEqual([FINALIZE_DEFAULT_WAIT_MS, 7000, 20_000]);
		expect(heads).toEqual(Array(3).fill('HEAD /api/v1/upload/abc'));
		// Announced at the start and after each busy answer: the panel shows "Finalizing".
		expect(signals).toBe(3);
	});

	it('does not fail before 30 minutes of busy answers, and fails after', async () => {
		const answers = Array.from({ length: 1000 }, () => busy('60'));
		const { deps, clock } = harness(answers);
		const result = await waitForFinalize('/u', open(), deps);
		expect(result.kind).toBe('failed');
		expect(clock.now).toBeGreaterThanOrEqual(FINALIZE_TIMEOUT_MS);
		expect(FINALIZE_TIMEOUT_MS).toBeGreaterThanOrEqual(30 * 60 * 1000);
	});

	it('goes on sending when the server has less than the whole file', async () => {
		const partial = new Response(null, {
			status: 200,
			headers: { 'Upload-Offset': '40', 'Upload-Length': '100' }
		});
		const { deps } = harness([busy('1'), partial]);
		expect(await waitForFinalize('/u', open(), deps)).toEqual({ kind: 'resume' });
	});

	it('fails on any other answer: an expired upload is a 404, a closed session a 401', async () => {
		const { deps } = harness([new Response(null, { status: 404 })]);
		expect(await waitForFinalize('/u', open(), deps)).toEqual({
			kind: 'failed',
			failure: { kind: 'expired', status: 404 }
		});
		const second = harness([new Response(null, { status: 401 })]);
		expect(await waitForFinalize('/u', open(), second.deps)).toMatchObject({
			kind: 'failed',
			failure: { kind: 'session' }
		});
	});

	it('survives a lost answer or two, but not five in a row', async () => {
		const flaky = harness([new Error('down'), new Error('down'), finished()]);
		expect((await waitForFinalize('/u', open(), flaky.deps)).kind).toBe('done');
		const dead = harness(Array.from({ length: 5 }, () => new Error('down')));
		expect(await waitForFinalize('/u', open(), dead.deps)).toEqual({
			kind: 'failed',
			failure: { kind: 'network', status: 0 }
		});
	});

	it('stops when the upload is paused or cancelled', async () => {
		const controller = new AbortController();
		controller.abort();
		const { deps, heads } = harness([finished()]);
		expect(await waitForFinalize('/u', controller.signal, deps)).toEqual({ kind: 'stopped' });
		expect(heads).toEqual([]);
	});
});

describe('an upload over 5 TiB', () => {
	it('is told apart by its code and offers no retry', () => {
		const failure = classifyFailure(413, 'too_large');
		expect(failure.kind).toBe('too_large');
		expect(canRetry(failure)).toBe(false);
		// The quota answer keeps its own kind.
		expect(classifyFailure(413, 'quota_exceeded').kind).toBe('quota');
	});
});
