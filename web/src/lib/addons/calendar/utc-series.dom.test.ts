import { flushSync, mount, unmount } from 'svelte';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import type { Api } from '#lib/api/types.ts';
import * as m from '#lib/paraglide/messages.js';
import { contract } from '#lib/test/utc-contract.ts';
import EventDialogHost from './EventDialogHost.test-host.svelte';
import type { CalendarFiles } from './files-port.ts';
import { calendarStubs } from './mock.ts';
import type { CalendarApi, CalendarEvent } from './types';

vi.mock('svelte-sonner', () => ({ toast: { success: vi.fn(), error: vi.fn() } }));

/*
 * A repeating series a device wrote on UTC's clock (#135): the box shows the
 * browser's clock (Paris here), sends the UTC values back exactly when no
 * time field changed, and the browser's zone when one did.
 */

const files: CalendarFiles = { api: {} as Api, open: async () => {} };
const now = () => new Date('2026-11-20T10:00:00Z');

beforeEach(() => {
	const real = Intl.DateTimeFormat.prototype.resolvedOptions;
	vi.spyOn(Intl.DateTimeFormat.prototype, 'resolvedOptions').mockImplementation(function (
		this: Intl.DateTimeFormat
	) {
		return { ...real.call(this), timeZone: 'Europe/Paris' };
	});
});

let mounted: object[] = [];
afterEach(() => {
	for (const c of mounted) void unmount(c);
	mounted = [];
	document.body.innerHTML = '';
	vi.restoreAllMocks();
});

async function settle() {
	for (let i = 0; i < 6; i++) {
		await Promise.resolve();
		flushSync();
		await new Promise((resolve) => setTimeout(resolve, 10));
	}
}

const base: CalendarEvent = {
	id: '7',
	occurrence: null,
	title: 'Arrosage',
	place: '',
	description: '',
	colour: 'teal',
	calendarId: 'c1',
	level: 'owner',
	allDay: false,
	start: { date: '2027-01-04', time: '23:30' },
	end: { date: '2027-01-05', time: '00:30' },
	tz: 'UTC',
	startAt: '2027-01-04T23:30:00.000Z',
	endAt: '2027-01-05T00:30:00.000Z',
	repeat: 'weekly',
	until: '2027-03-01',
	rule: {
		freq: 'weekly',
		interval: 1,
		days: ['MO'],
		monthly: null,
		until: '2027-03-01',
		count: null
	},
	moved: false,
	exceptions: 0,
	created: '2026-12-01T00:00:00.000Z',
	updated: '2026-12-01T00:00:00.000Z'
};

function fakeApi(event: CalendarEvent, master: CalendarEvent = event) {
	return {
		occurrences: vi.fn(async () => ({ occurrences: [], more: false })),
		linkedEvents: vi.fn(async () => ({ events: [] })),
		createEvent: vi.fn<CalendarApi['createEvent']>(async () => event),
		getEvent: vi.fn(async (_id: string, occurrence?: string | null) =>
			occurrence ? event : master
		),
		updateEvent: vi.fn<CalendarApi['updateEvent']>(async () => event),
		deleteEvent: vi.fn(async () => {}),
		eventLinks: vi.fn(async () => ({ links: [] })),
		linkEvent: vi.fn(async () => {}),
		unlinkEvent: vi.fn(async () => {}),
		searchEvents: vi.fn(async () => ({ events: [] })),
		...calendarStubs()
	} satisfies CalendarApi;
}

async function open(api: ReturnType<typeof fakeApi>, occurrence: string | null = null) {
	mounted.push(
		mount(EventDialogHost, {
			target: document.body,
			props: { api, files, target: { kind: 'edit', id: '7', occurrence }, now }
		})
	);
	document.getElementById('opener')!.click();
	await settle();
	return document.querySelector<HTMLElement>('[role="dialog"][data-state="open"]')!;
}

const value = (dialog: HTMLElement, id: string) =>
	dialog.querySelector<HTMLInputElement>(`#${id}`)!.value;

async function type(dialog: HTMLElement, id: string, text: string) {
	const input = dialog.querySelector<HTMLInputElement>(`#${id}`)!;
	input.value = text;
	input.dispatchEvent(new Event('input', { bubbles: true }));
	input.dispatchEvent(new Event('change', { bubbles: true }));
	await settle();
}

