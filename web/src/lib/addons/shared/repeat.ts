/**
 * The repeat rule of an event or a reminder (#68), as the server's
 * `RepeatRule` JSON says it, and the pure helpers of the repeat editor:
 * `defaultRule`, `nthOf`, `checkRule` (the mirror of the server's
 * `recur.CheckRule`) and `ruleSummary`. Dates are civil days, "YYYY-MM-DD".
 */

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

const NAMES = {
	fr: {
		days: ['lundi', 'mardi', 'mercredi', 'jeudi', 'vendredi', 'samedi', 'dimanche'],
		months: [
			'janvier',
			'février',
			'mars',
			'avril',
			'mai',
			'juin',
			'juillet',
			'août',
			'septembre',
			'octobre',
			'novembre',
			'décembre'
		]
	},
	en: {
		days: ['Monday', 'Tuesday', 'Wednesday', 'Thursday', 'Friday', 'Saturday', 'Sunday'],
		months: [
			'January',
			'February',
			'March',
			'April',
			'May',
			'June',
			'July',
			'August',
			'September',
			'October',
			'November',
			'December'
		]
	}
} as const;

const EN_NTH = ['', 'first', 'second', 'third', 'fourth', 'fifth'];

function list(items: string[], and: string): string {
	return items.length < 2
		? items.join('')
		: `${items.slice(0, -1).join(', ')} ${and} ${items.at(-1)}`;
}

function dayName(lang: 'fr' | 'en', d: Weekday): string {
	return NAMES[lang].days[WEEKDAYS.indexOf(d)];
}

function longDate(lang: 'fr' | 'en', s: string): string {
	const c = civil(s);
	if (!c) return s;
	const month = NAMES[lang].months[c.m - 1];
	return lang === 'fr' ? `${c.d === 1 ? '1er' : c.d} ${month} ${c.y}` : `${c.d} ${month} ${c.y}`;
}

/**
 * One line that says the rule, under the editor's fields: « Toutes les 2
 * semaines le lundi et le jeudi, 10 fois » / "Every 2 weeks on Monday and
 * Thursday, 10 times".
 */
export function ruleSummary(rule: RepeatRule, start: string, lang: 'fr' | 'en'): string {
	const n = rule.interval;
	const c = civil(start);
	const fr = lang === 'fr';
	let s: string;
	switch (rule.freq) {
		case 'daily':
			s = fr
				? n === 1
					? 'Tous les jours'
					: `Tous les ${n} jours`
				: n === 1
					? 'Daily'
					: `Every ${n} days`;
			break;
		case 'weekly': {
			s = fr
				? n === 1
					? 'Toutes les semaines'
					: `Toutes les ${n} semaines`
				: n === 1
					? 'Weekly'
					: `Every ${n} weeks`;
			const days = WEEKDAYS.filter((d) => rule.days.includes(d)).map((d) => dayName(lang, d));
			if (days.length > 0)
				s += fr
					? ` ${list(
							days.map((d) => `le ${d}`),
							'et'
						)}`
					: ` on ${list(days, 'and')}`;
			break;
		}
		case 'monthly': {
			s = fr
				? n === 1
					? 'Tous les mois'
					: `Tous les ${n} mois`
				: n === 1
					? 'Monthly'
					: `Every ${n} months`;
			const m = rule.monthly ?? (c ? { day: c.d, clamp: false } : null);
			if (m && 'day' in m) {
				if (m.day === -1) s += fr ? ' le dernier jour' : ' on the last day';
				else if (m.clamp && m.day >= 29)
					s += fr
						? ` le ${m.day}, ou le dernier jour des mois plus courts`
						: ` on day ${m.day}, or the last day of shorter months`;
				else s += fr ? ` le ${m.day === 1 ? '1er' : m.day}` : ` on day ${m.day}`;
			} else if (m) {
				const day = dayName(lang, m.weekday);
				if (m.nth === -1) s += fr ? ` le dernier ${day}` : ` on the last ${day}`;
				else
					s += fr
						? ` le ${m.nth === 1 ? '1er' : `${m.nth}e`} ${day}`
						: ` on the ${EN_NTH[m.nth]} ${day}`;
			}
			break;
		}
		default: {
			s = fr
				? n === 1
					? 'Tous les ans'
					: `Tous les ${n} ans`
				: n === 1
					? 'Yearly'
					: `Every ${n} years`;
			if (c) {
				const month = NAMES[lang].months[c.m - 1];
				s += fr ? ` le ${c.d === 1 ? '1er' : c.d} ${month}` : ` on ${c.d} ${month}`;
			}
		}
	}
	if (rule.count !== null) {
		s += fr ? `, ${rule.count} fois` : rule.count === 1 ? ', once' : `, ${rule.count} times`;
	} else if (rule.until !== null) {
		s += fr
			? `, jusqu'au ${longDate(lang, rule.until)}`
			: `, until ${longDate(lang, rule.until)}`;
	}
	return s;
}
