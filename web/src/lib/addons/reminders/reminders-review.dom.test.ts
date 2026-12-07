import { flushSync, mount, unmount } from 'svelte';
import { afterEach, describe, expect, it, vi } from 'vitest';
import type { Api } from '#lib/api/types.ts';
import type { RemindersFiles } from './files-port.ts';
import { createMockRemindersApi } from './mock.ts';
import Host from './RemindersHost.test-host.svelte';
import type { Reminder, RemindersApi } from './types';

/*
 * What the review of the web (REV160) asked of the open reminder: a reminder
 * with no title on the device is saved without one, the date of a device's rule
 * cannot be taken off, the zone of the date is said when it is not the
 * browser's, and Save waits for a repeat that holds.
 */

const NOW = new Date(2026, 10, 19, 10, 0);
const files: RemindersFiles = { api: {} as Api, open: async () => {} };
const browser = Intl.DateTimeFormat().resolvedOptions().timeZone;

let instance: object | null = null;
afterEach(async () => {
	if (instance) await unmount(instance);
	instance = null;
	document.body.innerHTML = '';
});

async function settle(ms = 0) {
	for (let i = 0; i < 4; i++) {
		await new Promise((resolve) => setTimeout(resolve, ms));
		flushSync();
	}
}

/** The open reminder, as the server says it (the mock plus what a device adds). */
async function openWith(over: Partial<Reminder>) {
	const mock = createMockRemindersApi({ now: () => NOW, empty: true });
	const made = await mock.createReminder({
		title: 'Poubelles',
		due: { date: '2026-11-21', time: '09:00', tz: browser }
	});
	const updateReminder = vi.fn<RemindersApi['updateReminder']>(async () => ({
		...made,
		...over
	}));
	const api: RemindersApi = {
		...mock,
		getReminder: async () => ({ ...made, ...over }),
		updateReminder
	};
	instance = mount(Host, {
		target: document.body,
		props: { api, files, now: () => NOW, initial: made.id }
	});
	await settle(5);
	return {
		updateReminder,
		detail: document.querySelector<HTMLElement>('[data-slot="reminder-detail"]')!
	};
}

const hasDate = () =>
	document.querySelector<HTMLInputElement>('#edit-has-date, input[type="checkbox"]')!;
const saveButton = () => document.querySelector<HTMLButtonElement>('form button[type="submit"]')!;
const setValue = async (el: HTMLInputElement | HTMLSelectElement, value: string) => {
	el.value = value;
	el.dispatchEvent(new Event('input', { bubbles: true }));
	el.dispatchEvent(new Event('change', { bubbles: true }));
	await settle();
};

