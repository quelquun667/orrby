import { describe, expect, it } from 'vitest';
import {
	checkPassword,
	DEFAULT_ACCOUNT_RULE,
	DEFAULT_LINK_RULE,
	kindCount,
	missingKinds,
	PASSWORD_KINDS,
	ruleFromDirectory
} from './rules.ts';

describe('checkPassword (#275)', () => {
	const all = { minLength: 1, minKinds: 0, upper: true, lower: true, digit: true, special: true };

	it('keeps the defaults of 0.5.0', () => {
		expect(checkPassword(DEFAULT_ACCOUNT_RULE, 'aaaaaaaaaa')).toBeNull();
		expect(checkPassword(DEFAULT_ACCOUNT_RULE, 'aaaaaaaaa')).toBe('too_short');
		expect(checkPassword(DEFAULT_LINK_RULE, 'Abcdé1-x')).toBeNull();
		expect(checkPassword(DEFAULT_LINK_RULE, 'abcdefg')).toBe('too_short');
		expect(checkPassword(DEFAULT_LINK_RULE, 'abcdé1-x')).toBe('weak');
		expect(checkPassword(DEFAULT_LINK_RULE, 'Abcd é1x')).toBeNull();
		expect(checkPassword(DEFAULT_LINK_RULE, '')).toBe('required');
		expect(checkPassword(DEFAULT_LINK_RULE, 'A'.repeat(257))).toBe('too_long');
	});

	it('asks only for the kinds of the rule, in the order of the rule', () => {
		expect(missingKinds('lagon bleu', all)).toEqual(['upper', 'digit']);
		expect(missingKinds('x', { ...all, upper: false, digit: false, special: false })).toEqual(
			[]
		);
		expect(missingKinds('ǅa1!', all)).toEqual(['upper']);
		expect(missingKinds('Aa1²', all)).toEqual(['special']);
		expect(
			checkPassword({ ...DEFAULT_ACCOUNT_RULE, minLength: 12, upper: true }, 'abcdefghijkl')
		).toBe('weak');
	});

	// The least number of kinds (#307), as internal/auth's TestCheckPasswordMinKinds.
	it('asks for at least minKinds kinds out of four, on top of the required ones', () => {
		const three = { ...DEFAULT_ACCOUNT_RULE, minLength: 8, minKinds: 3 };
		expect(checkPassword(three, 'Abcdefg1')).toBeNull();
		expect(checkPassword(three, 'abcdef1!')).toBeNull();
		expect(checkPassword(three, 'abcdefg1')).toBe('weak');
		expect(checkPassword(three, 'abcdefgh')).toBe('weak');
		expect(checkPassword({ ...three, minKinds: 4 }, 'Abcdefg1')).toBe('weak');
		expect(checkPassword({ ...three, minKinds: 4 }, 'Abcdef1 ')).toBeNull();
		expect(checkPassword({ ...three, minKinds: 3, digit: true }, 'Abcdefgh!')).toBe('weak');
		expect(checkPassword({ ...three, minKinds: 3, digit: true }, 'Abcdefg1')).toBeNull();
		expect(checkPassword({ ...three, minLength: 12 }, 'abc')).toBe('too_short');
		expect(kindCount('Ab1!')).toBe(4);
		expect(kindCount('²ǅ')).toBe(0);
	});

	// The mapping of a directory's rule, as auth.RuleFromDirectory.
	it('maps the directory rule: length bounded 8 to 128, 3 kinds when complex', () => {
		const rule = (minLength: number, minKinds: number) => ({
			...DEFAULT_ACCOUNT_RULE,
			minLength,
			minKinds
		});
		expect(ruleFromDirectory(0, false)).toEqual(rule(8, 0));
		expect(ruleFromDirectory(7, true)).toEqual(rule(8, 3));
		expect(ruleFromDirectory(12, true)).toEqual(rule(12, 3));
		expect(ruleFromDirectory(255, false)).toEqual(rule(128, 0));
	});

	// The same fingerprint as internal/auth (TestKindsFingerprint): one byte
	// per code point, surrogates skipped, bits upper 1, lower 2, digit 4,
	// special 8, hashed with SHA-256. A change of Unicode tables on one side
	// only fails on that side.
	it('finds the kinds the server finds, on every code point', async () => {
		const bytes = new Uint8Array(0x110000 - 0x800);
		let at = 0;
		for (let cp = 0; cp <= 0x10ffff; cp++) {
			if (cp >= 0xd800 && cp <= 0xdfff) continue;
			const s = String.fromCodePoint(cp);
			let b = 0;
			PASSWORD_KINDS.forEach(([, re], i) => {
				if (re.test(s)) b |= 1 << i;
			});
			bytes[at++] = b;
		}
		const digest = await crypto.subtle.digest('SHA-256', bytes);
		const hex = [...new Uint8Array(digest)]
			.map((b) => b.toString(16).padStart(2, '0'))
			.join('');
		expect(hex).toBe('09e63add65320079ec39ac358ecdbedeb4115a8b3bbae9c22e114bd648edb07c');
	});
});
