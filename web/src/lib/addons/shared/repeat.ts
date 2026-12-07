/**
 * The repeat rule of an event or a reminder (#68), as the server's
 * `RepeatRule` JSON says it, and the pure helpers of the repeat editor:
 * `defaultRule`, `nthOf`, `checkRule` (the mirror of the server's
 * `recur.CheckRule`) and `ruleSummary`. Dates are civil days, "YYYY-MM-DD".
 * The texts (the summary, the names of the days and months) follow the
 * language of the app: they are messages, and `Intl` names the days.
 */
import { getLocale } from '#lib/i18n/locale.ts';
import * as m from '#lib/paraglide/messages.js';

export type Weekday = 'MO' | 'TU' | 'WE' | 'TH' | 'FR' | 'SA' | 'SU';

export type Freq = 'daily' | 'weekly' | 'monthly' | 'yearly';

/**
 * Monthly only: on a day of the month (1 to 31, or -1 for the last day;
 * `clamp`: the last day of shorter months), or on a weekday of a rank
 * (1 to 5, or -1 for the last).
 */
export type MonthlyRule = { day: number; clamp: boolean } | { nth: number; weekday: Weekday };

export interface RepeatRule {
	freq: Freq;
	/** 1 to 999. */
	interval: number;
	/** Weekly only, at least one; `[]` otherwise. */
	days: Weekday[];
	/** Monthly only; null: the start's day. */
	monthly: MonthlyRule | null;
	/** The last day, included; at most one of `until` and `count`. */
	until: string | null;
	/** 1 to 999. */
	count: number | null;
}

/** The fields of a refused rule (422 `validation`), as `error.fields` names them. */
export type RepeatField =
	| 'rule'
	| 'rule.freq'
	| 'rule.interval'
	| 'rule.days'
	| 'rule.monthly'
	| 'rule.count'
	| 'rule.until';

/**
 * The codes: `rule` takes `start_not_occurrence`, `both`, `not_for_one` and
 * `conflict` (with `repeat` in the same request); `rule.days` `required`;
 * `rule.until` `before_start`; every field `invalid`.
 */
export type RepeatCode =
	| 'invalid'
	| 'required'
	| 'start_not_occurrence'
	| 'before_start'
	| 'both'
	| 'not_for_one'
	| 'conflict';

export type RepeatErrors = Partial<Record<RepeatField, RepeatCode>>;

/** A field Orrby only shows a view of: the device's text is longer. */
export type TruncatedField = 'title' | 'place' | 'description';

/** What the device's text holds that Orrby keeps without showing it. */
export type KeptPart = 'alarms' | 'attendees' | 'attachments' | 'other';

/** How the item's time zone was read: named, matched, or not known (read as UTC). */
export type ZoneState = 'known' | 'guessed' | 'unknown';

/**
 * What an event or a reminder says of itself from 1.6.0 (#68). Optional so
 * that the fixtures written before it still type-check; the server always
 * sends them.
 */
export interface DeviceFields {
	/** The rule Orrby understands; null when it does not repeat or with `ruleForeign`. */
	rule?: RepeatRule | null;
	/** The device's RRULE Orrby cannot edit ("Repeat set on your device"); null otherwise. */
	ruleForeign?: string | null;
	/** No title on the device: `title` is "" and the screen shows "Untitled". */
	untitled?: boolean;
	/** The fields cut to the column's size: read-only in the web. */
	truncated?: TruncatedField[];
	kept?: KeptPart[];
	zone?: ZoneState;
	/** A floating time, read in the collection's zone. */
	floating?: boolean;
}

/** What a change may send of the rule: `rule` (null: no longer repeat), and `replaceRule` over a device's rule. */
export interface RuleInput {
	rule?: RepeatRule | null;
	replaceRule?: boolean;
}

export const WEEKDAYS: readonly Weekday[] = ['MO', 'TU', 'WE', 'TH', 'FR', 'SA', 'SU'];

const FREQS: readonly Freq[] = ['daily', 'weekly', 'monthly', 'yearly'];

interface Civil {
	y: number;
	m: number;
	d: number;
}

