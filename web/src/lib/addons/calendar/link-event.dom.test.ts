import { flushSync } from 'svelte';
import { afterEach, describe, expect, it, vi } from 'vitest';
import type { Api } from '#lib/api/types.ts';
import type { CalendarFiles } from './files-port.ts';
import { openLinkEventDialog } from './link-event.ts';
import { calendarStubs } from './mock.ts';
import type { CalendarApi, CalendarEvent } from './types';

/* "+ Link" > "Link an event" from the details panel of a file. */

const event = (id: string, title: string, day: string): CalendarEvent => ({
	id,
	occurrence: null,
	title,
	place: '',
	colour: 'teal',
	calendarId: 'c1',
	level: 'owner',
	allDay: false,
	start: { date: day, time: '09:00' },
	end: { date: day, time: '10:00' },
	tz: 'Europe/Paris',
	startAt: `${day}T08:00:00.000Z`,
	endAt: `${day}T09:00:00.000Z`,
	repeat: 'weekly',
	until: null,
	moved: false,
	created: '2026-10-01T00:00:00.000Z',
	updated: '2026-10-01T00:00:00.000Z'
});

function fakeApi() {
	return {
		// A weekly series shows twice in the window: the list shows it once.
		occurrences: vi.fn(async () => ({
			occurrences: [
				event('1', 'Point hebdo', '2026-11-26'),
				event('2', 'Revue', '2026-11-27'),
				event('1', 'Point hebdo', '2026-12-03')
			],
			more: false
		})),
		linkedEvents: vi.fn(async () => ({ events: [event('2', 'Revue', '2026-11-27')] })),
		createEvent: vi.fn(async () => event('9', 'rapport.pdf', '2026-11-20')),
		getEvent: vi.fn(),
		updateEvent: vi.fn(),
		deleteEvent: vi.fn(),
		eventLinks: vi.fn(async () => ({ links: [] })),
		linkEvent: vi.fn(async () => {}),
		unlinkEvent: vi.fn(),
		searchEvents: vi.fn(async () => ({ events: [] })),
		...calendarStubs()
	} satisfies CalendarApi;
}

const files: CalendarFiles = { api: {} as Api, open: async () => {} };

async function settle() {
	for (let i = 0; i < 6; i++) {
		await Promise.resolve();
		flushSync();
		await new Promise((resolve) => setTimeout(resolve, 10));
	}
}

afterEach(() => {
	document.body.innerHTML = '';
});

describe('Link an event', () => {
	it('lists each coming event once, the linked one not pickable, and links the chosen one', async () => {
		const api = fakeApi();
		const done = openLinkEventDialog({ nodeId: 'n1', name: 'rapport.pdf' }, api, files);
		await settle();
		const rows = [...document.querySelectorAll<HTMLButtonElement>('button[data-event]')];
		expect(rows.map((b) => b.dataset.event)).toEqual(['1', '2']);
		expect(rows[1].disabled).toBe(true);
		rows[0].click();
		await settle();
		expect(api.linkEvent).toHaveBeenCalledWith('1', 'n1');
		await done;
		expect(document.querySelector('[role="dialog"][data-state="open"]')).toBeNull();
	});

	it('makes a new event titled after the item and links it', async () => {
		const api = fakeApi();
		const done = openLinkEventDialog({ nodeId: 'n1', name: 'rapport.pdf' }, api, files);
		await settle();
		const create = [...document.querySelectorAll<HTMLButtonElement>('button')].find((b) =>
			b.textContent?.includes('New linked event')
		)!;
		create.click();
		await settle();
		const title = document.querySelector<HTMLInputElement>('#event-title')!;
		expect(title.value).toBe('rapport.pdf');
		title.form!.requestSubmit();
		await settle();
		expect(api.createEvent).toHaveBeenCalledTimes(1);
		expect(api.linkEvent).toHaveBeenCalledWith('9', 'n1');
		await done;
	});

	it('writes a day over whole days as that date, whatever its zone', async () => {
		const api = fakeApi();
		api.occurrences.mockImplementation(async () => ({
			occurrences: [
				{
					...event('3', 'Congé', '2026-11-20'),
					allDay: true,
					tz: 'Pacific/Auckland',
					repeat: 'none' as const,
					startAt: '2026-11-19T11:00:00.000Z',
					endAt: '2026-11-20T11:00:00.000Z',
					end: { date: '2026-11-20', time: '00:00' }
				}
			],
			more: false
		}));
		openLinkEventDialog({ nodeId: 'n1', name: 'rapport.pdf' }, api, files);
		await settle();
		const row = document.querySelector<HTMLButtonElement>('button[data-event="3"]')!;
		expect(row.textContent).toContain('Friday, November 20, 2026');
		// It does not repeat: no hint.
		expect(row.querySelector('svg')).toBeNull();
	});

	it('hints which events repeat', async () => {
		const api = fakeApi();
		openLinkEventDialog({ nodeId: 'n1', name: 'rapport.pdf' }, api, files);
		await settle();
		const row = document.querySelector<HTMLButtonElement>('button[data-event="1"]')!;
		expect(row.querySelector('svg[aria-label="Repeats"]')).not.toBeNull();
	});
});
