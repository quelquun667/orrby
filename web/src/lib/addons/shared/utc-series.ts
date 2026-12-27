/*
 * A repeating series a device wrote on UTC's clock (#135) is shown on the
 * browser's clock: its fields hold the local date and time of the same
 * moments, and its repeat the local days. The offset is the browser zone's at
 * the series' first moment, the one the series would keep if it moved to the
 * local clock. Nothing here touches what is sent: the dialogs send the
 * original UTC values back when no time field changed (see `sameView`).
 */
import { WEEKDAYS, type MonthlyRule, type RepeatRule, type Weekday } from './repeat.ts';

/** A date and a time, "2026-11-20" and "09:00". */
export interface Wall {
	date: string;
	time: string;
}

const MINUTE = 60_000;
const DAY = 86_400_000;

function ms(w: Wall): number {
	return Date.parse(`${w.date}T${w.time}:00Z`);
}

function wallOf(at: number): Wall {
	const iso = new Date(at).toISOString();
	return { date: iso.slice(0, 10), time: iso.slice(11, 16) };
}

/** The wall clock `minutes` later. */
export function shiftWall(w: Wall, minutes: number): Wall {
	return wallOf(ms(w) + minutes * MINUTE);
}

/** The day `days` later. */
export function shiftDay(date: string, days: number): string {
	return wallOf(Date.parse(`${date}T00:00:00Z`) + days * DAY).date;
}

/** The offset of `zone` at a moment, in minutes east of UTC; 0 for a zone the browser does not know. */
export function zoneOffset(zone: string, at: Date): number {
	try {
		const parts = new Intl.DateTimeFormat('en-US', {
			timeZone: zone,
			hourCycle: 'h23',
			year: 'numeric',
			month: '2-digit',
			day: '2-digit',
			hour: '2-digit',
			minute: '2-digit',
			second: '2-digit'
		}).formatToParts(at);
		const n = (type: string) => Number(parts.find((p) => p.type === type)?.value);
		const local = Date.UTC(
			n('year'),
			n('month') - 1,
			n('day'),
			n('hour'),
			n('minute'),
			n('second')
		);
		return Math.round((local - Math.floor(at.getTime() / 1000) * 1000) / MINUTE);
	} catch {
		return 0;
	}
}

/** Whether an item is a repeating series written on UTC's clock, with hours to move (not a whole-day one). */
export function isUTCSeries(
	zone: string | null | undefined,
	repeats: boolean,
	hasTime = true
): boolean {
	return zone === 'UTC' && repeats && hasTime;
}

/**
 * Whether a zone is UTC itself (a browser set to UTC): a series on UTC's
 * clock reads the same there, and does not move to another zone.
 */
export function isUTCZone(zone: string): boolean {
	return /^(Etc\/)?(UTC|UCT|GMT|GMT[+-]?0|Zulu|Universal|Greenwich)$/.test(zone);
}

/** The offset the series is shown with: the browser's at the series' first moment (UTC wall clock). */
export function viewOffset(browser: string, first: Wall): number {
	return zoneOffset(browser, new Date(ms(first)));
}

/** Days from `a` to `b` (civil days). */
function daysBetween(a: string, b: string): number {
	return Math.round((Date.parse(`${b}T00:00:00Z`) - Date.parse(`${a}T00:00:00Z`)) / DAY);
}

const weekdayShift = (d: Weekday, by: number): Weekday =>
	WEEKDAYS[(((WEEKDAYS.indexOf(d) + by) % 7) + 7) % 7];

/** The last day of a repeat, as the last occurrence reads on the browser's clock. */
export function localUntil(until: string | null, first: Wall, off: number): string | null {
	if (until === null) return null;
	return shiftWall({ date: until, time: first.time }, off).date;
}

function localMonthly(rule: MonthlyRule | null, by: number): MonthlyRule | null {
	if (rule === null || by === 0) return rule;
	if ('weekday' in rule) return { ...rule, weekday: weekdayShift(rule.weekday, by) };
	if (rule.day === -1) return rule;
	const day = rule.day + by;
	return { day: day < 1 ? -1 : day > 31 ? 1 : day, clamp: false };
}

/**
 * The rule as it reads on the browser's clock: the days of a weekly repeat
 * and the day of a monthly one move with the date of the first moment, and
 * the last day with the last occurrence.
 */
export function localRule(rule: RepeatRule, first: Wall, off: number): RepeatRule {
	const by = daysBetween(first.date, shiftWall(first, off).date);
	return {
		...rule,
		days: rule.days.map((d) => weekdayShift(d, by)),
		monthly: localMonthly(rule.monthly, by),
		until: localUntil(rule.until, first, off)
	};
}

/**
 * Whether the days of a series on UTC's clock read exactly on the browser's
 * clock: always when its first moment falls on the same day there; else only
 * a daily repeat, or a weekly one by days. A monthly or yearly one does not
 * (the first Friday at 23:30Z is not a rank of Saturday, and the 31st has no
 * day after it), nor a rule only the device understands: such a series stays
 * on UTC's clock when its time, date or end changes, and moves to the
 * browser's only when its repeat is made again in the form (#135).
 */
export function convertible(
	freq: string | null,
	foreign: boolean,
	first: Wall,
	off: number
): boolean {
	if (shiftWall(first, off).date === first.date) return true;
	return !foreign && (freq === 'daily' || freq === 'weekly');
}

/** Days from the UTC date of a wall clock of the browser to its own date. */
export function dayShift(local: Wall, off: number): number {
	return daysBetween(shiftWall(local, -off).date, local.date);
}

/** How a repeat comes back (how often, which days), not how it ends. */
export function repeatShape(r: RepeatRule | null | undefined): string {
	return r ? JSON.stringify([r.freq, r.interval, r.days, r.monthly]) : 'none';
}

/**
 * A rule of a series that stays on UTC's clock, as the form left it: its own
 * days, and its end as the form set it, the last day back on UTC's clock
 * (that of the occurrence at `time` on the browser's clock that day).
 */
export function utcRuleBack(
	stored: RepeatRule,
	shownUntil: string | null,
	edited: RepeatRule,
	time: string,
	off: number
): RepeatRule {
	const until =
		edited.until === shownUntil
			? stored.until
			: edited.until === null
				? null
				: shiftWall({ date: edited.until, time }, -off).date;
	return { ...stored, until, count: edited.count };
}

/**
 * What the fields hold, to tell whether a person changed a time (the date, the
 * hour, the end, the whole-day box, the repeat or its last day). Compared as
 * they were shown, never as the UTC values behind them.
 */
export function viewKey(parts: {
	allDay?: boolean;
	start: string;
	end?: string;
	rule: RepeatRule | null;
}): string {
	return JSON.stringify([parts.allDay ?? false, parts.start, parts.end ?? '', parts.rule]);
}
