/** Whether the person asked for less motion (`prefers-reduced-motion`); false where the browser cannot tell. */
export function prefersReducedMotion(): boolean {
	return typeof window !== 'undefined' && typeof window.matchMedia === 'function'
		? window.matchMedia('(prefers-reduced-motion: reduce)').matches
		: false;
}

/** How long an item takes to fade in or out; 0 when motion is reduced or the list is too long to animate. */
export function fadeMs(animate: boolean): number {
	return animate && !prefersReducedMotion() ? 220 : 0;
}
