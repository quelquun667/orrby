import { describe, expect, it, vi } from 'vitest';
import { formatBytes, formatExactDate, formatPercent, formatRelativeTime } from './format';

// Intl output may use narrow or regular no-break spaces depending on ICU.
const spaces = (s: string) => s.replace(/[\u00a0\u202f]/g, ' ');

describe('formatBytes', () => {
	it('uses each language’s units and decimal separator', () => {
		expect(spaces(formatBytes(2.4 * 1024 ** 2, 'en'))).toBe('2.4 MB');
		expect(spaces(formatBytes(2.4 * 1024 ** 2, 'fr'))).toBe('2,4 Mo');
		expect(spaces(formatBytes(12.4 * 1024 ** 3, 'fr'))).toBe('12,4 Go');
	});

	it('keeps bytes whole and drops decimals from 100 up', () => {
		expect(spaces(formatBytes(0, 'fr'))).toBe('0 o');
		expect(spaces(formatBytes(1023, 'en'))).toBe('1,023 B');
		expect(spaces(formatBytes(512.4 * 1024, 'en'))).toBe('512 KB');
		expect(spaces(formatBytes(1536, 'en'))).toBe('1.5 KB');
	});

	it('moves up a unit instead of showing 1024', () => {
		expect(spaces(formatBytes(1024 ** 2 - 1, 'en'))).toBe('1 MB');
		expect(spaces(formatBytes(1024, 'fr'))).toBe('1 Ko');
	});

	it('separates the number from the unit with a no-break space', () => {
		expect(formatBytes(2048, 'fr')).toBe('2\u00a0Ko');
	});

	it('rejects what is not a size', () => {
		for (const bad of [-1, Number.NaN, Number.POSITIVE_INFINITY]) {
			expect(() => formatBytes(bad, 'en')).toThrow(RangeError);
		}
	});
});

describe('formatRelativeTime', () => {
	const now = new Date(2026, 10, 14, 15, 0, 0);
	const ago = (ms: number) => new Date(now.getTime() - ms);
	const MIN = 60_000;
	const rel = (locale: string) =>
		new Intl.RelativeTimeFormat(locale, { numeric: 'auto', style: 'short' });
	const relLong = (locale: string) => new Intl.RelativeTimeFormat(locale, { numeric: 'auto' });

	it('says "just now" under a minute, and for a clock slightly ahead', () => {
		expect(formatRelativeTime(ago(30_000), now, 'en')).toBe('just now');
		expect(formatRelativeTime(ago(-20_000), now, 'fr')).toBe('à l’instant');
	});

	it('counts minutes under an hour', () => {
		expect(formatRelativeTime(ago(MIN), now, 'en')).toBe(rel('en').format(-1, 'minute'));
		expect(formatRelativeTime(ago(59 * MIN + 59_000), now, 'fr')).toBe(
			rel('fr').format(-59, 'minute')
		);
	});

	it('counts hours the same day', () => {
		expect(formatRelativeTime(ago(2 * 60 * MIN), now, 'fr')).toBe(rel('fr').format(-2, 'hour'));
	});

	it('switches to days at midnight, not after 24 hours', () => {
		const lateYesterday = new Date(2026, 10, 13, 23, 30);
		expect(formatRelativeTime(lateYesterday, now, 'fr')).toBe('hier');
		const threeDays = new Date(2026, 10, 11, 9, 0);
		expect(formatRelativeTime(threeDays, now, 'en')).toBe(relLong('en').format(-3, 'day'));
		expect(formatRelativeTime(threeDays, now, 'fr')).toBe('il y a 3 jours');
	});

	it('gives a date from a week on, with the year only when it differs', () => {
		const sameYear = new Date(2026, 10, 7, 10, 0);
		expect(formatRelativeTime(sameYear, now, 'fr')).toBe(
			new Intl.DateTimeFormat('fr', { day: 'numeric', month: 'short' }).format(sameYear)
		);
		const lastYear = new Date(2025, 11, 24, 10, 0);
		expect(formatRelativeTime(lastYear, now, 'en')).toBe(
			new Intl.DateTimeFormat('en', {
				day: 'numeric',
				month: 'short',
				year: 'numeric'
			}).format(lastYear)
		);
	});

	it('gives a date for a time well in the future', () => {
		const tomorrow = new Date(2026, 10, 15, 9, 0);
		expect(formatRelativeTime(tomorrow, now, 'en')).toBe(
			new Intl.DateTimeFormat('en', { day: 'numeric', month: 'short' }).format(tomorrow)
		);
	});
});

describe('formatExactDate', () => {
	it('gives the long date and the time', () => {
		const date = new Date(2026, 10, 14, 15, 0);
		expect(spaces(formatExactDate(date, 'fr'))).toBe('14 novembre 2026 à 15:00');
	});
});

describe('the formatters of a long list (#174)', () => {
	it('are built once per locale and options, then kept, with the same results', () => {
		const dates = vi.spyOn(Intl, 'DateTimeFormat');
		const numbers = vi.spyOn(Intl, 'NumberFormat');
		const relative = vi.spyOn(Intl, 'RelativeTimeFormat');
		const now = new Date(2026, 10, 14, 15, 0);
		const run = () =>
			Array.from({ length: 50 }, (_, n) => [
				formatExactDate(new Date(2026, 10, 1 + (n % 10), 9, 0), 'fr'),
				formatBytes(1536 * (n + 1), 'en'),
				formatRelativeTime(new Date(now.getTime() - (n + 2) * 60_000), now, 'en'),
				formatRelativeTime(new Date(2026, 10, 12 - (n % 3)), now, 'fr'),
				formatRelativeTime(new Date(2025, 0, 1 + n), now, 'en')
			]);
		const first = run();
		const second = run();
		expect(second).toEqual(first);
		expect(dates.mock.calls.length).toBeLessThanOrEqual(2);
		expect(numbers.mock.calls.length).toBeLessThanOrEqual(2);
		expect(relative.mock.calls.length).toBeLessThanOrEqual(2);
		// Each locale keeps its own formatter: no French date in English.
		expect(spaces(formatExactDate(new Date(2026, 10, 14, 15, 0), 'en'))).toContain('November');
		expect(spaces(formatExactDate(new Date(2026, 10, 14, 15, 0), 'fr'))).toContain('novembre');
		expect(spaces(formatBytes(1536, 'fr'))).toBe('1,5 Ko');
		expect(spaces(formatBytes(1536, 'en'))).toBe('1.5 KB');
		vi.restoreAllMocks();
	});
});

describe('formatPercent (#298)', () => {
	it('writes the decimal sign of the language', () => {
		expect(formatPercent(79.3, 'fr')).toBe('79,3');
		expect(formatPercent(79.3, 'en')).toBe('79.3');
		expect(formatPercent(20.7, 'fr')).toBe('20,7');
	});

	it('keeps one decimal at most and none for a whole number', () => {
		expect(formatPercent(79.04, 'fr')).toBe('79');
		expect(formatPercent(0, 'fr')).toBe('0');
		expect(formatPercent(100, 'en')).toBe('100');
		expect(formatPercent(12.345, 'fr')).toBe('12,3');
	});

	it('says "less than a tenth" for a trace', () => {
		expect(formatPercent(0.04, 'fr')).toBe('< 0,1');
		expect(formatPercent(0.04, 'en')).toBe('< 0.1');
	});

	it('refuses what is not a percentage', () => {
		expect(() => formatPercent(Number.NaN, 'fr')).toThrow(RangeError);
		expect(() => formatPercent(-1, 'fr')).toThrow(RangeError);
	});
});
