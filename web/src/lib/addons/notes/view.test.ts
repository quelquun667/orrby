import { describe, expect, it } from 'vitest';
import type { NoteLabel, NoteSummary } from './types';
import { excerptOf, groupNotes, noteTitle, sortNotes } from './view.ts';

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
const label = (id: number, name: string): NoteLabel => ({
	id,
	name,
	notes: 0,
	created: '2026-11-01T09:00:00.000Z'
});

describe('noteTitle', () => {
	it('shows the title, else the start of the text, else the fallback', () => {
		expect(noteTitle({ title: 'Plan', excerpt: 'x' }, 'Untitled')).toBe('Plan');
		expect(noteTitle({ title: ' ', excerpt: 'Buy milk' }, 'Untitled')).toBe('Buy milk');
		expect(noteTitle({ title: '', excerpt: '' }, 'Untitled')).toBe('Untitled');
		expect(noteTitle({ title: '', excerpt: 'a'.repeat(100) }, 'Untitled')).toBe(
			`${'a'.repeat(60)}…`
		);
	});
});

describe('excerptOf', () => {
	it('puts the text on one line and cuts it at 160 characters', () => {
		expect(excerptOf('a\n\n  b\tc')).toBe('a b c');
		expect(excerptOf('x'.repeat(200))).toBe(`${'x'.repeat(160)}…`);
	});
});

describe('sortNotes', () => {
	const notes = [
		note('b', { updated: '2026-11-03T00:00:00.000Z' }),
		note('A', { updated: '2026-11-01T00:00:00.000Z' }),
		note('c', { updated: '2026-11-02T00:00:00.000Z', pinned: true })
	];
	it('puts the pinned first, then the latest change', () => {
		expect(sortNotes(notes, 'updated').map((n) => n.id)).toEqual(['c', 'b', 'A']);
	});
	it('sorts by title with the case ignored, the pinned still first', () => {
		expect(sortNotes(notes, 'title').map((n) => n.id)).toEqual(['c', 'A', 'b']);
	});
});

describe('groupNotes', () => {
	const notebooks = [label(1, 'Perso'), label(2, 'Travail')];
	const tags = [label(1, 'idées'), label(2, 'urgent')];
	const notes = [
		note('p', { pinned: true, notebookId: 2 }),
		note('a', { notebookId: 1, tagIds: [1, 2] }),
		note('b', { notebookId: 1 }),
		note('c', { tagIds: [1] })
	];
	const shape = (by: 'none' | 'notebook' | 'tag') =>
		groupNotes(notes, 'title', by, notebooks, tags).map((g) => [
			g.key,
			g.notes.map((n) => n.id)
		]);

	it('has one group without heading and the pinned ones apart', () => {
		expect(shape('none')).toEqual([
			['pinned', ['p']],
			['none', ['a', 'b', 'c']]
		]);
	});
	it('groups by notebook, the notes without one last', () => {
		expect(shape('notebook')).toEqual([
			['pinned', ['p']],
			['notebook:1', ['a', 'b']],
			['none', ['c']]
		]);
	});
	it('puts a note with several tags in each, the untagged last', () => {
		expect(shape('tag')).toEqual([
			['pinned', ['p']],
			['tag:1', ['a', 'c']],
			['tag:2', ['a']],
			['none', ['b']]
		]);
	});
});
