import { flushSync, mount, unmount } from 'svelte';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { api } from '#lib/api/index.ts';
import type { AdminSettings, ServerZoneMachine } from '#lib/api/types.ts';
import { pending } from '#lib/forms/pending.svelte.ts';
import * as m from '#lib/paraglide/messages.js';
import ServerZoneSection from './ServerZoneSection.svelte';

/*
 * Administration > About, "Server time" (1.15, #168): the choice of the time
 * zone, its first entry ("Like the machine"), the search, and the save bar.
 */
const where = vi.hoisted(() => ({ browser: 'Europe/Paris' }));
vi.mock('#lib/admin/serverzone.ts', async (original) => ({
	...(await original<typeof import('#lib/admin/serverzone.ts')>()),
	browserZone: () => where.browser
}));

const ZONES = [
	'America/Los_Angeles',
	'America/New_York',
	'America/St_Johns',
	'Asia/Kolkata',
	'Australia/Sydney',
	'Europe/Monaco',
	'Europe/Paris',
	'Pacific/Auckland',
	'UTC'
];
const docker: ServerZoneMachine = {
	name: null,
	label: 'CET (UTC+01:00)',
	source: 'localtime',
	candidates: ['Europe/Monaco', 'Europe/Paris']
};
const binary: ServerZoneMachine = {
	name: 'Europe/Paris',
	label: 'Europe/Paris',
	source: 'link',
	candidates: []
};

function settings(over: Partial<AdminSettings> = {}): AdminSettings {
	return {
		homeDiskForQuotaUsers: false,
		linkCreation: 'everyone',
		updateCheck: true,
		personalExport: true,
		timeZone: 'machine',
		timeZoneMachine: docker,
		timeZones: ZONES,
		...over
	};
}

let instance: object | null = null;
const onexpired = vi.fn();

async function open(read: AdminSettings = settings()) {
	vi.spyOn(api, 'adminSettings').mockResolvedValue(read);
	instance = mount(ServerZoneSection, { target: document.body, props: { onexpired } });
	await vi.waitFor(() => expect(field()).not.toBeNull());
}

const field = () => document.querySelector<HTMLInputElement>('#server-time-field');
const options = () =>
	[...document.querySelectorAll<HTMLElement>('[data-zone-option]')].map((o) =>
		o.textContent?.trim()
	);

function type(text: string) {
	const input = field()!;
	input.focus();
	input.value = text;
	input.dispatchEvent(new Event('input', { bubbles: true }));
	flushSync();
}

function press(key: string) {
	field()!.dispatchEvent(new KeyboardEvent('keydown', { key, bubbles: true, cancelable: true }));
	flushSync();
}

beforeEach(() => {
	where.browser = 'Europe/Paris';
	onexpired.mockReset();
});

afterEach(() => {
	if (instance) void unmount(instance);
	instance = null;
	document.body.innerHTML = '';
	vi.restoreAllMocks();
});

