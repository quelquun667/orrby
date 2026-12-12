/*
 * The context menu of the empty part of the file list (#98), as a pure
 * decision so it is tested without a browser: which entries it offers, in
 * which order. The component (EmptyMenu.svelte) only draws them.
 */

export type EmptyMenuKey =
	'new-folder' | 'send-files' | 'send-folder' | 'paste' | 'separator' | 'select-all' | 'refresh';

export interface EmptyMenuItem {
	key: EmptyMenuKey;
	/** Drawn but not pressable (Paste with nothing to paste). */
	disabled?: boolean;
}

/** Where the list is: a folder, or a collection (recent files, favorites) that has no folder to write in. */
export type EmptyMenuPlace = 'folder' | 'collection';

/**
 * The entries of the menu. In a folder the person can change, New folder,
 * Upload files, Upload a folder and Paste come first (Paste is disabled while
 * Orrby's clipboard is empty); then Select all and Refresh. Without the right
 * to write, the first four are absent; in a collection there is no folder, so
 * only the last two stay. `canUpload` is the right to send files, which a drop
 * box gives without the right to change things; it follows `canWrite` when
 * not given.
 */
export function emptyMenuItems(
	place: EmptyMenuPlace,
	canWrite: boolean,
	clipCount: number,
	canUpload: boolean = canWrite
): EmptyMenuItem[] {
	const items: EmptyMenuItem[] = [];
	if (place === 'folder') {
		if (canWrite) items.push({ key: 'new-folder' });
		if (canUpload) items.push({ key: 'send-files' }, { key: 'send-folder' });
		if (canWrite) items.push({ key: 'paste', disabled: clipCount === 0 });
	}
	if (items.length > 0) items.push({ key: 'separator' });
	items.push({ key: 'select-all' }, { key: 'refresh' });
	return items;
}

/** "Ctrl+C", or "⌘C" on Apple platforms: the hint beside Copy and Cut. */
export function shortcutHint(letter: string, platform: string): string {
	return /mac|iphone|ipad/i.test(platform) ? `⌘${letter}` : `Ctrl+${letter}`;
}

/**
 * Whether the right click was made in a text field: there the browser's own
 * menu (cut, copy, paste, spelling) stays, never Orrby's.
 */
export function keepsBrowserMenu(target: EventTarget | null): boolean {
	const { isContentEditable, tagName } = (target ?? {}) as {
		isContentEditable?: boolean;
		tagName?: string;
	};
	return Boolean(isContentEditable) || ['INPUT', 'TEXTAREA', 'SELECT'].includes(tagName ?? '');
}

/**
 * Whether the "Paste" bar of a phone is drawn: Orrby holds something, a
 * folder is open (not a collection) and the person can write in it.
 */
export function pasteBarShown(state: {
	clipCount: number;
	inCollection: boolean;
	canWrite: boolean;
}): boolean {
	return state.clipCount > 0 && !state.inCollection && state.canWrite;
}
