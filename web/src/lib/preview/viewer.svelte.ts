import { explorer, files } from '#lib/files/explorer.svelte.ts';
import type { FilesStore } from '#lib/files/files.svelte.ts';
import type { FileEntry } from '#lib/files/model.ts';
import { neighbours, previewable } from './reader.ts';

/** The row of a file in the list, to give the focus back to when the viewer closes. */
export function focusRow(id: string | null): void {
	if (id === null || typeof document === 'undefined') return;
	document.querySelector<HTMLElement>(`[data-entry-id="${CSS.escape(id)}"]`)?.focus();
}

/**
 * The full-screen viewer: which file of the folder on screen is open, and the
 * files either side of it. It reads the explorer's list, so a renamed file
 * keeps its place and a deleted one hands over to its neighbour.
 */
export class ViewerState {
	/** The file shown; null when the viewer is closed. */
	openId = $state<string | null>(null);
	/** The details panel of the viewer. */
	detailsOpen = $state(false);

	readonly #files: FilesStore;
	readonly #ready: () => boolean;

	/** The files the arrows walk through: the list as sorted and searched, folders left out. */
	readonly list: FileEntry[];
	readonly entry: FileEntry | null;
	readonly index: number;
	readonly nav: { previous: string | null; next: string | null };

	/** `files`: the list on screen; `ready`: whether that list is loaded (an empty one while loading is not "gone"). */
	constructor(files: FilesStore, ready: () => boolean) {
		this.#files = files;
		this.#ready = ready;
		this.list = $derived(previewable(files.visible));
		this.entry = $derived(this.list.find((e) => e.id === this.openId) ?? null);
		this.index = $derived(this.list.findIndex((e) => e.id === this.openId));
		this.nav = $derived(
			this.openId === null
				? { previous: null, next: null }
				: neighbours(
						this.list.map((e) => e.id),
						this.openId
					)
		);
	}

	/** Where to go if the file on screen leaves the list (kept from the last time it was there). */
	#heir: string | null = null;

	open(id: string): void {
		this.openId = id;
		this.#files.select(id);
	}

	/**
	 * A file asked for by the address (`?open=<id>`, a card of the home page):
	 * opened in the viewer when it has a preview, otherwise selected. Either way
	 * the files picked before (a multi-selection) are let go. Null when the file
	 * is not in the folder on screen.
	 */
	reveal(id: string): 'viewer' | 'selected' | null {
		if (this.list.some((entry) => entry.id === id)) {
			this.open(id);
			return 'viewer';
		}
		if (this.#files.visible.some((entry) => entry.id === id)) {
			this.#files.select(id);
			return 'selected';
		}
		return null;
	}

	/** Closes the viewer; the selection stays on the last file shown. */
	close(): void {
		this.openId = null;
		this.#heir = null;
	}

	/** To the neighbour on one side; false at the edge of the folder. */
	step(side: 'previous' | 'next'): boolean {
		const id = this.nav[side];
		if (id === null) return false;
		this.open(id);
		return true;
	}

	/**
	 * Called whenever the list changes: remembers the neighbour to fall back
	 * on, and when the file is gone (deleted) moves to it, or closes.
	 */
	follow(): void {
		if (this.openId === null || !this.#ready()) return;
		if (this.entry) {
			this.#heir = this.nav.next ?? this.nav.previous;
			return;
		}
		const heir = this.#heir;
		if (heir !== null && this.list.some((entry) => entry.id === heir)) this.open(heir);
		else this.close();
	}
}

export const viewer = new ViewerState(files, () => explorer.status === 'ready');
