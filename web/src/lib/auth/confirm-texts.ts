import { ApiError } from '#lib/api/client.ts';
import type { ConfirmHow, ConfirmReturn } from '#lib/api/types.ts';
import * as m from '#lib/paraglide/messages.js';
import { ssoErrorMessage } from '#lib/account/sso.ts';

/*
 * The texts of the confirmed mode (#329). Apart from `confirm.ts` so that the
 * opening of the app does not carry them: they are only read by the window
 * (`ReauthDialog.svelte`, loaded on its own) and when the browser comes back
 * from the provider (loaded then, by `watchConfirmReturn`).
 */

/** The message of `?confirm=<value>`; a value the server does not send reads as a failure. */
export function confirmBackMessage(value: string): { ok: boolean; text: string } {
	const known: Record<ConfirmReturn, () => string> = {
		ok: m.confirm_back_ok,
		identity: m.confirm_back_identity,
		session: m.confirm_back_session,
		disabled: m.confirm_back_disabled,
		password: m.confirm_back_password,
		refused: m.confirm_back_refused,
		stale_login: m.confirm_back_stale,
		failed: m.confirm_back_failed,
		unavailable: m.confirm_back_unavailable
	};
	const text = Object.hasOwn(known, value)
		? known[value as ConfirmReturn]
		: m.confirm_back_failed;
	return { ok: value === 'ok', text: text() };
}

/** What the window does with an error of POST /auth/confirm or /auth/confirm/sso. */
export type ConfirmFailure =
	/** A message in the window; `field` is the control to give the focus back to. */
	| { kind: 'message'; text: string; field: 'password' | 'code' | null }
	/** The session is over: back to the sign-in. */
	| { kind: 'session' }
	/** The account confirms the other way (403 `confirm_by_sso` or `confirm_by_password`). */
	| { kind: 'switch'; method: ConfirmHow['method'] };

export function confirmFailure(error: unknown): ConfirmFailure {
	if (!(error instanceof ApiError)) {
		return { kind: 'message', text: m.err_generic(), field: null };
	}
	if (error.status === 401) return { kind: 'session' };
	const text = (value: string, field: 'password' | 'code' | null = null): ConfirmFailure => ({
		kind: 'message',
		text: value,
		field
	});
	switch (error.code) {
		case 'confirm_by_sso':
			return { kind: 'switch', method: 'sso' };
		case 'confirm_by_password':
			return { kind: 'switch', method: 'password' };
		case 'wrong_password':
			return text(m.confirm_err_password(), 'password');
		case 'invalid_code':
			return text(m.confirm_err_code(), 'code');
		case 'rate_limited':
			return text(
				error.retryAfter === undefined
					? m.confirm_err_rate_unknown()
					: m.confirm_err_rate({ seconds: error.retryAfter })
			);
		case 'busy':
			return text(m.confirm_err_busy());
		case 'directory_unavailable':
			return text(m.confirm_err_directory());
		case 'code_unavailable':
			return text(m.confirm_err_code_unavailable());
		case 'sso_off':
			return text(m.confirm_err_sso_off());
		case 'not_linked':
			return text(m.confirm_err_not_linked());
		case 'network':
			return text(m.err_network());
	}
	// The remaining errors of the start of a provider confirmation read as the account page's.
	const sso = ssoErrorMessage(error.code);
	return text(sso);
}
