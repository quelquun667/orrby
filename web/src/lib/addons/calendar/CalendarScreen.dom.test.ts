import { flushSync, mount, unmount } from 'svelte';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import type { Api } from '#lib/api/types.ts';
import { session } from '#lib/auth/session.svelte.ts';
import CalendarScreen from './CalendarScreen.svelte';
import { calendarStubs } from './mock.ts';
import type { CalendarApi, CalendarEvent } from './types';

/*
 * The screen of the Calendar: the view and the day are in the address, a
 * change of view keeps the day, the days name themselves to a screen reader,
 * an event over midnight says it continues, and a phone's month shows dots.
 */

const nav = vi.hoisted(() => ({
	page: { url: new URL('http://localhost/a/calendar'), state: {} },
	pushState: vi.fn(),
	replaceState: vi.fn()
}));
vi.mock('$app/state', () => ({ page: nav.page }));
vi.mock('$app/navigation', () => ({
	goto: vi.fn(),
	beforeNavigate: vi.fn(),
	afterNavigate: vi.fn(),
	invalidateAll: vi.fn(),
	pushState: nav.pushState,
	replaceState: nav.replaceState
}));

const NOW = new Date(2026, 10, 20, 10, 0);
const now = () => NOW;

const event = (over: Partial<CalendarEvent>): CalendarEvent => ({
	id: '1',
	occurrence: null,
	title: 'Point',
	place: '',
	colour: 'teal',
	calendarId: 'c1',
	level: 'owner',
	allDay: false,
	start: { date: '2026-11-24', time: '09:00' },
	end: { date: '2026-11-24', time: '10:00' },
	tz: 'Europe/Paris',
	startAt: new Date(2026, 10, 24, 9).toISOString(),
	endAt: new Date(2026, 10, 24, 10).toISOString(),
	repeat: 'none',
	until: null,
	moved: false,
	created: '',
	updated: '',
	...over
});

function fakeApi(list: CalendarEvent[] = []) {
	return {
		occurrences: vi.fn(async () => ({ occurrences: list, more: false })),
		linkedEvents: vi.fn(),
		createEvent: vi.fn(),
		getEvent: vi.fn(),
		updateEvent: vi.fn(),
		deleteEvent: vi.fn(),
		eventLinks: vi.fn(async () => ({ links: [] })),
		linkEvent: vi.fn(),
		unlinkEvent: vi.fn(),
		searchEvents: vi.fn(async () => ({ events: [] })),
		...calendarStubs()
	} satisfies CalendarApi;
}

const files = { api: {} as Api, open: async () => {} };
let mounted: object[] = [];

beforeEach(() => {
	nav.page.url = new URL('http://localhost/a/calendar');
	nav.pushState.mockClear();
	nav.replaceState.mockClear();
});
afterEach(() => {
	for (const c of mounted) void unmount(c);
	mounted = [];
	document.body.innerHTML = '';
});

async function settle() {
	for (let i = 0; i < 6; i++) {
		await Promise.resolve();
		flushSync();
		await new Promise((resolve) => setTimeout(resolve, 10));
	}
}

async function show(search: string, api = fakeApi()) {
	nav.page.url = new URL(`http://localhost/a/calendar${search}`);
	mounted.push(
		mount(CalendarScreen, { target: document.body, props: { rest: '', api, files, now } })
	);
	await settle();
	return api;
}

const days = () =>
	[...document.querySelectorAll<HTMLElement>('[data-day]')].map((d) => d.dataset.day);
const viewButton = (id: string) =>
	document.querySelector<HTMLButtonElement>(`[data-view="${id}"]`)!;
const byLabel = (label: string) =>
	[...document.querySelectorAll<HTMLButtonElement>('button')].find(
		(b) => b.getAttribute('aria-label') === label
	)!;
const searchOf = (call: unknown[]) => (call[0] as URL).search;

