import type {
	EffectiveQuota,
	FieldCode,
	FileTypeRule,
	QuotaFullMode,
	QuotaSettings,
	QuotaSource,
	QuotaState,
	User
} from '#lib/api/types.ts';
import { getLocale, type Locale } from '#lib/i18n/locale.ts';
import * as m from '#lib/paraglide/messages.js';

/*
 * Quotas and file type filtering (#274): what the Quotas page, the Users
 * page's quota section and the Home gauge share. Pure helpers, tested in
 * quotas.test.ts.
 */

/**
 * The pages enter quotas in gigabytes of 1024^3 bytes, the unit of the
 * gauges (formatBytes): 50 GB typed show as 50 GB (owner's decision,
 * 2026-11-25).
 */
export const GB = 1024 ** 3;

/** Bytes from what was typed in gigabytes ("1,5" or "1.5"), or null when it is not a number of 0 or more. */
export function bytesFromGb(text: string): number | null {
	const t = text.trim().replace(',', '.');
	if (!/^\d+(\.\d+)?$/.test(t)) return null;
	const bytes = Math.round(Number(t) * GB);
	return Number.isSafeInteger(bytes) ? bytes : null;
}

/**
 * Gigabytes as the inputs and the texts show them (up to 3 decimals): with
 * a locale, its decimal separator ("0,098" in French, as the gauges'
 * Intl.NumberFormat), without grouping so that bytesFromGb reads it back.
 */
export function gbFromBytes(bytes: number | null, locale?: Locale): string {
	if (bytes === null) return '';
	const gb = Math.round((bytes / GB) * 1000) / 1000;
	return locale
		? new Intl.NumberFormat(locale, { maximumFractionDigits: 3, useGrouping: false }).format(gb)
		: String(gb);
}

/** The limit of an effective quota, in words. */
export function limitText(q: EffectiveQuota, locale: Locale = getLocale()): string {
	return q.limitBytes === null
		? m.quotas_no_limit()
		: m.quotas_gb_value({ gb: gbFromBytes(q.limitBytes, locale) });
}

/**
 * The limit the Users list shows for a person: the one that applies
 * (`effectiveQuota`), so that a person limited by a group or the server's
 * default no longer reads "no quota"; their own limit when the server did
 * not send it.
 */
export function listedQuota(u: User): { bytes: number | null; source: QuotaSource } {
	if (u.effectiveQuota)
		return { bytes: u.effectiveQuota.limitBytes, source: u.effectiveQuota.source };
	return u.quotaBytes ? { bytes: u.quotaBytes, source: 'own' } : { bytes: null, source: 'none' };
}

/** Where an effective quota comes from, in words. */
export function sourceText(q: EffectiveQuota): string {
	switch (q.source) {
		case 'own':
			return m.quotas_source_own();
		case 'group':
			return m.quotas_source_group();
		case 'server':
			return m.quotas_source_server();
		default:
			return m.quotas_source_none();
	}
}

/** What a state past the alert threshold tells; empty when all is well. */
export function stateText(state: QuotaState): string {
	switch (state) {
		case 'alert':
			return m.quotas_state_alert();
		case 'full':
			return m.quotas_state_full();
		case 'over':
			return m.quotas_state_over();
		default:
			return '';
	}
}

/** Whether two quota settings say the same. */
export function sameSettings(a: QuotaSettings, b: QuotaSettings): boolean {
	return (
		a.bytes === b.bytes &&
		a.unlimited === b.unlimited &&
		a.alertPercent === b.alertPercent &&
		a.fullMode === b.fullMode
	);
}

/**
 * A quota being edited (Users, Groups and Team spaces pages): `inherit` is
 * no limit of its own (a person or a group then takes the next source, a
 * team space has no limit), `unlimited` is for a person or a group only.
 */
export type QuotaChoice = 'inherit' | 'limit' | 'unlimited';
export interface QuotaDraft {
	choice: QuotaChoice;
	gb: string;
	alert: string;
	mode: '' | QuotaFullMode;
}

