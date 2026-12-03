import { describe, expect, it } from 'vitest';
import type { FileNode, PassageNode } from '#lib/api/types.ts';
import type { Api, ChildrenResponse } from '#lib/api/types.ts';
import { crumbTarget } from './drag.svelte.ts';
import { exactDate, relativeDate } from './labels.ts';
import { fromNode, moveBlock, sameEntries, sortEntries } from './model.ts';
import { FolderPicker } from './picker.svelte.ts';

// A passage (#321) comes without dates nor count: the views show "—".
const passage: PassageNode = {
	id: 'p',
	spaceId: 200,
	parentId: null,
	name: 'Services',
	isDir: true,
	size: 0,
	mime: '',
	thumbnail: 'none',
	passage: true
};

const open: FileNode = {
	id: 'o',
	spaceId: 200,
	parentId: null,
	name: 'Inbox',
	isDir: true,
	size: 0,
	mime: '',
	thumbnail: 'none',
	createdAt: '2026-11-10T08:00:00Z',
	modifiedAt: '2026-11-12T09:30:00Z',
	childCount: 2
};

describe('a passage in the explorer', () => {
	it('has no dates and no count, and says it is a passage', () => {
		const entry = fromNode(passage);
		expect(entry.modifiedAt).toBeNull();
		expect(entry.createdAt).toBeNull();
		expect(entry.passage).toBe(true);
		expect(entry.itemCount).toBe(0);
		expect(fromNode(open).passage).toBeUndefined();
	});

	it('shows "—" for its dates', () => {
		expect(relativeDate(null, new Date())).toBe('—');
		expect(exactDate(null)).toBe('—');
	});

	it('sorts by date as the oldest, and compares as a passage', () => {
		const entries = [fromNode(passage), fromNode(open)];
		const sorted = sortEntries(entries, 'date', 'desc', 'fr');
		expect(sorted.map((e) => e.id)).toEqual(['o', 'p']);
		expect(
			sameEntries([fromNode(passage)], [{ ...fromNode(passage), passage: undefined }])
		).toBe(false);
	});
});

describe('a closed root and a passage as targets', () => {
	const path = [
		{ id: 'svc', name: 'Services', passage: true },
		{ id: 'hr', name: 'HR' }
	];
	const entry = { id: 'f', spaceId: 200, parentId: 'hr' };

	it('the breadcrumb offers neither as a place to move to', () => {
		expect(moveBlock(entry, crumbTarget(200, path, -1, 'Company', true))).toBe('closed');
		expect(moveBlock(entry, crumbTarget(200, path, 0, 'Company', true))).toBe('closed');
		expect(moveBlock(entry, crumbTarget(200, path, -1, 'Company'))).toBeNull();
		expect(
			moveBlock({ ...entry, parentId: 'x' }, crumbTarget(200, path, 1, 'Company', true))
		).toBeNull();
	});

	it('the folder picker shows them, but offers no move into them', async () => {
		const listing = (access: ChildrenResponse['access'], folder: string | null) =>
			({
				space: { id: 200 },
				folder: folder === null ? null : { ...passage, id: folder },
				path: folder === null ? [] : [{ id: folder, name: 'Services', passage: true }],
				access,
				children: [passage]
			}) as unknown as ChildrenResponse;
		const api = {
			listRoot: async () => listing('none', null),
			listFolder: async (id: string) => listing(id === 'p' ? 'none' : 'read', id)
		} as unknown as Api;
		const picker = new FolderPicker(api, null);
		await picker.go(200, null);
		expect(picker.folders.map((f) => f.id)).toEqual(['p']);
		expect(moveBlock(entry, picker.target)).toBe('closed');
		await picker.go(200, 'p');
		expect(moveBlock(entry, picker.target)).toBe('closed');
		await picker.go(200, 'open');
		expect(moveBlock(entry, picker.target)).toBeNull();
	});
});