describe('the view and the day in the address', () => {
	it('opens the week an address names', async () => {
		const api = await show('?view=week&date=2026-11-23');
		expect(document.querySelector('[data-slot="calendar-week"]')).not.toBeNull();
		expect(days()).toEqual([
			'2026-11-23',
			'2026-11-24',
			'2026-11-25',
			'2026-11-26',
			'2026-11-27',
			'2026-11-28',
			'2026-11-29'
		]);
		expect(api.occurrences).toHaveBeenCalledTimes(1);
		// Opening writes nothing in the history.
		expect(nav.pushState).not.toHaveBeenCalled();
		expect(nav.replaceState).not.toHaveBeenCalled();
	});

	it('opens the default view, with no error, for an invalid address', async () => {
		await show('?view=decade&date=2026-02-30');
		expect(document.querySelector('[data-slot="calendar-month"]')).not.toBeNull();
		expect(days()).toContain('2026-11-20');
		expect(document.querySelector('[role="alert"]')).toBeNull();
	});

	it('replaces the entry with the arrows and Today, and adds one with a change of view', async () => {
		await show('?view=week&date=2026-11-23');
		byLabel('Next').click();
		await settle();
		expect(nav.replaceState).toHaveBeenCalledTimes(1);
		expect(searchOf(nav.replaceState.mock.calls[0])).toBe('?view=week&date=2026-11-30');
		byLabel('Previous').click();
		byLabel('Previous').click();
		await settle();
		expect(searchOf(nav.replaceState.mock.calls.at(-1)!)).toBe('?view=week&date=2026-11-16');
		[...document.querySelectorAll<HTMLButtonElement>('header button')]
			.find((b) => b.textContent?.trim() === 'Today')!
			.click();
		await settle();
		expect(searchOf(nav.replaceState.mock.calls.at(-1)!)).toBe('?view=week&date=2026-11-20');
		expect(nav.pushState).not.toHaveBeenCalled();
		viewButton('month').click();
		await settle();
		expect(nav.pushState).toHaveBeenCalledTimes(1);
		expect(searchOf(nav.pushState.mock.calls[0])).toBe('?view=month&date=2026-11-20');
		// The same view again adds nothing.
		viewButton('month').click();
		await settle();
		expect(nav.pushState).toHaveBeenCalledTimes(1);
	});
});

describe('a change of view keeps the day shown', () => {
	it('shows a week of December after December in month, and not today', async () => {
		await show('?view=month&date=2026-12-10');
		viewButton('week').click();
		await settle();
		expect(days()[0]).toBe('2026-12-07');
		expect(searchOf(nav.pushState.mock.calls.at(-1)!)).toBe('?view=week&date=2026-12-10');
	});

	it('does not put today back when it goes to the list', async () => {
		const api = await show('?view=month&date=2026-12-10');
		viewButton('list').click();
		await settle();
		expect(searchOf(nav.pushState.mock.calls.at(-1)!)).toBe('?view=list&date=2026-12-10');
		const [from] = api.occurrences.mock.calls.at(-1) as unknown as [string];
		expect(from).toBe(new Date(2026, 11, 10).toISOString());
	});

	it('lands in December when the month is paged, then the week is in December', async () => {
		await show('?view=month&date=2026-11-15');
		byLabel('Next').click();
		await settle();
		viewButton('week').click();
		await settle();
		expect(days().every((d) => d!.startsWith('2026-12'))).toBe(true);
	});
});

