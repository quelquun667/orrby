import type { AddonId } from '#lib/api/types.ts';

/*
 * The component whose page was opened last, so that the catalogue gives the
 * focus back to its card on the way back (breadcrumb, tab, or the browser's
 * back button). Kept in memory only: a reload starts on the catalogue's
 * title, as any page does.
 */
let last: AddonId | null = null;

/** The page of a component is open. */
export function rememberOpened(id: AddonId): void {
	last = id;
}

/** The component opened last, forgotten once read: the focus goes back once. */
export function takeLastOpened(): AddonId | null {
	const id = last;
	last = null;
	return id;
}
