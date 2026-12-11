import * as m from '#lib/paraglide/messages.js';
import { ApiError } from './client.ts';

/**
 * Where the documentation says what to set (the title "Nginx Proxy Manager"
 * of docs/installation.md). The page of a first install has no other way to
 * the documentation.
 */
export const ORIGIN_HELP_URL =
	'https://github.com/quelquun667/orrby/blob/main/docs/installation.md#nginx-proxy-manager';

/** The `reason` that the server gives its cross-origin refusal. */
export const CROSS_ORIGIN_REASON = 'cross_origin';

/**
 * #90: the server's CSRF refusal (403 `forbidden`, reason `cross_origin`).
 * The page was opened at an address the server does not receive, most often
 * behind a reverse proxy that does not pass the Host header, without
 * ORRBY_BASE_URL.
 *
 * A 403 `forbidden` with another reason is another refusal. One without any
 * reason comes from a server older than the reason (1.7.0 and before), where
 * nothing else answers 403 `forbidden` on a sign-in, its code step or the
 * setup requests: it is read as this one.
 */
export function isOriginRefused(error: unknown): error is ApiError {
	if (!(error instanceof ApiError) || error.status !== 403 || error.code !== 'forbidden') {
		return false;
	}
	const reason = error.details?.reason;
	return reason === undefined || reason === CROSS_ORIGIN_REASON;
}

/**
 * The words for that refusal, with the address of this page: "sign-in" for
 * the login page, "request" for the setup wizard, where it is not a sign-in
 * that is refused.
 */
export function originRefusedMessage(kind: 'sign-in' | 'request' = 'sign-in'): string {
	const values = { address: location.origin, help: ORIGIN_HELP_URL };
	return kind === 'request' ? m.err_origin_refused_setup(values) : m.err_origin_refused(values);
}
