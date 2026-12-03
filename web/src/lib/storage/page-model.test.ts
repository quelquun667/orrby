import { describe, expect, it } from 'vitest';
import type {
	DuplicateGroup,
	HistoryUsage,
	PlacedNode,
	StorageFolderResponse
} from '#lib/api/types.ts';
import {
	canPick,
	crumbs,
	extensionOf,
	extensionTotals,
	formatShare,
	groupKey,
	historyUsageView,
	keepOnly,
	onlyExtension,
	prunePicks,
	safePicks,
	share,
	usedCategories
} from './page-model.ts';

function copy(id: string, name = 'a.pdf'): PlacedNode {
	return {
		id,
		spaceId: 1,
		parentId: null,
		name,
		isDir: false,
		size: 10,
		mime: 'application/pdf',
		thumbnail: 'none',
		createdAt: '2024-01-01T00:00:00Z',
		modifiedAt: '2024-01-01T00:00:00Z',
		spaceName: 'Alex',
		spaceKind: 'personal',
		path: []
	};
}

const group = (ids: string[], sha = 'aa'): DuplicateGroup => ({
	sha256: sha,
	size: 10,
	wastedBytes: 10 * (ids.length - 1),
	copies: ids.map((id) => copy(id))
});

describe('the duplicates rule', () => {
	it('never lets the last copy that is not ticked be ticked', () => {
		const g = group(['a', 'b', 'c']);
		expect(canPick(g, [], 'a')).toBe(true);
		expect(canPick(g, ['a'], 'b')).toBe(true);
		// Two of three ticked: the third is the one that stays.
		expect(canPick(g, ['a', 'b'], 'c')).toBe(false);
		// A ticked one can always be unticked, and an unknown id is refused.
		expect(canPick(g, ['a', 'b'], 'a')).toBe(true);
		expect(canPick(g, [], 'zzz')).toBe(false);
	});

	it('refuses to tick anything in a group of one copy', () => {
		expect(canPick(group(['a']), [], 'a')).toBe(false);
	});

	it('"keep this one" ticks every other copy and never the kept one', () => {
		const g = group(['a', 'b', 'c']);
		expect(keepOnly(g, 'b')).toEqual(['a', 'c']);
		expect(keepOnly(g, 'zzz')).toEqual([]);
	});

	it('sends at most all but one copy, whatever was ticked', () => {
		const g = group(['a', 'b', 'c']);
		expect(safePicks(g, ['c', 'a'])).toEqual(['a', 'c']);
		// Every copy ticked (a stale tick): the oldest copy stays.
		expect(safePicks(g, ['a', 'b', 'c'])).toEqual(['b', 'c']);
		// Copies no longer in the group are dropped.
		expect(safePicks(g, ['gone', 'b'])).toEqual(['b']);
	});

	it('drops the ticks of groups and copies that are gone', () => {
		const a = group(['a', 'b'], 'aa');
		const b = group(['c', 'd'], 'bb');
		const picks = { [groupKey(a)]: ['a'], [groupKey(b)]: ['c', 'x'] };
		expect(prunePicks([b], picks)).toEqual({ [groupKey(b)]: ['c'] });
		expect(prunePicks([], picks)).toEqual({});
	});
});

