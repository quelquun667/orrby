import { UPLOAD_COMPLETE_HEADER, UPLOAD_NODE_HEADER } from '#lib/api/types.ts';
import { classifyFailure, type Failure } from './failure.ts';

/*
 * The end of an upload to S3. After the last byte the server sends the whole
 * file to S3, which can take minutes. While it does, a HEAD on the upload
 * answers 503 `busy` with `Retry-After`: that means "still finishing", not
 * "failed". A HEAD that answers 200 with `Orrby-Node-Id` and an offset equal
 * to the length means the file is complete. A drop link never tells a visitor
 * the id of a node: it answers `Orrby-Upload-Complete: 1` instead. Everything here is plain
 * functions, so tests can drive it with a fake fetch and a fake clock.
 */

/** How long the server may take to finish before the upload is called failed. */
export const FINALIZE_TIMEOUT_MS = 30 * 60 * 1000;

/** The wait between two HEADs when the server does not say, and its bounds, in ms. */
export const FINALIZE_DEFAULT_WAIT_MS = 5000;
export const FINALIZE_MIN_WAIT_MS = 1000;
export const FINALIZE_MAX_WAIT_MS = 60_000;

/** Calls in a row with no answer at all that end the wait. */
const MAX_SILENT = 5;

/** Seconds of a `Retry-After` header, as the wait in ms, kept within the bounds. */
export function waitFrom(header: string | null): number {
	if (header === null || !/^\d+$/.test(header.trim())) return FINALIZE_DEFAULT_WAIT_MS;
	return Math.min(FINALIZE_MAX_WAIT_MS, Math.max(FINALIZE_MIN_WAIT_MS, Number(header) * 1000));
}

/**
 * Whether an error answer of the upload route means "the server is finishing
 * the file": a 503 that is `busy` (the JSON body of a PATCH) or that carries
 * `Retry-After` (a HEAD has no body). A 503 `storage_unavailable` has neither.
 */
export function isFinalizing(
	status: number,
	code: string | undefined,
	retryAfter: string | null
): boolean {
	return status === 503 && (code === 'busy' || retryAfter !== null);
}

/**
 * True when a HEAD answer says the upload is complete: a node id, and the
 * whole length. For a drop link (`drop`), `Orrby-Upload-Complete: 1` takes the
 * place of the node id, which the route never gives; `/upload` is unchanged.
 */
export function isComplete(headers: { get(name: string): string | null }, drop = false): boolean {
	const offset = headers.get('Upload-Offset');
	const length = headers.get('Upload-Length');
	const said = drop
		? headers.get(UPLOAD_COMPLETE_HEADER) === '1'
		: (headers.get(UPLOAD_NODE_HEADER) ?? '') !== '';
	return said && offset !== null && offset === length && /^\d+$/.test(offset);
}

export type FinalizeResult =
	| { kind: 'done'; nodeId: string }
	| { kind: 'resume' }
	| { kind: 'failed'; failure: Failure }
	| { kind: 'stopped' };

export interface FinalizeDeps {
	fetchFn: typeof fetch;
	/** Resolves `true` after `ms`, or `false` at once when `signal` stops it. */
	sleep: (ms: number, signal: AbortSignal) => Promise<boolean>;
	now: () => number;
}

/**
 * Asks for the state of the upload until it is finished, failed, or
 * `FINALIZE_TIMEOUT_MS` has passed. `resume` means the server has less than
 * the whole file after all: the engine continues sending from its offset.
 */
export async function waitForFinalize(
	url: string,
	signal: AbortSignal,
	deps: FinalizeDeps,
	onWaiting: () => void = () => {},
	drop = false
): Promise<FinalizeResult> {
	const deadline = deps.now() + FINALIZE_TIMEOUT_MS;
	let silent = 0;
	let wait = FINALIZE_DEFAULT_WAIT_MS;
	onWaiting();
	for (;;) {
		if (!(await deps.sleep(wait, signal)) || signal.aborted) return { kind: 'stopped' };
		let response: Response;
		try {
			response = await deps.fetchFn(url, {
				method: 'HEAD',
				credentials: 'same-origin',
				headers: { 'Tus-Resumable': '1.0.0' },
				signal
			});
		} catch {
			if (signal.aborted) return { kind: 'stopped' };
			if (++silent >= MAX_SILENT) return { kind: 'failed', failure: classifyFailure(0) };
			wait = FINALIZE_DEFAULT_WAIT_MS;
			continue;
		}
		silent = 0;
		if (response.status === 200) {
			if (isComplete(response.headers, drop)) {
				return { kind: 'done', nodeId: response.headers.get(UPLOAD_NODE_HEADER) ?? '' };
			}
			return { kind: 'resume' };
		}
		const retryAfter = response.headers.get('Retry-After');
		if (!isFinalizing(response.status, undefined, retryAfter)) {
			return { kind: 'failed', failure: classifyFailure(response.status, undefined, true) };
		}
		if (deps.now() >= deadline) {
			return { kind: 'failed', failure: classifyFailure(503) };
		}
		wait = waitFrom(retryAfter);
		onWaiting();
	}
}

/** The real clock and timer. */
export const realDeps: FinalizeDeps = {
	fetchFn: (input, init) => fetch(input, init),
	now: () => Date.now(),
	sleep: (ms, signal) =>
		new Promise<boolean>((resolve) => {
			if (signal.aborted) return resolve(false);
			const timer = setTimeout(() => {
				signal.removeEventListener('abort', stop);
				resolve(true);
			}, ms);
			const stop = () => {
				clearTimeout(timer);
				resolve(false);
			};
			signal.addEventListener('abort', stop, { once: true });
		})
};
