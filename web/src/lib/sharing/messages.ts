import { ApiError } from '#lib/api/client.ts';
import type { FieldCode, LinkState } from '#lib/api/types.ts';
import { linkRule } from '#lib/auth/rules.ts';
import { getLocale } from '#lib/i18n/locale.ts';
import * as m from '#lib/paraglide/messages.js';
import { COUNT_MAX, missingKinds, PASSWORD_MAX, type PasswordKind } from './options.ts';

const KIND_WORDS: Record<PasswordKind, () => string> = {
	upper: m.share_kind_upper,
	lower: m.share_kind_lower,
	digit: m.share_kind_digit,
	special: m.share_kind_special
};

/**
 * Why a password is `weak`: the kinds of character it lacks, as a list
 * ("an upper-case letter and a digit"). Without the password, or when the
 * browser finds nothing missing (the server's Unicode tables may be newer),
 * the whole rule.
 */
function weakMessage(password: string | undefined): string {
	const missing = password === undefined ? [] : missingKinds(password);
	if (missing.length === 0) return m.share_err_password_weak();
	const kinds = new Intl.ListFormat(getLocale(), { type: 'conjunction' }).format(
		missing.map((kind) => KIND_WORDS[kind]())
	);
	return m.share_err_password_missing({ kinds });
}

/**
 * The text under a field of the Share dialog, for the browser's rule or a 422
 * of the server. `password` is what the password field holds: a `weak` one is
 * told what it lacks.
 */
export function linkFieldMessage(field: string, code: FieldCode, password?: string): string {
	switch (field) {
		case 'expiresAt':
			if (code === 'required') return m.share_err_date_required();
			return code === 'too_long' ? m.share_err_date_far() : m.share_err_date_past();
		case 'password':
			if (code === 'required') return m.err_password_required();
			if (code === 'too_long') return m.share_err_password_long({ max: PASSWORD_MAX });
			if (code === 'weak') return weakMessage(password);
			return m.share_err_password_short({ min: linkRule().minLength });
		case 'maxFileBytes':
			return m.share_err_size();
		case 'nodeId':
			return m.share_err_item();
		default:
			return m.share_err_count({ max: COUNT_MAX.toLocaleString() });
	}
}

/** Why a call about links failed, in words: for what no field explains. */
export function linkErrorMessage(error: unknown): string {
	if (!(error instanceof ApiError)) return m.err_generic();
	switch (error.code) {
		case 'link_not_allowed':
			return m.share_err_not_allowed();
		case 'link_options_locked':
			return m.share_err_options_locked();
		case 'forbidden':
			return m.share_err_forbidden();
		case 'not_found':
			return m.share_err_gone();
		case 'link_disabled':
			return m.share_err_disabled();
		case 'vault_locked':
			return m.share_err_vault_locked();
		case 'network':
			return m.err_network();
		default:
			return m.err_generic();
	}
}

/**
 * Why copying a link's address failed: a disabled link has none any more, and
 * a link whose address a reset of the secret store forgot cannot give it back,
 * though it still works.
 */
export function copyErrorMessage(error: unknown): string {
	if (error instanceof ApiError) {
		if (error.code === 'link_disabled') return m.share_err_url_disabled();
		if (error.code === 'link_url_lost') return m.share_err_url_lost();
	}
	return linkErrorMessage(error);
}

/** The state of a link as its owner reads it: one plain phrase. */
export function stateLabel(state: LinkState): string {
	switch (state) {
		case 'active':
			return m.shared_state_active();
		case 'disabled':
			return m.shared_state_disabled();
		case 'broken':
			return m.shared_state_broken();
		case 'deleted':
			return m.shared_state_deleted();
		case 'trashed':
			return m.shared_state_trashed();
		case 'expired':
			return m.shared_state_expired();
		case 'exhausted':
			return m.shared_state_exhausted();
	}
}

/** What the owner can do about a link that stopped, in a short hint under its state. */
export function stateHint(state: LinkState): string | null {
	switch (state) {
		case 'broken':
			return m.shared_hint_broken();
		case 'trashed':
			return m.shared_hint_trashed();
		case 'expired':
			return m.shared_hint_expired();
		case 'exhausted':
			return m.shared_hint_exhausted();
		default:
			return null;
	}
}
