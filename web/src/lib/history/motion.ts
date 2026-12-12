import { prefersReducedMotion } from '#lib/motion.ts';

export { prefersReducedMotion };

/** How long an item takes to fade in or out; 0 when motion is reduced or the list is too long to animate. */
export function fadeMs(animate: boolean): number {
	return animate && !prefersReducedMotion() ? 220 : 0;
}
