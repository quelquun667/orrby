/*
 * What several places share about motion: whether the person asked for less of
 * it, and the short cross-fade between two pages. The durations and curves live
 * in styles/tokens.css; the animations of the base components, in
 * styles/components.css and styles/shell.css.
 */

/** Whether the person asked for less motion (`prefers-reduced-motion`); false where the browser cannot tell. */
export function prefersReducedMotion(): boolean {
	return typeof window !== 'undefined' && typeof window.matchMedia === 'function'
		? window.matchMedia('(prefers-reduced-motion: reduce)').matches
		: false;
}

/** What `pageTransition` reads of SvelteKit's navigation (the argument of `onNavigate`). */
export type PageNavigation = {
	from: { url: URL } | null;
	to: { url: URL } | null;
	complete: Promise<unknown>;
};

/** The View Transitions API, which not every browser has. */
type TransitionDocument = Pick<Document, 'documentElement'> & {
	startViewTransition?: (update: () => Promise<void>) => {
		ready: Promise<unknown>;
		finished: Promise<unknown>;
		updateCallbackDone: Promise<unknown>;
	};
};

/**
 * `onNavigate` for the root layout: a short cross-fade between two pages. It
 * returns nothing (SvelteKit changes the page at once) when the browser has no
 * View Transitions API, when the person asked for less motion, or when only the
 * query or the fragment changes (typing in a search, a sort), so nothing waits.
 * While it plays, `<html data-vt="page">` lets the CSS keep the menu in place.
 */
export function pageTransition(
	navigation: PageNavigation,
	doc: TransitionDocument = document
): Promise<void> | void {
	if (typeof doc.startViewTransition !== 'function') return;
	if (prefersReducedMotion()) return;
	if (navigation.from?.url.pathname === navigation.to?.url.pathname) return;

	const root = doc.documentElement;
	const clear = () => {
		delete root.dataset.vt;
	};
	root.dataset.vt = 'page';
	return new Promise<void>((resolve) => {
		try {
			const transition = doc.startViewTransition!(async () => {
				resolve();
				await navigation.complete;
			});
			// A skipped or interrupted transition rejects these; the page has changed all the same.
			transition.ready.catch(() => {});
			transition.updateCallbackDone.catch(() => {});
			transition.finished.then(clear, clear);
		} catch {
			clear();
			resolve();
		}
	});
}
