import { flushSync, mount, unmount } from 'svelte';
import { afterEach, describe, expect, it, vi } from 'vitest';
import { pending } from './pending.svelte.ts';
import SaveBar from './SaveBar.svelte';

/*
 * The save bar tells the toasts how much room it takes at the bottom of the
 * window (from its top to the window's bottom), so that "press Save" never
 * covers Save; nothing once it is gone.
 */
let instance: object | null = null;
let release: (() => void) | null = null;

afterEach(() => {
	if (instance) void unmount(instance);
	instance = null;
	release?.();
	release = null;
	vi.restoreAllMocks();
	document.body.innerHTML = '';
	pending.barRoom = 0;
});

describe('the room of the save bar', () => {
	it('is measured from the bar’s top to the bottom of the window, and back to 0 without changes', () => {
		vi.spyOn(HTMLElement.prototype, 'getBoundingClientRect').mockImplementation(function (
			this: HTMLElement
		) {
			const top = this.dataset.slot === 'save-bar' ? window.innerHeight - 97 : 0;
			return {
				top,
				bottom: top + 65,
				left: 0,
				right: 0,
				width: 0,
				height: 65,
				x: 0,
				y: top
			} as DOMRect;
		});
		release = pending.register({ count: 1, save: async () => {}, discard: () => {} });
		instance = mount(SaveBar, { target: document.body });
		flushSync();
		expect(pending.barRoom).toBe(97);

		// Everything saved: the screen's source now counts nothing.
		release = pending.register({ count: 0, save: async () => {}, discard: () => {} });
		flushSync();
		expect(pending.barRoom).toBe(0);
	});
});
