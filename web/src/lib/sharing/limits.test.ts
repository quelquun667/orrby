import { describe, expect, it } from 'vitest';
import { ApiError } from '#lib/api/index.ts';
import { copyErrorMessage, linkFieldMessage } from './messages.ts';
import { emptyForm, missingKinds, passwordStrong, validateForm } from './options.ts';

const NOW = new Date('2026-11-23T12:00:00Z');

describe('a link password of 8 characters with each kind (owner decision, 2026-11-25)', () => {
	const form = { ...emptyForm(), passwordOn: true };
	const check = (password: string) => validateForm({ ...form, password }, NOW).password;

	it('refuses 7 characters and accepts 8', () => {
		expect(check('Abcé1-x')).toBe('too_short');
		expect(check('Abcdé1-x')).toBeUndefined();
	});

	it('counts characters as the server does, not UTF-16 units', () => {
		// An emoji is 2 UTF-16 units and 1 character.
		expect(check('A1a😀😀😀')).toBe('too_short'); // 6 characters, 9 units
		expect(check('A1a😀😀😀😀😀')).toBeUndefined(); // 8 characters
		expect(check('Aa1' + '😀'.repeat(253))).toBeUndefined(); // 256 characters, 509 units
		expect(check('Aa1' + '😀'.repeat(254))).toBe('too_long');
	});

	it('asks for an upper-case letter, a lower-case letter, a digit and a special character', () => {
		expect(check('abcdé1-x')).toBe('weak');
		expect(check('ABCDÉ1-X')).toBe('weak');
		expect(check('Abcdé!-x')).toBe('weak');
		expect(check('Abcdé1xy')).toBe('weak');
		expect(check('Abcd é1x')).toBeUndefined();
	});

	it('takes the same classes as sharing.PasswordStrong beyond ASCII', () => {
		expect(passwordStrong('Éé٣·')).toBe(true);
		expect(passwordStrong('Aa²!')).toBe(false);
		expect(passwordStrong('Aa1²')).toBe(false);
		expect(passwordStrong('Aa1中')).toBe(false);
		expect(passwordStrong('ǅa1!')).toBe(false);
		expect(passwordStrong('Aa1\u00a0')).toBe(true);
	});
});

describe('what a weak link password lacks', () => {
	it('lists the missing kinds in the order of the rule', () => {
		expect(missingKinds('lagon bleu')).toEqual(['upper', 'digit']);
		expect(missingKinds('LAGON')).toEqual(['lower', 'digit', 'special']);
		expect(missingKinds('Lagon-bleu7')).toEqual([]);
	});

	it('tells only what is missing under the field', () => {
		expect(linkFieldMessage('password', 'weak', 'lagon-bleu7')).toBe(
			'Still needed: an upper-case letter.'
		);
		expect(linkFieldMessage('password', 'weak', 'lagon bleu')).toBe(
			'Still needed: an upper-case letter and a digit.'
		);
	});

	it('asks for a password when the field is empty and the switch is on', () => {
		expect(linkFieldMessage('password', 'required')).toBe('Enter a password.');
	});

	it('gives the whole rule without the password, or when nothing seems missing', () => {
		const whole = linkFieldMessage('password', 'weak');
		expect(whole).toContain('upper-case');
		expect(whole).toContain('special character');
		expect(linkFieldMessage('password', 'weak', 'Lagon-bleu7')).toBe(whole);
	});
});

describe('why the address of a link cannot be copied', () => {
	it('tells a disabled link and a forgotten address apart from the rest', () => {
		const disabled = copyErrorMessage(new ApiError(409, 'link_disabled', 'x'));
		const lost = copyErrorMessage(new ApiError(409, 'link_url_lost', 'x'));
		const locked = copyErrorMessage(new ApiError(409, 'vault_locked', 'x'));
		expect(disabled).toContain('no address');
		expect(lost).toContain('forgotten');
		expect(new Set([disabled, lost, locked]).size).toBe(3);
	});
});
