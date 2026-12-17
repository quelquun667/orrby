import { describe, expect, it } from 'vitest';
import { ApiError } from '#lib/api/client.ts';
import * as m from '#lib/paraglide/messages.js';
import { errorText } from '#lib/storage/crypt.ts';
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

describe('an encrypted file the server cannot serve (1.12.0)', () => {
	const damaged = () => new ApiError(500, 'file_damaged', 'damaged');
	const unknownKey = () => new ApiError(500, 'files_key_unknown', 'unknown key');
	const locked = () => new ApiError(503, 'files_key_locked', 'locked');

	it('words a damaged file, an unknown key and a locked vault, not "an error occurred"', () => {
		expect(fileErrorMessage(damaged())).toBe(m.err_file_damaged());
		expect(fileErrorMessage(unknownKey())).toBe(m.err_files_key_unknown());
		expect(fileErrorMessage(locked())).toBe(m.err_files_key_locked());
		for (const error of [damaged(), unknownKey(), locked()]) {
			expect(fileErrorMessage(error)).not.toBe(m.err_generic());
		}
	});

	it('tells the administrator where to go, in both languages', () => {
		for (const text of [
			m.err_files_key_locked(),
			m.err_files_key_locked({}, { locale: 'fr' })
		]) {
			expect(text).toMatch(/Administration/);
		}
		expect(m.err_files_key_locked({}, { locale: 'fr' })).toContain('verrouillée');
		expect(m.err_file_damaged({}, { locale: 'fr' })).toContain('abîmé');
	});

	it('gives a folder that cannot be listed because of the vault its own failure', () => {
		expect(loadFailure(locked())).toBe('key_locked');
		// A damaged file is not a folder that fails to load.
		expect(loadFailure(damaged())).toBe('other');
	});

	it('words them in the encryption section too', () => {
		expect(errorText(damaged())).toBe(m.err_file_damaged());
		expect(errorText(unknownKey())).toBe(m.err_files_key_unknown());
		expect(errorText(locked())).toBe(m.crypt_err_key_locked());
	});
});