export function quotaDraftOf(q: QuotaSettings, locale?: Locale): QuotaDraft {
	return {
		choice: q.unlimited ? 'unlimited' : q.bytes === null ? 'inherit' : 'limit',
		gb: gbFromBytes(q.bytes, locale),
		alert: q.alertPercent === null ? '' : String(q.alertPercent),
		mode: q.fullMode ?? ''
	};
}

/** The settings a draft sends, or null while it is not valid (a size or a threshold that does not read). */
export function quotaSettingsOf(d: QuotaDraft): QuotaSettings | null {
	if (d.choice !== 'limit')
		return {
			bytes: null,
			unlimited: d.choice === 'unlimited',
			alertPercent: null,
			fullMode: null
		};
	const bytes = bytesFromGb(d.gb);
	const alert = d.alert.trim() === '' ? null : Number(d.alert);
	if (
		bytes === null ||
		(alert !== null && (!Number.isInteger(alert) || alert < 1 || alert > 100))
	)
		return null;
	return {
		bytes,
		unlimited: false,
		alertPercent: alert,
		fullMode: d.mode === '' ? null : d.mode
	};
}

/**
 * What a quota draft adds to a request: undefined when it says what is
 * saved. A draft that does not read is sent as a size of -1, so that the
 * server answers 422 `fields.quota.bytes` and the row keeps its message,
 * as on the Users page.
 */
export function quotaChange(
	saved: QuotaSettings,
	draft: QuotaDraft
): { quota: QuotaSettings } | undefined {
	const q = quotaSettingsOf(draft);
	if (q === null)
		return { quota: { bytes: -1, unlimited: false, alertPercent: null, fullMode: null } };
	// Compared with the saved settings as the field shows them: a size of
	// more than 3 decimals of a gigabyte, or an alert kept without a limit,
	// is not a change until the field is.
	const shown = quotaSettingsOf(quotaDraftOf(saved));
	return shown !== null && sameSettings(q, shown) ? undefined : { quota: q };
}

export type RuleInput = Omit<FileTypeRule, 'id' | 'createdAt'>;

/** A rule's place and pattern: one rule per key. */
export function ruleKey(r: RuleInput): string {
	return [r.scope, r.groupId, r.spaceId, r.kind, r.pattern].join('|');
}

/** The rules added and removed between two lists (by key and effect). */
export function rulesChanges(saved: readonly RuleInput[], draft: readonly RuleInput[]): number {
	const id = (r: RuleInput) => ruleKey(r) + '|' + r.effect;
	const a = new Set(saved.map(id));
	const b = new Set(draft.map(id));
	return [...b].filter((k) => !a.has(k)).length + [...a].filter((k) => !b.has(k)).length;
}

/**
 * The pattern as the server keeps it (trimmed, lower case), or the field
 * code of its refusal: the same rules as internal/quota.NormalPattern.
 */
export function normalPattern(
	kind: string,
	raw: string
): { pattern: string } | { code: FieldCode } {
	const p = raw.trim().toLowerCase();
	if (kind === 'extension') {
		if (p === '') return { code: 'invalid' };
		if ([...p].length > 32) return { code: 'too_long' };
		if (
			p.startsWith('.') ||
			p.endsWith('.') ||
			p.includes('..') ||
			/[/\\\s\p{Cc}\p{Cf}]/u.test(p)
		)
			return { code: 'invalid' };
		return { pattern: p };
	}
	if (kind === 'mime') {
		if (p.length > 127) return { code: 'too_long' };
		const token = /^[a-z0-9!#$&^_.+-]+$/;
		const [type, sub, more] = p.split('/');
		if (
			more !== undefined ||
			!type ||
			!token.test(type) ||
			!sub ||
			(sub !== '*' && !token.test(sub))
		)
			return { code: 'invalid' };
		return { pattern: p };
	}
	return { code: 'invalid' };
}
