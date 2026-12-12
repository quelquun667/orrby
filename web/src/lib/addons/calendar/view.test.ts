import { describe, expect, it } from 'vitest';
import type { CalendarEvent } from './types';
import {
	addDays,
	addMonths,
	byDay,
	coveredDays,
	daysOf,
	defaultTimes,
	isDay,
	locationSearch,
	losesExceptions,
	parseLocation,
	moveSeries,
	startOfWeek,
	step,
	weekday
} from './view.ts';

const event = (over: Partial<CalendarEvent>): CalendarEvent => ({
	id: '1',
	occurrence: null,
	title: 'x',
	place: '',
	colour: 'teal',
	calendarId: 'c1',
	level: 'owner',
	allDay: false,
	start: { date: '2026-11-20', time: '09:00' },
	end: { date: '2026-11-20', time: '10:00' },
	tz: 'Europe/Paris',
	startAt: new Date(2026, 10, 20, 9).toISOString(),
	endAt: new Date(2026, 10, 20, 10).toISOString(),
	repeat: 'none',
	until: null,
	moved: false,
	created: '',
	updated: '',
	...over
});

describe('days', () => {
	it('counts days across the change of the clocks and the years', () => {
		expect(addDays('2026-10-24', 2)).toBe('2026-10-26');
		expect(addDays('2026-12-31', 1)).toBe('2027-01-01');
		expect(addMonths('2026-01-31', 1)).toBe('2026-02-28');
		expect(addMonths('2026-01-15', -1)).toBe('2025-12-15');
	});

	it('starts the weeks on Monday', () => {
		expect(weekday('2026-11-23')).toBe(0);
		expect(weekday('2026-11-22')).toBe(6);
		expect(startOfWeek('2026-11-22')).toBe('2026-11-16');
	});

	it('shows six weeks for a month, from the Monday before the first', () => {
		const days = daysOf('month', '2026-11-20');
		expect(days).toHaveLength(42);
		expect(days[0]).toBe('2026-10-26');
		expect(days[41]).toBe('2026-12-06');
		expect(daysOf('week', '2026-11-20')).toEqual([
			'2026-11-16',
			'2026-11-17',
			'2026-11-18',
			'2026-11-19',
			'2026-11-20',
			'2026-11-21',
			'2026-11-22'
		]);
		expect(daysOf('list', '2026-11-20')[0]).toBe('2026-11-20');
	});

	it('pages by month, week and list', () => {
		expect(step('month', '2026-11-20', 1)).toBe('2026-12-20');
		expect(step('month', '2026-01-31', -1)).toBe('2025-12-31');
		expect(step('week', '2026-11-20', -1)).toBe('2026-11-13');
	});
});

describe('occurrences on days', () => {
	it('puts an event over whole days on each of its days', () => {
		const o = event({
			allDay: true,
			start: { date: '2026-11-20', time: '00:00' },
			end: { date: '2026-11-22', time: '00:00' }
		});
		expect(coveredDays(o)).toEqual(['2026-11-20', '2026-11-21', '2026-11-22']);
	});

	it('puts a timed event on the local days it covers, not the day it ends at midnight', () => {
		expect(coveredDays(event({}))).toEqual(['2026-11-20']);
		const toMidnight = event({ endAt: new Date(2026, 10, 21, 0).toISOString() });
		expect(coveredDays(toMidnight)).toEqual(['2026-11-20']);
		const night = event({ endAt: new Date(2026, 10, 21, 2).toISOString() });
		expect(coveredDays(night)).toEqual(['2026-11-20', '2026-11-21']);
	});

	it('groups by the days shown and drops the others', () => {
		const map = byDay([event({})], ['2026-11-19', '2026-11-20']);
		expect(map.get('2026-11-19')).toEqual([]);
		expect(map.get('2026-11-20')).toHaveLength(1);
	});
});

describe('editing all from one occurrence', () => {
	it('moves the series by what the occurrence moved', () => {
		const moved = moveSeries(
			{ date: '2026-10-15', time: '09:00' },
			{ date: '2026-10-29', time: '09:00' },
			{
				start: { date: '2026-10-29', time: '10:30' },
				end: { date: '2026-10-29', time: '12:00' }
			}
		);
		expect(moved).toEqual({
			start: { date: '2026-10-15', time: '10:30' },
			end: { date: '2026-10-15', time: '12:00' }
		});
	});

	it('keeps the series where it was when only the title changed', () => {
		const same = moveSeries(
			{ date: '2026-03-26', time: '09:00' },
			{ date: '2026-04-02', time: '09:00' },
			{
				start: { date: '2026-04-02', time: '09:00' },
				end: { date: '2026-04-02', time: '10:00' }
			}
		);
		expect(same.start).toEqual({ date: '2026-03-26', time: '09:00' });
	});
});

