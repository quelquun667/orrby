import { describe, expect, it } from 'vitest';
import { filterEntries, fold, sortEntries, type FileEntry } from './model.ts';

/*
 * What sorting and filtering 10,000 entries cost. The old way (a
 * `localeCompare` with options per comparison, a fold per entry per key
 * typed) is kept here to compare: the new one must give the same order and
 * the same rows; that is checked in every run.
 *
 * The timings depend on the machine and on what else it runs at the time (a
 * loaded build machine once took 5.5 s here), so they are only taken by
 * `npm run bench`, never in the test suite, where they could fail a build
 * that is right.
 */

/** Set by `npm run bench`. */
const BENCH = Boolean(process.env.ORRBY_BENCH);
/** Sorting 10,000 names the old way may take seconds on a busy machine: no tight limit. */
const SLOW_MS = 120_000;

function entries(count: number): FileEntry[] {
	const date = new Date(0);
	return Array.from({ length: count }, (_, i) => ({
		id: `n${i}`,
		spaceId: 1,
		parentId: null,
		mime: '',
		thumbnail: 'none' as const,
		kind: i % 20 === 0 ? ('folder' as const) : ('doc' as const),
		name: `Fichier ${(i * 7919) % count} Été ${i % 13}.txt`,
		bytes: i,
		format: 'TXT',
		modifiedAt: date,
		createdAt: date
	}));
}

function oldSort(list: readonly FileEntry[], locale: string): FileEntry[] {
	const byName = (a: FileEntry, b: FileEntry) =>
		a.name.localeCompare(b.name, locale, { numeric: true, sensitivity: 'base' });
	return list.toSorted((a, b) => {
		if ((a.kind === 'folder') !== (b.kind === 'folder')) return a.kind === 'folder' ? -1 : 1;
		return byName(a, b);
	});
}

function oldFilter(list: readonly FileEntry[], query: string): FileEntry[] {
	const needle = fold(query);
	return list.filter((e) => fold(e.name).includes(needle));
}

function time(run: () => void, times = 5): number {
	const spent: number[] = [];
	for (let i = 0; i < times; i++) {
		const start = performance.now();
		run();
		spent.push(performance.now() - start);
	}
	return spent.sort((a, b) => a - b)[Math.floor(times / 2)];
}

describe('sorting and filtering 10,000 entries', () => {
	const list = entries(10_000);

	it('gives the same order as the old comparison', { timeout: SLOW_MS }, () => {
		expect(sortEntries(list, 'name', 'asc', 'fr').map((e) => e.id)).toEqual(
			oldSort(list, 'fr').map((e) => e.id)
		);
	});

	it('keeps the same rows as the old filter', { timeout: SLOW_MS }, () => {
		filterEntries(list, 'ete');
		for (const query of ['ete 1', 'fichier 99', 'ÉTÉ', 'nothing like it']) {
			expect(filterEntries(list, query).map((e) => e.id)).toEqual(
				oldFilter(list, query).map((e) => e.id)
			);
		}
	});

	it.runIf(BENCH)(
		'is faster than the old way (timings written out)',
		{ timeout: SLOW_MS },
		() => {
			const sortNew = time(() => sortEntries(list, 'name', 'asc', 'fr'));
			const sortOld = time(() => oldSort(list, 'fr'));
			// The first key of a search folds every name; the next ones reuse them.
			filterEntries(list, 'ete');
			const filterNew = time(() => filterEntries(list, 'ete 1'));
			const filterOld = time(() => oldFilter(list, 'ete 1'));
			console.info(
				`10,000 entries, median of 5: sort by name ${sortOld.toFixed(1)} ms -> ${sortNew.toFixed(1)} ms; ` +
					`filter on a further key ${filterOld.toFixed(1)} ms -> ${filterNew.toFixed(1)} ms`
			);
			expect(sortNew).toBeLessThan(sortOld);
			expect(filterNew).toBeLessThan(filterOld);
		}
	);
});
