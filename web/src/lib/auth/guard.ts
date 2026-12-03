/*
 * The route guard, as a pure function: where must this path go, given the
 * state of setup and of the session? Used by the root +layout.ts load.
 */

interface Visitor {
	isAdmin: boolean;
}

// A placeholder origin to resolve paths against: only its sameness matters.
const ORIGIN = 'http://orrby.invalid';

/** Normalises a path: "/login/" is "/login". */
function pathnameOf(path: string): string {
	const { pathname } = new URL(path, ORIGIN);
	return pathname.length > 1 ? pathname.replace(/\/+$/, '') : pathname;
}

/**
 * A `next` value that is safe to go back to: a path of this app, never
 * another site and never a page that would only bounce the person again.
 *
 * The value is resolved the way the browser will resolve it, and must stay
 * on this origin. Checking the raw text is not enough: URL parsing drops
 * tabs and line breaks and reads "\\" as "/", so "/\t/evil.example" becomes
 * "//evil.example", another site.
 */
export function safeNext(value: string | null | undefined): string | null {
	if (!value || !value.startsWith('/')) return null;
	let url: URL;
	try {
		url = new URL(value, ORIGIN);
	} catch {
		return null;
	}
	if (url.origin !== ORIGIN) return null;
	const pathname = pathnameOf(url.pathname);
	if (pathname === '/login' || pathname === '/setup') return null;
	return url.pathname + url.search + url.hash;
}

/**
 * Whether a path is the visitor's page of a share or drop link, /s/<token>
 * (v0.5, #245, #246): no session, no setup check, no redirect. Visitors have
 * no account, and the page asks the link's own routes (/api/v1/public/...).
 */
export function isPublicLinkPath(pathname: string): boolean {
	return /^\/s\/[A-Za-z0-9_-]+\/?$/.test(pathname);
}

/**
 * The path to redirect to, or null to stay where we are.
 *
 *  - /dev/ui is never guarded, nor the visitor's page of a link (/s/<token>).
 *  - Setup not done: everything goes to /setup.
 *  - Setup done: /setup goes where the person belongs ("/" when signed in,
 *    the login page otherwise, so there is one redirect and not two).
 *  - No session: everything goes to /login?next=<where they wanted to go>.
 *  - Signed in: /login goes back to `next`, or "/".
 *  - /admin and /admin/* need an admin: others go to "/".
 *
 * `path` may carry a query string, which `next` is read from.
 */
export function routeFor(path: string, setupDone: boolean, user: Visitor | null): string | null {
	const pathname = pathnameOf(path);
	if (pathname === '/dev/ui' || pathname.startsWith('/dev/ui/')) return null;
	if (isPublicLinkPath(pathname)) return null;

	if (!setupDone) return pathname === '/setup' ? null : '/setup';

	if (pathname === '/setup') return user ? '/' : '/login';

	if (!user) {
		if (pathname === '/login') return null;
		const wanted = new URL(path, ORIGIN);
		const next = wanted.pathname + wanted.search;
		return next === '/' ? '/login' : `/login?next=${encodeURIComponent(next)}`;
	}

	if (pathname === '/login') {
		return safeNext(new URL(path, ORIGIN).searchParams.get('next')) ?? '/';
	}
	if ((pathname === '/admin' || pathname.startsWith('/admin/')) && !user.isAdmin) return '/';
	return null;
}
