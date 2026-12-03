import { api as realApi } from '#lib/api/index.ts';
import type { Api, FileNode, PathItem, TrashItem } from '#lib/api/types.ts';
import { loadFailure, type LoadFailure } from './errors.ts';
import { explorer } from './explorer.svelte.ts';
import { spaces as realSpaces, type SpacesStore } from './spaces.svelte.ts';

/** "My files / Factures": where a trashed item was, from the space root down. */
export function trashLocation(rootLabel: string, path: readonly PathItem[]): string {
	return [rootLabel, ...path.map((item) => item.name)].join(' / ');
}

/** The trash page: the items, and what can be done to them. */
export class TrashStore {
	status = $state<'loading' | 'ready' | 'error'>('loading');
	failure = $state<LoadFailure>('other');
	items = $state.raw<TrashItem[]>([]);

	readonly #api: Api;
	readonly #spaces: SpacesStore;
	readonly #onRestored: (node: FileNode) => void;

	/** `onRestored` is told where an item came back to (the explorer keeps lists of folders). */
	constructor(api: Api, spaces: SpacesStore, onRestored: (node: FileNode) => void = () => {}) {
		this.#api = api;
		this.#spaces = spaces;
		this.#onRestored = onRestored;
	}

	async load(): Promise<void> {
		this.status = 'loading';
		try {
			this.items = (await this.#api.listTrash()).items;
			this.status = 'ready';
		} catch (error) {
			this.failure = loadFailure(error);
			this.status = 'error';
		}
	}

	/**
	 * Puts an item back; it goes where it was, or to the root if that folder is gone.
	 * Resolves with how many files of a folder stayed in the trash, their type refused
	 * in the space now: they are listed again, each on its own.
	 */
	async restore(id: string): Promise<number> {
		const { node, keptInTrash = 0 } = await this.#api.restoreNode(id);
		this.#onRestored(node);
		this.items = this.items.filter((item) => item.id !== id);
		this.#refreshSpaces();
		if (keptInTrash > 0) {
			try {
				this.items = (await this.#api.listTrash()).items;
			} catch {
				// The restore is done; the list is read again at the next visit.
			}
		}
		return keptInTrash;
	}

	async deleteForever(id: string): Promise<void> {
		await this.#api.deleteForever(id);
		this.items = this.items.filter((item) => item.id !== id);
		this.#refreshSpaces();
	}

	async empty(): Promise<void> {
		await this.#api.emptyTrash();
		this.items = [];
		this.#refreshSpaces();
	}

	#refreshSpaces(): void {
		this.#spaces.changed();
	}
}

export const trashStore = new TrashStore(realApi, realSpaces, (node) => explorer.restored(node));
