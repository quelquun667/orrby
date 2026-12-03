import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { ApiError } from '#lib/api/client.ts';
import type { SearchResponse } from '#lib/api/types.ts';
import { SEARCH_DEBOUNCE_MS, SEARCH_LIMIT } from './model.ts';
import { PaletteSearch } from './search.svelte.ts';

/*
 * The live search of the palette: the pause before a request, the request a
 * newer keystroke cancels, and an answer that arrives late being ignored.
 */
const answer = (name: string): SearchResponse => ({
	folders: [],
	files: [
		{
			id: name,
			spaceId: 1,
			parentId: null,
			name,
			isDir: false,
			size: 1,
			mime: 'text/plain',
			thumbnail: 'none',
			createdAt: '',
			modifiedAt: '',
			spaceName: 'Alex',
			spaceKind: 'personal',
			path: []
		}
	],
	addons: [],
	unavailable: [],
	nextCursor: null
});

interface Call {
	q: string;
	signal: AbortSignal;
	resolve: (value: SearchResponse) => void;
	reject: (error: unknown) => void;
}

let calls: Call[] = [];
let online = true;
const api = {
	search: vi.fn(
		(q: string, options?: { signal?: AbortSignal; limit?: number }) =>
			new Promise<SearchResponse>((resolve, reject) => {
				calls.push({ q, signal: options!.signal!, resolve, reject });
			})
	)
};
const make = () => new PaletteSearch(api, () => online);

beforeEach(() => {
	vi.useFakeTimers();
	calls = [];
	online = true;
	api.search.mockClear();
});
afterEach(() => vi.useRealTimers());

describe('PaletteSearch', () => {
	it('asks nothing under 2 characters', async () => {
		const search = make();
		search.setQuery('a');
		await vi.advanceTimersByTimeAsync(1000);
		expect(api.search).not.toHaveBeenCalled();
		expect(search.status).toBe('idle');
	});

	it('waits for the pause, then asks once with the trimmed query and a limit', async () => {
		const search = make();
		search.setQuery('re');
		search.setQuery('rep');
		search.setQuery(' repo ');
		expect(search.status).toBe('loading');
		await vi.advanceTimersByTimeAsync(SEARCH_DEBOUNCE_MS - 1);
		expect(api.search).not.toHaveBeenCalled();
		await vi.advanceTimersByTimeAsync(1);
		expect(api.search).toHaveBeenCalledTimes(1);
		expect(api.search).toHaveBeenCalledWith('repo', {
			limit: SEARCH_LIMIT,
			signal: expect.any(AbortSignal)
		});
	});

	it('aborts the request in flight when the query changes', async () => {
		const search = make();
		search.setQuery('rep');
		await vi.advanceTimersByTimeAsync(SEARCH_DEBOUNCE_MS);
		expect(calls[0].signal.aborted).toBe(false);
		search.setQuery('repo');
		expect(calls[0].signal.aborted).toBe(true);
	});

	it('ignores the answer of a request that was replaced', async () => {
		const search = make();
		search.setQuery('rep');
		await vi.advanceTimersByTimeAsync(SEARCH_DEBOUNCE_MS);
		search.setQuery('repo');
		await vi.advanceTimersByTimeAsync(SEARCH_DEBOUNCE_MS);
		calls[1].resolve(answer('new'));
		await vi.advanceTimersByTimeAsync(0);
		calls[0].resolve(answer('old'));
		await vi.advanceTimersByTimeAsync(0);
		expect(search.response?.files[0].name).toBe('new');
		expect(search.status).toBe('ready');
	});

	it('does not show an error for a request it cancelled itself', async () => {
		const search = make();
		search.setQuery('rep');
		await vi.advanceTimersByTimeAsync(SEARCH_DEBOUNCE_MS);
		search.setQuery('');
		calls[0].reject(new ApiError(0, 'network', 'aborted'));
		await vi.advanceTimersByTimeAsync(0);
		expect(search.status).toBe('idle');
	});

	it('keeps the last answer on screen while the next one loads, and drops it under 2 characters', async () => {
		const search = make();
		search.setQuery('rep');
		await vi.advanceTimersByTimeAsync(SEARCH_DEBOUNCE_MS);
		calls[0].resolve(answer('one'));
		await vi.advanceTimersByTimeAsync(0);
		search.setQuery('repo');
		expect(search.status).toBe('loading');
		expect(search.response?.files[0].name).toBe('one');
		search.setQuery('r');
		expect(search.response).toBeNull();
	});

	it('says error when the request fails online, offline when the network is gone', async () => {
		const search = make();
		search.setQuery('rep');
		await vi.advanceTimersByTimeAsync(SEARCH_DEBOUNCE_MS);
		calls[0].reject(new ApiError(500, 'unknown', 'boom'));
		await vi.advanceTimersByTimeAsync(0);
		expect(search.status).toBe('error');

		online = false;
		search.setQuery('repo');
		expect(search.status).toBe('offline');
		await vi.advanceTimersByTimeAsync(1000);
		expect(api.search).toHaveBeenCalledTimes(1);
	});

	it('retry asks again at once', async () => {
		const search = make();
		search.setQuery('rep');
		await vi.advanceTimersByTimeAsync(SEARCH_DEBOUNCE_MS);
		calls[0].reject(new ApiError(500, 'unknown', 'boom'));
		await vi.advanceTimersByTimeAsync(0);
		search.retry();
		expect(api.search).toHaveBeenCalledTimes(2);
		calls[1].resolve(answer('ok'));
		await vi.advanceTimersByTimeAsync(0);
		expect(search.status).toBe('ready');
	});

	it('reset forgets everything and cancels the request', async () => {
		const search = make();
		search.setQuery('rep');
		await vi.advanceTimersByTimeAsync(SEARCH_DEBOUNCE_MS);
		search.reset();
		expect(calls[0].signal.aborted).toBe(true);
		expect(search.query).toBe('');
		expect(search.status).toBe('idle');
	});
});
