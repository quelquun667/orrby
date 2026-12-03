import { describe, expect, it } from 'vitest';
import { createMockFiles } from '#lib/mock/files.ts';
import {
	changeEntry,
	countByType,
	filterEntries,
	nextSort,
	removeEntry,
	renamedEntry,
	restoreEntry,
	sameEntries,
	selectionAfterRemoval,
	sortEntries,
	type FileEntry
} from './model.ts';

const NOW = new Date('2026-11-14T15:00:00Z');
const files = createMockFiles(NOW);

const names = (list: FileEntry[]) => list.map((e) => e.name);
const kinds = (list: FileEntry[]) => list.map((e) => e.kind === 'folder');

describe('createMockFiles', () => {
	it('is the folder of the mockups: 3 folders and 8 files', () => {
		expect(countByType(files)).toEqual({ folders: 3, files: 8 });
	});

	it('dates the entries from the given now', () => {
		const report = files.find((e) => e.id === 'rapport')!;
		expect(NOW.getTime() - report.modifiedAt!.getTime()).toBe(1600 * 60_000);
	});
});

describe('sortEntries', () => {
	for (const key of ['name', 'size', 'date'] as const) {
		for (const direction of ['asc', 'desc'] as const) {
			it(`keeps folders first when sorting by ${key} ${direction}`, () => {
				const flags = kinds(sortEntries(files, key, direction, 'en'));
				expect(flags).toEqual([
					true,
					true,
					true,
					false,
					false,
					false,
					false,
					false,
					false,
					false,
					false
				]);
			});
		}
	}

	it('sorts by name, ignoring case, with numbers in natural order', () => {
		const list = ['b10.txt', 'B2.txt', 'a.txt'].map((name, i): FileEntry => ({
			...files[3],
			id: String(i),
			name
		}));
		expect(names(sortEntries(list, 'name', 'asc', 'en'))).toEqual([
			'a.txt',
			'B2.txt',
			'b10.txt'
		]);
		expect(names(sortEntries(list, 'name', 'desc', 'en'))).toEqual([
			'b10.txt',
			'B2.txt',
			'a.txt'
		]);
	});

	it('sorts files by size and breaks ties by name', () => {
		const sorted = sortEntries(files, 'size', 'desc', 'en').filter((e) => e.kind !== 'folder');
		expect(sorted[0].id).toBe('montage');
		expect(sorted[1].id).toBe('sauvegarde');
		expect(sorted.at(-1)!.id).toBe('notes');
	});

	it('sorts by date, newest first when descending', () => {
		const sorted = sortEntries(files, 'date', 'desc', 'en').filter((e) => e.kind !== 'folder');
		expect(sorted[0].id).toBe('rapport');
		expect(sorted.at(-1)!.id).toBe('notes');
	});

	it('keeps folders A to Z when sorting by size', () => {
		const folders = sortEntries(files, 'size', 'desc', 'en').slice(0, 3);
		expect(names(folders)).toEqual(['Factures', 'Maquettes', 'Photos Lisbonne']);
	});

	it('sorts folders by date when the date order differs from the name order', () => {
		const at = (minutes: number) => new Date(NOW.getTime() - minutes * 60_000);
		// By name: Alpha, Bravo, Charlie. By date, oldest first: Alpha, Charlie, Bravo.
		const folders = [
			['alpha', 'Alpha', 300],
			['bravo', 'Bravo', 10],
			['charlie', 'Charlie', 100]
		].map(([id, name, ago]): FileEntry => ({
			...files[0],
			id: id as string,
			name: name as string,
			modifiedAt: at(ago as number)
		}));
		expect(names(sortEntries(folders, 'date', 'asc', 'en'))).toEqual([
			'Alpha',
			'Charlie',
			'Bravo'
		]);
		expect(names(sortEntries(folders, 'date', 'desc', 'en'))).toEqual([
			'Bravo',
			'Charlie',
			'Alpha'
		]);
		expect(names(sortEntries(folders, 'name', 'asc', 'en'))).toEqual([
			'Alpha',
			'Bravo',
			'Charlie'
		]);
	});

	it('does not change the list it is given', () => {
		const copy = [...files];
		sortEntries(files, 'size', 'desc', 'en');
		expect(files).toEqual(copy);
	});
});

