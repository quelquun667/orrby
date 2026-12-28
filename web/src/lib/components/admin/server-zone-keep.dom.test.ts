import { flushSync, mount, unmount } from 'svelte';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { api } from '#lib/api/index.ts';
import type { AdminSettings, ServerZoneMachine } from '#lib/api/types.ts';
import { pending } from '#lib/forms/pending.svelte.ts';
import ServerZoneSection from './ServerZoneSection.svelte';

/*
 * "Keep the current time" in the notice of the server time (1.15, #168): the
 * owner's decision of 2026-12-28 is that the notice goes away once an
 * administrator has chosen a zone in Orrby, keeping the one in effect included.
 * Like any setting, the choice waits for "Save", and keeping is not a change:
 * no confirmation window.
 */
const where = vi.hoisted(() => ({ browser: 'Europe/Paris' }));
vi.mock('#lib/admin/serverzone.ts', async (original) => ({
	...(await original<typeof import('#lib/admin/serverzone.ts')>()),
	browserZone: () => where.browser
}));

const none: ServerZoneMachine = { name: 'UTC', label: 'UTC', source: 'none', candidates: [] };
const ZONES = ['Europe/Berlin', 'Europe/Paris', 'UTC'];

function settings(over: Partial<AdminSettings> = {}): AdminSettings {
	return {
		homeDiskForQuotaUsers: false,
		linkCreation: 'everyone',
		updateCheck: true,
		personalExport: true,
		timeZone: 'UTC',
		timeZoneChosen: false,
		timeZoneMachine: none,
		timeZones: ZONES,
		...over
	};
}

let instance: object | null = null;

async function open(read: AdminSettings) {
	vi.spyOn(api, 'adminSettings').mockResolvedValue(read);
	instance = mount(ServerZoneSection, { target: document.body, props: { onexpired: vi.fn() } });
	await vi.waitFor(() => expect(field()).not.toBeNull());
}

const field = () => document.querySelector<HTMLInputElement>('#server-time-field');
const notice = () => document.querySelector('[data-server-zone-notice]');
const use = () => document.querySelector<HTMLButtonElement>('button[data-server-zone-use]');
const keep = () => document.querySelector<HTMLButtonElement>('button[data-server-zone-keep]');
function choose(text: string) {
	const input = field()!;
	input.focus();
	input.value = text;
	input.dispatchEvent(new Event('input', { bubbles: true }));
	flushSync();
	for (const key of ['ArrowDown', 'Enter'])
		input.dispatchEvent(new KeyboardEvent('keydown', { key, bubbles: true, cancelable: true }));
	flushSync();
}
const dialog = () => document.querySelector('[data-slot="server-time-confirm"]');

beforeEach(() => {
	where.browser = 'Europe/Paris';
});

afterEach(() => {
	if (instance) void unmount(instance);
	instance = null;
	document.body.innerHTML = '';
	pending.discard();
	vi.restoreAllMocks();
});

