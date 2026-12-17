import { describe, expect, it } from 'vitest';
import { ApiError } from '#lib/api/client.ts';
import {
	canRetry,
	classifyFailure,
	codeFromBody,
	failureFromError,
	shouldRetry
} from './failure.ts';

describe('classifyFailure', () => {
	it('trusts the not_implemented code whatever the status', () => {
		expect(classifyFailure(500, 'not_implemented').kind).toBe('unsupported');
	});

	it('maps the answers of the server to what the person can do', () => {
		expect(classifyFailure(413, 'quota_exceeded').kind).toBe('quota');
		expect(classifyFailure(422, 'validation').kind).toBe('name');
		expect(classifyFailure(404, 'not_found').kind).toBe('folder_gone');
		expect(classifyFailure(403, 'forbidden').kind).toBe('forbidden');
		expect(classifyFailure(401, 'unauthenticated').kind).toBe('session');
	});

	it('tells a dead drop link from an expired upload, resumed or not', () => {
		expect(classifyFailure(404, 'link_unavailable', true).kind).toBe('link_gone');
		expect(classifyFailure(404, 'link_unavailable', false).kind).toBe('link_gone');
		expect(classifyFailure(404, undefined, true).kind).toBe('expired');
		expect(canRetry(classifyFailure(404, 'link_unavailable', true))).toBe(false);
	});

	it('treats no answer as the network', () => {
		expect(classifyFailure(0).kind).toBe('network');
		expect(classifyFailure(0, 'network').kind).toBe('network');
	});

	it('reads the status when the body is plain text (the tus refusals)', () => {
		expect(classifyFailure(413).kind).toBe('quota');
		expect(classifyFailure(501).kind).toBe('unsupported');
	});

	it('says unsupported for a mounted space, and never offers Retry for it', () => {
		const failure = classifyFailure(501, 'not_implemented');
		expect(failure.kind).toBe('unsupported');
		expect(canRetry(failure)).toBe(false);
		expect(canRetry(classifyFailure(500))).toBe(true);
		expect(canRetry(null)).toBe(true);
	});

	it('says the upload expired when a 404 comes on a resumed one', () => {
		expect(classifyFailure(404, undefined, true).kind).toBe('expired');
		expect(classifyFailure(404, undefined, false).kind).toBe('folder_gone');
		expect(canRetry(classifyFailure(404, undefined, true))).toBe(true);
	});

	it('keeps anything else unknown', () => {
		expect(classifyFailure(500, 'internal').kind).toBe('unknown');
	});

	it('tells a full disk from a quota', () => {
		expect(classifyFailure(413, 'disk_full')).toEqual({ kind: 'disk_full', status: 413 });
		expect(canRetry(classifyFailure(413, 'disk_full'))).toBe(true);
	});

	it('tells a locked files key, which Retry can wait out', () => {
		const failure = classifyFailure(503, 'files_key_locked', false, '30');
		expect(failure).toEqual({ kind: 'key_locked', status: 503, retryAfter: '30' });
		expect(canRetry(failure)).toBe(true);
		// The same status without the code stays a plain failure.
		expect(classifyFailure(503, 'storage_unavailable').kind).toBe('unknown');
	});

	it('keeps the status', () => {
		expect(classifyFailure(413, 'quota_exceeded')).toEqual({ kind: 'quota', status: 413 });
	});
});

describe('failureFromError', () => {
	it('reads an ApiError', () => {
		expect(failureFromError(new ApiError(413, 'quota_exceeded', 'full')).kind).toBe('quota');
		expect(failureFromError(new ApiError(0, 'network', 'down')).kind).toBe('network');
	});

	it('does not trust anything else', () => {
		expect(failureFromError(new Error('boom')).kind).toBe('unknown');
	});
});

describe('codeFromBody', () => {
	it('reads the code of the JSON error body', () => {
		const body = JSON.stringify({ error: { code: 'quota_exceeded', message: 'full' } });
		expect(codeFromBody(body)).toBe('quota_exceeded');
	});

	it('gives undefined for a body that is not the documented JSON', () => {
		expect(codeFromBody('<html>Bad gateway</html>')).toBeUndefined();
		expect(codeFromBody('')).toBeUndefined();
		expect(codeFromBody(null)).toBeUndefined();
		expect(codeFromBody('{"error":{"code":3}}')).toBeUndefined();
		expect(codeFromBody('null')).toBeUndefined();
	});
});

describe('shouldRetry', () => {
	it('retries what may pass: no answer, server trouble, busy upload', () => {
		for (const status of [0, 500, 502, 503, 409, 423]) expect(shouldRetry(status)).toBe(true);
	});

	it('does not retry an answer that would come back the same', () => {
		for (const status of [400, 401, 403, 404, 413, 422])
			expect(shouldRetry(status)).toBe(false);
	});
});
