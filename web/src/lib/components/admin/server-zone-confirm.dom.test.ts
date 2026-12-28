import { flushSync, mount, unmount } from 'svelte';
import { afterAll, afterEach, beforeAll, beforeEach, describe, expect, it, vi } from 'vitest';
import { api } from '#lib/api/index.ts';
import type { AdminSettings, ServerZoneMachine } from '#lib/api/types.ts';
import { pending } from '#lib/forms/pending.svelte.ts';
import type { BackupState } from '#lib/serverbackup/types.ts';
import ServerZoneSection from './ServerZoneSection.svelte';

/*
 * The window that comes before the server's zone is saved (1.15, #168): the
 * automatic backup stays at its "HH:MM" in the new zone, and the window says
 * when the next one runs, in the zone about to be saved, never in the browser's.
 * The browser here is in New York, so a time written in the browser's zone is
 * not "02:00". Both seasons are checked.
 */
const where = vi.hoisted(() => ({ browser: 'America/New_York' }));
vi.mock('#lib/admin/serverzone.ts', async (original) => ({
	...(await original<typeof import('#lib/admin/serverzone.ts')>()),
	browserZone: () => where.browser
}));

const docker: ServerZoneMachine = {
	name: null,
	label: 'CET (UTC+01:00)',
	source: 'localtime',
	candidates: ['Europe/Monaco', 'Europe/Paris']
};
const read: AdminSettings = {
	homeDiskForQuotaUsers: false,
	linkCreation: 'everyone',
	updateCheck: true,
	personalExport: true,
	timeZone: 'UTC',
	timeZoneMachine: docker,
	timeZones: ['America/New_York', 'Europe/Monaco', 'Europe/Paris', 'UTC']
};

/** What GET /admin/backup says: only the schedule matters here. */
function backup(enabled: boolean, nextAt: string | null): BackupState {
	return {
		schedule: {
			enabled,
			frequency: 'daily',
			weekday: 0,
			time: '02:00',
			time_zone: 'Europe/Paris',
			next_at: nextAt,
			keep: 7,
			passphrase_set: true,
			no_passphrase: false
		}
	} as BackupState;
}

let instance: object | null = null;

/** Lets the dialog library finish its focus work (the pattern of the other dialog tests). */
async function settle() {
	for (let i = 0; i < 6; i++) {
		await Promise.resolve();
		flushSync();
		await new Promise((resolve) => setTimeout(resolve, 5));
	}
}
const realTZ = process.env.TZ;
const onexpired = vi.fn();

beforeAll(() => {
	// The machine running the test is in New York too: a time written in its zone shows.
	process.env.TZ = 'America/New_York';
});
afterAll(() => {
	if (realTZ === undefined) delete process.env.TZ;
	else process.env.TZ = realTZ;
});

async function open() {
	vi.spyOn(api, 'adminSettings').mockResolvedValue(read);
	const before = document.createElement('button');
	before.textContent = 'save';
	document.body.append(before);
	instance = mount(ServerZoneSection, { target: document.body, props: { onexpired } });
	await vi.waitFor(() => expect(field()).not.toBeNull());
	return before;
}

const field = () => document.querySelector<HTMLInputElement>('#server-time-field');
const dialog = () => document.querySelector<HTMLElement>('[data-slot="server-time-confirm"]');
const buttons = () => [...(dialog()?.querySelectorAll('button') ?? [])];
/** "Change the time": the window also has a close cross after its two buttons. */
const change = () => buttons().find((b) => b.textContent?.includes('Change the time'))!;

function choose(name: string) {
	const input = field()!;
	input.focus();
	input.value = name;
	input.dispatchEvent(new Event('input', { bubbles: true }));
	flushSync();
	input.dispatchEvent(
		new KeyboardEvent('keydown', { key: 'Enter', bubbles: true, cancelable: true })
	);
	flushSync();
}

beforeEach(() => {
	where.browser = 'America/New_York';
	onexpired.mockReset();
});

afterEach(() => {
	if (instance) void unmount(instance);
	instance = null;
	document.body.innerHTML = '';
	vi.restoreAllMocks();
});

