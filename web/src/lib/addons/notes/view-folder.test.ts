import { describe, expect, it } from 'vitest';
import type { LinkedFolder, NoteLink, NoteSummary } from './types';
import { foldersOf, groupNotes } from './view.ts';

function note(id: string, over: Partial<NoteSummary> = {}): NoteSummary {
	return {
		id,
		title: id,
		excerpt: '',
		notebookId: null,
		tagIds: [],
		pinned: false,
		created: '2026-11-01T09:00:00.000Z',
		updated: '2026-11-01T09:00:00.000Z',
		linkedFolders: [],
		...over
	};
}

const folder = (nodeId: string, name: string, trashed = false): LinkedFolder => ({
	nodeId,
	name,
	path: `/${name}`,
	trashed
});

const folderLink = (nodeId: string, name: string, state: 'live' | 'trashed'): NoteLink => ({
	linkId: 1,
	state,
	nodeId,
	name,
	path: `/${name}`,
	isDir: true
});
const file: NoteLink = {
	linkId: 9,
	state: 'live',
	nodeId: 'x9',
	name: 'a.txt',
	path: '/a.txt',
	isDir: false
};
const gone: NoteLink = {
	linkId: 8,
	state: 'gone',
	nodeId: null,
	name: null,
	path: null,
	isDir: null
};

describe('groupNotes by linked folder', () => {
	it('groups a note under each folder it is linked to, by folder name, and the rest last', () => {
		const notes = [
			note('a', { linkedFolders: [folder('f2', 'Zeta'), folder('f1', 'alpha')] }),
			note('b', { linkedFolders: [folder('f1', 'alpha', true)] }),
			note('c'),
			note('d'),
			note('p', { pinned: true, linkedFolders: [folder('f1', 'alpha')] })
		];
		const groups = groupNotes(notes, 'title', 'folder', [], []);
		expect(groups.map((g) => [g.key, g.notes.map((n) => n.id)])).toEqual([
			['pinned', ['p']],
			['folder:f1', ['a', 'b']],
			['folder:f2', ['a']],
			['none', ['c', 'd']]
		]);
		expect(groups[1]).toMatchObject({ kind: 'folder', name: 'alpha', detail: '/alpha' });
	});

	it('keeps only the folders among the links: a file, a gone or an unreadable link is none', () => {
		expect(foldersOf([file, gone])).toEqual([]);
		expect(foldersOf([folderLink('f1', 'alpha', 'trashed')])).toEqual([
			{ nodeId: 'f1', name: 'alpha', path: '/alpha', trashed: true }
		]);
	});

	it('puts a note linked to no folder in the last group', () => {
		const groups = groupNotes([note('a')], 'title', 'folder', [], []);
		expect(groups.map((g) => g.key)).toEqual(['none']);
	});
});
