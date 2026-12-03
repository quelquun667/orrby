import { describe, expect, it } from 'vitest';
import {
	normalizeSetupCode,
	passwordStrength,
	validatePassword,
	validateSetupCode,
	validateUsername
} from './rules.ts';

describe('validateUsername', () => {
	it.each([
		['', 'required'],
		['ab', 'too_short'],
		['a'.repeat(33), 'too_long'],
		['Alex', 'invalid'],
		['1alex', 'invalid'],
		['.alex', 'invalid'],
		['al ex', 'invalid'],
		['alé', 'invalid'],
		['alex', null],
		['abc', null],
		['a'.repeat(32), null],
		['a.b_c-d9', null]
	])('%j gives %s', (input, expected) => {
		expect(validateUsername(input)).toBe(expected);
	});
});

describe('validatePassword', () => {
	it.each([
		['', 'required'],
		['123456789', 'too_short'],
		['x'.repeat(257), 'too_long'],
		['1234567890', null],
		['x'.repeat(256), null],
		['pass word 12', null]
	])('%j gives %s', (input, expected) => {
		expect(validatePassword(input)).toBe(expected);
	});

	it('counts characters, not UTF-16 units', () => {
		// Nine emoji are 18 UTF-16 units but only 9 characters.
		expect(validatePassword('😀'.repeat(9))).toBe('too_short');
		expect(validatePassword('😀'.repeat(10))).toBeNull();
	});
});

describe('passwordStrength', () => {
	it('is weak for an empty or low-variety password', () => {
		expect(passwordStrength('').level).toBe('weak');
		expect(passwordStrength('abcdefghij').level).toBe('weak');
	});

	it('grows with length and variety', () => {
		expect(passwordStrength('abcdefghijklmnop').level).toBe('fair');
		expect(passwordStrength('Tr0ub4dor&3xyz').level).toBe('strong');
		expect(passwordStrength('Tr0ub4dor&3xyz').score).toBeGreaterThan(
			passwordStrength('troubadorxyzabc').score
		);
	});

	it('rewards a long passphrase', () => {
		expect(passwordStrength('correct horse battery staple').level).toBe('strong');
	});

	it('is lowered when the password contains the username', () => {
		expect(passwordStrength('alex-Lemon-42!', 'alex').score).toBeLessThan(
			passwordStrength('quux-Lemon-42!', 'alex').score
		);
		expect(passwordStrength('alexalexalex', 'alex').level).toBe('weak');
		expect(passwordStrength('ALEXander12', 'alex').level).toBe('weak');
	});

	it('does not penalise a name shorter than the minimum', () => {
		expect(passwordStrength('ab-Lemon-42!xyz', 'ab')).toEqual(
			passwordStrength('ab-Lemon-42!xyz')
		);
	});

	it('caps repetitive passwords', () => {
		expect(passwordStrength('aaaaaaaaaaaaaaaaaaaaaaaa').level).toBe('weak');
	});

	it('stays advisory: any 10-character password is still accepted', () => {
		expect(validatePassword('aaaaaaaaaa')).toBeNull();
		expect(passwordStrength('aaaaaaaaaa').level).toBe('weak');
	});
});

describe('setup code', () => {
	it('normalizes like the server: upper case, no spaces or dashes', () => {
		expect(normalizeSetupCode('K7QM-4XJ2-PR8T')).toBe('K7QM4XJ2PR8T');
		expect(normalizeSetupCode(' k7qm - 4xj2 - pr8t ')).toBe('K7QM4XJ2PR8T');
		expect(normalizeSetupCode('k7qm\u00a04xj2pr8t')).toBe('K7QM4XJ2PR8T');
		expect(normalizeSetupCode('K7QM\u00854XJ2PR8T')).toBe('K7QM4XJ2PR8T');
		expect(normalizeSetupCode('K7QM\u20134XJ2\u2014PR8T')).toBe('K7QM4XJ2PR8T');
		expect(normalizeSetupCode('K7QM\u22124XJ2\u2010PR8T')).toBe('K7QM4XJ2PR8T');
	});

	it.each([
		['', 'required'],
		[' - ', 'required'],
		['K7QM-4XJ2', 'invalid'],
		['K7QM-4XJ2-PR8', 'invalid'],
		['K7QM-4XJ2-PR8TT', 'invalid'],
		['K7QM-4XJ2-PR8€', 'invalid'],
		['K7QM_4XJ2_PR8T', 'invalid'],
		['K7QM-4XJ2-PR8T', null],
		['k7qm 4xj2 pr8t', null]
	])('%j is %s', (typed, expected) => {
		expect(validateSetupCode(typed)).toBe(expected);
	});
});
