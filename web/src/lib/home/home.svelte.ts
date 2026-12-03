import { api } from '#lib/api/index.ts';
import type { Api, HomeResponse } from '#lib/api/types.ts';

/** How many recent files the home page asks for. */
export const HOME_RECENT = 6;

/** The home page's data: one GET /home, loaded again on "Retry". */
export class HomeState {
	status = $state<'loading' | 'error' | 'ready'>('loading');
	data = $state<HomeResponse | null>(null);

	readonly #api: Pick<Api, 'home'>;
	#token = 0;

	constructor(source: Pick<Api, 'home'> = api) {
		this.#api = source;
	}

	async load(): Promise<void> {
		const token = ++this.#token;
		this.status = 'loading';
		try {
			const data = await this.#api.home(HOME_RECENT);
			if (token !== this.#token) return;
			this.data = data;
			this.status = 'ready';
		} catch {
			if (token !== this.#token) return;
			this.status = 'error';
		}
	}
}
