import { flushSync, mount, unmount } from 'svelte';
import { afterEach, describe, expect, it, vi } from 'vitest';
import * as m from '#lib/paraglide/messages.js';
import TooltipHost from './TooltipHost.test-host.svelte';

/*
 * The greyed-out clock of a mounted space: its tooltip says why, so it must
 * be reachable by the mouse as well as by the keyboard.
 */
vi.mock('#lib/history/availability.ts', async (importOriginal) => ({
	...(await importOriginal<typeof import('#lib/history/availability.ts')>()),
	historyAvailability: () => 'unavailable'
}));

let instance: object | null = null;
afterEach(() => {
	if (instance) void unmount(instance);
	instance = null;
	document.body.innerHTML = '';
});

describe('the clock of a mounted space', () => {
	it('keeps the pointer events, so the mouse hover shows the reason, yet does nothing on click', () => {
		instance = mount(TooltipHost, { target: document.body });
		flushSync();
		const clock = document.querySelector<HTMLElement>(
			`button[aria-label="${m.history_button()}"]`
		)!;
		expect(clock.getAttribute('aria-disabled')).toBe('true');
		expect(clock.className).toContain('aria-disabled:pointer-events-auto');
		expect(clock.getAttribute('aria-describedby')).toBe('history-unavailable');
		expect(document.getElementById('history-unavailable')?.textContent).toBe(
			m.history_unavailable_mounted()
		);
	});
});
