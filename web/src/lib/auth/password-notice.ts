/*
 * The notice "your password no longer follows the rules" can be closed for
 * the browsing session (the tab). Signing in again brings it back.
 * Storage can be missing or refuse: then the notice simply stays.
 */
const KEY = 'orrby.password-notice.closed';

export function passwordNoticeClosed(): boolean {
	try {
		return sessionStorage.getItem(KEY) === '1';
	} catch {
		return false;
	}
}

export function closePasswordNotice(): void {
	try {
		sessionStorage.setItem(KEY, '1');
	} catch {
		// Closed for this page only.
	}
}

/** A new sign-in: the notice may show again. */
export function reopenPasswordNotice(): void {
	try {
		sessionStorage.removeItem(KEY);
	} catch {
		// Nothing was kept.
	}
}