function civil(s: string | null | undefined): Civil | null {
	const match = /^(\d{4})-(\d{2})-(\d{2})$/.exec(s ?? '');
	if (!match) return null;
	const [y, m, d] = [Number(match[1]), Number(match[2]), Number(match[3])];
	if (m < 1 || m > 12 || d < 1 || d > daysIn(y, m)) return null;
	return { y, m, d };
}

function daysIn(y: number, m: number): number {
	return new Date(Date.UTC(y, m, 0)).getUTCDate();
}

/** The weekday of a civil day; null for a day that is not one. */
export function weekdayOf(start: string): Weekday | null {
	const c = civil(start);
	if (!c) return null;
	// getUTCDay: 0 is Sunday.
	return WEEKDAYS[(new Date(Date.UTC(c.y, c.m - 1, c.d)).getUTCDay() + 6) % 7];
}

/**
 * The rank of the start's weekday in its month (1 to 5), and whether it is
 * also the last one (the start is in the month's last 7 days): the editor
 * then offers "the last Tuesday" (`nth: -1`) besides "the 4th Tuesday".
 */
export function nthOf(start: string): { nth: number; last: boolean } {
	const c = civil(start);
	if (!c) return { nth: 0, last: false };
	return { nth: Math.ceil(c.d / 7), last: c.d + 7 > daysIn(c.y, c.m) };
}

/**
 * A new rule of the web for freq: every 1, weekly on the start's day,
 * monthly on the start's day (with `clamp` from the 29th: "or the last day
 * of shorter months"), no end.
 */
export function defaultRule(freq: Freq, start: string): RepeatRule {
	const c = civil(start);
	const day = weekdayOf(start);
	return {
		freq,
		interval: 1,
		days: freq === 'weekly' && day ? [day] : [],
		monthly: freq === 'monthly' && c ? { day: c.d, clamp: c.d >= 29 } : null,
		until: null,
		count: null
	};
}

const isInt = (n: unknown, lo: number, hi: number): n is number =>
	typeof n === 'number' && Number.isInteger(n) && n >= lo && n <= hi;

/** Whether the start falls on the monthly rule. */
function onMonthly(rule: MonthlyRule | null, c: Civil): boolean {
	if (!rule) return true;
	const last = daysIn(c.y, c.m);
	if ('day' in rule) {
		if (rule.day === -1) return c.d === last;
		return c.d === rule.day || (rule.clamp && rule.day > last && c.d === last);
	}
	const wd = WEEKDAYS[(new Date(Date.UTC(c.y, c.m - 1, c.d)).getUTCDay() + 6) % 7];
	if (wd !== rule.weekday) return false;
	return rule.nth === -1 ? c.d + 7 > last : Math.ceil(c.d / 7) === rule.nth;
}

function monthlyValid(m: unknown): m is MonthlyRule {
	if (typeof m !== 'object' || m === null) return false;
	const r = m as Record<string, unknown>;
	if ('day' in r) {
		return (
			(isInt(r.day, 1, 31) || r.day === -1) && typeof r.clamp === 'boolean' && !('nth' in r)
		);
	}
	return (
		(isInt(r.nth, 1, 5) || r.nth === -1) &&
		WEEKDAYS.includes(r.weekday as Weekday) &&
		!('day' in r)
	);
}

/**
 * The mirror of the server's check: the fields refused and their codes,
 * `{}` for a rule the server takes. The start must fall on the rule (a day
 * ticked, the right rank, the right day of the month).
 */
