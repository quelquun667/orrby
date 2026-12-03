import { describe, expect, it } from 'vitest';
import { CACHE_ENTRIES, CACHE_PLACES, FRESH_MS, ViewCache } from './cache.ts';
import type { FileEntry } from './model.ts';

function entry(id: string): FileEntry {
	const date = new Date(0);
	return {
		id,
		spaceId: 1,
		parentId: null,
		mime: '',
		thumbnail: 'none',
		kind: 'doc',
		name: id,
		bytes: 1,
		format: '',
		modifiedAt: date,
		createdAt: date
	};
}

const view = (...ids: string[]) => ({ entries: ids.map(entry) });

describe('ViewCache', () => {
	it('keeps at most CACHE_PLACES places and drops the least recently used', () => {
		const cache = new ViewCache<{ entries: FileEntry[] }>();
		for (let i = 0; i < CACHE_PLACES + 5; i++) cache.set(`p${i}`, view('a'));
		expect(cache.size).toBe(CACHE_PLACES);
		expect(cache.get('p0')).toBeNull();
		expect(cache.get(`p${CACHE_PLACES + 4}`)).not.toBeNull();
	});

	it('counts a read as a use', () => {
		const cache = new ViewCache<{ entries: FileEntry[] }>();
		for (let i = 0; i < CACHE_PLACES; i++) cache.set(`p${i}`, view('a'));
		cache.get('p0');
		cache.set('new', view('a'));
		expect(cache.get('p0')).not.toBeNull();
		expect(cache.get('p1')).toBeNull();
	});

	it('is bounded by the number of entries too, and keeps the newest place even when it is big', () => {
		const cache = new ViewCache<{ entries: FileEntry[] }>();
		const big = Array.from({ length: CACHE_ENTRIES * 0.6 }, (_, i) => `e${i}`);
		cache.set('one', view(...big));
		cache.set('two', view(...big));
		expect(cache.get('one')).toBeNull();
		expect(cache.get('two')).not.toBeNull();
		cache.set('huge', view(...big, ...big));
		expect(cache.size).toBe(1);
		expect(cache.get('huge')).not.toBeNull();
	});

	it('says a place is fresh for a while, then stale; a stale mark asks for it again', () => {
		let now = 1000;
		const cache = new ViewCache<{ entries: FileEntry[] }>(() => now);
		cache.set('a', view('x'));
		expect(cache.get('a')!.fresh).toBe(true);
		expect(cache.isFresh('a')).toBe(true);
		now += FRESH_MS;
		expect(cache.get('a')!.fresh).toBe(false);
		cache.set('a', view('x'));
		cache.markStale(() => true);
		expect(cache.get('a')).toMatchObject({ fresh: false });
		expect(cache.get('a')!.view.entries).toHaveLength(1);
		expect(cache.isFresh('nothing')).toBe(false);
	});

	it('edits every place, and only those the change touches', () => {
		const cache = new ViewCache<{ entries: FileEntry[] }>();
		cache.set('a', view('x', 'y'));
		cache.set('b', view('z'));
		const before = cache.get('b')!.view;
		cache.edit((entries) => (entries.some((e) => e.id === 'x') ? entries.slice(1) : entries));
		expect(cache.get('a')!.view.entries.map((e) => e.id)).toEqual(['y']);
		expect(cache.get('b')!.view).toBe(before);
	});
});
