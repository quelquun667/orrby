import { describe, expect, it } from 'vitest';
import { mockAccountPassword } from '#lib/api/mock-passwords.ts';
import type { FieldCode } from '#lib/api/types.ts';
import * as m from '#lib/paraglide/messages.js';
import { fieldMessage } from './messages.ts';
import { checkAccountPassword, DEFAULT_ACCOUNT_RULE } from './rules.ts';

// The same cases as TestCheckAccountPassword (internal/auth), but `common`:
// the list stays on the server.
describe('checkAccountPassword', () => {
	const cases: [string, string, FieldCode | null][] = [
		['Velvet harbor 42', 'alex', null],
		['alex', 'alex', 'too_short'],
		['', 'alex', 'required'],
		['my-alex-password', 'alex', 'has_username'],
		['My-ALEX-Password', 'Alex', 'has_username'],
		['my-alex-password', '  alex ', 'has_username'],
		['my-al-password-x', 'al', null],
		['Velvet harbor 42', '', null],
		['aaaaaaaaaa', 'alex', 'repetitive'],
		['abcdabcdabcd', 'alex', 'repetitive'],
		['AaBbCcDdAaBb', 'alex', 'repetitive'],
		['abcdeabcdeab', 'alex', null],
		['alexalexalex', 'alex', 'has_username'],
		['1111111111', 'alex', 'repetitive'],
		['azertyuiop', 'azerty', 'has_username'],
		['azertyuiop', 'alex', null]
	];
	it.each(cases)('%j for %j gives %j', (password, username, want) => {
		expect(checkAccountPassword(DEFAULT_ACCOUNT_RULE, password, username)).toBe(want);
	});

	it('gives the code of the rule first', () => {
		expect(
			checkAccountPassword({ ...DEFAULT_ACCOUNT_RULE, digit: true }, 'aaaaaaaaaa', 'alex')
		).toBe('weak');
	});
});

describe('the mock server', () => {
	it('refuses a few of the most used passwords, as the server', () => {
		for (const password of ['azertyuiop', 'motdepasse', '1234567890', 'AZERTYuiop'])
			expect(mockAccountPassword(DEFAULT_ACCOUNT_RULE, password, 'alex')).toBe('common');
		expect(mockAccountPassword(DEFAULT_ACCOUNT_RULE, 'Velvet harbor 42', 'alex')).toBeNull();
		expect(mockAccountPassword(DEFAULT_ACCOUNT_RULE, 'alex-motdepasse', 'alex')).toBe(
			'has_username'
		);
	});
});

describe('the messages of the three codes', () => {
	it('on every password field', () => {
		for (const field of ['password', 'newPassword', 'admin.password']) {
			expect(fieldMessage(field, 'has_username')).toBe(m.err_password_has_username());
			expect(fieldMessage(field, 'repetitive')).toBe(m.err_password_repetitive({ min: 5 }));
			expect(fieldMessage(field, 'common')).toBe(m.err_password_common());
		}
	});
});
