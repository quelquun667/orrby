import * as m from '#lib/paraglide/messages.js';

/*
 * The account's single sign-on (v0.7, plan §1.7.5): the messages of the
 * return from the provider (`/account?sso=<code>`, internal/api/sso_link.go)
 * and of the dialog's errors. Pure.
 */

/** The message of `/account?sso=<code>`; an unknown code reads as a failure. */
export function ssoBackMessage(code: string): string {
	switch (code) {
		case 'linked':
			return m.account_sso_back_linked();
		case 'session':
			return m.account_sso_back_session();
		case 'disabled':
			return m.account_sso_back_disabled();
		case 'password':
			return m.account_sso_back_password();
		case 'refused':
			return m.account_sso_back_refused();
		case 'taken':
			return m.account_sso_back_taken();
		case 'issuer':
			return m.account_sso_back_issuer();
		case 'stale_login':
			return m.account_sso_back_stale();
		case 'unavailable':
			return m.account_sso_back_unavailable();
		case 'busy':
			return m.account_sso_back_busy();
	}
	return m.account_sso_back_failed();
}

/** The dialog's message for the error code of POST /account/sso/link or /unlink. */
export function ssoErrorMessage(code: string): string {
	switch (code) {
		// 1.11.0: an account of the Entra ID sync links itself and cannot be unlinked.
		case 'entra_account':
			return m.account_sso_entra_account();
		case 'wrong_password':
			return m.account_sso_err_password();
		case 'invalid_code':
			return m.account_sso_err_code();
		case 'rate_limited':
			return m.account_sso_err_rate();
		case 'directory_unavailable':
		case 'sso_needs_base_url':
			return m.account_sso_back_unavailable();
		case 'already_linked':
			return m.account_sso_back_issuer();
		case 'unauthenticated':
			return m.account_sso_err_session();
		case 'sso_required':
			return m.account_sso_err_sso_required();
	}
	return m.err_generic();
}