describe('the section "Server time"', () => {
	it('shows the saved choice, and says what the setting changes and what it does not', async () => {
		await open();
		expect(field()!.value).toBe(m.serverzone_machine({ zone: 'Europe/Paris' }));
		const text = document.querySelector('[data-server-time]')!.textContent ?? '';
		expect(text).toContain(m.serverzone_help());
		expect(m.serverzone_help()).toMatch(/Calendar|Calendrier/);
		expect(pending.count).toBe(0);
	});

	it('writes "Like the machine" with the browser zone when it is a candidate', async () => {
		await open(settings({ timeZoneMachine: docker }));
		expect(field()!.value).toContain('(Europe/Paris)');
	});

	it('writes it with the label of the machine when the browser zone is not a candidate', async () => {
		where.browser = 'America/New_York';
		await open(settings({ timeZoneMachine: docker }));
		expect(field()!.value).toBe(m.serverzone_machine({ zone: 'CET (UTC+01:00)' }));
	});

	it('writes it with the name the server knows, whatever the browser', async () => {
		where.browser = 'America/New_York';
		await open(settings({ timeZoneMachine: binary }));
		expect(field()!.value).toBe(m.serverzone_machine({ zone: 'Europe/Paris' }));
	});

	it('lists "Like the machine" first, then the names of the server', async () => {
		await open();
		field()!.click();
		flushSync();
		const list = options();
		expect(list[0]).toBe(m.serverzone_machine({ zone: 'Europe/Paris' }));
		expect(list.slice(1)).toEqual(ZONES);
	});

	describe('the list opens only on purpose', () => {
		const list = () => document.querySelector('[data-zone-list]');

		it('stays closed when the focus arrives without a click (Tab, or handed back after "Save")', async () => {
			await open();
			field()!.focus();
			flushSync();
			expect(document.activeElement).toBe(field());
			expect(list()).toBeNull();
			expect(field()!.getAttribute('aria-expanded')).toBe('false');
		});

		it('stays closed when Tab is pressed in the field', async () => {
			await open();
			field()!.focus();
			press('Tab');
			expect(list()).toBeNull();
		});

		it('opens on a click', async () => {
			await open();
			field()!.click();
			flushSync();
			expect(list()).not.toBeNull();
		});

		it('opens on the Down arrow, and on Alt+Down', async () => {
			await open();
			field()!.focus();
			press('ArrowDown');
			expect(list()).not.toBeNull();
			press('Escape');
			expect(list()).toBeNull();
			field()!.dispatchEvent(
				new KeyboardEvent('keydown', {
					key: 'ArrowDown',
					altKey: true,
					bubbles: true,
					cancelable: true
				})
			);
			flushSync();
			expect(list()).not.toBeNull();
		});

		it('opens on typing', async () => {
			await open();
			type('par');
			expect(list()).not.toBeNull();
		});

		it('does not open by itself once "Save" gives the focus back', async () => {
			await open();
			vi.spyOn(api.serverBackup, 'state').mockResolvedValue({
				schedule: { enabled: false }
			} as never);
			vi.spyOn(api, 'updateAdminSettings').mockResolvedValue(
				settings({ timeZone: 'Europe/Paris' })
			);
			type('paris');
			press('ArrowDown');
			press('Enter');
			await pending.save();
			await vi.waitFor(() => expect(document.activeElement).toBe(field()));
			expect(list()).toBeNull();
		});
	});

	it('searches by what is typed: "new" finds New York only', async () => {
		await open();
		type('new');
		expect(options()).toEqual(['America/New_York']);
		type('new york');
		expect(options()).toEqual(['America/New_York']);
		type('zzz');
		expect(options()).toEqual([]);
		expect(document.querySelector('[data-zone-none]')).not.toBeNull();
	});

	it('picks with the keyboard, and the choice waits for "Save"', async () => {
		await open();
		type('paris');
		press('ArrowDown');
		press('Enter');
		expect(field()!.value).toBe('Europe/Paris');
		expect(pending.count).toBe(1);
		expect(document.querySelector('[data-zone-list]')).toBeNull();
	});

	it('picks with the pointer', async () => {
		await open();
		type('auck');
		document.querySelector<HTMLElement>('[data-zone-option="Pacific/Auckland"]')!.click();
		flushSync();
		expect(field()!.value).toBe('Pacific/Auckland');
		expect(pending.count).toBe(1);
	});

	it('Escape closes the list and keeps the choice', async () => {
		await open();
		type('new');
		press('Escape');
		expect(document.querySelector('[data-zone-list]')).toBeNull();
		expect(field()!.value).toBe(m.serverzone_machine({ zone: 'Europe/Paris' }));
		expect(pending.count).toBe(0);
	});

	it('saves the choice with PATCH, and "Cancel" drops it', async () => {
		await open();
		// No automatic backup: no window before saving (the window has its own tests).
		vi.spyOn(api.serverBackup, 'state').mockResolvedValue({
			schedule: { enabled: false }
		} as never);
		const patch = vi
			.spyOn(api, 'updateAdminSettings')
			.mockResolvedValue(settings({ timeZone: 'Pacific/Auckland' }));
		type('auck');
		press('Enter');
		await pending.save();
		expect(patch).toHaveBeenCalledWith({ timeZone: 'Pacific/Auckland' });
		expect(field()!.value).toBe('Pacific/Auckland');
		expect(pending.count).toBe(0);

		type('new');
		press('Enter');
		expect(pending.count).toBe(1);
		pending.discard();
		flushSync();
		expect(field()!.value).toBe('Pacific/Auckland');
		expect(pending.count).toBe(0);
	});

	it('is not shown by a server that does not send the setting (before 1.15)', async () => {
		vi.spyOn(api, 'adminSettings').mockResolvedValue({
			homeDiskForQuotaUsers: false,
			linkCreation: 'everyone',
			updateCheck: true,
			personalExport: true
		});
		instance = mount(ServerZoneSection, { target: document.body, props: { onexpired } });
		await vi.waitFor(() =>
			expect(document.querySelector('.animate-pulse, [data-slot="skeleton"]')).toBeNull()
		);
		expect(document.querySelector('[data-server-time]')).toBeNull();
	});
});

describe('a reading that fails (review 1.15, #168)', () => {
	it('shows the error with "Retry", which reads again and puts the focus in the field', async () => {
		const read = vi
			.spyOn(api, 'adminSettings')
			.mockRejectedValueOnce(new Error('offline'))
			.mockResolvedValue(settings());
		instance = mount(ServerZoneSection, { target: document.body, props: { onexpired } });
		await vi.waitFor(() => expect(document.querySelector('[role="alert"]')).not.toBeNull());
		expect(field()).toBeNull();
		const retry = document.querySelector<HTMLButtonElement>('[data-server-time-retry]')!;
		expect(retry.textContent?.trim()).toBe('Retry');
		retry.click();
		await vi.waitFor(() => expect(field()).not.toBeNull());
		expect(read).toHaveBeenCalledTimes(2);
		expect(document.querySelector('[role="alert"]')).toBeNull();
		await vi.waitFor(() => expect(document.activeElement).toBe(field()));
	});
});
