import { describe, expect, it } from 'vitest';
import type { RepeatRule } from './repeat';
import {
	convertible,
	isUTCSeries,
	localRule,
	localUntil,
	shiftWall,
	viewKey,
	viewOffset
} from './utc-series';

/*
 * A series a device wrote on UTC's clock reads on the browser's (#135): the
 * offset is the browser zone's at the series' first moment, so a series made
 * at 23:30Z reads 00:30 in a Paris winter and 01:30 in a Paris summer.
 */

const weekly = (days: RepeatRule['days'], until: string | null): RepeatRule => ({
	freq: 'weekly',
	interval: 1,
	days,
	monthly: null,
	until,
	count: null
});

describe('the clock of a series written in UTC', () => {
	it('puts a daily 23:30Z on the next day, at 00:30 in winter and 01:30 in summer', () => {
		for (const [first, off, local] of [
			['2027-01-05', 60, { date: '2027-01-06', time: '00:30' }],
			['2027-07-05', 120, { date: '2027-07-06', time: '01:30' }]
		] as const) {
			const at = { date: first, time: '23:30' };
			expect(viewOffset('Europe/Paris', at)).toBe(off);
			expect(shiftWall(at, off)).toEqual(local);
		}
		expect(viewOffset('UTC', { date: '2027-01-05', time: '23:30' })).toBe(0);
		expect(viewOffset('America/New_York', { date: '2027-01-05', time: '23:30' })).toBe(-300);
	});

	it('moves the days of a weekly repeat that passes midnight: Monday at 23:30Z reads Tuesday', () => {
		const first = { date: '2027-01-04', time: '23:30' };
		const rule = localRule(weekly(['MO', 'FR'], '2027-03-01'), first, 60);
		expect(rule.days).toEqual(['TU', 'SA']);
		// The last occurrence, Monday 1 March at 23:30Z, is Tuesday 2 March at 00:30.
		expect(rule.until).toBe('2027-03-02');
		expect(localUntil(null, first, 60)).toBeNull();
	});

	it('keeps the days and the last day of a repeat that does not pass midnight', () => {
		const first = { date: '2027-01-04', time: '09:00' };
		const rule = localRule(weekly(['MO'], '2027-03-01'), first, 60);
		expect(rule.days).toEqual(['MO']);
		expect(rule.until).toBe('2027-03-01');
	});

	it('moves a west-of-UTC series back a day', () => {
		const first = { date: '2027-01-05', time: '02:00' };
		expect(localRule(weekly(['TU'], null), first, -300).days).toEqual(['MO']);
	});

	it('moves the day of a monthly repeat with the date', () => {
		const first = { date: '2027-01-10', time: '23:30' };
		const rule = (monthly: RepeatRule['monthly']): RepeatRule => ({
			...weekly([], null),
			freq: 'monthly',
			monthly
		});
		expect(localRule(rule({ day: 10, clamp: false }), first, 60).monthly).toEqual({
			day: 11,
			clamp: false
		});
		expect(localRule(rule({ nth: 2, weekday: 'SU' }), first, 60).monthly).toEqual({
			nth: 2,
			weekday: 'MO'
		});
		expect(localRule(rule({ day: -1, clamp: false }), first, 60).monthly).toEqual({
			day: -1,
			clamp: false
		});
	});

	it('is a series only in UTC, repeating, with hours', () => {
		expect(isUTCSeries('UTC', true)).toBe(true);
		expect(isUTCSeries('UTC', false)).toBe(false);
		expect(isUTCSeries('Europe/Paris', true)).toBe(false);
		expect(isUTCSeries('UTC', true, false)).toBe(false);
		expect(isUTCSeries(null, true)).toBe(false);
	});

	it('tells a change of a time field by what is shown', () => {
		const rule = weekly(['TU'], '2027-03-02');
		const key = viewKey({ start: '2027-01-05 00:30', end: '2027-01-05 01:30', rule });
		expect(viewKey({ start: '2027-01-05 00:30', end: '2027-01-05 01:30', rule })).toBe(key);
		expect(viewKey({ start: '2027-01-05 00:31', end: '2027-01-05 01:30', rule })).not.toBe(key);
		expect(
			viewKey({
				start: '2027-01-05 00:30',
				end: '2027-01-05 01:30',
				rule: weekly(['TU'], '2027-03-09')
			})
		).not.toBe(key);
		expect(
			viewKey({ allDay: true, start: '2027-01-05 00:30', end: '2027-01-05 01:30', rule })
		).not.toBe(key);
	});
});

describe('convertible', () => {
	const late = { date: '2027-01-01', time: '23:30' };
	const morning = { date: '2027-01-15', time: '10:00' };
	it('says the days of a daily or weekly repeat read on the browser clock across midnight', () => {
		expect(convertible('daily', false, late, 60)).toBe(true);
		expect(convertible('weekly', false, late, 60)).toBe(true);
	});
	it('says those of a monthly, yearly or foreign repeat do not, across midnight', () => {
		expect(convertible('monthly', false, late, 60)).toBe(false);
		expect(convertible('yearly', false, late, 60)).toBe(false);
		expect(convertible('weekly', true, late, 60)).toBe(false);
		expect(convertible('monthly', false, { date: '2027-01-01', time: '00:30' }, -60)).toBe(
			false
		);
	});
	it('says any repeat reads so when its first moment stays on the same day', () => {
		expect(convertible('monthly', false, morning, 60)).toBe(true);
		expect(convertible('yearly', true, morning, 60)).toBe(true);
	});
});
