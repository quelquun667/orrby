import { flushSync, mount, unmount } from 'svelte';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import type { Api } from '#lib/api/types.ts';
import { session } from '#lib/auth/session.svelte.ts';
import * as m from '#lib/paraglide/messages.js';
import { hexOf } from '../shared/collections.ts';
import CalendarScreen from './CalendarScreen.svelte';
import CalendarsColumn from './CalendarsColumn.svelte';
import { calendarStubs } from './mock.ts';
import type { CalendarApi, CalendarEvent, CalendarInfo } from './types';

vi.mock('svelte-sonner', () => ({
	toast: Object.assign(vi.fn(), { error: vi.fn(), success: vi.fn() })
}));
const nav = vi.hoisted(() => ({
	page: { url: new URL('http://localhost/a/calendar'), state: {} }
}));
vi.mock('$app/state', () => ({ page: nav.page }));
vi.mock('$app/navigation', () => ({
	goto: vi.fn(),
	beforeNavigate: vi.fn(),
	afterNavigate: vi.fn(),
	invalidateAll: vi.fn(),
	pushState: vi.fn(),
	replaceState: vi.fn()
}));

/*
 * The column of calendars: "My calendars" and "Shared with me" (the owner under
 * each), the box that shows or hides one at once, the menu of a calendar of
 * one's own and of a shared one, the confirmation before deleting, and the
 * colour an event takes from its calendar.
 */

const cal = (over: Partial<CalendarInfo>): CalendarInfo => ({
	id: 'c1',
	name: 'Perso',
	legacy: true,
	colour: 'teal',
	level: 'owner',
	owner: null,
	hidden: false,
	myColour: null,
	ordering: 0,
	shared: 0,
	...over
});
const CALENDARS: CalendarInfo[] = [
	cal({}),
	cal({ id: 'c2', name: 'Travail', legacy: false, colour: 'blue', ordering: 1, shared: 2 }),
	cal({
		id: 'c3',
		name: 'Famille',
		legacy: false,
		colour: 'amber',
		level: 'read',
		owner: { id: 2, name: 'sam' },
		ordering: 2
	}),
	cal({
		id: 'c4',
		name: 'Club',
		legacy: false,
		colour: 'green',
		level: 'edit',
		owner: { id: 3, name: 'kim' },
		ordering: 3
	})
];

function fakeApi(calendars = CALENDARS, events: CalendarEvent[] = []) {
	return {
		occurrences: vi.fn(async () => ({ occurrences: events, more: false })),
		linkedEvents: vi.fn(),
		createEvent: vi.fn(),
		getEvent: vi.fn(),
		updateEvent: vi.fn(),
		deleteEvent: vi.fn(async () => {}),
		eventLinks: vi.fn(async () => ({ links: [] })),
		linkEvent: vi.fn(),
		unlinkEvent: vi.fn(),
		searchEvents: vi.fn(async () => ({ events: [] })),
		...calendarStubs(),
		calendars: vi.fn(async () => ({ calendars })),
		setCalendarView: vi.fn(async () => cal({})),
		updateCalendar: vi.fn(async () => cal({})),
		deleteCalendar: vi.fn(async () => {})
	} satisfies CalendarApi;
}