async function save(dialog: HTMLElement) {
	dialog.querySelector<HTMLFormElement>('form')!.requestSubmit();
	await settle();
}

describe('the box of a series written in UTC', () => {
	it('shows the dates and times of the browser, the last day and the days of the week', async () => {
		const dialog = await open(fakeApi(base));
		// Monday 23:30Z to Tuesday 00:30Z is Tuesday 00:30 to 01:30 in Paris.
		expect(value(dialog, 'event-start-date')).toBe('2027-01-05');
		expect(value(dialog, 'event-start-time')).toBe('00:30');
		expect(value(dialog, 'event-end-date')).toBe('2027-01-05');
		expect(value(dialog, 'event-end-time')).toBe('01:30');
		// The last Monday, 1 March at 23:30Z, is Tuesday 2 March.
		expect(value(dialog, 'event-until')).toBe('2027-03-02');
	});

	it('reads a daily series made at 23:30Z one hour later in winter and two in summer', async () => {
		const daily = (day: string): CalendarEvent => ({
			...base,
			repeat: 'daily',
			rule: { freq: 'daily', interval: 1, days: [], monthly: null, until: null, count: null },
			until: null,
			start: { date: day, time: '23:30' },
			end: { date: day, time: '23:45' }
		});
		const winter = await open(fakeApi(daily('2027-01-05')));
		expect([value(winter, 'event-start-date'), value(winter, 'event-start-time')]).toEqual([
			'2027-01-06',
			'00:30'
		]);
		await unmount(mounted.pop()!);
		document.body.innerHTML = '';
		const summer = await open(fakeApi(daily('2027-07-05')));
		expect([value(summer, 'event-start-date'), value(summer, 'event-start-time')]).toEqual([
			'2027-07-06',
			'01:30'
		]);
	});

	it('takes the season of the first occurrence when an occurrence of another season is opened', async () => {
		const occurrence: CalendarEvent = {
			...base,
			occurrence: '2027-02-08T23:30',
			start: { date: '2027-02-08', time: '23:30' },
			end: { date: '2027-02-09', time: '00:30' }
		};
		const dialog = await open(fakeApi(occurrence, base), '2027-02-08T23:30');
		expect(value(dialog, 'event-start-date')).toBe('2027-02-09');
		expect(value(dialog, 'event-start-time')).toBe('00:30');
	});

	it('says where the series comes from, and what changing a time does', async () => {
		const dialog = await open(fakeApi(base));
		expect(dialog.querySelector('[data-slot="event-zone"]')?.textContent).toBe(
			m.device_series_utc_edit()
		);
	});

	it('ties the note to the time fields, for a screen reader', async () => {
		const dialog = await open(fakeApi(base));
		for (const id of [
			'event-start-date',
			'event-start-time',
			'event-end-date',
			'event-end-time'
		]) {
			const by = dialog.querySelector(`#${id}`)!.getAttribute('aria-describedby');
			expect(by).toBe('event-zone-note');
			expect(document.getElementById(by!)?.textContent?.trim()).toBe(
				m.device_series_utc_edit()
			);
		}
	});

	it('says only where a series of a calendar shared to read comes from', async () => {
		const dialog = await open(fakeApi({ ...base, level: 'read' }));
		expect(dialog.querySelector('[data-slot="event-zone"]')?.textContent).toBe(
			m.device_series_utc()
		);
	});

	it('sends back exactly what it received when nothing changes', async () => {
		const api = fakeApi(base);
		const dialog = await open(api);
		await save(dialog);
		const sent = api.updateEvent.mock.calls[0][1];
		contract('calendar', 'untouched', sent);
		expect(sent).toMatchObject({
			tz: 'UTC',
			start: { date: '2027-01-04', time: '23:30' },
			end: { date: '2027-01-05', time: '00:30' },
			rule: base.rule
		});
	});

	it('sends back exactly what it received when only the title changes', async () => {
		const api = fakeApi(base);
		const dialog = await open(api);
		await type(dialog, 'event-title', 'Arrosage du soir');
		await save(dialog);
		expect(api.updateEvent).toHaveBeenCalledTimes(1);
		const sent = api.updateEvent.mock.calls[0][1];
		contract('calendar', 'title_only', sent);
		expect(sent).toMatchObject({
			title: 'Arrosage du soir',
			tz: 'UTC',
			start: { date: '2027-01-04', time: '23:30' },
			end: { date: '2027-01-05', time: '00:30' },
			rule: base.rule
		});
	});

	it('sends the shown values and the zone of the browser when the time changes', async () => {
		const api = fakeApi(base);
		const dialog = await open(api);
		await type(dialog, 'event-start-time', '07:00');
		await type(dialog, 'event-end-time', '08:00');
		await save(dialog);
		contract('calendar', 'time_changed', api.updateEvent.mock.calls[0][1]);
		expect(api.updateEvent.mock.calls[0][1]).toMatchObject({
			tz: 'Europe/Paris',
			start: { date: '2027-01-05', time: '07:00' },
			end: { date: '2027-01-05', time: '08:00' },
			rule: { freq: 'weekly', days: ['TU'], until: '2027-03-02' }
		});
	});

	it('stays on UTC when only its last day changes, the day back on UTC', async () => {
		const api = fakeApi(base);
		const dialog = await open(api);
		await type(dialog, 'event-until', '2027-04-06');
		await save(dialog);
		contract('calendar', 'last_day_changed', api.updateEvent.mock.calls[0][1]);
		// Tuesday 6 April at 00:30 in Paris is Monday 5 April at 23:30Z.
		expect(api.updateEvent.mock.calls[0][1]).toMatchObject({
			tz: 'UTC',
			start: { date: '2027-01-04', time: '23:30' },
			end: { date: '2027-01-05', time: '00:30' },
			rule: { days: ['MO'], until: '2027-04-05' }
		});
	});

	it('leaves an event alone in UTC as it is: its times, no series note, its zone', async () => {
		const alone: CalendarEvent = {
			...base,
			repeat: 'none',
			rule: null,
			until: null,
			start: { date: '2027-01-04', time: '23:30' },
			end: { date: '2027-01-05', time: '00:30' }
		};
		const api = fakeApi(alone);
		const dialog = await open(api);
		expect(value(dialog, 'event-start-date')).toBe('2027-01-04');
		expect(value(dialog, 'event-start-time')).toBe('23:30');
		expect(dialog.querySelector('[data-slot="event-zone"]')?.textContent).not.toBe(
			m.device_series_utc_edit()
		);
		await save(dialog);
		expect(api.updateEvent.mock.calls[0][1]).toMatchObject({
			tz: 'UTC',
			start: { date: '2027-01-04', time: '23:30' },
			end: { date: '2027-01-05', time: '00:30' }
		});
	});
});

