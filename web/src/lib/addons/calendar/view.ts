/*
 * Pure helpers of the Calendar screens: the days a view shows, the window it
 * asks the server for, the days an occurrence covers, and the move of a whole
 * series when one of its occurrences is edited for "all".
 *
 * Days are "2026-11-20" strings on the browser's wall clock; the arithmetic on
 * them goes through Date.UTC, so it never meets a change of the clocks.
 */
import type { CalendarEvent, Colour, Repeat, WallClock } from './types';

export type View = 'month' | 'week' | 'list';

/** What the box of an event opens on: a new event on a day, or an event (one occurrence of it). */
export type DialogTarget =
	{ kind: 'new'; day: string } | { kind: 'edit'; id: string; occurrence: string | null };

export const REPEATS: Repeat[] = ['none', 'daily', 'weekly', 'monthly', 'yearly'];

/** The colours of the events, as the server knows them, and how they show. */
export const COLOURS: Record<Colour, string> = {
	teal: '#0e7490',
	blue: '#2563eb',
	green: '#15803d',
	amber: '#b45309',
	red: '#b91c1c',
	violet: '#6d28d9',
	grey: '#52525b'
};

/** How many days ahead the list of what is coming shows. */
export const LIST_DAYS = 60;

export const VIEW_IDS: View[] = ['month', 'week', 'list'];

/** Whether `s` is a real day, "2026-11-23", in the years the server accepts. */
export function isDay(s: string | null): s is string {
	if (s === null || !/^2\d{3}-\d{2}-\d{2}$/.test(s)) return false;
	return addDays(s, 0) === s;
}

/**
 * The view and the day an address names: `?view=week&date=2026-11-23`. What is
 * missing or invalid is the default: `fallback` for the view, `today` for the day.
 */
export function parseLocation(
	search: string,
	today: string,
	fallback: View
): { view: View; anchor: string } {
	const params = new URLSearchParams(search);
	const v = params.get('view');
	const d = params.get('date');
	return {
		view: VIEW_IDS.find((id) => id === v) ?? fallback,
		anchor: isDay(d) ? d : today
	};
}

/** The query string that names a view and a day: "?view=week&date=2026-11-23". */
export function locationSearch(view: View, anchor: string): string {
	return `?view=${view}&date=${anchor}`;
}

/**
 * Whether saving "all" of a repeating event drops the occurrences changed on
 * their own: its start on the wall clock, its all-day or its repeat changes
 * (the rule of the server, `keepsExceptions`). `next.start` is what the person
 * wrote; for an occurrence it differs from the series' start exactly when the
 * series moves.
 */
export function losesExceptions(
	shown: CalendarEvent,
	next: { allDay: boolean; repeat: Repeat; start: WallClock }
): boolean {
	if (shown.repeat === 'none' || (shown.exceptions ?? 0) === 0) return false;
	return (
		next.allDay !== shown.allDay ||
		next.repeat !== shown.repeat ||
		next.start.date !== shown.start.date ||
		next.start.time !== shown.start.time
	);
}

/** The IANA time zone of the browser ("Europe/Paris"), UTC when it gives none. */
export function browserZone(): string {
	try {
		return Intl.DateTimeFormat().resolvedOptions().timeZone || 'UTC';
	} catch {
		return 'UTC';
	}
}

const pad = (n: number) => String(n).padStart(2, '0');

/** "2026-11-20", the local date of `d` in the browser. */
export function localDate(d: Date): string {
	return `${d.getFullYear()}-${pad(d.getMonth() + 1)}-${pad(d.getDate())}`;
}

/** "09:05", the local time of `d` in the browser. */
export function localTime(d: Date): string {
	return `${pad(d.getHours())}:${pad(d.getMinutes())}`;
}

function parts(day: string): [number, number, number] {
	const [y, mo, d] = day.split('-').map(Number);
	return [y, mo, d];
}

/** The day `n` days after `day`. */
export function addDays(day: string, n: number): string {
	const [y, mo, d] = parts(day);
	const t = new Date(Date.UTC(y, mo - 1, d + n));
	return `${t.getUTCFullYear()}-${pad(t.getUTCMonth() + 1)}-${pad(t.getUTCDate())}`;
}

/** The same day `n` months later, kept within the month (31 → 30). */
export function addMonths(day: string, n: number): string {
	const [y, mo, d] = parts(day);
	const first = new Date(Date.UTC(y, mo - 1 + n, 1));
	const last = new Date(
		Date.UTC(first.getUTCFullYear(), first.getUTCMonth() + 1, 0)
	).getUTCDate();
	return `${first.getUTCFullYear()}-${pad(first.getUTCMonth() + 1)}-${pad(Math.min(d, last))}`;
}

