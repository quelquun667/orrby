import { afterEach, describe, expect, it } from 'vitest';
import { overwriteGetLocale } from '#lib/paraglide/runtime.js';
import {
	checkRule,
	defaultRule,
	nthOf,
	repeatFieldMessage,
	ruleFieldsMessage,
	ruleSummary,
	weekdayOf,
	type RepeatRule
} from './repeat';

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
	// The texts are messages: they follow the language of the app.
	afterEach(() => overwriteGetLocale(() => 'en'));
	const say = (lang: 'fr' | 'en', r: RepeatRule, start: string) => {
		overwriteGetLocale(() => lang);
		return ruleSummary(r, start);
	};

	it('says the rule in French', () => {
		expect(say('fr', rule({ interval: 2, days: ['TH', 'MO'], count: 10 }), '2026-12-07')).toBe(
			'Toutes les 2 semaines le lundi et le jeudi, 10 fois'
		);
		expect(
			say(
				'fr',
				rule({ freq: 'monthly', days: [], monthly: { nth: 3, weekday: 'TU' } }),
				'2026-12-15'
			)
		).toBe('Tous les mois le 3e mardi');
		expect(
			say(
				'fr',
				rule({ freq: 'monthly', days: [], monthly: { day: 31, clamp: true } }),
				'2026-12-31'
			)
		).toBe('Tous les mois le 31, ou le dernier jour des mois plus courts');
		// The French apostrophe is the typographic one (messages.test.ts).
		expect(
			say('fr', rule({ freq: 'yearly', days: [], until: '2030-03-01' }), '2026-03-15')
		).toBe('Tous les ans le 15 mars, jusqu’au 1er mars 2030');
	});
	it('says the rule in English', () => {
		expect(say('en', rule({ interval: 2, days: ['MO', 'TH'], count: 10 }), '2026-12-07')).toBe(
			'Every 2 weeks on Monday and Thursday, 10 times'
		);
		expect(
			say(
				'en',
				rule({ freq: 'monthly', days: [], monthly: { nth: -1, weekday: 'TU' } }),
				'2026-12-29'
			)
		).toBe('Monthly on the last Tuesday');
		expect(
			say('en', rule({ freq: 'daily', days: [], interval: 3, count: 1 }), '2026-12-07')
		).toBe('Every 3 days, once');
		expect(say('en', rule({ freq: 'yearly', days: [] }), '2026-03-15')).toBe(
			'Yearly on 15 March'
		);
	});
	it('lists three days with "and" last, and says the start day of a monthly rule with none', () => {
		expect(say('en', rule({ days: ['MO', 'WE', 'FR'] }), '2026-12-07')).toBe(
			'Weekly on Monday, Wednesday and Friday'
		);
		expect(say('en', rule({ freq: 'monthly', days: [] }), '2026-12-15')).toBe(
			'Monthly on day 15'
		);
	});
});

describe('the messages of the rule fields', () => {
	it('names each field in the language of the app, and none for a code it does not know', () => {
		overwriteGetLocale(() => 'en');
		expect(repeatFieldMessage('rule.days', 'required')).toBe('Choose at least one day.');
		expect(repeatFieldMessage('rule', 'start_not_occurrence', 'weekly')).toBe(
			'The start must fall on one of the chosen days.'
		);
		expect(repeatFieldMessage('rule', 'start_not_occurrence', 'monthly')).toBe(
			'The start must fall on this day of the month.'
		);
		expect(repeatFieldMessage('rule', 'whatever')).toBeNull();
		expect(ruleFieldsMessage({ title: 'required' })).toBeNull();
		expect(ruleFieldsMessage({ 'rule.count': 'invalid' })).toBe(
			'The number of times must be from 1 to 999.'
		);
	});
});
