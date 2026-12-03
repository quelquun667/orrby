import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { ARRIVE_MS, FilesStore } from './files.svelte.ts';

/* The mark on the row that just arrived ("Show" on a finished task). */
describe('FilesStore.arrive', () => {
	beforeEach(() => vi.useFakeTimers());
	afterEach(() => vi.useRealTimers());

	it('marks the row, then lets it go', () => {
		const store = new FilesStore([], () => 'en');
		store.arrive('r1');
		expect(store.arrivedId).toBe('r1');
		vi.advanceTimersByTime(ARRIVE_MS - 1);
		expect(store.arrivedId).toBe('r1');
		vi.advanceTimersByTime(1);
		expect(store.arrivedId).toBeNull();
	});

	it('moves the mark to a later row without the first one clearing it early', () => {
		const store = new FilesStore([], () => 'en');
		store.arrive('r1');
		vi.advanceTimersByTime(ARRIVE_MS - 100);
		store.arrive('r2');
		vi.advanceTimersByTime(200);
		expect(store.arrivedId).toBe('r2');
		vi.advanceTimersByTime(ARRIVE_MS);
		expect(store.arrivedId).toBeNull();
	});
});
