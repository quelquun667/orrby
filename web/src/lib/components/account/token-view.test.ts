import { describe, expect, it } from 'vitest';
import { ApiError } from '#lib/api/client.ts';
import type { ApiToken, FieldErrors } from '#lib/api/types.ts';
import { createErrorMessages, expiryLabel, sortTokens, tokenDates } from './token-view.ts';

const base: ApiToken = {
	id: 1,
	name: 'sync',
	scope: 'read',
	state: 'active',
	createdAt: '2026-11-25T12:00:00Z',
	expiresAt: '2027-02-23T12:00:00Z',
	lastUsedAt: null,
	revokedAt: null
};

describe('token-view', () => {
	// The tests run in the default language, English.
	it('says when a token ends, or how it ended', () => {
		expect(tokenDates(base, 'en')).toBe('Created Nov 25, 2026, expires Feb 23, 2027');
		expect(
			tokenDates({ ...base, state: 'revoked', revokedAt: '2026-12-01T08:00:00Z' }, 'en')
		).toBe('Revoked Dec 1, 2026');
		expect(tokenDates({ ...base, state: 'expired' }, 'en')).toBe('Expired Feb 23, 2027');
	});

	it('names the expiry choices', () => {
		expect(expiryLabel(90)).toBe('90 days');
		expect(expiryLabel(366)).toBe('1 year');
	});

	it('turns a refused creation into the message of its field or of the form', () => {
		const v = (name: string) =>
			new ApiError(422, 'validation', 'x', { fields: { name } as FieldErrors });
		expect(createErrorMessages(v('required')).name).toBe('Give the token a name.');
		expect(createErrorMessages(v('too_long')).name).toBe('80 characters at most.');
		expect(createErrorMessages(v('invalid')).name).toContain('not allowed');
		expect(createErrorMessages(new ApiError(409, 'tokens_too_many', 'x')).form).toContain('50');
		expect(createErrorMessages(new Error('network')).form).toContain('Try again');
	});

	it('puts the active tokens first, then the newest', () => {
		const list = [
			{ ...base, id: 1 },
			{ ...base, id: 2, state: 'revoked' as const },
			{ ...base, id: 3 }
		];
		expect(sortTokens(list).map((t) => t.id)).toEqual([3, 1, 2]);
	});
});