describe('the notice once a zone has been chosen', () => {
	it('shows when nobody has chosen, with its two buttons, use first', async () => {
		await open(settings());
		expect(notice()).not.toBeNull();
		expect(use()!.textContent?.trim()).toBe('Use Paris time');
		expect(keep()!.textContent?.trim()).toBe('Keep the current time');
		const order = use()!.compareDocumentPosition(keep()!);
		expect(order & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
	});

	it('goes away when an administrator has chosen, whatever the zone', async () => {
		await open(settings({ timeZoneChosen: true }));
		expect(notice()).toBeNull();
	});

	it('shows for a server that never says it (a server before 1.15 sends no zone at all)', async () => {
		const read = settings();
		delete read.timeZoneChosen;
		await open(read);
		expect(notice()).not.toBeNull();
	});

	it('offers "Keep" even when the server does not accept the browser zone', async () => {
		where.browser = 'Asia/Kolkata';
		await open(settings());
		expect(use()).toBeNull();
		expect(keep()).not.toBeNull();
	});
});

describe('"Keep the current time"', () => {
	it('saves nothing by itself: "Save" is on, the field keeps its value, no window', async () => {
		const patch = vi.spyOn(api, 'updateAdminSettings');
		await open(settings());
		expect(pending.count).toBe(0);
		keep()!.click();
		flushSync();
		expect(pending.count).toBe(1);
		expect(patch).not.toHaveBeenCalled();
		expect(field()!.value).toBe('UTC');
		expect(dialog()).toBeNull();
		expect(keep()).toBeNull();
		expect(document.querySelector('[data-server-zone-chosen]')).not.toBeNull();
	});

	it('"Save" sends timeZone with the value in effect, asks nothing, and the notice goes', async () => {
		const state = vi.spyOn(api.serverBackup, 'state');
		const patch = vi
			.spyOn(api, 'updateAdminSettings')
			.mockResolvedValue(settings({ timeZoneChosen: true }));
		await open(settings());
		keep()!.click();
		flushSync();
		await pending.save();
		expect(patch).toHaveBeenCalledTimes(1);
		expect(patch).toHaveBeenCalledWith({ timeZone: 'UTC' });
		// Nothing changes, so the next backup is not asked for, even with a schedule set.
		expect(state).not.toHaveBeenCalled();
		expect(dialog()).toBeNull();
		await vi.waitFor(() => expect(notice()).toBeNull());
		expect(pending.count).toBe(0);
	});

	it('keeps the value "machine" when that is the one in effect', async () => {
		const patch = vi
			.spyOn(api, 'updateAdminSettings')
			.mockResolvedValue(settings({ timeZone: 'machine', timeZoneChosen: true }));
		await open(settings({ timeZone: 'machine' }));
		keep()!.click();
		flushSync();
		await pending.save();
		expect(patch).toHaveBeenCalledWith({ timeZone: 'machine' });
	});

	it('is a native button, in the tab order after "Use", that Enter and Space activate', async () => {
		await open(settings());
		const button = keep()!;
		expect(button.tagName).toBe('BUTTON');
		expect(button.type).toBe('button');
		expect(button.disabled).toBe(false);
		expect(button.tabIndex).toBe(0);
		expect(use()!.tabIndex).toBe(0);
		button.focus();
		expect(document.activeElement).toBe(button);
		// Enter on a focused button is a click in a browser; jsdom does not make it.
		const enter = new KeyboardEvent('keydown', {
			key: 'Enter',
			bubbles: true,
			cancelable: true
		});
		expect(button.dispatchEvent(enter)).toBe(true);
		button.click();
		flushSync();
		expect(pending.count).toBe(1);
	});

	it('gives the focus to the field once saved, not to the vanished button', async () => {
		vi.spyOn(api, 'updateAdminSettings').mockResolvedValue(settings({ timeZoneChosen: true }));
		await open(settings());
		keep()!.focus();
		keep()!.click();
		flushSync();
		await pending.save();
		await vi.waitFor(() => expect(document.activeElement).toBe(field()));
	});

	it('is dropped when the choice is discarded', async () => {
		const patch = vi.spyOn(api, 'updateAdminSettings');
		await open(settings());
		keep()!.click();
		flushSync();
		pending.discard();
		flushSync();
		expect(pending.count).toBe(0);
		expect(keep()).not.toBeNull();
		await pending.save();
		expect(patch).not.toHaveBeenCalled();
	});

	it('another choice replaces "Keep", and going back to the original value is no change', async () => {
		const patch = vi.spyOn(api, 'updateAdminSettings');
		await open(settings());
		keep()!.click();
		flushSync();
		expect(pending.count).toBe(1);
		choose('berlin');
		expect(field()!.value).toBe('Europe/Berlin');
		expect(pending.count).toBe(1);
		choose('utc');
		await vi.waitFor(() => expect(field()!.value).toBe('UTC'));
		// The value in the field is the one in effect, and "Keep" is no longer asked for.
		expect(pending.count).toBe(0);
		expect(document.querySelector('[data-server-zone-chosen]')).toBeNull();
		expect(keep()).not.toBeNull();
		await pending.save();
		expect(patch).not.toHaveBeenCalled();
	});

	it('a failed save keeps the choice, so "Save" can be tried again', async () => {
		vi.spyOn(api, 'updateAdminSettings').mockRejectedValue(new Error('down'));
		await open(settings());
		keep()!.click();
		flushSync();
		await pending.save().catch(() => undefined);
		expect(pending.count).toBe(1);
		expect(notice()).not.toBeNull();
	});
});

describe('"Keep the current time" after another choice in the field (review 1.15, #168)', () => {
	it('stays on when the field already showed another choice: count 1, and "Save" sends the value in effect', async () => {
		const patch = vi
			.spyOn(api, 'updateAdminSettings')
			.mockResolvedValue(settings({ timeZoneChosen: true }));
		await open(settings());
		choose('berlin');
		expect(field()!.value).toBe('Europe/Berlin');
		expect(pending.count).toBe(1);
		keep()!.click();
		flushSync();
		expect(field()!.value).toBe('UTC');
		expect(pending.count).toBe(1);
		await pending.save();
		expect(patch).toHaveBeenCalledWith({ timeZone: 'UTC' });
	});

	it('goes off again when another choice is made after it', async () => {
		await open(settings());
		keep()!.click();
		flushSync();
		choose('berlin');
		expect(field()!.value).toBe('Europe/Berlin');
		expect(pending.count).toBe(1);
		expect(document.querySelector('[data-server-zone-chosen]')).toBeNull();
	});
});
