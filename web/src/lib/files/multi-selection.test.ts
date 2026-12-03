import { describe, expect, it } from 'vitest';
import { FilesStore } from './files.svelte.ts';
import type { FileEntry } from './model.ts';

function entry(id: string): FileEntry {
	return {
		id,
		spaceId: 1,
		parentId: null,
		mime: 'text/plain',
		thumbnail: 'none',
		kind: 'doc',
		name: `${id}.txt`,
		bytes: 1,
		format: 'TXT',
		modifiedAt: new Date(0),
		createdAt: new Date(0)
	};
}

function store() {
	return new FilesStore(['a', 'b', 'c', 'd'].map(entry), () => 'en');
}

const ids = (set: Set<string>) => [...set].sort();

describe('multi-selection', () => {
	it('Ctrl click adds a row to the picked ones, and takes it off again', () => {
		const files = store();
		files.select('a');
		files.toggleChecked('c');
		expect(ids(files.checkedIds)).toEqual(['a', 'c']);
		expect(files.multiple).toBe(true);
		files.toggleChecked('a');
		// Down to one row: it is a plain selection again.
		expect(files.multiple).toBe(false);
		expect(files.checkedIds.size).toBe(0);
		expect(files.selectedId).toBe('c');
	});

	it('Shift click picks the range from the selected row', () => {
		const files = store();
		files.select('b');
		files.checkRange('d');
		expect(ids(files.checkedIds)).toEqual(['b', 'c', 'd']);
	});

	it('Ctrl+A picks every visible row, and only those the search shows', () => {
		const files = store();
		files.selectAll();
		expect(ids(files.checkedIds)).toEqual(['a', 'b', 'c', 'd']);
		files.clearChecked();
		files.query = 'c.txt';
		files.selectAll();
		expect(files.checkedIds.size).toBe(0);
		expect(files.selectedId).toBe('c');
	});

	it('a plain click or an arrow key lets go of the others', () => {
		const files = store();
		files.selectAll();
		files.select('b');
		expect(files.checkedIds.size).toBe(0);
		expect(files.selectedId).toBe('b');
	});

	it('focus alone does not break a multiple selection', () => {
		const files = store();
		files.selectAll();
		files.focusRow('b');
		expect(files.checkedIds.size).toBe(4);
		files.clearChecked();
		files.focusRow('b');
		expect(files.selectedId).toBe('b');
	});

	it('the targets are the picked rows, else the selected one, else nothing', () => {
		const files = store();
		expect(files.targets).toEqual([]);
		files.select('b');
		expect(files.targets.map((e) => e.id)).toEqual(['b']);
		files.toggleChecked('d');
		expect(files.targets.map((e) => e.id)).toEqual(['b', 'd']);
	});

	it('a row that leaves the list leaves the selection', () => {
		const files = store();
		files.selectAll();
		files.setEntries(['a', 'b'].map(entry));
		expect(ids(files.checkedIds)).toEqual(['a', 'b']);
	});
});