it('starts a new event at 9:00, or at the next hour today', () => {
	expect(defaultTimes('2026-11-24', new Date(2026, 10, 20, 15, 10)).start.time).toBe('09:00');
	const late = defaultTimes('2026-11-20', new Date(2026, 10, 20, 23, 10));
	expect(late.start.time).toBe('23:00');
	expect(late.end).toEqual({ date: '2026-11-21', time: '00:00' });
});

describe('changing view keeps the day', () => {
	it('lands in the month shown: December in month, then a week of December', () => {
		const december = step('month', '2026-11-20', 1);
		expect(december.slice(0, 7)).toBe('2026-12');
		const week = daysOf('week', december);
		expect(week.every((d) => d.slice(0, 7) === '2026-12')).toBe(true);
		expect(daysOf('month', december)).toContain('2026-12-31');
	});

	it('keeps the end of a short month, and goes back to the long one', () => {
		expect(step('month', '2026-01-31', 1)).toBe('2026-02-28');
		expect(step('month', '2026-03-31', -1)).toBe('2026-02-28');
	});
});

describe('the address of a view', () => {
	it('names the view and the day', () => {
		expect(locationSearch('week', '2026-11-23')).toBe('?view=week&date=2026-11-23');
		expect(parseLocation('?view=week&date=2026-11-23', '2026-11-20', 'month')).toEqual({
			view: 'week',
			anchor: '2026-11-23'
		});
	});

	it('gives the defaults, with no error, for what is missing or invalid', () => {
		const today = '2026-11-20';
		const fallback = { view: 'list', anchor: today };
		expect(parseLocation('', today, 'list')).toEqual(fallback);
		expect(parseLocation('?view=year&date=soon', today, 'list')).toEqual(fallback);
		expect(parseLocation('?view=&date=2026-13-40', today, 'list')).toEqual(fallback);
		expect(parseLocation('?date=2026-02-30', today, 'list')).toEqual(fallback);
		expect(parseLocation('?date=1999-12-31', today, 'list')).toEqual(fallback);
		// A good half stays when the other is bad.
		expect(parseLocation('?view=month&date=nope', today, 'list')).toEqual({
			view: 'month',
			anchor: today
		});
		expect(parseLocation('?view=nope&date=2026-12-24', today, 'list')).toEqual({
			view: 'list',
			anchor: '2026-12-24'
		});
	});

	it('recognises real days only', () => {
		expect(isDay('2026-02-28')).toBe(true);
		expect(isDay('2028-02-29')).toBe(true);
		expect(isDay('2026-02-29')).toBe(false);
		expect(isDay('2026-2-3')).toBe(false);
		expect(isDay(null)).toBe(false);
	});
});

describe('what saving "all" drops', () => {
	const series = event({
		occurrence: '2026-11-20T09:00',
		repeat: 'weekly',
		exceptions: 2
	});
	const same = { allDay: false, repeat: 'weekly' as const, start: series.start };

	it('is nothing when the start, the all-day and the repeat stay', () => {
		expect(losesExceptions(series, same)).toBe(false);
	});

	it('is the exceptions when the start, the all-day or the repeat changes', () => {
		expect(
			losesExceptions(series, { ...same, start: { date: '2026-11-21', time: '09:00' } })
		).toBe(true);
		expect(
			losesExceptions(series, { ...same, start: { date: '2026-11-20', time: '10:00' } })
		).toBe(true);
		expect(losesExceptions(series, { ...same, allDay: true })).toBe(true);
		expect(losesExceptions(series, { ...same, repeat: 'daily' })).toBe(true);
		expect(losesExceptions(series, { ...same, repeat: 'none' })).toBe(true);
	});

	it('is nothing without exceptions, or without a repeat', () => {
		const moved = { ...same, repeat: 'daily' as const };
		expect(losesExceptions({ ...series, exceptions: 0 }, moved)).toBe(false);
		expect(losesExceptions({ ...series, exceptions: undefined }, moved)).toBe(false);
		expect(losesExceptions({ ...series, repeat: 'none', exceptions: 3 }, moved)).toBe(false);
	});
});
