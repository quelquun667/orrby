import { describe, expect, it } from 'vitest';
import { passwordChangeCount } from './password-changes.ts';

const none = { accounts: false, links: false, flagOutsideRule: false, followDirectory: false };

describe("the Save bar's count on the password rules (#307)", () => {
	it('counts ticking "Follow the directory\'s rule" as one change', () => {
		// The accounts' rule shown changes with the tick: not a change of its own.
		expect(passwordChangeCount({ ...none, accounts: true, followDirectory: true }, true)).toBe(
			1
		);
	});

	it('counts each part otherwise', () => {
		expect(passwordChangeCount(none, false)).toBe(0);
		expect(passwordChangeCount({ ...none, accounts: true }, false)).toBe(1);
		expect(
			passwordChangeCount(
				{ accounts: true, links: true, flagOutsideRule: true, followDirectory: true },
				false
			)
		).toBe(4);
		expect(passwordChangeCount({ ...none, links: true, followDirectory: true }, true)).toBe(2);
	});
});
