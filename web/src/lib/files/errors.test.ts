import { describe, expect, it } from 'vitest';
import { ApiError } from '#lib/api/client.ts';
import * as m from '#lib/paraglide/messages.js';
import { fileErrorMessage, loadFailure } from './errors.ts';

const unavailable = () => new ApiError(503, 'storage_unavailable', 'The storage is unavailable');

describe('a folder that fails to load', () => {
	it('tells an unavailable storage from a lost connection', () => {
		expect(loadFailure(unavailable())).toBe('storage_unavailable');
		expect(loadFailure(new ApiError(0, 'network', 'down'))).toBe('other');
		// A busy server is not the storage.
		expect(loadFailure(new ApiError(503, 'busy', 'busy'))).toBe('other');
	});

	it('keeps the missing and forbidden cases', () => {
		expect(loadFailure(new ApiError(404, 'not_found', ''))).toBe('not_found');
		expect(loadFailure(new ApiError(403, 'forbidden', ''))).toBe('forbidden');
	});

	it('words a trash blocked on the disk of a mounted space, not "an error occurred"', () => {
		const taken = new ApiError(409, 'mount_trash_taken', '');
		expect(fileErrorMessage(taken)).toBe(m.err_mount_trash_taken());
		expect(fileErrorMessage(taken)).not.toBe(m.err_generic());
	});

	it('words an action that hit the unavailable storage, without "check the connection"', () => {
		expect(fileErrorMessage(unavailable())).toBe(m.err_storage_unavailable());
		expect(fileErrorMessage(unavailable())).not.toBe(m.err_network());
	});
});