describe('the open reminder', () => {
	it('saves a reminder with no title without sending one', async () => {
		const { updateReminder } = await openWith({ title: '', untitled: true });
		document.querySelector('form')!.requestSubmit();
		await settle(5);
		expect(updateReminder).toHaveBeenCalledTimes(1);
		expect(updateReminder.mock.calls[0][1]).not.toHaveProperty('title');
	});

	it('sends the title once one is typed, and the browser zone apart', async () => {
		const { updateReminder } = await openWith({ title: '', untitled: true });
		await setValue(document.querySelector<HTMLInputElement>('#edit-title')!, 'Sortir');
		document.querySelector('form')!.requestSubmit();
		await settle(5);
		expect(updateReminder.mock.calls[0][1]).toMatchObject({ title: 'Sortir', homeTz: browser });
	});

	it('keeps the date box off while the rule of a device is in place', async () => {
		await openWith({ ruleForeign: 'FREQ=MONTHLY;BYDAY=MO,TU;BYSETPOS=1', rule: null });
		expect(hasDate().disabled).toBe(true);
		expect(document.querySelector('#edit-date-locked')?.textContent).toContain(
			'Replace the rule first'
		);
	});

	it('leaves the date box free for a reminder without a device rule', async () => {
		await openWith({});
		expect(hasDate().disabled).toBe(false);
		expect(document.querySelector('#edit-date-locked')).toBeNull();
	});

	it('says the zone of a date written in another zone, and keeps quiet in the browser zone', async () => {
		await openWith({ due: { date: '2026-11-21', time: '09:00', tz: 'America/New_York' } });
		expect(document.querySelector('[data-slot="reminder-zone"]')?.textContent).toBe(
			'New York time (America/New_York)'
		);
	});

	it('shows a title cut on the device as read-only, and a note cut too', async () => {
		await openWith({ truncated: ['title', 'description'] });
		expect(document.querySelector<HTMLInputElement>('#edit-title')!.readOnly).toBe(true);
		expect(document.querySelector<HTMLTextAreaElement>('#edit-note')!.readOnly).toBe(true);
	});

	it('leaves the title free when nothing was cut', async () => {
		await openWith({});
		expect(document.querySelector<HTMLInputElement>('#edit-title')!.readOnly).toBe(false);
	});

	it('does not say a zone for a date without a time', async () => {
		await openWith({ due: { date: '2026-11-21', time: null, tz: 'America/New_York' } });
		expect(document.querySelector('[data-slot="reminder-zone"]')).toBeNull();
	});

	it('says the zone again as soon as a time is given, and not while it is empty', async () => {
		await openWith({ due: { date: '2026-11-21', time: '09:00', tz: 'America/New_York' } });
		const zone = () => document.querySelector('[data-slot="reminder-zone"]');
		const time = document.querySelector<HTMLInputElement>('#edit-time')!;
		expect(zone()).not.toBeNull();
		await setValue(time, '');
		expect(zone()).toBeNull();
		await setValue(time, '09:00');
		expect(zone()?.textContent).toBe('New York time (America/New_York)');
	});

	it('does not say the zone when it is the browser zone', async () => {
		await openWith({});
		expect(document.querySelector('[data-slot="reminder-zone"]')).toBeNull();
	});

	it('keeps Save off for an end chosen and left empty', async () => {
		await openWith({});
		await setValue(document.querySelector<HTMLSelectElement>('#edit-repeat')!, 'daily');
		expect(saveButton().disabled).toBe(false);
		document.querySelectorAll<HTMLInputElement>('input[name="edit-end"]')[2].click();
		await settle();
		await setValue(document.querySelector<HTMLInputElement>('#edit-count')!, '');
		expect(saveButton().disabled).toBe(true);
	});

	it('keeps Save off when the end of a repeat already saved is emptied, in each mode, and keeps the mode', async () => {
		const rule = { freq: 'daily' as const, interval: 1, days: [], monthly: null };
		const ends = () =>
			[...document.querySelectorAll<HTMLInputElement>('input[name="edit-end"]')].map(
				(r) => r.checked
			);
		await openWith({ repeat: 'daily', rule: { ...rule, until: null, count: 6 } });
		const count = document.querySelector<HTMLInputElement>('#edit-count')!;
		expect(ends()).toEqual([false, false, true]);
		await setValue(count, '');
		expect(saveButton().disabled).toBe(true);
		expect(ends()).toEqual([false, false, true]);
		expect(count.disabled).toBe(false);
		expect(count.getAttribute('aria-invalid')).toBe('true');
		await setValue(count, '4');
		expect(saveButton().disabled).toBe(false);
		await unmount(instance!);
		instance = null;
		document.body.innerHTML = '';
		await openWith({ repeat: 'daily', rule: { ...rule, until: '2026-12-31', count: null } });
		const until = document.querySelector<HTMLInputElement>('#edit-until')!;
		expect(ends()).toEqual([false, true, false]);
		await setValue(until, '');
		expect(saveButton().disabled).toBe(true);
		expect(ends()).toEqual([false, true, false]);
		expect(until.disabled).toBe(false);
		expect(until.getAttribute('aria-invalid')).toBe('true');
	});

	it('keeps Save off for a repeat the check refuses', async () => {
		await openWith({});
		await setValue(document.querySelector<HTMLSelectElement>('#edit-repeat')!, 'daily');
		await setValue(document.querySelector<HTMLInputElement>('#edit-interval')!, '0');
		expect(saveButton().disabled).toBe(true);
	});

	it('sends the zone of the browser apart when a reminder is marked done', async () => {
		const { updateReminder } = await openWith({});
		const mark = [...document.querySelectorAll<HTMLButtonElement>('button')].find((b) =>
			/mark.*done/i.test(b.getAttribute('aria-label') ?? '')
		);
		expect(mark).toBeDefined();
		mark!.click();
		await settle(5);
		expect(updateReminder).toHaveBeenCalledWith(expect.any(String), {
			done: true,
			homeTz: browser
		});
	});
});
