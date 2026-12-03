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

describe('multi-selection guards', () => {
	it('focus moving over a row does not undo a multi-selection', () => {
		const files = store();
		files.select('a');
		files.toggleChecked('b');
		files.focusRow('c');
		expect(files.selectedId).toBe('b');
		expect([...files.checkedIds].sort()).toEqual(['a', 'b']);
		expect(files.targets.map((e) => e.id)).toEqual(['a', 'b']);
	});

	it('focus picks the row when only one is selected', () => {
		const files = store();
		files.select('a');
		files.focusRow('c');
		expect(files.selectedId).toBe('c');
		expect(files.checkedIds.size).toBe(0);
	});

	it('a Shift click on the selected row itself is a plain selection: the arrows still move it', () => {
		const files = store();
		files.select('b');
		files.checkRange('b');
		expect(files.checkedIds.size).toBe(0);
		expect(files.multiple).toBe(false);
		files.focusRow('c');
		expect(files.selectedId).toBe('c');
	});
});
