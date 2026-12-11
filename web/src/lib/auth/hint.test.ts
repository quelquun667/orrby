import { describe, expect, it } from 'vitest';
import * as m from '#lib/paraglide/messages.js';
import type { PasswordRule } from '#lib/api/types.ts';
import { fieldMessage } from './messages.ts';
import { kindsInWords, passwordHint, passwordKindsMessage } from './kinds.ts';
import { accountRule, DEFAULT_ACCOUNT_RULE, setPasswordRules } from './rules.ts';

// Adapted (account password rule): the help of an account password ends with the
// sentence about the username and the different characters.
const account = (rule: string) => `${rule} ${m.passwords_hint_account({ min: 5 })}`;

/* The help under a new account password follows the rule in force (#275). */

const hard: PasswordRule = {
	minLength: 12,
	minKinds: 0,
	upper: true,
	lower: true,
	digit: true,
	special: true
};

describe('passwordHint', () => {
	it('keeps the advice about a long sentence when the rule asks for no kind', () => {
		expect(passwordHint(DEFAULT_ACCOUNT_RULE)).toBe(
			account(m.setup_password_hint({ min: 10 }))
		);
		expect(passwordHint({ ...DEFAULT_ACCOUNT_RULE, minLength: 16 })).toBe(
			account(m.setup_password_hint({ min: 16 }))
		);
	});

	it('gives the length and the four kinds, and no advice that contradicts the rule', () => {
		const hint = passwordHint(hard);
		const all = kindsInWords(['upper', 'lower', 'digit', 'special']);
		expect(hint).toBe(account(m.passwords_hint_kinds({ min: 12, kinds: all })));
		expect(hint).toContain('12');
		expect(hint).toContain(m.share_kind_upper());
		expect(hint).toContain(m.share_kind_special());
		expect(hint).not.toContain(m.setup_password_hint({ min: 12 }).split('. ')[1]);
	});

	it('names only the kinds the rule asks for, in the order of the rule', () => {
		const hint = passwordHint({ ...hard, minLength: 14, lower: false, special: false });
		expect(hint).toBe(
			account(m.passwords_hint_kinds({ min: 14, kinds: kindsInWords(['upper', 'digit']) }))
		);
		expect(hint).not.toContain(m.share_kind_lower());
		expect(hint).not.toContain(m.share_kind_special());
	});
});

describe('the weak error of an account password', () => {
	it('says what is missing, like the Share dialog', () => {
		setPasswordRules({ accounts: hard, links: hard, flagOutsideRule: true });
		try {
			expect(accountRule()).toBe(hard);
			const text = fieldMessage('newPassword', 'weak', 'lagonbleudemain');
			expect(text).toBe(
				m.share_err_password_missing({ kinds: kindsInWords(['upper', 'digit', 'special']) })
			);
			expect(text).not.toContain(m.share_kind_lower());
			expect(passwordKindsMessage(hard, 'lagon bleu 2')).toBe(
				m.share_err_password_missing({ kinds: kindsInWords(['upper']) })
			);
		} finally {
			setPasswordRules({
				accounts: DEFAULT_ACCOUNT_RULE,
				links: hard,
				flagOutsideRule: true
			});
		}
	});

	it('names what the rule asks for when the typed password is not known', () => {
		expect(passwordKindsMessage(hard)).toBe(
			m.passwords_err_needs({ kinds: kindsInWords(['upper', 'lower', 'digit', 'special']) })
		);
	});
});

describe('the least number of kinds (#307)', () => {
	const three: PasswordRule = { ...DEFAULT_ACCOUNT_RULE, minLength: 8, minKinds: 3 };

	it('says how many kinds the rule asks for in the help and in the error', () => {
		expect(passwordHint(three)).toBe(account(m.passwords_hint_min_kinds({ min: 8, count: 3 })));
		expect(passwordKindsMessage(three)).toBe(m.passwords_err_min_kinds({ count: 3 }));
	});

	it('adds the total when more kinds are asked than required by name', () => {
		const rule = { ...three, digit: true };
		expect(passwordHint(rule)).toContain(m.passwords_hint_min_kinds_more({ count: 3 }));
		expect(passwordKindsMessage(rule)).toContain(m.passwords_hint_min_kinds_more({ count: 3 }));
	});
});
