import { tick } from 'svelte';
import type { HomeBlockId } from '#lib/api/types.ts';
import * as m from '#lib/paraglide/messages.js';

/*
 * What Customize says of each block, and where the focus goes after a
 * change. Loaded with Customize, never at the opening of the app.
 */

export const BLOCK_TEXT: Record<HomeBlockId, { name: () => string; desc: () => string }> = {
	space: { name: m.home_block_space, desc: m.home_block_space_desc },
	devices: { name: m.home_block_devices, desc: m.home_block_devices_desc },
	recent: { name: m.home_block_recent, desc: m.home_block_recent_desc },
	favorites: { name: m.home_block_favorites, desc: m.home_block_favorites_desc },
	teamSpaces: { name: m.home_block_team_spaces, desc: m.home_block_team_spaces_desc },
	quota: { name: m.home_block_quota, desc: m.home_block_quota_desc }
};

/** The id of a block's control in Customize: "up", "down", "hide" or "show". */
export function controlId(id: HomeBlockId, control: 'up' | 'down' | 'hide' | 'show'): string {
	return `home-block-${id}-${control}`;
}

/** The "Customize" button of the home page, where the focus goes back. */
export const CUSTOMIZE_BUTTON = 'home-customize';
/** The heading of the edit mode, focused when it opens. */
export const CUSTOMIZE_TITLE = 'home-customize-title';
/** The "Available blocks" button. */
export const HIDDEN_TOGGLE = 'home-hidden-toggle';
/** What "Available blocks" opens: the panel or the drawer (never both), and its heading. */
export const DRAWER_ID = 'home-hidden-panel';
export const DRAWER_TITLE = 'home-hidden-title';
/** The window width from which "Available blocks" is a drawer, not a panel under the header. */
export const DRAWER_MIN_WIDTH = 1100;

/**
 * Moves the focus, once the page is drawn again, to the first of `ids`
 * that exists and is enabled. A block that moved is a new place in the
 * page: the browser drops the focus, this puts it back.
 */
export async function focusFirst(...ids: string[]): Promise<void> {
	await tick();
	for (const id of ids) {
		const el = document.getElementById(id);
		if (el instanceof HTMLElement && !(el as HTMLButtonElement).disabled) {
			el.focus();
			return;
		}
	}
}
