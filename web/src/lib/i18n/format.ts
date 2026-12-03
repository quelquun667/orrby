import { time_just_now } from '#lib/paraglide/messages.js';
import type { Locale } from '#lib/paraglide/runtime.js';

/**
 * Locale-aware formatting of sizes and dates. Every function takes the
 * locale explicitly, so it is pure and testable; components pass getLocale().
 */

const NBSP = '\u00a0';

/*
 * Building an Intl formatter costs far more than using one (a list of 100
 * rows built about 400 of them, a third of the time it took to draw it,
 * #174): each one is built once per locale and set of options, then kept.
 */
const formatters = new Map<
	string,
	Intl.NumberFormat | Intl.DateTimeFormat | Intl.RelativeTimeFormat
>();

function cached<T extends Intl.NumberFormat | Intl.DateTimeFormat | Intl.RelativeTimeFormat>(
	key: string,
	make: () => T
): T {
	let formatter = formatters.get(key) as T | undefined;
	if (!formatter) {
		formatter = make();
		formatters.set(key, formatter);
	}
	return formatter;
}

// Powers of 1024, as Windows and most file managers count.
const SIZE_UNITS: Record<Locale, readonly string[]> = {
	en: ['B', 'KB', 'MB', 'GB', 'TB', 'PB'],
	fr: ['o', 'Ko', 'Mo', 'Go', 'To', 'Po']
};

/** "2.4 MB", "2,4 Mo". One decimal under 100, none above, none for bytes. */
export function formatBytes(bytes: number, locale: Locale): string {
	if (!Number.isFinite(bytes) || bytes < 0) {
		throw new RangeError(`not a size: ${bytes}`);
	}
	const units = SIZE_UNITS[locale];
	let value = bytes;
	let unit = 0;
	while (value >= 1024 && unit < units.length - 1) {
		value /= 1024;
		unit++;
	}
	let digits = unit === 0 || value >= 100 ? 0 : 1;
	// 1023.96 KB rounds to 1024: show it as 1 MB instead.
	if (round(value, digits) >= 1024 && unit < units.length - 1) {
		value /= 1024;
		unit++;
		digits = 1;
	}
	const text = cached(
		`n:${locale}:${digits}`,
		() => new Intl.NumberFormat(locale, { maximumFractionDigits: digits })
	).format(value);
	return `${text}${NBSP}${units[unit]}`;
}

/**
 * A percentage without its sign, in the language: "79,3" in French, "79.3" in
 * English. One decimal at most ("79" for 79.04), "< 0,1" under a tenth. The
 * messages put the "%" after it (#298).
 */
export function formatPercent(percent: number, locale: Locale): string {
	if (!Number.isFinite(percent) || percent < 0) {
		throw new RangeError(`not a percentage: ${percent}`);
	}
	const number = cached(
		`p:${locale}`,
		() => new Intl.NumberFormat(locale, { maximumFractionDigits: 1 })
	);
	return percent > 0 && percent < 0.1 ? `< ${number.format(0.1)}` : number.format(percent);
}

function round(value: number, digits: number): number {
	const factor = 10 ** digits;
	return Math.round(value * factor) / factor;
}

const MINUTE = 60_000;
const HOUR = 60 * MINUTE;

/**
 * "just now", "5 min. ago", "2 hr. ago", "yesterday", "3 days ago", then an
 * absolute date: "12 nov.", or "12 nov. 2025" for another year.
 */
export function formatRelativeTime(date: Date, now: Date, locale: Locale): string {
	const elapsed = now.getTime() - date.getTime();
	if (elapsed < MINUTE) {
		// Also a date slightly in the future: clocks are never quite in sync.
		if (elapsed > -MINUTE) return time_just_now({}, { locale });
		return formatShortDate(date, now, locale);
	}
	// Short for minutes and hours ("il y a 5 min"), long for days ("il y a 3 jours").
	const short = cached(
		`rs:${locale}`,
		() => new Intl.RelativeTimeFormat(locale, { numeric: 'auto', style: 'short' })
	);
	if (elapsed < HOUR) return short.format(-Math.floor(elapsed / MINUTE), 'minute');
	const days = calendarDaysBetween(date, now);
	if (days === 0) return short.format(-Math.floor(elapsed / HOUR), 'hour');
	const long = cached(
		`rl:${locale}`,
		() => new Intl.RelativeTimeFormat(locale, { numeric: 'auto' })
	);
	if (days < 7) return long.format(-days, 'day');
	return formatShortDate(date, now, locale);
}

/** The full date and time, for a tooltip: "14 novembre 2026 à 15:00". */
export function formatExactDate(date: Date, locale: Locale): string {
	return cached(
		`de:${locale}`,
		() => new Intl.DateTimeFormat(locale, { dateStyle: 'long', timeStyle: 'short' })
	).format(date);
}

function formatShortDate(date: Date, now: Date, locale: Locale): string {
	const sameYear = date.getFullYear() === now.getFullYear();
	return cached(
		`ds:${locale}:${sameYear}`,
		() =>
			new Intl.DateTimeFormat(locale, {
				day: 'numeric',
				month: 'short',
				year: sameYear ? undefined : 'numeric'
			})
	).format(date);
}

/** Whole days between two local calendar dates (yesterday at 23:59 is 1). */
function calendarDaysBetween(from: Date, to: Date): number {
	const start = Date.UTC(from.getFullYear(), from.getMonth(), from.getDate());
	const end = Date.UTC(to.getFullYear(), to.getMonth(), to.getDate());
	return Math.round((end - start) / (24 * HOUR));
}