describe('the confirmation before the zone is saved', () => {
	it('opens when the value changes and a backup is set, and saves nothing until "Change the time"', async () => {
		await open();
		const state = vi
			.spyOn(api.serverBackup, 'state')
			.mockResolvedValue(backup(true, '2027-01-14T01:00:00Z'));
		const patch = vi.spyOn(api, 'updateAdminSettings').mockResolvedValue({
			...read,
			timeZone: 'Europe/Paris'
		});
		choose('europe/paris');
		const saving = pending.save();
		await vi.waitFor(() => expect(dialog()).not.toBeNull());
		expect(state).toHaveBeenCalledWith({ zone: 'Europe/Paris' });
		expect(patch).not.toHaveBeenCalled();
		expect(dialog()!.textContent).toContain('02:00');
		expect(dialog()!.textContent).toContain('at Paris time');
		change().click();
		await saving;
		expect(patch).toHaveBeenCalledWith({ timeZone: 'Europe/Paris' });
		expect(pending.count).toBe(0);
	});

	it('does not open when the backup is off: it saves at once', async () => {
		await open();
		vi.spyOn(api.serverBackup, 'state').mockResolvedValue(backup(false, null));
		const patch = vi.spyOn(api, 'updateAdminSettings').mockResolvedValue({
			...read,
			timeZone: 'Europe/Paris'
		});
		choose('europe/paris');
		await pending.save();
		expect(dialog()).toBeNull();
		expect(patch).toHaveBeenCalledWith({ timeZone: 'Europe/Paris' });
	});

	it('does not ask anything when the value did not change', async () => {
		await open();
		const state = vi.spyOn(api.serverBackup, 'state');
		const patch = vi.spyOn(api, 'updateAdminSettings').mockResolvedValue(read);
		await pending.save();
		expect(state).not.toHaveBeenCalled();
		expect(dialog()).toBeNull();
		expect(patch).not.toHaveBeenCalled();
	});

	it('writes the next backup at 02:00 in Paris in winter (01:00 UTC), not in the browser zone', async () => {
		await open();
		vi.spyOn(api.serverBackup, 'state').mockResolvedValue(backup(true, '2027-01-14T01:00:00Z'));
		choose('europe/paris');
		void pending.save();
		await vi.waitFor(() => expect(dialog()).not.toBeNull());
		const next = document.querySelector('[data-server-time-next]')!.textContent!;
		expect(next).toContain('02:00');
		expect(next).not.toContain('20:00');
	});

	it('writes the next backup at 02:00 in Paris in summer (00:00 UTC), not at 01:00', async () => {
		await open();
		vi.spyOn(api.serverBackup, 'state').mockResolvedValue(backup(true, '2027-07-14T00:00:00Z'));
		choose('europe/paris');
		void pending.save();
		await vi.waitFor(() => expect(dialog()).not.toBeNull());
		const next = document.querySelector('[data-server-time-next]')!.textContent!;
		expect(next).toContain('02:00');
		expect(next).not.toContain('01:00');
		expect(next).not.toContain('20:00');
	});

	it('"Like the machine" is the zone of the machine: its name when the browser is one of its candidates', async () => {
		where.browser = 'Europe/Paris';
		await open();
		const state = vi
			.spyOn(api.serverBackup, 'state')
			.mockResolvedValue(backup(true, '2027-07-14T00:00:00Z'));
		choose('machine');
		void pending.save();
		await vi.waitFor(() => expect(dialog()).not.toBeNull());
		expect(state).toHaveBeenCalledWith({ zone: 'machine' });
		expect(dialog()!.textContent).toContain('at Paris time');
		expect(document.querySelector('[data-server-time-next]')!.textContent).toContain('02:00');
	});

	it('"Like the machine" falls back to its label when the browser is elsewhere, and still reads the next backup in the machine zone', async () => {
		await open();
		const state = vi
			.spyOn(api.serverBackup, 'state')
			.mockResolvedValue(backup(true, '2027-07-14T00:00:00Z'));
		choose('machine');
		void pending.save();
		await vi.waitFor(() => expect(dialog()).not.toBeNull());
		expect(state).toHaveBeenCalledWith({ zone: 'machine' });
		expect(dialog()!.textContent).toContain('CET (UTC+01:00)');
		const next = document.querySelector('[data-server-time-next]')!.textContent!;
		expect(next).toContain('02:00');
		expect(next).not.toContain('20:00');
	});

	it('Escape is "Cancel": nothing is saved and the choice stays pending', async () => {
		const trigger = await open();
		vi.spyOn(api.serverBackup, 'state').mockResolvedValue(backup(true, '2027-01-14T01:00:00Z'));
		const patch = vi.spyOn(api, 'updateAdminSettings');
		choose('europe/paris');
		trigger.focus();
		void pending.save();
		await vi.waitFor(() => expect(dialog()).not.toBeNull());
		dialog()!.dispatchEvent(
			new KeyboardEvent('keydown', { key: 'Escape', bubbles: true, cancelable: true })
		);
		await vi.waitFor(() => expect(dialog()).toBeNull());
		expect(patch).not.toHaveBeenCalled();
		expect(pending.count).toBe(1);
		await vi.waitFor(() => expect(document.activeElement).toBe(trigger));
	});

	it('after "Change the time" the focus goes to the field, not to the vanished Save button', async () => {
		await open();
		vi.spyOn(api.serverBackup, 'state').mockResolvedValue(backup(true, '2027-01-14T01:00:00Z'));
		vi.spyOn(api, 'updateAdminSettings').mockResolvedValue({
			...read,
			timeZone: 'Europe/Paris'
		});
		choose('europe/paris');
		const saving = pending.save();
		await vi.waitFor(() => expect(dialog()).not.toBeNull());
		change().click();
		await saving;
		await settle();
		expect(dialog()).toBeNull();
		expect(document.activeElement).toBe(field());
	});

	it('Tab and Shift+Tab stay inside the window', async () => {
		const trigger = await open();
		vi.spyOn(api.serverBackup, 'state').mockResolvedValue(backup(true, '2027-01-14T01:00:00Z'));
		choose('europe/paris');
		void pending.save();
		await vi.waitFor(() => expect(dialog()).not.toBeNull());
		await settle();
		const controls = buttons();
		const key = (el: Element, shiftKey: boolean) =>
			el.dispatchEvent(
				new KeyboardEvent('keydown', {
					key: 'Tab',
					shiftKey,
					bubbles: true,
					cancelable: true
				})
			);
		controls.at(-1)!.focus();
		key(controls.at(-1)!, false);
		await settle();
		expect(dialog()!.contains(document.activeElement)).toBe(true);
		controls[0].focus();
		key(controls[0], true);
		await settle();
		expect(dialog()!.contains(document.activeElement)).toBe(true);
		trigger.focus();
		await settle();
		expect(dialog()!.contains(document.activeElement)).toBe(true);
	});

	it('"Cancel" saves nothing, keeps the choice pending, and gives the focus back', async () => {
		const trigger = await open();
		vi.spyOn(api.serverBackup, 'state').mockResolvedValue(backup(true, '2027-01-14T01:00:00Z'));
		const patch = vi.spyOn(api, 'updateAdminSettings');
		choose('europe/paris');
		trigger.focus();
		void pending.save();
		await vi.waitFor(() => expect(dialog()).not.toBeNull());
		buttons()[0].click();
		await vi.waitFor(() => expect(dialog()).toBeNull());
		expect(patch).not.toHaveBeenCalled();
		expect(pending.count).toBe(1);
		expect(field()!.value).toBe('Europe/Paris');
		await vi.waitFor(() => expect(document.activeElement).toBe(trigger));
	});

	it('puts the focus on the first control of the window', async () => {
		await open();
		vi.spyOn(api.serverBackup, 'state').mockResolvedValue(backup(true, '2027-01-14T01:00:00Z'));
		choose('europe/paris');
		void pending.save();
		await vi.waitFor(() => expect(dialog()).not.toBeNull());
		await settle();
		expect(document.activeElement).toBe(buttons()[0]);
		// Its two buttons and the close cross are all of its controls: Tab stays in them.
		expect(buttons()).toHaveLength(3);
		expect(dialog()!.getAttribute('role')).toBe('dialog');
	});

	it('keeps the choice and says so when the next backup cannot be read', async () => {
		await open();
		vi.spyOn(api.serverBackup, 'state').mockRejectedValue(new Error('offline'));
		const patch = vi.spyOn(api, 'updateAdminSettings');
		choose('europe/paris');
		await pending.save().catch(() => {});
		expect(patch).not.toHaveBeenCalled();
		expect(pending.count).toBe(1);
	});
});