describe('the days for a screen reader', () => {
	it('names each day with its full date and marks today', async () => {
		await show('?view=week&date=2026-11-23');
		const groups = [...document.querySelectorAll<HTMLElement>('[data-day]')];
		expect(groups.every((g) => g.getAttribute('role') === 'group')).toBe(true);
		expect(groups[1].getAttribute('aria-label')).toBe('Tuesday, November 24, 2026');
		expect(document.querySelectorAll('[aria-current="date"]')).toHaveLength(0);
		await unmount(mounted.pop()!);
		document.body.innerHTML = '';
		await show('?view=week&date=2026-11-16');
		const current = document.querySelectorAll('[aria-current="date"]');
		expect(current).toHaveLength(1);
		expect((current[0] as HTMLElement).dataset.day).toBe('2026-11-20');
	});

	it('puts the date in the name of an event', async () => {
		await show('?view=week&date=2026-11-23', fakeApi([event({})]));
		const chip = document.querySelector<HTMLButtonElement>(
			'[data-day="2026-11-24"] button[aria-label^="Point"]'
		)!;
		expect(chip.getAttribute('aria-label')).toBe(
			'Point, Tuesday, November 24, 2026, 09:00 – 10:00'
		);
	});
});

describe('an event over midnight', () => {
	const over = event({
		title: 'Veille',
		start: { date: '2026-11-24', time: '23:00' },
		end: { date: '2026-11-25', time: '01:00' },
		startAt: new Date(2026, 10, 24, 23).toISOString(),
		endAt: new Date(2026, 10, 25, 1).toISOString()
	});

	it('shows its start on the first day and that it continues on the next', async () => {
		await show('?view=week&date=2026-11-23', fakeApi([over]));
		const first = document.querySelector(
			'[data-day="2026-11-24"] button[aria-label^="Veille"]'
		)!;
		const next = document.querySelector(
			'[data-day="2026-11-25"] button[aria-label^="Veille"]'
		)!;
		expect(first.textContent).toContain('23:00');
		expect(next.textContent).toContain('continued');
		expect(next.textContent).not.toContain('23:00');
		expect(next.getAttribute('aria-label')).toContain('Wednesday, November 25, 2026');
	});

	it('says it in the list too', async () => {
		await show('?view=list&date=2026-11-23', fakeApi([over]));
		const rows = [...document.querySelectorAll('[data-slot="calendar-list"] li')];
		expect(rows).toHaveLength(2);
		expect(rows[0].textContent).toContain('23:00 – 01:00');
		expect(rows[1].textContent).toContain('continued');
	});
});

describe('the month on a phone', () => {
	it('has a button per day that opens its week, and dots for its events', async () => {
		await show(
			'?view=month&date=2026-11-20',
			fakeApi([event({ id: '1' }), event({ id: '2', colour: 'red' })])
		);
		const cell = document.querySelector<HTMLElement>('[data-day="2026-11-24"]')!;
		expect(cell.querySelectorAll('[data-slot="day-dots"] span')).toHaveLength(2);
		const open = cell.querySelector<HTMLButtonElement>('[data-slot="day-open"]')!;
		expect(open.getAttribute('aria-label')).toBe('Tuesday, November 24, 2026, 2 events');
		// Fewer than 4 rows of 55 px: the six weeks stay on a phone's screen.
		expect(document.querySelector('[data-slot="calendar-month"]')!.className).toContain(
			'max-md:grid-rows-[auto_repeat(6,minmax(3.25rem,1fr))]'
		);
		open.click();
		await settle();
		expect(searchOf(nav.pushState.mock.calls.at(-1)!)).toBe('?view=week&date=2026-11-24');
		expect(days()[0]).toBe('2026-11-23');
	});

	it('counts what the dots do not show', async () => {
		const many = Array.from({ length: 6 }, (_, i) => event({ id: String(i + 1) }));
		await show('?view=month&date=2026-11-20', fakeApi(many));
		const dots = document.querySelector('[data-day="2026-11-24"] [data-slot="day-dots"]')!;
		expect(dots.querySelectorAll('.rounded-full')).toHaveLength(4);
		expect(dots.textContent).toContain('+2');
	});
});

describe('the Export button of the screen', () => {
	afterEach(() => {
		session.canExport = false;
	});

	it('links to the calendar export', async () => {
		session.canExport = true;
		await show('');
		const link = document.querySelector<HTMLAnchorElement>('a[data-export]');
		expect(link?.getAttribute('href')).toBe('/api/v1/addons/calendar/export');
	});
});