describe('numbers of the report', () => {
	it('reads an extension like the server: lower case, none for a dot name', () => {
		expect(extensionOf('Photo.JPG')).toBe('jpg');
		expect(extensionOf('archive.tar.gz')).toBe('gz');
		expect(extensionOf('.bashrc')).toBe('');
		expect(extensionOf('Makefile')).toBe('');
	});

	it('filters a list on an extension, "" being the files without one', () => {
		const files = [copy('1', 'a.pdf'), copy('2', 'b.PDF'), copy('3', 'c'), copy('4', 'd.zip')];
		expect(onlyExtension(files, 'pdf').map((f) => f.id)).toEqual(['1', '2']);
		expect(onlyExtension(files, '').map((f) => f.id)).toEqual(['3']);
		expect(onlyExtension(files, null)).toHaveLength(4);
	});

	it('adds the extensions up and keeps shares between 0 and 1', () => {
		expect(
			extensionTotals([
				{ extension: 'a', files: 2, bytes: 30 },
				{ extension: 'b', files: 1, bytes: 5 }
			])
		).toEqual({ files: 3, bytes: 35 });
		expect(share(5, 20)).toBe(0.25);
		expect(share(5, 0)).toBe(0);
		expect(share(50, 20)).toBe(1);
	});

	it('keeps the categories that hold something', () => {
		const rows = usedCategories({
			categories: [
				{ category: 'image', bytes: 5, files: 1 },
				{ category: 'video', bytes: 0, files: 0 },
				{ category: 'trash', bytes: 0, files: 2 }
			]
		});
		expect(rows.map((r) => r.category)).toEqual(['image', 'trash']);
	});

	it('builds the breadcrumb from the space down to the folder', () => {
		expect(crumbs('Alex', null)).toEqual([{ id: null, name: 'Alex' }]);
		const response = {
			path: [{ id: 'p1', name: 'A' }],
			folder: { id: 'f2', name: 'B' }
		} as unknown as StorageFolderResponse;
		expect(crumbs('Alex', response)).toEqual([
			{ id: null, name: 'Alex' },
			{ id: 'p1', name: 'A' },
			{ id: 'f2', name: 'B' }
		]);
	});
});

describe('formatShare', () => {
	it('never reads 0 % for a file that exists: a few KB among gigabytes read "< 1 %"', () => {
		expect(formatShare(4_000, 5_000_000_000, 'en')).toBe('< 1%');
		expect(formatShare(4_000, 5_000_000_000, 'fr')).toMatch(/^< 1\s%$/u);
		expect(formatShare(4_000, 5_000_000_000, 'en', 1)).toBe('< 0.1%');
	});

	it('reads 0 % for nothing, and the rounded share otherwise', () => {
		expect(formatShare(0, 100, 'en')).toBe('0%');
		expect(formatShare(0, 0, 'en')).toBe('0%');
		expect(formatShare(1, 100, 'en')).toBe('1%');
		expect(formatShare(5, 1000, 'en', 1)).toBe('0.5%');
		expect(formatShare(100, 100, 'en')).toBe('100%');
	});

	it('never reads 100 % while something is left: 99.6 % reads "> 99 %"', () => {
		expect(formatShare(996, 1000, 'en')).toBe('> 99%');
		expect(formatShare(996, 1000, 'fr')).toMatch(/^> 99\s%$/u);
		expect(formatShare(9996, 10000, 'en', 1)).toBe('> 99.9%');
		expect(formatShare(985, 1000, 'en')).toBe('99%');
	});
});

describe('historyUsageView', () => {
	const usage: HistoryUsage = {
		spaces: [
			{ spaceId: 1, bytes: 300, versions: 4, floor: 1700000000, capBytes: 500 },
			{ spaceId: 2, bytes: 70, versions: null, floor: null, capBytes: null },
			{ spaceId: 3, bytes: 20, versions: 2, floor: 1700000100, capBytes: null }
		],
		unquotedBytes: 90,
		unquotedMaxBytes: 1000
	};

	it('tells the line of the space looked at, with its cap', () => {
		expect(historyUsageView(usage, 1)).toEqual({
			bytes: 300,
			versions: 4,
			floor: 1700000000,
			capBytes: 500,
			shared: null
		});
	});

	it('tells the bytes alone of another person’s personal space, and the shared total of a space without a quota', () => {
		expect(historyUsageView(usage, 2)).toEqual({
			bytes: 70,
			versions: null,
			floor: null,
			capBytes: null,
			shared: { bytes: 90, maxBytes: 1000 }
		});
		expect(historyUsageView(usage, 3)?.shared).toEqual({ bytes: 90, maxBytes: 1000 });
	});

	it('tells no shared total to someone who is not told it', () => {
		const plain = { ...usage, unquotedBytes: null, unquotedMaxBytes: null };
		expect(historyUsageView(plain, 3)?.shared).toBeNull();
	});

	it('tells nothing for a space with no line, no space, or no answer', () => {
		expect(historyUsageView(usage, 9)).toBeNull();
		expect(historyUsageView(usage, undefined)).toBeNull();
		expect(historyUsageView(null, 1)).toBeNull();
	});
});
