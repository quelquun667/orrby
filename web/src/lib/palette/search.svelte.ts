import { api as realApi } from '#lib/api/index.ts';
import type { Api, SearchResponse } from '#lib/api/types.ts';
import { connection } from '#lib/shell/online.svelte.ts';
import { isSearchable, SEARCH_DEBOUNCE_MS, SEARCH_LIMIT } from './model.ts';

/** idle: nothing to search; loading: a request is due or in flight; error: it failed; offline: no network. */
export type SearchStatus = 'idle' | 'loading' | 'ready' | 'error' | 'offline';

/**
 * The live search of the palette. Each change of the query cancels the request
 * before it and, from 2 characters, asks again after a short pause, so a
 * burst of keystrokes makes one request. The answer of a request that was
 * replaced never shows, even if it arrives late.
 */
export class PaletteSearch {
	query = $state('');
	status = $state<SearchStatus>('idle');
	/** The last answer; it stays on screen while the next one loads. */
	response = $state.raw<SearchResponse | null>(null);

	readonly #api: Pick<Api, 'search'>;
	readonly #online: () => boolean;
	#timer: ReturnType<typeof setTimeout> | undefined;
	#controller: AbortController | null = null;

	constructor(api: Pick<Api, 'search'>, online: () => boolean = () => connection.online) {
		this.#api = api;
		this.#online = online;
	}

	setQuery(query: string): void {
		this.query = query;
		this.#cancel();
		if (!isSearchable(query)) {
			this.response = null;
			this.status = 'idle';
			return;
		}
		if (!this.#online()) {
			this.status = 'offline';
			return;
		}
		this.status = 'loading';
		this.#timer = setTimeout(() => void this.#run(query.trim()), SEARCH_DEBOUNCE_MS);
	}

	/** Asks again at once (the Retry button, or the network coming back). */
	retry(): void {
		if (!isSearchable(this.query)) return;
		this.#cancel();
		if (!this.#online()) {
			this.status = 'offline';
			return;
		}
		this.status = 'loading';
		void this.#run(this.query.trim());
	}

	/** Forgets the query and the answer (the palette closed). */
	reset(): void {
		this.#cancel();
		this.query = '';
		this.response = null;
		this.status = 'idle';
	}

	#cancel(): void {
		clearTimeout(this.#timer);
		this.#controller?.abort();
		this.#controller = null;
	}

	async #run(query: string): Promise<void> {
		const controller = new AbortController();
		this.#controller = controller;
		try {
			const response = await this.#api.search(query, {
				limit: SEARCH_LIMIT,
				signal: controller.signal
			});
			if (controller.signal.aborted) return;
			this.response = response;
			this.status = 'ready';
		} catch {
			if (controller.signal.aborted) return;
			this.response = null;
			this.status = this.#online() ? 'error' : 'offline';
		}
	}
}

export const paletteSearch = new PaletteSearch(realApi);
