import type { SsoPublicInfo } from '#lib/api/types.ts';

/*
 * The sign-in page keeps the last successful answer of GET /auth/sso in
 * localStorage (`orrby.sso`): a 429, a network error or a 5xx must not hide
 * the button, because an account made by the SSO has no password and would
 * be locked out. With nothing kept, the page shows the button with its
 * default text: /auth/sso/start says clearly when the SSO is in fact closed
 * (owner's decision, 2026-11-26). Every access is in a try/catch: the
 * storage can be blocked or empty (a private window).
 */
export const SSO_KEY = 'orrby.sso';

/** The longest provider name the server accepts (internal/addons/sso). */
const MAX_LABEL = 40;

/** The last successful answer, or null when none is kept (or it is unreadable). */
export function readKeptSso(): SsoPublicInfo | null {
	try {
		const raw = localStorage.getItem(SSO_KEY);
		if (!raw) return null;
		const value: unknown = JSON.parse(raw);
		if (typeof value !== 'object' || value === null) return null;
		const { enabled, label } = value as Record<string, unknown>;
		if (typeof enabled !== 'boolean') return null;
		// Longer than the server allows: not an answer it gave.
		if (typeof label === 'string' && label.length > MAX_LABEL) return null;
		return { enabled, label: typeof label === 'string' ? label : '' };
	} catch {
		return null;
	}
}

/** Keeps a successful answer. */
export function keepSso(info: SsoPublicInfo): void {
	try {
		localStorage.setItem(SSO_KEY, JSON.stringify({ enabled: info.enabled, label: info.label }));
	} catch {
		// Blocked storage: the page works without it.
	}
}

/** What the page shows after a failed GET /auth/sso: the kept answer, else the button with its default text. */
export function ssoAfterError(): SsoPublicInfo {
	return readKeptSso() ?? { enabled: true, label: '' };
}
