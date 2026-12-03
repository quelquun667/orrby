import type { FileEntry } from './model.ts';

/** What a cached place has to hold: the entries on screen. The rest is the caller's. */
export interface Cacheable {
	entries: FileEntry[];
}

interface Slot<V> {
	view: V;
	/** When the list was last known to be true; 0 when something changed it behind the cache's back. */
	at: number;
}

/** How many places are kept. */
export const CACHE_PLACES = 20;

/** How many entries all the kept places hold at most: a folder of 10,000 files weighs a few MB. */
export const CACHE_ENTRIES = 30_000;

/** A list younger than this is shown as it is and not asked for again. */
export const FRESH_MS = 5000;

/**
 * The lists of the places already seen (folders, space roots, the recent
 * files, the favorites), most recently used last. A place that was seen opens
 * from here at once and is then refreshed in the background. Bounded by the
 * number of places and by the number of entries they hold in all.
 */
export class ViewCache<V extends Cacheable> {
	readonly #slots = new Map<string, Slot<V>>();
	readonly #now: () => number;

	constructor(now: () => number = Date.now) {
		this.#now = now;
	}

	get size(): number {
		return this.#slots.size;
	}

	/** The place's list and whether it is fresh; null when never seen. Reading makes it the most recent. */
	get(key: string): { view: V; fresh: boolean } | null {
		const slot = this.#slots.get(key);
		if (!slot) return null;
		this.#slots.delete(key);
		this.#slots.set(key, slot);
		return { view: slot.view, fresh: slot.at !== 0 && this.#now() - slot.at < FRESH_MS };
	}

	/** True when the place is kept and fresh (no request needed). Does not count as a use. */
	isFresh(key: string): boolean {
		const slot = this.#slots.get(key);
		return !!slot && slot.at !== 0 && this.#now() - slot.at < FRESH_MS;
	}

	/** Keeps a place's list; with `fresh` false, it shows at the next visit but is asked for again. */
	set(key: string, view: V, fresh = true): void {
		this.#slots.delete(key);
		this.#slots.set(key, { view, at: fresh ? this.#now() : 0 });
		this.#trim();
	}

	delete(key: string): void {
		this.#slots.delete(key);
	}

	clear(): void {
		this.#slots.clear();
	}

	/** Keeps the list but says it must be asked for again at the next visit. */
	markStale(match: (view: V) => boolean): void {
		for (const slot of this.#slots.values()) if (match(slot.view)) slot.at = 0;
	}

	/** Changes what every kept place holds besides its entries; `change` returns the same view when it has nothing to do. Freshness stays. */
	rewrite(change: (view: V) => V): void {
		for (const slot of this.#slots.values()) slot.view = change(slot.view);
	}

	/** Forgets the places `match` says. */
	drop(match: (view: V) => boolean): void {
		for (const [key, slot] of this.#slots) if (match(slot.view)) this.#slots.delete(key);
	}

	/**
	 * Changes the entries of every kept place. `change` returns the same array
	 * when it has nothing to do. A place that changed is not marked stale: the
	 * change is what the server just said.
	 */
	edit(change: (entries: FileEntry[], view: V) => FileEntry[]): void {
		for (const slot of this.#slots.values()) {
			const entries = change(slot.view.entries, slot.view);
			if (entries !== slot.view.entries) slot.view = { ...slot.view, entries };
		}
		this.#trim();
	}

	#trim(): void {
		let total = 0;
		for (const slot of this.#slots.values()) total += slot.view.entries.length;
		for (const key of this.#slots.keys()) {
			if (this.#slots.size <= CACHE_PLACES && total <= CACHE_ENTRIES) break;
			// The most recent place is kept even when it alone is over the limit.
			if (this.#slots.size === 1) break;
			total -= this.#slots.get(key)!.view.entries.length;
			this.#slots.delete(key);
		}
	}
}
