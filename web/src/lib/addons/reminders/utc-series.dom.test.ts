import { flushSync, mount, unmount } from 'svelte';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import type { Api } from '#lib/api/types.ts';
import * as m from '#lib/paraglide/messages.js';
import { contract } from '#lib/test/utc-contract.ts';
import type { RemindersFiles } from './files-port.ts';
import { createMockRemindersApi } from './mock.ts';
import Host from './RemindersHost.test-host.svelte';
import type { Reminder, RemindersApi } from './types';

/*
 * A repeating reminder a device wrote on UTC's clock (#135): the detail shows
 * the browser's clock (Paris here), sends the UTC values back exactly when the
 * date, the time and the repeat did not change, and the browser's zone when
 * one did.
 */

const NOW = new Date('2026-12-20T10:00:00Z');
const files: RemindersFiles = { api: {} as Api, open: async () => {} };

beforeEach(() => {
	const real = Intl.DateTimeFormat.prototype.resolvedOptions;
	vi.spyOn(Intl.DateTimeFormat.prototype, 'resolvedOptions').mockImplementation(function (
		this: Intl.DateTimeFormat
	) {
		return { ...real.call(this), timeZone: 'Europe/Paris' };
	});
});

let instance: object | null = null;
afterEach(async () => {
	if (instance) await unmount(instance);
	instance = null;
	document.body.innerHTML = '';
	vi.restoreAllMocks();
});

async function settle() {
	for (let i = 0; i < 4; i++) {
		await new Promise((resolve) => setTimeout(resolve, 5));
		flushSync();
	}
}

const series: Reminder = {
	id: 'r1',
	title: 'Sortir les poubelles',
	note: '',
	due: { date: '2027-01-04', time: '23:30', tz: 'UTC' },
	dueAt: '2027-01-04T23:30:00.000Z',
	repeat: 'weekly',
	rule: {
		freq: 'weekly',
		interval: 1,
		days: ['MO'],
		monthly: null,
		until: '2027-03-01',
		count: null
	},
	done: false,
	doneAt: null,
	listId: 'l1',
	level: 'owner',
	created: '2026-12-01T00:00:00.000Z',
	updated: '2026-12-01T00:00:00.000Z'
};

async function open(reminder: Reminder) {
	const mock = createMockRemindersApi({ now: () => NOW, empty: true });
	const updateReminder = vi.fn<RemindersApi['updateReminder']>(async () => reminder);
	const api: RemindersApi = { ...mock, getReminder: async () => reminder, updateReminder };
	instance = mount(Host, {
		target: document.body,
		props: { api, files, now: () => NOW, initial: reminder.id }
	});
	await settle();
	return updateReminder;
}

const input = (id: string) => document.querySelector<HTMLInputElement>(`#${id}`)!;

async function type(id: string, text: string) {
	input(id).value = text;
	input(id).dispatchEvent(new Event('input', { bubbles: true }));
	input(id).dispatchEvent(new Event('change', { bubbles: true }));
	await settle();
}

async function save() {
	document.querySelector<HTMLFormElement>('form')!.requestSubmit();
	await settle();
}

