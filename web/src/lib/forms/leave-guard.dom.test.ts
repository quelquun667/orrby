import { flushSync, mount, unmount } from 'svelte';
import { afterEach, beforeAll, describe, expect, it, vi } from 'vitest';
import * as m from '#lib/paraglide/messages.js';
import LeaveGuard from './LeaveGuard.svelte';
import { pending } from './pending.svelte.ts';

/*
 * The leave guard: with changes pending, leaving asks with three buttons and
 * the focus on "Stay"; Escape stays; closing the tab is warned about only
 * while something is pending.
 */
let instance: object | null = null;
let release: (() => void) | null = null;

function withPending(count: number) {
	release = pending.register({ count, save: async () => {}, discard: () => {} });
}

function unloadBlocked(): boolean {
	const event = new Event('beforeunload', { cancelable: true });
	window.dispatchEvent(event);
	return event.defaultPrevented;
}

afterEach(() => {
	if (instance) void unmount(instance);
	instance = null;
	release?.();
	release = null;
	pending.settleWaiting(false);
	document.body.innerHTML = '';
});

describe('the leave guard', () => {
	// The window is fetched by the guard once the page is drawn (see Deferred); a cold
	// import in the test runner can take longer than a wait, so it is loaded first.
	beforeAll(async () => {
		await import('./LeaveDialog.svelte');
	});

	it('asks with the focus on Stay, and Escape stays', async () => {
		withPending(1);
		instance = mount(LeaveGuard, { target: document.body });
		flushSync();
		const leave = vi.fn();
		pending.askBeforeLeaving(leave);
		flushSync();
		await vi.waitFor(() =>
			expect(document.activeElement?.textContent?.trim()).toBe(m.leave_stay())
		);
		const labels = [...document.querySelectorAll('[role="dialog"] button')].map((b) =>
			b.textContent?.trim()
		);
		expect(labels).toEqual([m.leave_stay(), m.leave_discard(), m.leave_save()]);

		document.activeElement?.dispatchEvent(
			new KeyboardEvent('keydown', { key: 'Escape', bubbles: true })
		);
		flushSync();
		await vi.waitFor(() => expect(document.querySelector('[role="dialog"]')).toBeNull());
		expect(leave).not.toHaveBeenCalled();
		expect(pending.waiting).toBeNull();
	});

	it('warns before the tab closes only while something is pending', () => {
		withPending(0);
		instance = mount(LeaveGuard, { target: document.body });
		flushSync();
		expect(unloadBlocked()).toBe(false);
		release?.();
		withPending(1);
		flushSync();
		expect(unloadBlocked()).toBe(true);
	});
});
