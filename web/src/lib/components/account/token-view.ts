import { ApiError } from '#lib/api/client.ts';
import type { ApiToken, ApiTokenScope } from '#lib/api/types.ts';
import type { Locale } from '#lib/i18n/locale.ts';
import * as m from '#lib/paraglide/messages.js';

/*
 * What the two token screens (#276) show of a token: the Account section
 * (AccountTokens.svelte) and the panel of Administration > Security
 * (SecurityTokens.svelte). Pure, tested without a page.
 */

/** The choices of expiry offered, in days: 90 first, the default (types.ts). */
export const TOKEN_EXPIRIES = [30, 90, 180, 366] as const;
export const TOKEN_DEFAULT_EXPIRY = 90;

export function scopeLabel(scope: ApiTokenScope): string {
	return scope === 'read' ? m.tokens_scope_read() : m.tokens_scope_read_write();
}

export function stateLabel(state: ApiToken['state']): string {
	switch (state) {
		case 'active':
			return m.tokens_state_active();
		case 'expired':
			return m.tokens_state_expired();
		case 'revoked':
			return m.tokens_state_revoked();
	}
}

export function expiryLabel(days: number): string {
	return days >= 365 ? m.tokens_expiry_year() : m.tokens_expiry_days({ days });
}

/** A day, without the time: "25 nov. 2026". */
export function formatDay(iso: string, locale: Locale): string {
	return new Intl.DateTimeFormat(locale, { dateStyle: 'medium' }).format(new Date(iso));
}

/** The line under a token's name: when it ends, or when it ended and how. */
export function tokenDates(token: ApiToken, locale: Locale): string {
	if (token.state === 'revoked' && token.revokedAt) {
		return m.tokens_revoked_on({ date: formatDay(token.revokedAt, locale) });
	}
	if (token.state === 'expired') {
		return m.tokens_expired_on({ date: formatDay(token.expiresAt, locale) });
	}
	return m.tokens_dates({
		created: formatDay(token.createdAt, locale),
		expires: formatDay(token.expiresAt, locale)
	});
}

/** The message of a refused creation, for the field or the form. */
export function createErrorMessages(err: unknown): { name?: string; form?: string } {
	if (err instanceof ApiError) {
		if (err.code === 'cancelled') return { form: m.confirm_cancelled_note() };
		if (err.code === 'tokens_too_many') return { form: m.tokens_too_many() };
		if (err.code === 'validation' && err.fields) {
			switch (err.fields.name) {
				case 'required':
					return { name: m.tokens_error_name_required() };
				case 'too_long':
					return { name: m.tokens_error_name_too_long() };
				case 'invalid':
					return { name: m.tokens_error_name_invalid() };
			}
		}
	}
	return { form: m.tokens_error_generic() };
}

/** Active tokens first, then the most recent: what a person acts on comes first. */
export function sortTokens<T extends ApiToken>(tokens: readonly T[]): T[] {
	return [...tokens].sort((a, b) => {
		const live = Number(b.state === 'active') - Number(a.state === 'active');
		return live !== 0 ? live : b.id - a.id;
	});
}