describe('the exceptions of a series written in UTC', () => {
	// The server keeps them when the start stays the same moment, and drops them
	// when it moves, as for a series written in a zone (keptKeys).
	const warning = (dialog: HTMLElement) =>
		dialog.querySelector('[data-slot="exceptions-warning"]')?.textContent?.trim() ?? null;

	it('keeps them when only its last day changes: no warning', async () => {
		const api = fakeApi({ ...base, exceptions: 2 });
		const dialog = await open(api);
		await type(dialog, 'event-until', '2027-04-06');
		expect(warning(dialog)).toBeNull();
		await save(dialog);
		contract('calendar', 'last_day_changed', api.updateEvent.mock.calls[0][1]);
	});

	it('keeps them when only its end changes: no warning', async () => {
		const api = fakeApi({ ...base, exceptions: 2 });
		const dialog = await open(api);
		await type(dialog, 'event-end-time', '02:00');
		expect(warning(dialog)).toBeNull();
	});

	it('warns that they go when its time changes', async () => {
		const api = fakeApi({ ...base, exceptions: 2 });
		const dialog = await open(api);
		await type(dialog, 'event-start-time', '07:00');
		await type(dialog, 'event-end-time', '08:00');
		expect(warning(dialog)).toBe(m.calendar_exceptions_warning({ count: 2 }));
		await save(dialog);
		contract('calendar', 'time_changed', api.updateEvent.mock.calls[0][1]);
	});

	it('warns that they go when its date changes', async () => {
		const api = fakeApi({ ...base, exceptions: 2 });
		const dialog = await open(api);
		await type(dialog, 'event-start-date', '2027-01-06');
		expect(warning(dialog)).toBe(m.calendar_exceptions_warning({ count: 2 }));
	});
});

