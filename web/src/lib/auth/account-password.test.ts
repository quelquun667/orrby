import { describe, expect, it } from 'vitest';
import { mockAccountPassword } from '#lib/api/mock-passwords.ts';
import type { FieldCode } from '#lib/api/types.ts';
import * as m from '#lib/paraglide/messages.js';
import { fieldMessage } from './messages.ts';
import { checkAccountPassword, DEFAULT_ACCOUNT_RULE, visibleOf } from './rules.ts';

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
		['azertyuiop', 'alex', null],
		// Edge spaces and format characters (Cf) do not hide a refusal.
		['al\u200bex-velvet-42', 'alex', 'has_username'],
		['\ufeffmy-alex-password', 'alex', 'has_username'],
		['aaaaaaaaaa\u200b\u200c\u200d\u2060', 'alex', 'repetitive'],
		['  aaaaaaaaaa  ', 'alex', 'repetitive'],
		['azerty\u200buiop', 'azerty', 'has_username'],
		['Velvet harbor 42 ', 'alex', null],
		// By code points, as the server: four emojis are four characters.
		[
			'\u{1F600}\u{1F601}\u{1F602}\u{1F923}\u{1F600}\u{1F601}\u{1F602}\u{1F923}\u{1F600}\u{1F601}',
			'alex',
			'repetitive'
		],
		[
			'\u{1F600}\u{1F601}\u{1F602}\u{1F923}\u{1F973}\u{1F600}\u{1F601}\u{1F602}\u{1F923}\u{1F973}',
			'alex',
			null
		]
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

describe('visibleOf', () => {
	it('drops the format characters and the edge spaces, nothing else', () => {
		expect(visibleOf('\u200b a\u200cb c\u200d\u2060 \ufeff')).toBe('ab c');
		expect(visibleOf('\u0085 x \u00a0')).toBe('x');
		expect(visibleOf('in ner')).toBe('in ner');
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
