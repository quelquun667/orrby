import type { Locale } from '#lib/paraglide/runtime.js';

/*
 * The pure part of the time bar: the stops the cursor can take, where they
 * sit on the track, which day each belongs to, and how a date is written.
 * Times are Unix seconds; days are the browser's local days (the server knows
 * no time zone).
 */

export interface Change {
	at: number;
	n: number;
}

/**
 * The stops of the cursor, oldest first: the floor (the oldest state the
 * space can rebuild), then each instant a change was made, without
 * duplicates. The last position, the present, is not in the list: it is
 * `stops.length`.
 */
export function stopsOf(floor: number, changes: readonly Change[], nowS: number): number[] {
	const out = [floor];
	for (const { at } of [...changes].sort((a, b) => a.at - b.at)) {
		if (at > out[out.length - 1] && at < nowS) out.push(at);
	}
	return out;
}

/** The index of the stop at or before `t` (the first one when `t` is before them all). */
export function stopAtOrBefore(stops: readonly number[], t: number): number {
	let low = 0;
	let high = stops.length - 1;
	while (low < high) {
		const mid = (low + high + 1) >> 1;
		if (stops[mid] <= t) low = mid;
		else high = mid - 1;
	}
	return low;
}

/**
 * The cursor position (0 to stops.length, the last being the present) nearest
 * to the instant `t`; the present counts as `nowS`.
 */
export function nearestPosition(stops: readonly number[], nowS: number, t: number): number {
	const all = [...stops, nowS];
	let best = 0;
	for (let i = 1; i < all.length; i++) {
		if (Math.abs(all[i] - t) < Math.abs(all[best] - t)) best = i;
	}
	return best;
}

/** Where a position sits on the track, from 0 (the floor) to 1 (the present). */
export function fractionOf(stops: readonly number[], nowS: number, position: number): number {
	const span = nowS - stops[0];
	if (span <= 0) return position >= stops.length ? 1 : 0;
	const t = position >= stops.length ? nowS : stops[position];
	return Math.min(1, Math.max(0, (t - stops[0]) / span));
}

/** The instant under a point of the track (0 to 1). */
export function instantAt(stops: readonly number[], nowS: number, fraction: number): number {
	return stops[0] + Math.min(1, Math.max(0, fraction)) * (nowS - stops[0]);
}

/** A tick of the track: where, and how many changes it stands for. */
export interface Tick {
	/** 0 to 1. */
	at: number;
	n: number;
}

/** The changes drawn as ticks: near ones share a tick, so 10,000 changes make at most `buckets`. */
export function ticksOf(
	stops: readonly number[],
	changes: readonly Change[],
	nowS: number,
	buckets = 160
): Tick[] {
	const span = nowS - stops[0];
	if (span <= 0) return [];
	const map = new Map<number, number>();
	for (const { at, n } of changes) {
		const bucket = Math.min(
			buckets - 1,
			Math.max(0, Math.floor(((at - stops[0]) / span) * buckets))
		);
		map.set(bucket, (map.get(bucket) ?? 0) + n);
	}
	return [...map]
		.sort((a, b) => a[0] - b[0])
		.map(([bucket, n]) => ({ at: (bucket + 0.5) / buckets, n }));
}

/** The local day of an instant, as "2026-11-12". */
export function dayKey(at: number): string {
	const d = new Date(at * 1000);
	return `${d.getFullYear()}-${String(d.getMonth() + 1).padStart(2, '0')}-${String(d.getDate()).padStart(2, '0')}`;
}

export interface Day {
	key: string;
	/** The first stop of the day, as a position. */
	first: number;
	/** The last stop of the day, as a position. */
	last: number;
	/** How many changes the day holds. */
	n: number;
}

/** The local days that hold at least one change, oldest first, with the positions of their stops. */
export function daysOf(stops: readonly number[], changes: readonly Change[]): Day[] {
	const counts = new Map<number, number>();
	for (const { at, n } of changes) counts.set(at, (counts.get(at) ?? 0) + n);
	const days: Day[] = [];
	for (let i = 1; i < stops.length; i++) {
		const key = dayKey(stops[i]);
		const last = days.at(-1);
		const n = counts.get(stops[i]) ?? 0;
		if (last?.key === key) {
			last.last = i;
			last.n += n;
		} else days.push({ key, first: i, last: i, n });
	}
	return days;
}

/** The position a day-step lands on: the last stop of the previous day, the first of the next; the present past the last day. */
export function stepDay(
	stops: readonly number[],
	changes: readonly Change[],
	position: number,
	direction: -1 | 1
): number {
	const days = daysOf(stops, changes);
	if (direction === 1) {
		const next = days.find((day) => day.first > position);
		return next ? next.first : stops.length;
	}
	const before = days.filter((day) => day.last < position);
	if (before.length > 0) return before[before.length - 1].last;
	return 0;
}

/** The instant a position stands for; null for the present. */
export function instantOf(stops: readonly number[], position: number): number | null {
	return position >= stops.length ? null : stops[position];
}

const formatters = new Map<string, Intl.DateTimeFormat>();
function formatter(locale: Locale, key: string, options: Intl.DateTimeFormatOptions) {
	const id = `${locale}:${key}`;
	let f = formatters.get(id);
	if (!f) formatters.set(id, (f = new Intl.DateTimeFormat(locale, options)));
	return f;
}

/** "12 nov., 14:30", with the year when it is not the current one. */
export function badgeDate(at: number, locale: Locale, nowS: number, seconds = false): string {
	const sameYear = new Date(at * 1000).getFullYear() === new Date(nowS * 1000).getFullYear();
	return formatter(locale, `${sameYear ? 'short' : 'long'}${seconds ? '-s' : ''}`, {
		day: 'numeric',
		month: 'short',
		...(sameYear ? {} : { year: 'numeric' }),
		hour: '2-digit',
		minute: '2-digit',
		...(seconds ? { second: '2-digit' } : {})
	}).format(new Date(at * 1000));
}

/** The instants (seconds) that share their minute with another one of the list. */
export function sharedMinutes(ats: readonly number[]): Set<number> {
	const seen = new Map<number, number>();
	const shared = new Set<number>();
	for (const at of ats) {
		const minute = Math.floor(at / 60);
		const first = seen.get(minute);
		if (first === undefined) seen.set(minute, at);
		else {
			shared.add(first);
			shared.add(at);
		}
	}
	return shared;
}

/** "12 nov." for a day chip and the "since" label. */
export function dayLabel(at: number, locale: Locale): string {
	return formatter(locale, 'day', { day: 'numeric', month: 'short' }).format(new Date(at * 1000));
}

/** "14:30". */
export function timeLabel(at: number, locale: Locale, seconds = false): string {
	return formatter(locale, seconds ? 'time-s' : 'time', {
		hour: '2-digit',
		minute: '2-digit',
		...(seconds ? { second: '2-digit' } : {})
	}).format(new Date(at * 1000));
}