describe('a series written in UTC whose end alone changes', () => {
	// A year of Mondays at 23:30Z: 00:30 on Tuesdays in Paris in winter, 01:30
	// in summer. Changing only its end moves no occurrence: it stays on UTC's
	// clock, its exceptions with it; at 00:30 all year on the browser's clock,
	// the summer ones would move an hour the form never showed (#135).
	const year: CalendarEvent = {
		...base,
		until: '2027-12-27',
		rule: { ...base.rule!, until: '2027-12-27' },
		exceptions: 3
	};
	const summer: CalendarEvent = {
		...year,
		start: { date: '2027-07-05', time: '23:30' },
		end: { date: '2027-07-06', time: '00:30' },
		startAt: '2027-07-05T23:30:00.000Z',
		endAt: '2027-07-06T00:30:00.000Z'
	};
	const warning = (dialog: HTMLElement) =>
		dialog.querySelector('[data-slot="exceptions-warning"]')?.textContent?.trim() ?? null;
	const note = (dialog: HTMLElement) =>
		dialog.querySelector('[data-slot="event-zone"]')?.textContent ?? null;

	it('shows the last day of the browser and keeps the series on UTC when only that day changes', async () => {
		const api = fakeApi(year);
		const dialog = await open(api);
		expect(value(dialog, 'event-until')).toBe('2027-12-28');
		expect(note(dialog)).toBe(m.device_series_utc_edit());
		await type(dialog, 'event-until', '2028-01-11');
		expect(warning(dialog)).toBeNull();
		await save(dialog);
		const sent = api.updateEvent.mock.calls[0][1];
		contract('calendar', 'end_last_day', sent);
		expect(sent).toMatchObject({
			tz: 'UTC',
			start: { date: '2027-01-04', time: '23:30' },
			end: { date: '2027-01-05', time: '00:30' },
			rule: { freq: 'weekly', days: ['MO'], until: '2028-01-10', count: null }
		});
	});

	it('keeps the series on UTC when only the end time changes', async () => {
		const api = fakeApi(year);
		const dialog = await open(api);
		await type(dialog, 'event-end-time', '02:00');
		expect(warning(dialog)).toBeNull();
		await save(dialog);
		const sent = api.updateEvent.mock.calls[0][1];
		contract('calendar', 'end_time', sent);
		expect(sent).toMatchObject({
			tz: 'UTC',
			start: { date: '2027-01-04', time: '23:30' },
			end: { date: '2027-01-05', time: '01:00' },
			rule: { days: ['MO'], until: '2027-12-27' }
		});
	});

	it('keeps the series on UTC when only its count changes', async () => {
		const api = fakeApi(year);
		const dialog = await open(api);
		dialog.querySelectorAll<HTMLInputElement>('input[name="event-end"]')[2].click();
		await settle();
		await type(dialog, 'event-count', '52');
		await save(dialog);
		const sent = api.updateEvent.mock.calls[0][1];
		contract('calendar', 'end_count', sent);
		expect(sent).toMatchObject({
			tz: 'UTC',
			start: { date: '2027-01-04', time: '23:30' },
			rule: { days: ['MO'], until: null, count: 52 }
		});
	});

	it('moves to the browser clock when the last day and the start time change together', async () => {
		const api = fakeApi(year);
		const dialog = await open(api);
		await type(dialog, 'event-until', '2028-01-11');
		await type(dialog, 'event-start-time', '07:00');
		await type(dialog, 'event-end-time', '08:00');
		expect(warning(dialog)).toBe(m.calendar_exceptions_warning({ count: 3 }));
		await save(dialog);
		expect(api.updateEvent.mock.calls[0][1]).toMatchObject({
			tz: 'Europe/Paris',
			start: { date: '2027-01-05', time: '07:00' },
			rule: { days: ['TU'], until: '2028-01-11' }
		});
	});

	it('brings the last day of a summer series back on UTC with the summer offset', async () => {
		const api = fakeApi(summer);
		const dialog = await open(api);
		expect([value(dialog, 'event-start-date'), value(dialog, 'event-start-time')]).toEqual([
			'2027-07-06',
			'01:30'
		]);
		expect(value(dialog, 'event-until')).toBe('2027-12-28');
		await type(dialog, 'event-until', '2027-12-21');
		await save(dialog);
		const sent = api.updateEvent.mock.calls[0][1];
		contract('calendar', 'end_summer_last_day', sent);
		// Tuesday 21 December at 01:30 on the summer clock is Monday 20 December at 23:30Z.
		expect(sent).toMatchObject({
			tz: 'UTC',
			start: { date: '2027-07-05', time: '23:30' },
			rule: { days: ['MO'], until: '2027-12-20' }
		});
	});
});

