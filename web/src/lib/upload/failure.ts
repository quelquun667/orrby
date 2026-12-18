import { ApiError } from '#lib/api/client.ts';

/** Why an upload stopped, in terms of what the person can do about it. */
export type FailureKind =
	| 'quota'
	/** The server's disk (or a mounted space's) has no room left for it. */
	| 'disk_full'
	/** The files key is locked (the vault): an administrator reopens it, then Retry works. */
	| 'key_locked'
	/** A file type rule refuses this file here: trying again changes nothing. */
	| 'file_type'
	| 'name'
	| 'folder_gone'
	| 'forbidden'
	| 'session'
	| 'network'
	/** The server cannot do this here (a mounted space is read only): trying again changes nothing. */
	| 'unsupported'
	/** Over what S3 can store (5 TiB): trying again changes nothing. */
	| 'too_large'
	/** The unfinished upload was forgotten by the server: it has to start from the beginning. */
	| 'expired'
	/** A drop link stopped working (disabled, expired, deleted): nothing more can go through it. */
	| 'link_gone'
	| 'unknown';

export interface Failure {
	kind: FailureKind;
	/** The HTTP status, 0 when there was no answer. */
	status: number;
	/** The `Retry-After` header of the answer (seconds), when it had one. */
	retryAfter?: string;
}

/**
 * Maps an answer of the server (or no answer: status 0) to a failure. The
 * `code` is the one of the JSON error body, when there is one (the tus
 * refusals are plain text, so only the status tells). `resumed` is true when
 * the upload continued a stored one: a 404 then means it expired, unless the
 * code says the drop link itself is dead (`link_unavailable`).
 */
export function classifyFailure(
	status: number,
	code?: string,
	resumed = false,
	retryAfter?: string | null
): Failure {
	const failure: Failure = { kind: kindOf(status, code, resumed), status };
	if (retryAfter) failure.retryAfter = retryAfter;
	return failure;
}

/** Whether "Retry" can work: not when the server said it does not do this at all. */
export function canRetry(failure: Failure | null): boolean {
	return (
		failure?.kind !== 'unsupported' &&
		failure?.kind !== 'file_type' &&
		failure?.kind !== 'too_large' &&
		failure?.kind !== 'link_gone'
	);
}

function kindOf(status: number, code: string | undefined, resumed: boolean): FailureKind {
	if (status === 0 || code === 'network') return 'network';
	// Before the status: a dead link is a 404 whether or not the upload was resumed.
	if (code === 'link_unavailable') return 'link_gone';
	if (code === 'too_large') return 'too_large';
	if (code === 'quota_exceeded') return 'quota';
	if (code === 'disk_full') return 'disk_full';
	if (code === 'files_key_locked') return 'key_locked';
	if (code === 'file_type_blocked') return 'file_type';
	if (code === 'not_implemented') return 'unsupported';
	switch (status) {
		case 413:
			return 'quota';
		case 501:
			return 'unsupported';
		case 401:
			return 'session';
		case 403:
			return 'forbidden';
		case 404:
			return resumed ? 'expired' : 'folder_gone';
		case 422:
			return 'name';
		default:
			return 'unknown';
	}
}

/** The failure of an API call (the folder creation, or the mock). */
export function failureFromError(error: unknown): Failure {
	if (error instanceof ApiError) return classifyFailure(error.status, error.code);
	return { kind: 'unknown', status: 0 };
}

/** The code of a JSON error body ({ error: { code } }), or undefined for anything else. */
export function codeFromBody(body: string | null | undefined): string | undefined {
	if (!body) return undefined;
	try {
		const code = (JSON.parse(body) as { error?: { code?: unknown } } | null)?.error?.code;
		return typeof code === 'string' ? code : undefined;
	} catch {
		return undefined;
	}
}

/**
 * Whether tus-js-client should retry after an error: when the network failed
 * (no answer), the server had a problem (5xx), or the upload is busy (409,
 * 423). Any other answer is final: retrying would get the same one.
 */
export function shouldRetry(status: number): boolean {
	return status === 0 || status >= 500 || status === 409 || status === 423;
}

/** Waits between the retries of a failed request, in ms: about a minute in all. */
export const RETRY_DELAYS_MS: readonly number[] = [0, 1000, 2000, 4000, 8000, 15000, 30000];
