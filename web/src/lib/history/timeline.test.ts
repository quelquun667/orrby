import { describe, expect, it } from 'vitest';
import {
	badgeDate,
	sharedMinutes,
	timeLabel,
	dayKey,
	daysOf,
	fractionOf,
	instantAt,
	instantOf,
	nearestPosition,
	stepDay,
	stopAtOrBefore,
	stopsOf,
	ticksOf
} from './timeline.ts';

const at = (y: number, mo: number, d: number, h = 12, mi = 0) =>
	Math.floor(new Date(y, mo - 1, d, h, mi).getTime() / 1000);

const NOW = at(2026, 11, 19, 15, 30);
const FLOOR = at(2026, 11, 12, 9);
const changes = [
	{ at: at(2026, 11, 14, 11), n: 2 },
	{ at: at(2026, 11, 13, 10), n: 1 },
	{ at: at(2026, 11, 13, 16), n: 3 },
	{ at: at(2026, 11, 18, 8), n: 1 }
];
const stops = stopsOf(FLOOR, changes, NOW);

describe('stops of the cursor', () => {
	it('starts at the floor, is sorted and has no duplicates', () => {
		expect(stops).toEqual([
			FLOOR,
			at(2026, 11, 13, 10),
			at(2026, 11, 13, 16),
			at(2026, 11, 14, 11),
			at(2026, 11, 18, 8)
		]);
		expect(stopsOf(FLOOR, [{ at: FLOOR, n: 1 }, ...changes, changes[0]], NOW)).toEqual(stops);
	});

	it('leaves out an instant that is not before now (the present is the last position)', () => {
		expect(stopsOf(FLOOR, [{ at: NOW, n: 1 }], NOW)).toEqual([FLOOR]);
	});

	it('maps a position to an instant, the present to null', () => {
		expect(instantOf(stops, 2)).toBe(stops[2]);
		expect(instantOf(stops, stops.length)).toBeNull();
	});

	it('finds the stop at or before an instant', () => {
		expect(stopAtOrBefore(stops, at(2026, 11, 13, 12))).toBe(1);
		expect(stopAtOrBefore(stops, stops[2])).toBe(2);
		expect(stopAtOrBefore(stops, FLOOR - 5)).toBe(0);
		expect(stopAtOrBefore(stops, NOW)).toBe(stops.length - 1);
	});
});

describe('the cursor position', () => {
	it('puts the present at the right end and the floor at the left end', () => {
		expect(fractionOf(stops, NOW, 0)).toBe(0);
		expect(fractionOf(stops, NOW, stops.length)).toBe(1);
		const middle = fractionOf(stops, NOW, 3);
		expect(middle).toBeGreaterThan(0);
		expect(middle).toBeLessThan(1);
	});

	it('goes from a point of the track to the nearest stop, the present included', () => {
		const t = instantAt(stops, NOW, fractionOf(stops, NOW, 2) + 0.001);
		expect(nearestPosition(stops, NOW, t)).toBe(2);
		expect(nearestPosition(stops, NOW, NOW + 100)).toBe(stops.length);
		expect(nearestPosition(stops, NOW, FLOOR - 100)).toBe(0);
	});

	it('merges close changes in one tick and counts them', () => {
		const ticks = ticksOf(stops, changes, NOW, 4);
		expect(ticks.length).toBeLessThanOrEqual(4);
		expect(ticks.reduce((n, tick) => n + tick.n, 0)).toBe(7);
		for (const tick of ticks) {
			expect(tick.at).toBeGreaterThan(0);
			expect(tick.at).toBeLessThan(1);
		}
	});
});

describe('local days', () => {
	it('groups the stops by local day, leaving the floor out', () => {
		const days = daysOf(stops, changes);
		expect(days.map((d) => d.key)).toEqual(['2026-11-13', '2026-11-14', '2026-11-18']);
		expect(days[0]).toMatchObject({ first: 1, last: 2, n: 4 });
		expect(dayKey(stops[1])).toBe('2026-11-13');
	});

	it('steps a day: the last stop of the day before, the first of the next, the present after the last', () => {
		expect(stepDay(stops, changes, 3, -1)).toBe(2);
		expect(stepDay(stops, changes, 1, 1)).toBe(3);
		expect(stepDay(stops, changes, 4, 1)).toBe(stops.length);
		expect(stepDay(stops, changes, 1, -1)).toBe(0);
	});
});

describe('how a date is written', () => {
	it('gives day, month and time, with the year only when it is not this one', () => {
		const same = badgeDate(at(2026, 11, 12, 14, 30), 'en', NOW);
		expect(same).toContain('12');
		expect(same).not.toContain('2026');
		expect(badgeDate(at(2025, 11, 12, 14, 30), 'fr', NOW)).toContain('2025');
	});

	it('shows the seconds on request, and finds the instants that share a minute', () => {
		const a = at(2026, 11, 19, 15, 58) + 12;
		const b = a + 20;
		const c = a + 120;
		expect(badgeDate(a, 'fr', NOW, true)).not.toBe(badgeDate(b, 'fr', NOW, true));
		expect(badgeDate(a, 'fr', NOW)).toBe(badgeDate(b, 'fr', NOW));
		expect(timeLabel(a, 'en', true)).not.toBe(timeLabel(b, 'en', true));
		expect([...sharedMinutes([a, b, c])].sort()).toEqual([a, b]);
		expect(sharedMinutes([a, c]).size).toBe(0);
	});
});