describe('a summer occurrence of a series written in UTC', () => {
	// A year of Mondays at 23:30Z from 4 January: 00:30 on Tuesdays in Paris in
	// winter, 01:30 in summer, as the grid shows. Opened on the occurrence of
	// 28 June, the box shows its own time, 01:30, not the winter one; what it
	// sends puts no occurrence where the form did not show it.
	const series: CalendarEvent = {
		...base,
		until: '2027-12-27',
		rule: { ...base.rule!, until: '2027-12-27' },
		exceptions: 3
	};
	const key = '2027-06-28T23:30';
	const summer: CalendarEvent = {
		...series,
		occurrence: key,
		start: { date: '2027-06-28', time: '23:30' },
		end: { date: '2027-06-29', time: '00:30' },
		startAt: '2027-06-28T23:30:00.000Z',
		endAt: '2027-06-29T00:30:00.000Z'
	};
	const warning = (dialog: HTMLElement) =>
		dialog.querySelector('[data-slot="exceptions-warning"]')?.textContent?.trim() ?? null;
	const scopeAll = async (dialog: HTMLElement) => {
		dialog.querySelector<HTMLInputElement>('input[name="event-scope"][value="all"]')!.click();
		await settle();
	};
	async function openSummer() {
		const api = fakeApi(summer, series);
		return { api, dialog: await open(api, key) };
	}

	it('shows the time of the occurrence in its own season, the repeat in that of the series', async () => {
		const { dialog } = await openSummer();
		expect([
			value(dialog, 'event-start-date'),
			value(dialog, 'event-start-time'),
			value(dialog, 'event-end-date'),
			value(dialog, 'event-end-time'),
			value(dialog, 'event-until')
		]).toEqual(['2027-06-29', '01:30', '2027-06-29', '02:30', '2027-12-28']);
	});

	it('this one, nothing changed: sends its moment back as it came', async () => {
		const { api, dialog } = await openSummer();
		await save(dialog);
		const [, sent, occurrence] = api.updateEvent.mock.calls[0];
		expect(occurrence).toBe(key);
		contract('calendar', 'summer_one_untouched', sent);
		expect(sent).toMatchObject({
			tz: 'UTC',
			start: { date: '2027-06-28', time: '23:30' },
			end: { date: '2027-06-29', time: '00:30' }
		});
	});

	it('this one, its title only: keeps its moment', async () => {
		const { api, dialog } = await openSummer();
		await type(dialog, 'event-title', 'Arrosage long');
		await save(dialog);
		const [, sent, occurrence] = api.updateEvent.mock.calls[0];
		expect(occurrence).toBe(key);
		contract('calendar', 'summer_one_title', sent);
		expect(sent).toMatchObject({
			title: 'Arrosage long',
			tz: 'UTC',
			start: { date: '2027-06-28', time: '23:30' },
			end: { date: '2027-06-29', time: '00:30' }
		});
	});

	it('this one, its time: at the time typed, on the browser clock', async () => {
		const { api, dialog } = await openSummer();
		await type(dialog, 'event-start-time', '02:00');
		await type(dialog, 'event-end-time', '03:00');
		await save(dialog);
		const [, sent, occurrence] = api.updateEvent.mock.calls[0];
		expect(occurrence).toBe(key);
		contract('calendar', 'summer_one_time', sent);
		expect(sent).toMatchObject({
			tz: 'Europe/Paris',
			start: { date: '2027-06-29', time: '02:00' },
			end: { date: '2027-06-29', time: '03:00' }
		});
	});

	it('this one, its end only: its start stays the same moment, the end back on UTC in summer', async () => {
		const { api, dialog } = await openSummer();
		await type(dialog, 'event-end-time', '03:00');
		await save(dialog);
		const [, sent, occurrence] = api.updateEvent.mock.calls[0];
		expect(occurrence).toBe(key);
		contract('calendar', 'summer_one_end', sent);
		expect(sent).toMatchObject({
			tz: 'UTC',
			start: { date: '2027-06-28', time: '23:30' },
			end: { date: '2027-06-29', time: '01:00' }
		});
	});

	it('all, its title only: the series stays on UTC, its times as they were', async () => {
		const { api, dialog } = await openSummer();
		await scopeAll(dialog);
		await type(dialog, 'event-title', 'Arrosage long');
		await save(dialog);
		const [, sent, occurrence] = api.updateEvent.mock.calls[0];
		expect(occurrence).toBeUndefined();
		contract('calendar', 'summer_all_title', sent);
		expect(sent).toMatchObject({
			tz: 'UTC',
			start: { date: '2027-01-04', time: '23:30' },
			end: { date: '2027-01-05', time: '00:30' },
			rule: series.rule
		});
	});

	it('all, its start time: the series moves to the browser clock at the time typed, with the warning', async () => {
		const { api, dialog } = await openSummer();
		await scopeAll(dialog);
		await type(dialog, 'event-start-time', '02:30');
		await type(dialog, 'event-end-time', '03:30');
		expect(warning(dialog)).toBe(m.calendar_exceptions_warning({ count: 3 }));
		await save(dialog);
		const sent = api.updateEvent.mock.calls[0][1];
		contract('calendar', 'summer_all_time', sent);
		// 02:30 on the summer Tuesday, so 02:30 on the first one, 5 January.
		expect(sent).toMatchObject({
			tz: 'Europe/Paris',
			start: { date: '2027-01-05', time: '02:30' },
			end: { date: '2027-01-05', time: '03:30' },
			rule: { days: ['TU'], until: '2027-12-28' }
		});
	});

	it('all, its end only: the series stays on UTC, its start the same moment', async () => {
		const { api, dialog } = await openSummer();
		await scopeAll(dialog);
		await type(dialog, 'event-end-time', '03:00');
		expect(warning(dialog)).toBeNull();
		await save(dialog);
		const sent = api.updateEvent.mock.calls[0][1];
		contract('calendar', 'summer_all_end', sent);
		expect(sent).toMatchObject({
			tz: 'UTC',
			start: { date: '2027-01-04', time: '23:30' },
			end: { date: '2027-01-05', time: '01:00' },
			rule: series.rule
		});
	});

	it('all, its last day only: back on UTC with the season of the series, not of the occurrence', async () => {
		const { api, dialog } = await openSummer();
		await scopeAll(dialog);
		await type(dialog, 'event-until', '2028-01-11');
		await save(dialog);
		const sent = api.updateEvent.mock.calls[0][1];
		contract('calendar', 'summer_all_last_day', sent);
		// Tuesday 11 January 2028 at 00:30 in Paris is Monday 10 January at 23:30Z.
		expect(sent).toMatchObject({
			tz: 'UTC',
			start: { date: '2027-01-04', time: '23:30' },
			rule: { days: ['MO'], until: '2028-01-10' }
		});
	});
});