export function checkRule(rule: RepeatRule, start: string): RepeatErrors {
	const out: RepeatErrors = {};
	if (!FREQS.includes(rule.freq)) out['rule.freq'] = 'invalid';
	if (!isInt(rule.interval, 1, 999)) out['rule.interval'] = 'invalid';
	const days = Array.isArray(rule.days) ? rule.days : null;
	if (
		days === null ||
		days.some((d) => !WEEKDAYS.includes(d)) ||
		new Set(days).size !== days.length
	) {
		out['rule.days'] = 'invalid';
	} else if (rule.freq === 'weekly' && days.length === 0) {
		out['rule.days'] = 'required';
	} else if (rule.freq !== 'weekly' && days.length > 0) {
		out['rule.days'] = 'invalid';
	}
	if (rule.monthly !== null && (rule.freq !== 'monthly' || !monthlyValid(rule.monthly))) {
		out['rule.monthly'] = 'invalid';
	}
	if (rule.count !== null && !isInt(rule.count, 1, 999)) out['rule.count'] = 'invalid';
	const c = civil(start);
	if (rule.until !== null) {
		const u = civil(rule.until);
		if (!u) out['rule.until'] = 'invalid';
		else if (c && rule.until < start) out['rule.until'] = 'before_start';
	}
	if (rule.until !== null && rule.count !== null) {
		out.rule = 'both';
	} else if (c && !out['rule.days'] && !out['rule.monthly'] && !out['rule.freq']) {
		const wd = weekdayOf(start) as Weekday;
		const on =
			rule.freq === 'weekly'
				? days!.includes(wd)
				: rule.freq === 'monthly'
					? onMonthly(rule.monthly, c)
					: true;
		if (!on) out.rule = 'start_not_occurrence';
	}
	return out;
}

/** The locale `Intl` names the days and months with: French, or English day-first ("1 March 2030"). */
const intlLocale = () => (getLocale() === 'fr' ? 'fr' : 'en-GB');

/** The name of a weekday, long ("lundi") or narrow ("L"). */
export function weekdayName(d: Weekday, style: 'long' | 'narrow' = 'long'): string {
	// 2024-01-01 was a Monday.
	const at = Date.UTC(2024, 0, 1 + WEEKDAYS.indexOf(d));
	return new Intl.DateTimeFormat(intlLocale(), { weekday: style, timeZone: 'UTC' }).format(at);
}

/** A civil day as `Intl` says it; French says the first as "1er" (`Intl` does not). */
function formatCivil(c: Civil, withYear: boolean): string {
	return new Intl.DateTimeFormat(intlLocale(), {
		day: 'numeric',
		month: 'long',
		...(withYear ? { year: 'numeric' as const } : {}),
		timeZone: 'UTC'
	})
		.formatToParts(Date.UTC(c.y, c.m - 1, c.d))
		.map((p) => (p.type === 'day' && c.d === 1 && getLocale() === 'fr' ? '1er' : p.value))
		.join('');
}

/** "15 mars" / "15 March": the day and month of a civil day. */
export function dayAndMonth(s: string): string {
	const c = civil(s);
	return c ? formatCivil(c, false) : s;
}

function longDate(s: string): string {
	const c = civil(s);
	return c ? formatCivil(c, true) : s;
}

/** "first" to "fifth" / "1er" to "5e". */
export function nthName(nth: number): string {
	const names = [m.repeat_nth_1, m.repeat_nth_2, m.repeat_nth_3, m.repeat_nth_4, m.repeat_nth_5];
	return (names[nth - 1] ?? (() => String(nth)))();
}

function list(items: string[]): string {
	return items.length < 2
		? items.join('')
		: `${items.slice(0, -1).join(', ')} ${m.repeat_sum_and()} ${items.at(-1)}`;
}

/**
 * One line that says the rule, under the editor's fields: « Toutes les 2
 * semaines le lundi et le jeudi, 10 fois » / "Every 2 weeks on Monday and
 * Thursday, 10 times". It follows the language of the app.
 */
