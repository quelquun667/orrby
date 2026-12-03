import { api as realApi } from '#lib/api/index.ts';
import type { Api, Space } from '#lib/api/types.ts';
import type { UploadTarget } from '#lib/upload/index.ts';

/** The first personal space of a list (the server sends it first). */
export function personalSpace(spaces: readonly Space[]): Space | null {
	return spaces.find((space) => space.kind === 'personal') ?? null;
}

/** Where the home page's "Upload" puts files: the root of "My files". Null until the spaces are known. */
export function personalRoot(spaces: readonly Space[]): UploadTarget | null {
	const space = personalSpace(spaces);
	return space ? { spaceId: space.id, parentId: null } : null;
}

/** Changes that come close together are one look at the server, this long after the last. */
export const SPACES_CHANGE_DEBOUNCE_MS = 300;

/**
 * The spaces the person can open, for the sidebar (the spaces, the storage
 * gauge) and for finding "My files". Loaded once, refreshed after anything
 * that changes the bytes used: `changed()` for a change that may come in a
 * burst (one file of a folder of 2,000), `refresh()` to look at once.
 */
export class SpacesStore {
	list = $state.raw<Space[]>([]);
	loaded = $state(false);
	readonly #api: Api;
	#loading: Promise<void> | null = null;
	#timer: ReturnType<typeof setTimeout> | undefined;
	// Answers can arrive out of order: only one newer than the one on screen is shown.
	#asked = 0;
	#shown = 0;

	constructor(api: Api) {
		this.#api = api;
	}

	personal = $derived(personalSpace(this.list));

	/** Asks the server once; later calls reuse the answer. */
	load(): Promise<void> {
		this.#loading ??= this.refresh();
		return this.#loading;
	}

	/**
	 * Something changed the bytes used (a file arrived, was deleted for good,
	 * the trash was emptied...): looks again once the changes stop, so a burst
	 * costs one request. A failure keeps what is shown.
	 */
	changed(): void {
		clearTimeout(this.#timer);
		this.#timer = setTimeout(() => {
			this.#timer = undefined;
			void this.refresh().catch(() => {});
		}, SPACES_CHANGE_DEBOUNCE_MS);
	}

	/** Asks again. A failure keeps what is shown and lets the next `load` retry. */
	async refresh(): Promise<void> {
		const asked = ++this.#asked;
		try {
			const { spaces } = await this.#api.listSpaces();
			// An older answer that arrives after a newer one would bring back old numbers.
			if (asked > this.#shown) {
				this.#shown = asked;
				this.list = spaces;
				// An answer for a person who has left must not mark the next one as loaded.
				this.loaded = true;
			}
		} catch (error) {
			this.#loading = null;
			throw error;
		}
	}

	/** Forgets everything (another person signs in). */
	reset(): void {
		clearTimeout(this.#timer);
		this.#timer = undefined;
		// What is still on its way belongs to the person who left.
		this.#shown = this.#asked;
		this.list = [];
		this.loaded = false;
		this.#loading = null;
	}
}

export const spaces = new SpacesStore(realApi);
