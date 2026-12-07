import { flushSync, mount, unmount } from 'svelte';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { api } from '#lib/api/index.ts';
import type { AddonAccess, AdminAddon } from '#lib/api/types.ts';
import * as m from '#lib/paraglide/messages.js';
import { overwriteGetLocale } from '#lib/paraglide/runtime.js';
import Host from './AddonAccessHost.test-host.svelte';

/*
 * After "Remove <chip>" the search field has the focus (the button is gone),
 * but its list stays shut: it opens when the person types or presses the
 * down arrow, as it does for a field the person focused themself.
 */
let instance: object | null = null;

const chosen: AddonAccess = {
	everyone: false,
	users: [{ id: 4, name: 'sam', disabled: false }],
	groups: [{ id: 2, name: 'Compta', source: 'local' }],
	people: 2
};

let principals: ReturnType<typeof vi.spyOn>;

beforeEach(() => {
	vi.useFakeTimers();
	overwriteGetLocale(() => 'fr');
	vi.spyOn(api, 'previewAddonAccess').mockResolvedValue({ people: 1, includesYou: false });
	principals = vi.spyOn(api.teams.access, 'principals').mockResolvedValue({
		principals: [
			{ kind: 'group', id: 2, name: 'Compta' },
			{ kind: 'user', id: 4, name: 'sam' },
			{ kind: 'user', id: 5, name: 'alex' }
		]
	});
	instance = mount(Host, {
		target: document.body,
		props: {
			addon: {
				id: 'notes',
				nameKey: 'addon_notes_name',
				descriptionKey: 'addon_notes_description',
				version: '1.0.0',
				state: 'added',
				lastError: null,
				idleCost: { memoryBytes: 0, tasks: 0 },
				needsTools: false,
				addedAt: '2026-12-01T10:00:00Z',
				audience: 'people',
				access: chosen
			} as AdminAddon
		}
	});
	flushSync();
});

afterEach(() => {
	if (instance) void unmount(instance);
	instance = null;
	document.body.innerHTML = '';
	vi.useRealTimers();
	vi.restoreAllMocks();
	overwriteGetLocale(() => 'en');
});

const field = () => document.querySelector<HTMLInputElement>('input[role="combobox"]')!;
const options = () => [...document.querySelectorAll<HTMLElement>('[role="option"]')];

function removeSam() {
	const button = document.querySelector<HTMLButtonElement>(
		`button[aria-label="${m.addons_access_remove_named({ name: 'sam' })}"]`
	)!;
	button.focus();
	button.click();
	flushSync();
}

describe('the search field after a chip is removed', () => {
	it('has the focus, with its list shut and no search sent', async () => {
		removeSam();
		await vi.advanceTimersByTimeAsync(400);
		flushSync();
		expect(document.activeElement).toBe(field());
		expect(field().getAttribute('aria-expanded')).toBe('false');
		expect(options()).toHaveLength(0);
		expect(principals).not.toHaveBeenCalled();
	});

	it('opens its list on the down arrow', async () => {
		removeSam();
		field().dispatchEvent(
			new KeyboardEvent('keydown', { key: 'ArrowDown', bubbles: true, cancelable: true })
		);
		await vi.advanceTimersByTimeAsync(0);
		flushSync();
		expect(options().length).toBeGreaterThan(0);
	});

	it('opens its list on typing', async () => {
		removeSam();
		field().value = 'a';
		field().dispatchEvent(new Event('input', { bubbles: true }));
		await vi.advanceTimersByTimeAsync(300);
		flushSync();
		expect(principals).toHaveBeenCalledWith('a');
		expect(options().length).toBeGreaterThan(0);
	});

	it('still opens at once when the person puts the focus there themself', async () => {
		field().focus();
		await vi.advanceTimersByTimeAsync(0);
		flushSync();
		expect(principals).toHaveBeenCalledTimes(1);
		expect(options().length).toBeGreaterThan(0);
	});
});
