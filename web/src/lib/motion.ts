/*
 * What several places share about motion: whether the person asked for less of
 * it, and the short fade of the page area after a page change. The durations and curves live
 * in styles/tokens.css; the animations of the base components, in
 * styles/components.css and styles/shell.css.
 */

/** Whether the person asked for less motion (`prefers-reduced-motion`); false where the browser cannot tell. */
export function prefersReducedMotion(): boolean {
	return typeof window !== 'undefined' && typeof window.matchMedia === 'function'
		? window.matchMedia('(prefers-reduced-motion: reduce)').matches
		: false;
}

/** What `fadePage` reads of SvelteKit's navigation (the argument of `afterNavigate`). */
export type PageChange = {
	type?: string;
	from: { url: URL } | null;
	to: { url: URL } | null;
};

/** The fade that is playing, so that the next page change can cancel it. */
let running: Animation | null = null;

/** A duration token (`120ms`, `0.12s`) in milliseconds, or the fallback when the page does not define it. */
function tokenMs(name: string, fallback: number): number {
	if (typeof document === 'undefined' || typeof getComputedStyle !== 'function') return fallback;
	const raw = getComputedStyle(document.documentElement).getPropertyValue(name).trim();
	const value = Number.parseFloat(raw);
	if (Number.isNaN(value)) return fallback;
	return raw.endsWith('ms') ? value : raw.endsWith('s') ? value * 1000 : fallback;
}

function tokenText(name: string, fallback: string): string {
	if (typeof document === 'undefined' || typeof getComputedStyle !== 'function') return fallback;
	return getComputedStyle(document.documentElement).getPropertyValue(name).trim() || fallback;
}

/**
 * For `afterNavigate`: the page area fades in over `--duration-fast` once the
 * page has changed. Nothing waits and nothing is blocked (the page is already
 * there, so the address and the screen cannot disagree). No fade on the first
 * display, when only the query or the fragment changes (typing in a search, a
 * sort), when the person asked for less motion, or where the browser has no
 * Web Animations API. A fade still playing is cancelled before the next one.
 */
export function fadePage(
	element: Pick<Element, 'animate'> | null | undefined,
	change: PageChange
): Animation | null {
	if (!element || typeof element.animate !== 'function') return null;
	if (change.type === 'enter' || !change.from || !change.to) return null;
	if (change.from.url.pathname === change.to.url.pathname) return null;
	if (prefersReducedMotion()) return null;

	running?.cancel();
	const animation = element.animate([{ opacity: 0 }, { opacity: 1 }], {
		duration: tokenMs('--duration-fast', 120),
		easing: tokenText('--easing-out', 'cubic-bezier(0.22, 1, 0.36, 1)')
	});
	running = animation;
	const done = () => {
		if (running === animation) running = null;
	};
	animation.finished.then(done, done);
	return animation;
}
