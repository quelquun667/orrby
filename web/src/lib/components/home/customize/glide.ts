import { tick } from 'svelte';

/*
 * The blocks of the home page glide to their new place when Customize
 * moves, hides or shows one, or applies a template: where each block was,
 * where it is once the page is drawn again, and a transform from one to the
 * other (FLIP). It lives with Customize, loaded when the person presses it,
 * so the opening of the app carries neither this nor Svelte's animate
 * runtime. Nothing moves for a person who asks for less motion.
 */

const DURATION = 240;
/** Close to Svelte's cubicOut, the easing animate:flip used. */
const EASING = 'cubic-bezier(0.33, 1, 0.68, 1)';

function rects(): Map<string, DOMRect> {
	const out = new Map<string, DOMRect>();
	for (const el of document.querySelectorAll<HTMLElement>('[data-block]'))
		out.set(el.dataset['block'] ?? '', el.getBoundingClientRect());
	return out;
}

export function reducedMotion(): boolean {
	return window.matchMedia?.('(prefers-reduced-motion: reduce)').matches ?? false;
}

/**
 * Applies `change` (a change of the layout being customized), then makes
 * every block that was already on the page glide from its old place and
 * size to the new one. A block that appears just appears.
 */
export async function glide(change: () => void): Promise<void> {
	const before = rects();
	change();
	if (reducedMotion()) return;
	await tick();
	for (const el of document.querySelectorAll<HTMLElement>('[data-block]')) {
		const was = before.get(el.dataset['block'] ?? '');
		if (!was || typeof el.animate !== 'function') continue;
		const now = el.getBoundingClientRect();
		const dx = was.left - now.left;
		const dy = was.top - now.top;
		const sx = now.width ? was.width / now.width : 1;
		const sy = now.height ? was.height / now.height : 1;
		if (dx === 0 && dy === 0 && sx === 1 && sy === 1) continue;
		el.animate(
			[
				{
					transformOrigin: '0 0',
					transform: `translate(${dx}px, ${dy}px) scale(${sx}, ${sy})`
				},
				{ transformOrigin: '0 0', transform: 'none' }
			],
			{ duration: DURATION, easing: EASING }
		);
	}
}