/** 0 for Monday to 6 for Sunday: the weeks start on Monday. */
export function weekday(day: string): number {
	const [y, mo, d] = parts(day);
	return (new Date(Date.UTC(y, mo - 1, d)).getUTCDay() + 6) % 7;
}

/** The Monday of the week of `day`. */
export function startOfWeek(day: string): string {
	return addDays(day, -weekday(day));
}

/** The days a view shows around `anchor`: six weeks for a month, seven days, or the days ahead. */
export function daysOf(view: View, anchor: string): string[] {
	let first: string;
	let count: number;
	if (view === 'month') {
		first = startOfWeek(`${anchor.slice(0, 7)}-01`);
		count = 42;
	} else if (view === 'week') {
		first = startOfWeek(anchor);
		count = 7;
	} else {
		first = anchor;
		count = LIST_DAYS;
	}
	return Array.from({ length: count }, (_, i) => addDays(first, i));
}

/** The local midnight that starts `day`, as a Date. */
export function midnight(day: string): Date {
	const [y, mo, d] = parts(day);
	return new Date(y, mo - 1, d);
}

/** The window of a view: from the midnight of its first day to the one after its last, ISO 8601. */
export function windowOf(days: string[]): { from: string; to: string } {
	return {
		from: midnight(days[0]).toISOString(),
		to: midnight(addDays(days[days.length - 1], 1)).toISOString()
	};
}

/** The anchor of the next or previous page of a view. */
export function step(view: View, anchor: string, by: 1 | -1): string {
	// The day is kept (the 31st gives the end of a short month), so a change of view lands in the same month.
	if (view === 'month') return addMonths(anchor, by);
	return addDays(anchor, by * (view === 'week' ? 7 : LIST_DAYS));
}

/**
 * The days an occurrence covers in the browser: its dates over whole days, or
 * the local days from its start to the moment before its end.
 */
export function coveredDays(o: CalendarEvent): string[] {
	let first: string;
	let last: string;
	if (o.allDay) {
		first = o.start.date;
		last = o.end.date;
	} else {
		const start = new Date(o.startAt);
		const end = new Date(Math.max(start.getTime(), Date.parse(o.endAt) - 1));
		first = localDate(start);
		last = localDate(end);
	}
	const out: string[] = [];
	for (let d = first; d <= last && out.length < 400; d = addDays(d, 1)) out.push(d);
	return out;
}

/** The occurrences of each day of `days`, in the order the server sent them. */
export function byDay(list: CalendarEvent[], days: string[]): Map<string, CalendarEvent[]> {
	const out = new Map<string, CalendarEvent[]>(days.map((d) => [d, []]));
	for (const o of list) {
		for (const d of coveredDays(o)) out.get(d)?.push(o);
	}
	return out;
}

function minutes(c: WallClock): number {
	const [y, mo, d] = parts(c.date);
	const [h, mi] = c.time.split(':').map(Number);
	return Date.UTC(y, mo - 1, d, h, mi) / 60000;
}

function clockOf(min: number): WallClock {
	const t = new Date(min * 60000);
	return {
		date: `${t.getUTCFullYear()}-${pad(t.getUTCMonth() + 1)}-${pad(t.getUTCDate())}`,
		time: `${pad(t.getUTCHours())}:${pad(t.getUTCMinutes())}`
	};
}

/**
 * Editing "all" from one occurrence: the series moves by what the person moved
 * that occurrence by, and lasts what they made it last. `seriesStart` is the
 * first occurrence of the series, `from` the occurrence as it was shown,
 * `to` what the person wrote.
 */
export function moveSeries(
	seriesStart: WallClock,
	from: WallClock,
	to: { start: WallClock; end: WallClock }
): { start: WallClock; end: WallClock } {
	const start = minutes(seriesStart) + (minutes(to.start) - minutes(from));
	return { start: clockOf(start), end: clockOf(start + minutes(to.end) - minutes(to.start)) };
}

/** A new event on `day`: 9:00 to 10:00, or the next hour when `day` is today. */
export function defaultTimes(day: string, now: Date): { start: WallClock; end: WallClock } {
	const hour = day === localDate(now) ? Math.min(now.getHours() + 1, 23) : 9;
	return {
		start: { date: day, time: `${pad(hour)}:00` },
		end: { date: hour === 23 ? addDays(day, 1) : day, time: `${pad((hour + 1) % 24)}:00` }
	};
}

/** The UTF-8 size of a text, what the server counts. */
export function textBytes(s: string): number {
	return new TextEncoder().encode(s).length;
}

export const MAX_DESCRIPTION_BYTES = 10000;
