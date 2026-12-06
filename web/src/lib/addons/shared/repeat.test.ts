import { describe, expect, it } from 'vitest';
import { checkRule, defaultRule, nthOf, ruleSummary, weekdayOf, type RepeatRule } from './repeat';

const rule = (over: Partial<RepeatRule>): RepeatRule => ({
	freq: 'weekly',
	interval: 1,
	days: ['MO'],
	monthly: null,
	until: null,
	count: null,
	...over
});

describe('defaultRule and nthOf', () => {
	it('starts from the start', () => {
		// 2026-12-07 is a Monday.
		expect(weekdayOf('2026-12-07')).toBe('MO');
		expect(defaultRule('weekly', '2026-12-07').days).toEqual(['MO']);
		expect(defaultRule('monthly', '2026-12-15').monthly).toEqual({ day: 15, clamp: false });
		expect(defaultRule('monthly', '2026-12-31').monthly).toEqual({ day: 31, clamp: true });
		expect(defaultRule('daily', '2026-12-07')).toEqual({
			freq: 'daily',
			interval: 1,
			days: [],
			monthly: null,
			until: null,
			count: null
		});
	});
	it('gives the rank and whether it is the last', () => {
		expect(nthOf('2026-12-08')).toEqual({ nth: 2, last: false });
		expect(nthOf('2026-12-29')).toEqual({ nth: 5, last: true });
		expect(nthOf('2026-12-25')).toEqual({ nth: 4, last: true });
		expect(nthOf('2026-02-31')).toEqual({ nth: 0, last: false });
	});
});

describe('checkRule', () => {
	it('takes a well-formed rule', () => {
		expect(
			checkRule(rule({ days: ['MO', 'TH'], interval: 2, count: 10 }), '2026-12-07')
		).toEqual({});
		expect(
			checkRule(
				rule({ freq: 'monthly', days: [], monthly: { nth: -1, weekday: 'TU' } }),
				'2026-12-29'
			)
		).toEqual({});
		expect(
			checkRule(
				rule({ freq: 'monthly', days: [], monthly: { day: 31, clamp: true } }),
				'2026-02-28'
			)
		).toEqual({});
		expect(
			checkRule(rule({ freq: 'yearly', days: [], until: '2030-12-07' }), '2026-12-07')
		).toEqual({});
	});
	it('names each field refused', () => {
		expect(checkRule(rule({ days: [] }), '2026-12-07')).toEqual({ 'rule.days': 'required' });
		expect(checkRule(rule({ days: ['TU'] }), '2026-12-07')).toEqual({
			rule: 'start_not_occurrence'
		});
		expect(checkRule(rule({ interval: 1000 }), '2026-12-07')).toEqual({
			'rule.interval': 'invalid'
		});
		expect(checkRule(rule({ count: 0 }), '2026-12-07')).toEqual({ 'rule.count': 'invalid' });
		expect(checkRule(rule({ until: '2026-12-06' }), '2026-12-07')).toEqual({
			'rule.until': 'before_start'
		});
		expect(checkRule(rule({ until: '2027-01-01', count: 3 }), '2026-12-07')).toEqual({
			rule: 'both'
		});
		expect(checkRule(rule({ freq: 'daily' }), '2026-12-07')).toEqual({
			'rule.days': 'invalid'
		});
		expect(checkRule(rule({ monthly: { day: 7, clamp: false } }), '2026-12-07')).toEqual({
			'rule.monthly': 'invalid'
		});
		expect(
			checkRule(
				rule({ freq: 'monthly', days: [], monthly: { nth: 2, weekday: 'TU' } }),
				'2026-12-15'
			)
		).toEqual({ rule: 'start_not_occurrence' });
		expect(
			checkRule(
				rule({ freq: 'monthly', days: [], monthly: { day: 31, clamp: false } }),
				'2026-02-28'
			)
		).toEqual({ rule: 'start_not_occurrence' });
	});
});

describe('ruleSummary', () => {
	it('says the rule in French', () => {
		expect(
			ruleSummary(rule({ interval: 2, days: ['TH', 'MO'], count: 10 }), '2026-12-07', 'fr')
		).toBe('Toutes les 2 semaines le lundi et le jeudi, 10 fois');
		expect(
			ruleSummary(
				rule({ freq: 'monthly', days: [], monthly: { nth: 3, weekday: 'TU' } }),
				'2026-12-15',
				'fr'
			)
		).toBe('Tous les mois le 3e mardi');
		expect(
			ruleSummary(
				rule({ freq: 'monthly', days: [], monthly: { day: 31, clamp: true } }),
				'2026-12-31',
				'fr'
			)
		).toBe('Tous les mois le 31, ou le dernier jour des mois plus courts');
		expect(
			ruleSummary(rule({ freq: 'yearly', days: [], until: '2030-03-01' }), '2026-03-15', 'fr')
		).toBe("Tous les ans le 15 mars, jusqu'au 1er mars 2030");
	});
	it('says the rule in English', () => {
		expect(
			ruleSummary(rule({ interval: 2, days: ['MO', 'TH'], count: 10 }), '2026-12-07', 'en')
		).toBe('Every 2 weeks on Monday and Thursday, 10 times');
		expect(
			ruleSummary(
				rule({ freq: 'monthly', days: [], monthly: { nth: -1, weekday: 'TU' } }),
				'2026-12-29',
				'en'
			)
		).toBe('Monthly on the last Tuesday');
		expect(
			ruleSummary(
				rule({ freq: 'daily', days: [], interval: 3, count: 1 }),
				'2026-12-07',
				'en'
			)
		).toBe('Every 3 days, once');
		expect(ruleSummary(rule({ freq: 'yearly', days: [] }), '2026-03-15', 'en')).toBe(
			'Yearly on 15 March'
		);
	});
});