describe('the detail of a reminder written in UTC', () => {
	it('shows the date, the time, the last day and the note of the browser', async () => {
		await open(series);
		// Monday 23:30Z is Tuesday 00:30 in Paris, and the last Monday is Tuesday 2 March.
		expect(input('edit-date').value).toBe('2027-01-05');
		expect(input('edit-time').value).toBe('00:30');
		expect(input('edit-until').value).toBe('2027-03-02');
		expect(document.querySelector('[data-slot="reminder-zone"]')?.textContent).toBe(
			m.device_series_utc_edit()
		);
	});

	it('ties the note to the date and the time, for a screen reader', async () => {
		await open(series);
		for (const id of ['edit-date', 'edit-time']) {
			const by = input(id).getAttribute('aria-describedby') ?? '';
			expect(by.split(' ')).toContain('edit-zone');
			expect(document.getElementById('edit-zone')?.textContent?.trim()).toBe(
				m.device_series_utc_edit()
			);
		}
	});

	it('reads a summer series two hours later', async () => {
		await open({ ...series, due: { date: '2027-07-05', time: '23:30', tz: 'UTC' } });
		expect([input('edit-date').value, input('edit-time').value]).toEqual([
			'2027-07-06',
			'01:30'
		]);
	});

	it('says only where a series of a list shared to read comes from', async () => {
		await open({ ...series, level: 'read' });
		expect(document.querySelector('[data-slot="reminder-zone"]')?.textContent).toBe(
			m.device_series_utc()
		);
	});

	it('sends back exactly what it received when nothing changes', async () => {
		const update = await open(series);
		await save();
		contract('reminders', 'untouched', update.mock.calls[0][1]);
		expect(update.mock.calls[0][1]).toMatchObject({
			due: { date: '2027-01-04', time: '23:30', tz: 'UTC' },
			rule: series.rule
		});
	});

	it('sends back exactly what it received when only the title changes', async () => {
		const update = await open(series);
		await type('edit-title', 'Poubelles');
		await save();
		expect(update).toHaveBeenCalledTimes(1);
		contract('reminders', 'title_only', update.mock.calls[0][1]);
		expect(update.mock.calls[0][1]).toMatchObject({
			title: 'Poubelles',
			due: { date: '2027-01-04', time: '23:30', tz: 'UTC' },
			rule: series.rule
		});
	});

	it('sends the shown values and the zone of the browser when the time changes', async () => {
		const update = await open(series);
		await type('edit-time', '07:00');
		await save();
		contract('reminders', 'time_changed', update.mock.calls[0][1]);
		expect(update.mock.calls[0][1]).toMatchObject({
			due: { date: '2027-01-05', time: '07:00', tz: 'Europe/Paris' },
			rule: { freq: 'weekly', days: ['TU'], until: '2027-03-02' }
		});
	});

	it('stays on UTC when only its last day changes, the day back on UTC', async () => {
		const update = await open(series);
		await type('edit-until', '2027-04-06');
		await save();
		contract('reminders', 'last_day_changed', update.mock.calls[0][1]);
		expect(update.mock.calls[0][1]).toMatchObject({
			due: { date: '2027-01-04', time: '23:30', tz: 'UTC' },
			rule: { days: ['MO'], until: '2027-04-05', count: null }
		});
	});

	it('stays on UTC when only its count changes', async () => {
		const update = await open(series);
		document.querySelectorAll<HTMLInputElement>('input[name="edit-end"]')[2].click();
		await settle();
		await type('edit-count', '9');
		await save();
		contract('reminders', 'count_changed', update.mock.calls[0][1]);
		expect(update.mock.calls[0][1]).toMatchObject({
			due: { date: '2027-01-04', time: '23:30', tz: 'UTC' },
			rule: { days: ['MO'], until: null, count: 9 }
		});
	});

	it('moves to the zone of the browser when its last day and its time change together', async () => {
		const update = await open(series);
		await type('edit-until', '2027-04-06');
		await type('edit-time', '07:00');
		await save();
		expect(update.mock.calls[0][1]).toMatchObject({
			due: { date: '2027-01-05', time: '07:00', tz: 'Europe/Paris' },
			rule: { days: ['TU'], until: '2027-04-06' }
		});
	});

	it('brings the last day of a summer series back on UTC with the summer offset', async () => {
		const update = await open({
			...series,
			due: { date: '2027-07-05', time: '23:30', tz: 'UTC' },
			rule: { ...series.rule!, until: '2027-12-27' }
		});
		expect([
			input('edit-date').value,
			input('edit-time').value,
			input('edit-until').value
		]).toEqual(['2027-07-06', '01:30', '2027-12-28']);
		await type('edit-until', '2027-12-21');
		await save();
		expect(update.mock.calls[0][1]).toMatchObject({
			due: { date: '2027-07-05', time: '23:30', tz: 'UTC' },
			rule: { days: ['MO'], until: '2027-12-20' }
		});
	});

	it('leaves a reminder alone in UTC as it is', async () => {
		const update = await open({ ...series, repeat: 'none', rule: null });
		expect([input('edit-date').value, input('edit-time').value]).toEqual([
			'2027-01-04',
			'23:30'
		]);
		expect(document.querySelector('[data-slot="reminder-zone"]')?.textContent).not.toBe(
			m.device_series_utc_edit()
		);
		await save();
		expect(update.mock.calls[0][1]).toMatchObject({
			due: { date: '2027-01-04', time: '23:30', tz: 'UTC' }
		});
	});
});

