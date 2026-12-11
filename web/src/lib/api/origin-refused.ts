import * as m from '#lib/paraglide/messages.js';
import { ApiError } from './client.ts';

/**
 * #90: the server's CSRF refusal (403 `forbidden`, "Cross-origin request
 * refused."). On a sign-in, its code step and the setup requests, nothing
 * else answers 403 `forbidden`: the page was opened at an address the server
 * does not receive, most often behind a reverse proxy that does not pass the
 * Host header, without ORRBY_BASE_URL.
 */
export function isOriginRefused(error: unknown): error is ApiError {
	return error instanceof ApiError && error.status === 403 && error.code === 'forbidden';
}

/** The words for that refusal, with the address of this page. */
export function originRefusedMessage(): string {
	return m.err_origin_refused({ address: location.origin });
}
