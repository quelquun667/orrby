import { flushSync, mount, unmount } from 'svelte';
import { afterEach, describe, expect, it, vi } from 'vitest';
import type { Api } from '#lib/api/types.ts';
import type { RemindersFiles } from './files-port.ts';
import { createMockRemindersApi } from './mock.ts';
import Host from './RemindersHost.test-host.svelte';
import type { Reminder, RemindersApi } from './types';

/*
 * A reminder without a time (DUE;VALUE=DATE from a device, or the time left
 * empty in the web): no time is made up in the list or in the form, saving
 * it untouched sends it back without one, and clearing the time sends none.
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

/** The screen with two reminders of today, one without a time; `open` opens one. */
async function screen(open: 'dateOnly' | 'timed' | '' = '') {
	const mock = createMockRemindersApi({ now: () => NOW, empty: true });
	const dateOnly = await mock.createReminder({
		title: 'Pain',
		due: { date: '2026-11-19', time: null, tz: browser }
	});
	const timed = await mock.createReminder({
		title: 'Plantes',
		due: { date: '2026-11-19', time: '09:00', tz: browser }
	});
	const updateReminder = vi.fn<RemindersApi['updateReminder']>(
		async (id) => (id === dateOnly.id ? dateOnly : timed) as Reminder
	);
	const api: RemindersApi = { ...mock, updateReminder };
	const initial = open === 'dateOnly' ? dateOnly.id : open === 'timed' ? timed.id : '';
	instance = mount(Host, {
		target: document.body,
		props: { api, files, now: () => NOW, initial }
	});
	await settle(5);
	return { updateReminder, dateOnly, timed };
}

const row = (id: string) => document.querySelector<HTMLElement>(`[data-reminder="${id}"]`)!;
const timeInput = () => document.querySelector<HTMLInputElement>('form input[type="time"]')!;
const noTime = () => document.querySelector<HTMLElement>('[data-slot="reminder-no-time"]');

describe('a reminder without a time', () => {
	it('is listed by its date alone, and not overdue during its day', async () => {
		const { dateOnly, timed } = await screen();
		const shown = row(dateOnly.id).textContent ?? '';
		expect(shown).not.toMatch(/\d{1,2}:\d{2}/);
		expect(row(dateOnly.id).querySelector('.text-destructive')).toBeNull();
		// The one at 9:00 is an hour late: the list does tell the two apart.
		expect(row(timed.id).textContent).toMatch(/\d{1,2}:\d{2}/);
		expect(row(timed.id).querySelector('.text-destructive')).not.toBeNull();
	});

	it('opens with an empty time that says so, and is saved without one', async () => {
		const { updateReminder } = await screen('dateOnly');
		expect(timeInput().value).toBe('');
		expect(noTime()?.textContent).toMatch(/No time|Sans heure/);
		expect(timeInput().getAttribute('aria-describedby')).toBe(noTime()!.id);
		document.querySelector('form')!.requestSubmit();
		await settle(5);
		expect(updateReminder).toHaveBeenCalledTimes(1);
		expect(updateReminder.mock.calls[0][1].due).toEqual({
			date: '2026-11-19',
			time: null,
			tz: browser
		});
	});

	it('is what a cleared time gives', async () => {
		const { updateReminder } = await screen('timed');
		expect(timeInput().value).toBe('09:00');
		expect(noTime()).toBeNull();
		timeInput().value = '';
		timeInput().dispatchEvent(new Event('input', { bubbles: true }));
		await settle();
		expect(noTime()).not.toBeNull();
		document.querySelector('form')!.requestSubmit();
		await settle(5);
		expect(updateReminder.mock.calls[0][1].due).toEqual({
			date: '2026-11-19',
			time: null,
			tz: browser
		});
	});
});