describe('a reminder written in UTC whose days do not read on the browser clock', () => {
	const firstFriday: Reminder = {
		...series,
		due: { date: '2027-01-01', time: '23:30', tz: 'UTC' },
		repeat: 'monthly',
		rule: {
			freq: 'monthly',
			interval: 1,
			days: [],
			monthly: { nth: 1, weekday: 'FR' },
			until: null,
			count: null
		}
	};

	it('shows the browser clock, says it repeats on UTC time and stays on UTC when its time changes', async () => {
		const update = await open(firstFriday);
		expect([input('edit-date').value, input('edit-time').value]).toEqual([
			'2027-01-02',
			'00:30'
		]);
		expect(document.querySelector('[data-slot="reminder-zone"]')?.textContent).toBe(
			m.device_series_utc()
		);
		await type('edit-time', '00:45');
		await save();
		contract('reminders', 'first_friday_time', update.mock.calls[0][1]);
		expect(update.mock.calls[0][1]).toMatchObject({
			due: { date: '2027-01-01', time: '23:45', tz: 'UTC' },
			rule: firstFriday.rule
		});
	});
});

describe('a reminder written in UTC seen from a browser on UTC', () => {
	it('shows its time as it is and says nothing of a move', async () => {
		vi.restoreAllMocks();
		const real = Intl.DateTimeFormat.prototype.resolvedOptions;
		vi.spyOn(Intl.DateTimeFormat.prototype, 'resolvedOptions').mockImplementation(function (
			this: Intl.DateTimeFormat
		) {
			return { ...real.call(this), timeZone: 'Etc/UTC' };
		});
		await open(series);
		expect(input('edit-time').value).toBe('23:30');
		// Etc/UTC is not the name UTC: the usual line of another zone may say so, never a move.
		const note = document.querySelector('[data-slot="reminder-zone"]')?.textContent ?? null;
		expect([m.device_series_utc(), m.device_series_utc_edit()]).not.toContain(note);
	});
});

describe('a reminder written in UTC seen from a zone on UTC time in winter', () => {
	// In London in January the fields read as the UTC values: only the zone
	// sent tells that the repeat changed, and the series moves to it.
	it('moves to the zone of the browser when only its repeat changes', async () => {
		vi.restoreAllMocks();
		const real = Intl.DateTimeFormat.prototype.resolvedOptions;
		vi.spyOn(Intl.DateTimeFormat.prototype, 'resolvedOptions').mockImplementation(function (
			this: Intl.DateTimeFormat
		) {
			return { ...real.call(this), timeZone: 'Europe/London' };
		});
		const update = await open(series);
		expect([input('edit-date').value, input('edit-time').value]).toEqual([
			'2027-01-04',
			'23:30'
		]);
		await type('edit-interval', '2');
		await save();
		expect(update.mock.calls[0][1]).toMatchObject({
			due: { date: '2027-01-04', time: '23:30', tz: 'Europe/London' },
			rule: { days: ['MO'], interval: 2 }
		});
	});
});
