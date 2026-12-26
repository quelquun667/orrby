import { describe, expect, it, vi } from 'vitest';
import {
	afterSave,
	afterWait,
	goOnTo,
	heldBack,
	leaveDecision,
	shouldWarnOnUnload
} from './guard.ts';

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

describe('heldBack', () => {
	const to = { url: new URL('http://localhost/files') };

	it('keeps the step of a back or forward button, and no step for a link', () => {
		expect(heldBack({ type: 'popstate', to, delta: -1 })).toEqual({ url: to.url, delta: -1 });
		expect(heldBack({ type: 'popstate', to, delta: 2 })).toEqual({ url: to.url, delta: 2 });
		expect(heldBack({ type: 'link', to, delta: -1 })).toEqual({ url: to.url, delta: null });
		expect(heldBack({ type: 'goto', to })).toEqual({ url: to.url, delta: null });
	});

	it('holds a navigation that has no URL to give (a page outside the app)', () => {
		expect(heldBack({ type: 'popstate', to: null, delta: -1 })).toEqual({
			url: null,
			delta: -1
		});
		expect(heldBack({ type: 'popstate' })).toEqual({ url: null, delta: null });
	});
});

describe('goOnTo', () => {
	const make = () => ({ history: vi.fn(), goto: vi.fn(async () => {}) });
	const url = new URL('http://localhost/files');

	it('goes by a step in the history for a back or forward button, never by a new page', async () => {
		const go = make();
		await goOnTo({ url, delta: -1 }, go);
		await goOnTo({ url: null, delta: 2 }, go);
		expect(go.history.mock.calls).toEqual([[-1], [2]]);
		expect(go.goto).not.toHaveBeenCalled();
	});

	it('goes by goto for a link', async () => {
		const go = make();
		await goOnTo({ url, delta: null }, go);
		expect(go.goto).toHaveBeenCalledExactlyOnceWith(url);
		expect(go.history).not.toHaveBeenCalled();
	});

	it('goes nowhere with nothing held back, or nothing to go to', async () => {
		const go = make();
		await goOnTo(null, go);
		await goOnTo({ url: null, delta: null }, go);
		expect(go.history).not.toHaveBeenCalled();
		expect(go.goto).not.toHaveBeenCalled();
	});
});

describe('leaveDecision while a save runs (#156)', () => {
	const types = ['link', 'goto', 'popstate', 'form', 'enter'] as const;

	it('holds every way out until the save ends, with something pending or not', () => {
		for (const type of types) {
			expect(leaveDecision({ pending: 0, saving: true, type })).toBe('wait');
			expect(leaveDecision({ pending: 1, saving: true, type })).toBe('wait');
		}
	});

	it('still asks, as before, when nothing is saving', () => {
		for (const type of types) {
			expect(leaveDecision({ pending: 1, saving: false, type })).toBe('ask');
			expect(leaveDecision({ pending: 0, saving: false, type })).toBe('allow');
		}
	});

	it('leaves closing the tab to the browser, and a change of hash or query alone', () => {
		expect(leaveDecision({ pending: 0, saving: true, type: 'leave' })).toBe('allow');
		expect(leaveDecision({ pending: 1, saving: true, type: 'link', sameScreen: true })).toBe(
			'allow'
		);
	});
});

describe('shouldWarnOnUnload while a save runs (#156)', () => {
	it('warns while a save runs even when nothing is left pending', () => {
		expect(shouldWarnOnUnload(0, true)).toBe(true);
		expect(shouldWarnOnUnload(0, false)).toBe(false);
		expect(shouldWarnOnUnload(0)).toBe(false);
	});
});

describe('afterWait', () => {
	it('goes on only when nothing is left pending and the session is still there', () => {
		expect(afterWait({ pendingLeft: 0, signedIn: true })).toBe('leave');
		expect(afterWait({ pendingLeft: 2, signedIn: true })).toBe('stay');
	});

	it('stays after a refusal even when the refusal left nothing pending', () => {
		expect(afterWait({ pendingLeft: 0, signedIn: true, saved: false })).toBe('stay');
		expect(afterWait({ pendingLeft: 0, signedIn: true, saved: true })).toBe('leave');
	});

	it('drops the held way out when the session expired: the sign-in screen wins', () => {
		expect(afterWait({ pendingLeft: 0, signedIn: false })).toBe('drop');
		expect(afterWait({ pendingLeft: 1, signedIn: false })).toBe('drop');
		expect(afterWait({ pendingLeft: 0, signedIn: false, saved: false })).toBe('drop');
	});
});
