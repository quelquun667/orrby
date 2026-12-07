/*
 * Pure helpers of the Reminders screens: the person's day and time zone,
 * what is overdue, the groups of a list, and the default due date.
 */
import type { Due, Reminder, Repeat } from './types';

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

/** The end of the person's day (the next local midnight), as ISO 8601: `until` of the lists. */
export function endOfDay(now: Date): string {
	const next = new Date(now.getFullYear(), now.getMonth(), now.getDate() + 1);
	return next.toISOString();
}

/** Tomorrow at 9:00 on the browser's clock: the date a new reminder starts with. */
export function defaultDue(now: Date): Due {
	const t = new Date(now.getFullYear(), now.getMonth(), now.getDate() + 1);
	return { date: localDate(t), time: '09:00', tz: browserZone() };
}

/** "2026-11-20", the date of `now` on the clock of `tz`; the browser's date when the zone is unknown. */
export function dateIn(now: Date, tz: string): string {
	try {
		const parts = new Intl.DateTimeFormat('en-CA', {
			timeZone: tz,
			year: 'numeric',
			month: '2-digit',
			day: '2-digit'
		}).formatToParts(now);
		const part = (type: string) => parts.find((p) => p.type === type)?.value ?? '';
		return `${part('year')}-${part('month')}-${part('day')}`;
	} catch {
		return localDate(now);
	}
}

/** Due now or before, and not done; a date without a time once its day is over in its zone. */
export function isOverdue(r: Reminder, now: Date): boolean {
	if (r.done || r.dueAt === null) return false;
	if (r.due && r.due.time === null) return r.due.date < dateIn(now, r.due.tz);
	return Date.parse(r.dueAt) <= now.getTime();
}

export type GroupKey = 'overdue' | 'today' | 'tomorrow' | 'later' | 'nodate' | 'done';

export interface Group {
	key: GroupKey;
	/** For `later`: the local date of its reminders. */
	date?: string;
	items: Reminder[];
}

/** The group of a reminder when the list is grouped by day. */
export function groupOf(r: Reminder, now: Date): { key: GroupKey; date?: string } {
	if (r.done) return { key: 'done' };
	if (r.dueAt === null) return { key: 'nodate' };
	if (isOverdue(r, now)) return { key: 'overdue' };
	const day = r.due && r.due.time === null ? r.due.date : localDate(new Date(r.dueAt));
	if (day === localDate(now)) return { key: 'today' };
	const tomorrow = new Date(now.getFullYear(), now.getMonth(), now.getDate() + 1);
	if (day === localDate(tomorrow)) return { key: 'tomorrow' };
	return { key: 'later', date: day };
}

const ORDER: Record<GroupKey, number> = {
	overdue: 0,
	today: 1,
	tomorrow: 2,
	later: 3,
	nodate: 4,
	done: 5
};

/**
 * The list cut by day: overdue, today, tomorrow, each later date, no date,
 * done. The order inside a group is the order of the list (its sort); groups
 * without a reminder are left out.
 */
export function groupByDay(list: readonly Reminder[], now: Date): Group[] {
	const groups = new Map<string, Group>();
	for (const r of list) {
		const g = groupOf(r, now);
		const id = g.key === 'later' ? `later:${g.date}` : g.key;
		let group = groups.get(id);
		if (!group) {
			group = { key: g.key, ...(g.date ? { date: g.date } : {}), items: [] };
			groups.set(id, group);
		}
		group.items.push(r);
	}
	return [...groups.values()].sort(
		(a, b) => ORDER[a.key] - ORDER[b.key] || (a.date ?? '').localeCompare(b.date ?? '')
	);
}

/** "Thu 20 Nov, 09:00" in the browser's language and time zone. */
export function formatDue(dueAt: string, locale: string): string {
	return new Intl.DateTimeFormat(locale, {
		weekday: 'short',
		day: 'numeric',
		month: 'short',
		hour: '2-digit',
		minute: '2-digit'
	}).format(new Date(dueAt));
}

/** The due date of a reminder as the lists show it: `formatDue`, or "Thu 20 Nov" for a date without a time. */
export function formatWhen(r: Pick<Reminder, 'due' | 'dueAt'>, locale: string): string {
	if (r.due && r.due.time === null) {
		const [y, m, d] = r.due.date.split('-').map(Number);
		return new Intl.DateTimeFormat(locale, {
			weekday: 'short',
			day: 'numeric',
			month: 'short'
		}).format(new Date(y, m - 1, d));
	}
	return r.dueAt ? formatDue(r.dueAt, locale) : '';
}

/** "Thursday 20 November" for the heading of a later date. */
export function formatDay(date: string, locale: string): string {
	const [y, m, d] = date.split('-').map(Number);
	return new Intl.DateTimeFormat(locale, {
		weekday: 'long',
		day: 'numeric',
		month: 'long'
	}).format(new Date(y, m - 1, d));
}

export const REPEATS: readonly Repeat[] = ['none', 'daily', 'weekly', 'monthly', 'yearly'];

/** The text of a reminder without accents or case, for the filter of the list. */
export function fold(text: string): string {
	return text.normalize('NFD').replace(/\p{M}/gu, '').toLowerCase();
}

/** The largest note the server takes, in bytes of UTF-8 (`MaxNote` in the Go component). */
export const MAX_NOTE_BYTES = 10000;

/** The size of a note as the server counts it: bytes of UTF-8, not characters. */
export function noteBytes(note: string): number {
	return new TextEncoder().encode(note).length;
}
