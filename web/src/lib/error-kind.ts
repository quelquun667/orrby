/** What the error page tells the person, from the HTTP status SvelteKit gives it. */
export type ErrorKind = 'not_found' | 'down' | 'generic';

/**
 * 404 is a page that does not exist. 5xx and 0 (a network failure while the
 * root load asks `/setup/status` or `/auth/me`) mean Orrby does not answer.
 * Anything else gets a neutral message.
 */
export function errorKind(status: number): ErrorKind {
	if (status === 404) return 'not_found';
	if (status === 0 || status >= 500) return 'down';
	return 'generic';
}