describe('a series written in UTC whose days do not read on the browser clock', () => {
	// The first Friday at 23:30Z is a Saturday at 00:30 in Paris, but the first
	// Friday is not a rank of Saturday: the series stays on UTC's clock.
	const firstFriday: CalendarEvent = {
		...base,
		repeat: 'monthly',
		until: null,
		start: { date: '2027-01-01', time: '23:30' },
		end: { date: '2027-01-02', time: '00:30' },
		rule: {
			freq: 'monthly',
			interval: 1,
			days: [],
			monthly: { nth: 1, weekday: 'FR' },
			until: null,
			count: null
		}
	};
	const note = (dialog: HTMLElement) =>
		dialog.querySelector('[data-slot="event-zone"]')?.textContent ?? null;

	it('from a summer occurrence, reads the side of midnight in the season of that occurrence', async () => {
		// The first Friday of July 2027 at 23:30Z is Saturday 3 July at 01:30 in Paris.
		const july: CalendarEvent = {
			...firstFriday,
			occurrence: '2027-07-02T23:30',
			start: { date: '2027-07-02', time: '23:30' },
			end: { date: '2027-07-03', time: '00:30' }
		};
		const all = async (time: string) => {
			const api = fakeApi(july, firstFriday);
			const dialog = await open(api, '2027-07-02T23:30');
			expect(value(dialog, 'event-start-time')).toBe('01:30');
			dialog
				.querySelector<HTMLInputElement>('input[name="event-scope"][value="all"]')!
				.click();
			await settle();
			await type(dialog, 'event-start-time', time);
			await save(dialog);
			const sent = api.updateEvent.mock.calls[0][1];
			await unmount(mounted.pop()!);
			document.body.innerHTML = '';
			return sent;
		};
		// 01:45 is 23:45Z on Friday: still the day before in UTC, the series stays there.
		expect(await all('01:45')).toMatchObject({
			tz: 'UTC',
			start: { date: '2027-01-01', time: '23:45' },
			rule: firstFriday.rule
		});
		// 02:30 is 00:30Z on Saturday: across midnight, the series moves to Paris.
		expect(await all('02:30')).toMatchObject({ tz: 'Europe/Paris' });
	});

	it('shows the browser clock and says it repeats on UTC time', async () => {
		const dialog = await open(fakeApi(firstFriday));
		expect([value(dialog, 'event-start-date'), value(dialog, 'event-start-time')]).toEqual([
			'2027-01-02',
			'00:30'
		]);
		expect(note(dialog)).toBe(m.device_series_utc());
	});

	it('stays on UTC when only its time changes, its rule as the device wrote it', async () => {
		const api = fakeApi(firstFriday);
		const dialog = await open(api);
		await type(dialog, 'event-start-time', '00:45');
		await type(dialog, 'event-end-time', '01:45');
		await save(dialog);
		const sent = api.updateEvent.mock.calls[0][1];
		contract('calendar', 'first_friday_time', sent);
		expect(sent).toMatchObject({
			tz: 'UTC',
			start: { date: '2027-01-01', time: '23:45' },
			end: { date: '2027-01-02', time: '00:45' },
			rule: firstFriday.rule
		});
	});

	it('moves to the browser clock when its start goes to the other side of midnight', async () => {
		// Friday 22:00 in Paris is Friday 21:00Z: on UTC's clock the first Friday
		// would still hold, but not the day the form shows next to it; the series
		// moves to the browser's clock, on the first Friday there.
		const api = fakeApi(firstFriday);
		const dialog = await open(api);
		await type(dialog, 'event-start-date', '2027-01-01');
		await type(dialog, 'event-start-time', '22:00');
		await type(dialog, 'event-end-date', '2027-01-01');
		await type(dialog, 'event-end-time', '23:00');
		await save(dialog);
		const sent = api.updateEvent.mock.calls[0][1];
		contract('calendar', 'first_friday_other_side', sent);
		expect(sent).toMatchObject({
			tz: 'Europe/Paris',
			start: { date: '2027-01-01', time: '22:00' },
			end: { date: '2027-01-01', time: '23:00' },
			rule: { freq: 'monthly', monthly: { nth: 1, weekday: 'FR' } }
		});
	});

	it('moves to the browser clock when only its time crosses midnight back on UTC', async () => {
		// Saturday 23:00 in Paris is Saturday 22:00Z: the first Friday on UTC's
		// clock would fall a day before the Saturday the form shows. The repeat
		// shown is not touched, so only the day of the start tells it.
		const api = fakeApi(firstFriday);
		const dialog = await open(api);
		await type(dialog, 'event-start-time', '23:00');
		await type(dialog, 'event-end-time', '23:45');
		await type(dialog, 'event-end-date', '2027-01-02');
		await save(dialog);
		const sent = api.updateEvent.mock.calls[0][1];
		contract('calendar', 'first_friday_late', sent);
		expect(sent).toMatchObject({
			tz: 'Europe/Paris',
			start: { date: '2027-01-02', time: '23:00' },
			rule: { freq: 'monthly', monthly: { nth: 1, weekday: 'SA' } }
		});
	});

	it('moves to the browser clock when its repeat is made again', async () => {
		const api = fakeApi(firstFriday);
		const dialog = await open(api);
		await type(dialog, 'event-interval', '2');
		await save(dialog);
		expect(api.updateEvent.mock.calls[0][1]).toMatchObject({
			tz: 'Europe/Paris',
			start: { date: '2027-01-02', time: '00:30' },
			rule: { freq: 'monthly', interval: 2 }
		});
	});

	it('keeps the rule of a device as it is and stays on UTC when its time changes', async () => {
		const foreign: CalendarEvent = {
			...firstFriday,
			rule: null,
			ruleForeign: 'FREQ=MONTHLY;BYDAY=FR;BYSETPOS=1'
		};
		const api = fakeApi(foreign);
		const dialog = await open(api);
		expect(value(dialog, 'event-start-time')).toBe('00:30');
		expect(note(dialog)).toBe(m.device_series_utc());
		await type(dialog, 'event-start-time', '00:45');
		await type(dialog, 'event-end-time', '01:45');
		await save(dialog);
		const sent = api.updateEvent.mock.calls[0][1];
		contract('calendar', 'foreign_time', sent);
		expect(sent).toMatchObject({ tz: 'UTC', start: { date: '2027-01-01', time: '23:45' } });
		expect(sent).not.toHaveProperty('rule');
	});

	it('moves a monthly series on the 15th that does not cross midnight to the browser clock', async () => {
		const fifteenth: CalendarEvent = {
			...firstFriday,
			start: { date: '2027-01-15', time: '10:00' },
			end: { date: '2027-01-15', time: '11:00' },
			rule: { ...firstFriday.rule!, monthly: { day: 15, clamp: false } }
		};
		const api = fakeApi(fifteenth);
		const dialog = await open(api);
		expect(value(dialog, 'event-start-time')).toBe('11:00');
		expect(note(dialog)).toBe(m.device_series_utc_edit());
		await type(dialog, 'event-start-time', '12:00');
		await type(dialog, 'event-end-time', '13:00');
		await save(dialog);
		const sent = api.updateEvent.mock.calls[0][1];
		contract('calendar', 'monthly_15_time', sent);
		expect(sent).toMatchObject({
			tz: 'Europe/Paris',
			start: { date: '2027-01-15', time: '12:00' },
			rule: { freq: 'monthly', monthly: { day: 15 } }
		});
	});
});