describe('nextSort', () => {
	it('flips the direction of the current column', () => {
		expect(nextSort({ key: 'name', direction: 'asc' }, 'name')).toEqual({
			key: 'name',
			direction: 'desc'
		});
	});

	it('starts a new column with its natural direction', () => {
		expect(nextSort({ key: 'name', direction: 'desc' }, 'date')).toEqual({
			key: 'date',
			direction: 'desc'
		});
		expect(nextSort({ key: 'size', direction: 'desc' }, 'name')).toEqual({
			key: 'name',
			direction: 'asc'
		});
	});
});

describe('filterEntries', () => {
	it('matches without case or accents', () => {
		const withAccent: FileEntry = { ...files[0], id: 'x', name: 'Été 2026' };
		expect(filterEntries([withAccent], 'ete')).toHaveLength(1);
		expect(filterEntries([withAccent], 'ÉTÉ')).toHaveLength(1);
	});

	it('keeps everything for an empty query', () => {
		expect(filterEntries(files, '   ')).toHaveLength(files.length);
	});

	it('returns nothing when no name matches', () => {
		expect(filterEntries(files, 'zzz')).toEqual([]);
	});
});

describe('removeEntry and restoreEntry', () => {
	it('removes an entry and remembers its place', () => {
		const result = removeEntry(files, 'logo')!;
		expect(result.entries).toHaveLength(files.length - 1);
		expect(result.removed.index).toBe(5);
		expect(removeEntry(files, 'nope')).toBeNull();
	});

	it('puts the entry back at its place', () => {
		const { entries, removed } = removeEntry(files, 'logo')!;
		expect(restoreEntry(entries, removed)).toEqual(files);
	});

	it('appends when the list got shorter than the old place', () => {
		const { removed } = removeEntry(files, 'notes')!;
		const restored = restoreEntry(files.slice(0, 2), removed);
		expect(restored.at(-1)!.id).toBe('notes');
	});

	it('never duplicates an entry', () => {
		const { removed } = removeEntry(files, 'logo')!;
		expect(restoreEntry(files, removed)).toHaveLength(files.length);
	});
});

describe('selectionAfterRemoval', () => {
	it('clears the selection only for the removed entry', () => {
		expect(selectionAfterRemoval('a', 'a')).toBeNull();
		expect(selectionAfterRemoval('a', 'b')).toBe('a');
		expect(selectionAfterRemoval(null, 'b')).toBeNull();
	});
});

describe('changing a list in place', () => {
	const base = (id: string, name: string, kind: FileEntry['kind'] = 'doc'): FileEntry => ({
		id,
		spaceId: 1,
		parentId: null,
		mime: '',
		thumbnail: 'none',
		kind,
		name,
		bytes: 1,
		format: kind === 'folder' ? '' : 'TXT',
		modifiedAt: new Date(0),
		createdAt: new Date(0)
	});

	it('changeEntry copies the list with one entry changed, and returns the same list when nothing changes', () => {
		const list = [base('a', 'a.txt'), base('b', 'b.txt')];
		const next = changeEntry(list, 'b', (e) => ({ ...e, starred: true }));
		expect(next).not.toBe(list);
		expect(next[1].starred).toBe(true);
		expect(next[0]).toBe(list[0]);
		expect(list[1].starred).toBeUndefined();
		expect(changeEntry(list, 'zz', (e) => ({ ...e, starred: true }))).toBe(list);
		expect(changeEntry(list, 'a', (e) => e)).toBe(list);
	});

	it('renamedEntry follows the extension for a file and leaves a folder alone', () => {
		expect(renamedEntry(base('a', 'a.txt'), 'a.pdf')).toMatchObject({
			kind: 'pdf',
			format: 'PDF'
		});
		expect(renamedEntry(base('f', 'docs', 'folder'), 'docs.pdf')).toMatchObject({
			kind: 'folder',
			format: ''
		});
	});

	it('sameEntries sees a changed name, a star, a count or a date, and nothing else', () => {
		const a = [base('a', 'a.txt'), base('b', 'b.txt')];
		const copy = a.map((e) => ({ ...e, modifiedAt: new Date(e.modifiedAt!) }));
		expect(sameEntries(a, copy)).toBe(true);
		expect(sameEntries(a, copy.slice(1))).toBe(false);
		expect(sameEntries(a, [copy[0], { ...copy[1], name: 'c.txt' }])).toBe(false);
		expect(sameEntries(a, [copy[0], { ...copy[1], starred: true }])).toBe(false);
		expect(sameEntries(a, [copy[0], { ...copy[1], itemCount: 3 }])).toBe(false);
		expect(sameEntries(a, [copy[0], { ...copy[1], modifiedAt: new Date(5) }])).toBe(false);
	});
});
