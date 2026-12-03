import { redirect } from '@sveltejs/kit';
import { ApiError } from '#lib/api/index.ts';
import { isPublicLinkPath, routeFor } from '#lib/auth/guard.ts';
import { session } from '#lib/auth/session.svelte.ts';
import type { LayoutLoad } from './$types';

// Orrby's UI is a single-page app: the Go server serves the static shell and
// the app renders in the browser.
export const ssr = false;

/**
 * The guard. It asks the server once whether setup is done and who is signed
 * in (the session store keeps the answer), then routeFor decides where this
 * page may be shown.
 */
export const load: LayoutLoad = async ({ url }) => {
	// The component reference never depends on the server.
	if (url.pathname === '/dev/ui' || url.pathname.startsWith('/dev/ui/')) {
		return { loadFailure: null };
	}
	// A link's visitor has no account: no session to ask for (v0.5).
	if (isPublicLinkPath(url.pathname)) return { loadFailure: null };
	try {
		await session.load();
	} catch (error) {
		// SvelteKit cannot show +error.svelte for a failing root load (it falls
		// back to its bare page), so the root layout shows the error card.
		return { loadFailure: { status: error instanceof ApiError ? error.status : 500 } };
	}
	const target = routeFor(url.pathname + url.search, session.setupDone, session.user);
	if (target) redirect(307, target);
	return { loadFailure: null };
};