let mounted: object[] = [];
beforeEach(() => {
	session.canExport = false;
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

async function column(api = fakeApi()) {
	const onreload = vi.fn();
	mounted.push(
		mount(CalendarsColumn, {
			target: document.body,
			props: { items: CALENDARS, api, onreload }
		})
	);
	await settle();
	return { api, onreload };
}

const row = (id: string) => document.querySelector<HTMLElement>(`[data-collection="${id}"]`)!;

async function openMenu(id: string) {
	const trigger = row(id).querySelector<HTMLElement>('button[aria-haspopup="menu"]')!;
	trigger.dispatchEvent(
		new MouseEvent('pointerdown', { bubbles: true, cancelable: true, button: 0 })
	);
	await settle();
	return [...document.querySelectorAll<HTMLElement>('[role="menuitem"], [role="menuitemradio"]')];
}
const labels = (items: HTMLElement[]) => items.map((i) => i.textContent?.trim());

describe('the column of calendars', () => {
	it('has two groups, and says who shares each calendar of the second', async () => {
		await column();
		const mine = document.querySelector('[aria-labelledby="collections-mine-calendar"]')!;
		const shared = document.querySelector('[aria-labelledby="collections-shared-calendar"]')!;
		expect(mine.textContent).toContain(m.calendars_mine());
		expect(mine.querySelectorAll('[data-collection]')).toHaveLength(2);
		expect(shared.textContent).toContain(m.calendars_shared());
		expect(row('c3').textContent).toContain('Famille');
		expect(row('c3').textContent).toContain('sam');
		expect(row('c4').textContent).toContain('kim');
		expect(mine.textContent).not.toContain('Famille');
	});

	it('has the menu of the owner for one of its own, and a shorter one for a shared calendar', async () => {
		session.canExport = true;
		await column();
		const own = labels(await openMenu('c2'));
		expect(own).toEqual(
			expect.arrayContaining([
				m.calendars_menu_rename(),
				m.calendars_menu_share(),
				m.calendars_menu_export(),
				m.calendars_menu_delete()
			])
		);
		expect(own.filter((l) => l === m.calendar_colour_blue())).toHaveLength(1);
		document.body.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true }));
		await settle();
		const theirs = labels(await openMenu('c3'));
		expect(theirs).toContain(m.calendars_menu_hide());
		for (const gone of [
			m.calendars_menu_rename(),
			m.calendars_menu_share(),
			m.calendars_menu_export(),
			m.calendars_menu_delete()
		])
			expect(theirs).not.toContain(gone);
	});

	it('hides the export when the server turned it off', async () => {
		session.canExport = false;
		await column();
		expect(labels(await openMenu('c2'))).not.toContain(m.calendars_menu_export());
	});

	it('hides a calendar at once with its box: PUT /view, no Save', async () => {
		const { api, onreload } = await column();
		const box = row('c3').querySelector<HTMLInputElement>('input[type="checkbox"]')!;
		expect(box.checked).toBe(true);
		box.click();
		await settle();
		expect(api.setCalendarView).toHaveBeenCalledWith('c3', { hidden: true });
		expect(onreload).toHaveBeenCalled();
	});

	it('asks before deleting, and says so when others share it', async () => {
		const { api } = await column();
		for (const item of await openMenu('c2')) {
			if (item.textContent?.trim() === m.calendars_menu_delete()) item.click();
		}
		await settle();
		const text = document.querySelector('[role="dialog"]')!.textContent!;
		expect(text).toContain(m.calendars_delete_shared({ name: 'Travail', count: 2 }));
		expect(api.deleteCalendar).not.toHaveBeenCalled();
	});

	it('says only what is lost when it is not shared', async () => {
		await column();
		for (const item of await openMenu('c1')) {
			if (item.textContent?.trim() === m.calendars_menu_delete()) item.click();
		}
		await settle();
		expect(document.querySelector('[role="dialog"]')!.textContent).toContain(
			m.calendars_delete_plain()
		);
	});
});

describe('the events of the calendars shown', () => {
	const event = (over: Partial<CalendarEvent>): CalendarEvent => ({
		id: '1',
		occurrence: null,
		title: 'Point',
		place: '',
		colour: null,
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
	const files = { api: {} as Api, open: async () => {} };

	async function screen(api: CalendarApi) {
		nav.page.url = new URL('http://localhost/a/calendar?view=week&date=2026-11-23');
		mounted.push(
			mount(CalendarScreen, {
				target: document.body,
				props: { rest: '', api, files, now: () => new Date(2026, 10, 20, 10, 0) }
			})
		);
		await settle();
	}
	// The browser writes a colour as rgb(): compare in that form.
	const rgb = (hex: string) =>
		`rgb(${[1, 3, 5].map((i) => parseInt(hex.slice(i, i + 2), 16)).join(', ')})`;
	const chip = (title: string) =>
		[...document.querySelectorAll<HTMLElement>('[data-day] button')].find((b) =>
			b.textContent?.includes(title)
		)!;

	it('takes the colour of its calendar for me, and keeps its own colour when it has one (colour)', async () => {
		const calendars = [
			cal({ id: 'c1', colour: 'teal', myColour: 'red' }),
			cal({ id: 'c2', name: 'Travail', colour: 'blue', legacy: false })
		];
		const api = fakeApi(calendars, [
			event({ id: '1', title: 'Sans couleur', calendarId: 'c1' }),
			event({ id: '2', title: 'Au bleu', calendarId: 'c2' }),
			event({ id: '3', title: 'Verte', calendarId: 'c1', colour: 'green' })
		]);
		await screen(api);
		expect(chip('Sans couleur').getAttribute('style')).toContain(rgb(hexOf('red')));
		expect(chip('Au bleu').getAttribute('style')).toContain(rgb(hexOf('blue')));
		expect(chip('Verte').getAttribute('style')).toContain(rgb(hexOf('green')));
	});

	it('asks for the calendars shown only, and for none when all are hidden', async () => {
		const some = fakeApi([cal({}), cal({ id: 'c2', name: 'Travail', hidden: true })]);
		await screen(some);
		expect((some.occurrences.mock.calls.at(-1) as unknown[])[2]).toEqual(['c1']);
		document.body.innerHTML = '';
		const none = fakeApi([cal({ hidden: true })]);
		await screen(none);
		expect(none.occurrences).not.toHaveBeenCalled();
	});
});
