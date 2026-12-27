/*
 * The in-memory Calendar API (types.ts) for `npm run dev:mock` and the
 * tests: Alex's two calendars ("Perso", the one of before 1.9.0, and
 * "Travail"), "Famille" shared by Sam to read and "Club" shared by Kim to
 * edit, with a few events in each, and the rules of the server the screens
 * rely on (ceiling of 50, the last calendar stays, 404 for what is not
 * visible, 403 for what is not allowed). Events do not repeat here. Fictional
 * data only.
 */
import { ApiError } from '#lib/api/client.ts';
import { createCollectionStore } from '../shared/mock-collections.ts';
import type {
	CalendarApi,
	CalendarEvent,
	CalendarInfo,
	Colour,
	EventInput,
	WallClock
} from './types';

export interface MockOptions {
	/** The clock of the mock; the real time by default. */
	now?: () => Date;
	/** Starts with the calendars but no events. */
	empty?: boolean;
}

const pad = (n: number) => String(n).padStart(2, '0');

export function createMockCalendarApi(options: MockOptions = {}): CalendarApi {
	const now = options.now ?? (() => new Date());
	const store = createCollectionStore(
		{
			notOwner: 'calendar_not_owner',
			last: 'calendar_last',
			tooMany: 'calendar_too_many_calendars'
		},
		[
			{
				id: 'c1',
				name: 'Perso',
				legacy: true,
				colour: 'teal',
				level: 'owner',
				owner: null,
				hidden: false,
				myColour: null,
				ordering: 0,
				shared: 0
			},
			{
				id: 'c2',
				name: 'Travail',
				legacy: false,
				colour: 'blue',
				level: 'owner',
				owner: null,
				hidden: false,
				myColour: null,
				ordering: 1,
				shared: 0
			},
			{
				id: 'c3',
				name: 'Famille',
				legacy: false,
				colour: 'amber',
				level: 'read',
				owner: { id: 2, name: 'sam' },
				hidden: false,
				myColour: null,
				ordering: 2,
				shared: 0
			},
			{
				id: 'c4',
				name: 'Club',
				legacy: false,
				colour: 'green',
				level: 'edit',
				owner: { id: 3, name: 'kim' },
				hidden: false,
				myColour: null,
				ordering: 3,
				shared: 0
			}
		]
	);
	const events: CalendarEvent[] = [];
	/** Occurrences of a series shown apart from it (the summer one of `?mockUtcSeries`). */
	const occurrences: CalendarEvent[] = [];
	let nextId = 500;
	const day = (offset: number) => {
		const d = new Date(now().getTime() + offset * 86400000);
		return `${d.getFullYear()}-${pad(d.getMonth() + 1)}-${pad(d.getDate())}`;
	};
	const moment = (date: string, time: string) => new Date(`${date}T${time}:00Z`).toISOString();
	const levelOf = (calendarId: string) => store.visible(calendarId).level;

	function make(input: EventInput, calendarId: string): CalendarEvent {
		const start: WallClock = input.start ?? { date: day(0), time: '09:00' };
		const end: WallClock = input.end ?? { date: start.date, time: '10:00' };
		return {
			id: String(nextId++),
			occurrence: null,
			title: input.title ?? '',
			place: input.place ?? '',
			description: input.description ?? '',
			colour: input.colour ?? null,
			calendarId,
			level: levelOf(calendarId),
			allDay: input.allDay ?? false,
			start,
			end,
			tz: input.tz ?? 'UTC',
			startAt: moment(start.date, start.time),
			endAt: moment(end.date, end.time),
			repeat: 'none',
			until: null,
			moved: false,
			created: now().toISOString(),
			updated: now().toISOString()
		};
	}
	function find(id: string): CalendarEvent {
		const found = events.find((e) => e.id === id);
		if (!found) throw new ApiError(404, 'not_found', 'Not found');
		store.visible(found.calendarId);
		return { ...found, level: levelOf(found.calendarId) };
	}
	function writable(calendarId: string) {
		const level = levelOf(calendarId);
		if (level === 'read') throw new ApiError(403, 'calendar_read_only', 'Read only');
	}

	if (!options.empty) {
		const seed: [string, string, number, string, string | null][] = [
			['c1', 'Médecin', 1, '10:00', null],
			['c1', 'Anniversaire de Léa', 6, '19:00', 'red'],
			['c2', 'Point hebdo', 0, '09:30', null],
			['c2', 'Revue de projet', 3, '14:00', null],
			['c2', 'Bilan trimestriel', 9, '11:00', null],
			['c3', 'Repas de famille', 2, '12:30', null],
			['c3', 'Vacances de Noël', 12, '08:00', null],
			['c4', 'Entraînement', 4, '18:30', null],
			['c4', 'Tournoi', 8, '09:00', null]
		];
		for (const [calendar, title, offset, time, colour] of seed)
			events.push(
				make(
					{
						title,
						start: { date: day(offset), time },
						end: {
							date: day(offset),
							time: `${pad(Number(time.slice(0, 2)) + 1)}${time.slice(2)}`
						},
						colour: colour as Colour | null
					},
					calendar
				)
			);
		// `?mockUtcSeries` (dev only): a series a device wrote on UTC's clock, Monday at 23:30Z (#135).
		if (
			typeof location !== 'undefined' &&
			new URLSearchParams(location.search).has('mockUtcSeries')
		) {
			const monday = (() => {
				let n = 0;
				while (new Date(`${day(n)}T00:00:00Z`).getUTCDay() !== 1) n++;
				return n;
			})();
			const series = make(
				{
					title: 'Arrosage du jardin',
					tz: 'UTC',
					start: { date: day(monday), time: '23:30' },
					end: { date: day(monday + 1), time: '00:30' }
				},
				'c1'
			);
			series.repeat = 'weekly';
			series.rule = {
				freq: 'weekly',
				interval: 1,
				days: ['MO'],
				monthly: null,
				until: null,
				count: null
			};
			events.push(series);
			// One of its summer occurrences, two hours after UTC in Paris (01:30), not one.
			let summer = monday;
			while (!/-06-(2[2-8])$/.test(day(summer))) summer += 7;
			const at = (n: number, time: string) => ({ date: day(n), time });
			occurrences.push({
				...series,
				occurrence: `${day(summer)}T23:30`,
				start: at(summer, '23:30'),
				end: at(summer + 1, '00:30'),
				startAt: `${day(summer)}T23:30:00.000Z`,
				endAt: `${day(summer + 1)}T00:30:00.000Z`
			});
		}
		store.seedShare('c2', [
			{ kind: 'group', id: 1, level: 'read' },
			{ kind: 'user', id: 3, level: 'edit' }
		]);
	}

	return {
		async occurrences(from, to, calendars) {
			const infos = store.list();
			const wanted = calendars ?? infos.filter((i) => !i.hidden).map((i) => i.id);
			const list = [...events, ...occurrences]
				.filter((e) => wanted.includes(e.calendarId) && e.startAt >= from && e.startAt < to)
				.map((e) => ({ ...e, level: levelOf(e.calendarId) }))
				.sort((a, b) => a.startAt.localeCompare(b.startAt));
			return { occurrences: list, more: false };
		},
		async linkedEvents() {
			return { events: [] };
		},
		async createEvent(input) {
			const calendarId = input.calendarId ?? store.defaultId()!;
			store.visible(calendarId);
			writable(calendarId);
			const made = make(input, calendarId);
			events.push(made);
			return made;
		},
		async getEvent(id, occurrence) {
			return (
				(occurrence &&
					occurrences.find((o) => o.id === id && o.occurrence === occurrence)) ||
				find(id)
			);
		},
		async updateEvent(id, input) {
			const found = find(id);
			writable(found.calendarId);
			const index = events.findIndex((e) => e.id === id);
			const target = input.calendarId ?? found.calendarId;
			if (target !== found.calendarId) {
				store.visible(target);
				writable(target);
			}
			const merged = make({ ...found, ...input, calendarId: target } as EventInput, target);
			events[index] = { ...merged, id, created: found.created };
			return events[index];
		},
		async deleteEvent(id) {
			const found = find(id);
			writable(found.calendarId);
			events.splice(
				events.findIndex((e) => e.id === id),
				1
			);
		},
		async eventLinks() {
			return { links: [] };
		},
		async linkEvent(id) {
			const found = find(id);
			if (found.level !== 'owner')
				throw new ApiError(403, 'calendar_not_owner', 'Not the owner');
		},
		async unlinkEvent(id) {
			const found = find(id);
			if (found.level !== 'owner')
				throw new ApiError(403, 'calendar_not_owner', 'Not the owner');
		},
		async searchEvents(q) {
			const needle = q.toLowerCase();
			return {
				events: events
					.filter((e) => e.title.toLowerCase().includes(needle))
					.map((e) => ({ ...e, level: levelOf(e.calendarId) }))
			};
		},
		async calendars() {
			return { calendars: store.list() as CalendarInfo[] };
		},
		async createCalendar(input) {
			return store.create(input) as CalendarInfo;
		},
		async updateCalendar(id, input) {
			return store.update(id, input) as CalendarInfo;
		},
		async deleteCalendar(id) {
			store.remove(id);
			for (let i = events.length - 1; i >= 0; i--)
				if (events[i].calendarId === id) events.splice(i, 1);
		},
		async setCalendarView(id, input) {
			return store.setView(id, input) as CalendarInfo;
		},
		calendarShares: (id) => store.shares(id),
		setCalendarShares: (id, request) => store.setShares(id, request),
		previewCalendarShares: (id, user, group) => store.preview(id, user, group),
		async exportCalendar(id) {
			const calendar = store.owned(id);
			const lines = events
				.filter((e) => e.calendarId === id)
				.map((e) => `BEGIN:VEVENT\r\nSUMMARY:${e.title}\r\nEND:VEVENT\r\n`);
			return new Blob(
				[
					`BEGIN:VCALENDAR\r\nVERSION:2.0\r\nX-WR-CALNAME:${calendar.name}\r\n${lines.join('')}END:VCALENDAR\r\n`
				],
				{ type: 'text/calendar' }
			);
		}
	};
}

/** One calendar of the caller's own, as the old tests of the screens need it. */
export const STUB_CALENDAR: CalendarInfo = {
	id: 'c1',
	name: 'Perso',
	legacy: true,
	colour: 'teal',
	level: 'owner',
	owner: null,
	hidden: false,
	myColour: null,
	ordering: 0,
	shared: 0
};

/**
 * The 1.9.0 methods of CalendarApi for a test of the screens that is about
 * something else: one calendar, and the others refused if they are called.
 */
export function calendarStubs(): Pick<
	CalendarApi,
	| 'calendars'
	| 'createCalendar'
	| 'updateCalendar'
	| 'deleteCalendar'
	| 'setCalendarView'
	| 'calendarShares'
	| 'setCalendarShares'
	| 'previewCalendarShares'
	| 'exportCalendar'
> {
	const unused = async (): Promise<never> => {
		throw new Error('not stubbed');
	};
	return {
		calendars: async () => ({ calendars: [STUB_CALENDAR] }),
		createCalendar: unused,
		updateCalendar: unused,
		deleteCalendar: unused,
		setCalendarView: unused,
		calendarShares: unused,
		setCalendarShares: unused,
		previewCalendarShares: unused,
		exportCalendar: unused
	};
}
