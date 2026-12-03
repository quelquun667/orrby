/*
 * The confirmed mode, as pure decisions on addresses (#329; owner's decision,
 * 2026-12-02). A sensitive action asks again for the password (or the
 * provider's sign-in) when the last sign-in or confirmation is older than 10
 * minutes. The window that asks is `ReauthDialog.svelte`; the replay of the
 * refused request is in `api/client.ts` (`retryAfterConfirm`); the texts
 * are in `confirm-texts.ts`.
 */

/** The parts of an address these functions read (a `URL`, or SvelteKit's `page.url`). */
export type UrlParts = Pick<URL, 'pathname' | 'search' | 'hash'>;

/** The parameter the browser comes back with from the provider (`ConfirmReturn`). */
export const CONFIRM_PARAM = 'confirm';

/** Where the provider's page sends the browser back to: the current page, without a previous answer or a fragment. */
export function returnPath(url: UrlParts): string {
	const search = new URLSearchParams(url.search);
	search.delete(CONFIRM_PARAM);
	const text = search.toString();
	return `${url.pathname}${text ? `?${text}` : ''}`;
}

/**
 * The `?confirm=` the page was opened with, and the address without it (to
 * put in the address bar). `value` is null when there is none. The other
 * parameters and the fragment stay.
 */
export function takeConfirmReturn(url: UrlParts): { value: string | null; clean: string } {
	const value = new URLSearchParams(url.search).get(CONFIRM_PARAM);
	if (value === null) return { value: null, clean: `${url.pathname}${url.search}${url.hash}` };
	const search = new URLSearchParams(url.search);
	search.delete(CONFIRM_PARAM);
	const text = search.toString();
	return { value, clean: `${url.pathname}${text ? `?${text}` : ''}${url.hash}` };
}