export function ruleSummary(rule: RepeatRule, start: string): string {
	const n = rule.interval;
	const c = civil(start);
	let s: string;
	switch (rule.freq) {
		case 'daily':
			s = n === 1 ? m.repeat_sum_daily() : m.repeat_sum_daily_many({ n });
			break;
		case 'weekly': {
			s = n === 1 ? m.repeat_sum_weekly() : m.repeat_sum_weekly_many({ n });
			const days = WEEKDAYS.filter((d) => rule.days.includes(d)).map((d) =>
				m.repeat_sum_day_item({ day: weekdayName(d) })
			);
			if (days.length > 0) s += ` ${m.repeat_sum_on_days({ days: list(days) })}`;
			break;
		}
		case 'monthly': {
			s = n === 1 ? m.repeat_sum_monthly() : m.repeat_sum_monthly_many({ n });
			const mo = rule.monthly ?? (c ? { day: c.d, clamp: false } : null);
			if (mo && 'day' in mo) {
				if (mo.day === -1) s += ` ${m.repeat_sum_month_last_day()}`;
				else if (mo.clamp && mo.day >= 29)
					s += ` ${m.repeat_sum_month_day_clamp({ day: mo.day })}`;
				else if (mo.day === 1) s += ` ${m.repeat_sum_month_day_first()}`;
				else s += ` ${m.repeat_sum_month_day({ day: mo.day })}`;
			} else if (mo) {
				const weekday = weekdayName(mo.weekday);
				s +=
					mo.nth === -1
						? ` ${m.repeat_sum_month_last({ weekday })}`
						: ` ${m.repeat_sum_month_nth({ nth: nthName(mo.nth), weekday })}`;
			}
			break;
		}
		default:
			s = n === 1 ? m.repeat_sum_yearly() : m.repeat_sum_yearly_many({ n });
			if (c) s += ` ${m.repeat_sum_year_on({ date: dayAndMonth(start) })}`;
	}
	if (rule.count !== null) {
		s += `, ${rule.count === 1 ? m.repeat_sum_once() : m.repeat_sum_count({ count: rule.count })}`;
	} else if (rule.until !== null) {
		s += `, ${m.repeat_sum_until({ date: longDate(rule.until) })}`;
	}
	return s;
}

/**
 * The simple rule an older answer says with `repeat` and `until` only (no
 * `rule` field): null for "none".
 */
export function ruleFromRepeat(
	repeat: 'none' | Freq,
	until: string | null,
	start: string
): RepeatRule | null {
	if (repeat === 'none') return null;
	return { ...defaultRule(repeat, start), until: until || null };
}

/** What a request says of the rule: `replaceRule` too, once a device's rule was replaced. */
export function ruleInput(rule: RepeatRule | null, replaceRule: boolean): RuleInput {
	return replaceRule ? { rule, replaceRule: true } : { rule };
}

/** The message of a refused rule field (`checkRule`, or the server's 422), null for a code it does not know. */
export function repeatFieldMessage(field: RepeatField, code: string, freq?: Freq): string | null {
	switch (field) {
		case 'rule.freq':
			return m.repeat_err_freq();
		case 'rule.interval':
			return m.repeat_err_interval();
		case 'rule.days':
			return code === 'required' ? m.repeat_err_days_required() : m.repeat_err_days_invalid();
		case 'rule.monthly':
			return m.repeat_err_monthly();
		case 'rule.count':
			return m.repeat_err_count();
		case 'rule.until':
			return code === 'before_start'
				? m.repeat_err_until_before()
				: m.repeat_err_until_invalid();
		default:
			switch (code) {
				case 'start_not_occurrence':
					return freq === 'monthly'
						? m.repeat_err_start_monthly()
						: m.repeat_err_start_weekly();
				case 'both':
					return m.repeat_err_both();
				case 'not_for_one':
					return m.repeat_err_not_for_one();
				case 'conflict':
					return m.repeat_err_conflict();
				default:
					return null;
			}
	}
}

const RULE_FIELDS: readonly RepeatField[] = [
	'rule.freq',
	'rule.interval',
	'rule.days',
	'rule.monthly',
	'rule.count',
	'rule.until',
	'rule'
];

/** The message of the first rule field a 422 names (`error.fields`), null when none is one. */
export function ruleFieldsMessage(fields: Record<string, string> | undefined): string | null {
	for (const field of RULE_FIELDS) {
		const code = fields?.[field];
		if (code) return repeatFieldMessage(field, code);
	}
	return null;
}

/**
 * The title shown for an event or a reminder: one a device wrote without a
 * title (`untitled`) shows `untitledLabel` ("Untitled") instead (#68).
 */
export function shownTitle(
	item: { title: string; untitled?: boolean },
	untitledLabel: string
): string {
	return item.untitled === true || item.title.trim() === '' ? untitledLabel : item.title;
}
