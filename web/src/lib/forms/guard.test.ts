import { describe, expect, it } from 'vitest';
import { afterSave, leaveDecision, shouldWarnOnUnload } from './guard.ts';

describe('leaveDecision', () => {
	it('lets the person go when nothing is pending', () => {
		expect(leaveDecision({ pending: 0, type: 'link' })).toBe('allow');
	});

	it('asks for every way of navigating inside the app when something is pending', () => {
		for (const type of ['link', 'goto', 'popstate', 'form', 'enter'] as const) {
			expect(leaveDecision({ pending: 2, type })).toBe('ask');
		}
	});

	it('leaves closing and reloading to the browser warning', () => {
		expect(leaveDecision({ pending: 2, type: 'leave' })).toBe('allow');
	});

	it('does not ask for a change of hash or query on the same screen', () => {
		expect(leaveDecision({ pending: 2, type: 'link', sameScreen: true })).toBe('allow');
	});
});

describe('shouldWarnOnUnload', () => {
	it('warns only while something is pending', () => {
		expect(shouldWarnOnUnload(0)).toBe(false);
		expect(shouldWarnOnUnload(1)).toBe(true);
	});
});

describe('afterSave', () => {
	it('goes on only when nothing is left pending', () => {
		expect(afterSave(0)).toBe('leave');
		expect(afterSave(1)).toBe('stay');
	});
});
