import { goto } from '$app/navigation';
import { resolve } from '$app/paths';
import { toast } from 'svelte-sonner';
import {
	action_undo,
	favorites_added,
	favorites_removed,
	toast_trashed
} from '#lib/paraglide/messages.js';
import { viewer } from '#lib/preview/viewer.svelte.ts';
import { shell } from '#lib/shell/shell.svelte.ts';
import { fileErrorMessage } from './errors.ts';
import { explorer, files, isProvisional } from './explorer.svelte.ts';
import { LEAVE_MS } from './files.svelte.ts';
import { openFileHref } from './nav.ts';
import { neighbourAfterRemoval, type FileEntry } from './model.ts';

/*
 * The quick gestures of the explorer: the ones that only move the selection,
 * the address or a piece of state, and that the rows and menus call while they
 * are drawn or on a click (star, trash). They import nothing heavy (no upload
 * queue, no conflict question, no zip), so the file pages keep them at opening
 * and they act at once; `actions.ts` re-exports them, and the gestures that
 * need more go through `actions-gate.ts`.
 */

/** How long the "moved to trash" toast waits for an Undo. */
export const UNDO_MS = 5000;

/**
 * A click on a row: select it. Ctrl or Cmd adds it to the picked rows, Shift
 * picks a range. On a phone a folder is entered, and a file opens its bottom sheet.
 */
export function pick(
	id: string,
	event?: Pick<MouseEvent, 'ctrlKey' | 'metaKey' | 'shiftKey'>
): void {
	if (event?.shiftKey) return files.checkRange(id);
	if (event?.ctrlKey || event?.metaKey) return files.toggleChecked(id);
	files.select(id);
	if (!shell.isPhone) return;
	const entry = files.entries.find((e) => e.id === id);
	if (entry?.kind === 'folder') openEntry(entry);
	else shell.sheetOpen = true;
}

/** Show the details of an entry, whichever form they take on this screen. */
export function showDetails(id: string): void {
	files.select(id);
	if (shell.isPhone) shell.sheetOpen = true;
	else shell.detailsOpen = true;
}

/** Open: a folder is entered (its address changes), a file opens in the viewer. */
export function openEntry(entry: FileEntry): void {
	// A new folder the server has not made yet has no page to open.
	if (isProvisional(entry.id)) return;
	if (entry.kind === 'folder') {
		shell.sheetOpen = false;
		void goto(resolve('/(app)/files/[id]', { id: entry.id }));
	} else {
		shell.sheetOpen = false;
		viewer.open(entry.id);
	}
}

/** From a collection: the folder an entry is in, with the entry picked (or a file opened). */
export function showInFolder(entry: FileEntry): void {
	const place = explorer.places[entry.id];
	if (!place) return;
	shell.sheetOpen = false;
	// openFileHref builds the address with resolve() (nav.ts), then adds ?open=.
	// eslint-disable-next-line svelte/no-navigation-without-resolve
	void goto(openFileHref({ id: entry.spaceId, kind: place.spaceKind }, entry));
}

/** Moves the selection to a folder: the dialog (MoveDialog) asks which one. */
export function startMove(id: string, ids: readonly string[] = [id]): void {
	if (isProvisional(id)) return;
	shell.sheetOpen = false;
	const active = typeof document === 'undefined' ? null : document.activeElement;
	shell.moving = {
		id,
		ids: ids.filter((other) => !isProvisional(other)),
		opener: active instanceof HTMLElement && active !== document.body ? active : null
	};
}

/** Starts the download of a file: the browser follows the link, nothing is read into memory. */
export function download(id: string): void {
	const link = document.createElement('a');
	link.href = explorer.api.downloadUrl(id);
	link.download = '';
	link.click();
}

/**
 * Stars the entries, or unstars them when all of them are starred already
 * (the menu, the details and the selection bar say which).
 */
export async function toggleFavorite(entries: readonly FileEntry[]): Promise<void> {
	if (entries.length === 0) return;
	const on = !entries.every((entry) => entry.starred);
	const count = entries.length;
	try {
		await explorer.setFavorite(
			entries.map((entry) => entry.id),
			on
		);
		toast((on ? favorites_added : favorites_removed)({ count }));
	} catch (error) {
		toast.error(fileErrorMessage(error));
	}
}

/**
 * The row that left took the focus with it: once it is gone, the next row has
 * it (the previous one at the end), unless the focus went somewhere else.
 */
function focusRowAfterLeave(id: string | null): void {
	if (id === null || typeof document === 'undefined') return;
	setTimeout(() => {
		const active = document.activeElement;
		if (active && active !== document.body && active.isConnected) return;
		document.querySelector<HTMLElement>(`[data-entry-id="${CSS.escape(id)}"]`)?.focus();
	}, LEAVE_MS + 50);
}

/** Delete: the row slides out, a toast offers to put it back. */
export async function trash(id: string): Promise<void> {
	shell.sheetOpen = false;
	const next = neighbourAfterRemoval(
		files.visible.map((entry) => entry.id),
		id
	);
	try {
		const undo = await explorer.trash(id);
		if (!undo) return;
		focusRowAfterLeave(next);
		toast(toast_trashed(), {
			duration: UNDO_MS,
			action: {
				label: action_undo(),
				onClick: () => void undo().catch((error) => toast.error(fileErrorMessage(error)))
			}
		});
	} catch (error) {
		toast.error(fileErrorMessage(error));
	}
}