describe('a series written in UTC seen from a zone on UTC time in winter', () => {
	// In London in January the start reads as the UTC values: only a comparison
	// of every time field, the end and the last day with it, tells that one
	// changed. Each change is sent, back on UTC's clock.
	beforeEach(() => {
		vi.restoreAllMocks();
		const real = Intl.DateTimeFormat.prototype.resolvedOptions;
		vi.spyOn(Intl.DateTimeFormat.prototype, 'resolvedOptions').mockImplementation(function (
			this: Intl.DateTimeFormat
		) {
			return { ...real.call(this), timeZone: 'Europe/London' };
		});
	});

	it('sends a new end time alone', async () => {
		const api = fakeApi(base);
		const dialog = await open(api);
		expect([value(dialog, 'event-start-date'), value(dialog, 'event-start-time')]).toEqual([
			'2027-01-04',
			'23:30'
		]);
		await type(dialog, 'event-end-time', '01:15');
		await save(dialog);
		expect(api.updateEvent.mock.calls[0][1]).toMatchObject({
			tz: 'UTC',
			start: { date: '2027-01-04', time: '23:30' },
			end: { date: '2027-01-05', time: '01:15' },
			rule: base.rule
		});
	});

	it('sends a new last day alone', async () => {
		const api = fakeApi(base);
		const dialog = await open(api);
		await type(dialog, 'event-until', '2027-04-05');
		await save(dialog);
		expect(api.updateEvent.mock.calls[0][1]).toMatchObject({
			tz: 'UTC',
			start: { date: '2027-01-04', time: '23:30' },
			end: { date: '2027-01-05', time: '00:30' },
			rule: { days: ['MO'], until: '2027-04-05' }
		});
	});
});

describe('a series written in UTC seen from a browser on UTC', () => {
	beforeEach(() => {
		vi.restoreAllMocks();
		const real = Intl.DateTimeFormat.prototype.resolvedOptions;
		vi.spyOn(Intl.DateTimeFormat.prototype, 'resolvedOptions').mockImplementation(function (
			this: Intl.DateTimeFormat
		) {
			return { ...real.call(this), timeZone: 'UTC' };
		});
	});

	it('shows its times as they are, says nothing of a move, and stays on UTC', async () => {
		const api = fakeApi(base);
		const dialog = await open(api);
		expect(value(dialog, 'event-start-time')).toBe('23:30');
		expect(dialog.querySelector('[data-slot="event-zone"]')).toBeNull();
		await type(dialog, 'event-start-time', '07:00');
		await type(dialog, 'event-end-time', '08:00');
		await type(dialog, 'event-end-date', '2027-01-04');
		await save(dialog);
		const sent = api.updateEvent.mock.calls[0][1];
		contract('calendar', 'browser_utc_time', sent);
		expect(sent).toMatchObject({
			tz: 'UTC',
			start: { date: '2027-01-04', time: '07:00' },
			rule: { days: ['MO'] }
		});
	});
});
