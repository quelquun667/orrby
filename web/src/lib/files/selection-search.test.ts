import { describe, expect, it } from 'vitest';
import { FilesStore } from './files.svelte.ts';
import type { FileEntry } from './model.ts';

/*
 * Rows picked with Ctrl+A and then hidden by the search are not counted:
 * what the selection bar says, and what Trash and F2 act on, are the rows on
 * screen.
 */
function entry(name: string): FileEntry {
	return {
		id: name,
		spaceId: 1,
		parentId: null,
		mime: 'text/plain',
		thumbnail: 'none',
		kind: 'doc',
		name: `${name}.txt`,
		bytes: 1,
		format: 'TXT',
		modifiedAt: new Date(0),
		createdAt: new Date(0)
	};
}

function ten() {
	const names = [
		'red-1',
		'red-2',
		'blue-1',
		'blue-2',
		'blue-3',
		'blue-4',
		'blue-5',
		'blue-6',
		'blue-7',
		'blue-8'
	];
	return new FilesStore(names.map(entry), () => 'en');
}

describe('selection and search', () => {
	it('counts only the rows the search shows', () => {
		const files = ten();
		files.selectAll();
		expect(files.targets).toHaveLength(10);
		expect(files.multiple).toBe(true);

		files.query = 'red';
		expect(files.checkedIds.size).toBe(10);
		expect(files.targets.map((e) => e.id)).toEqual(['red-1', 'red-2']);
		expect(files.targets).toHaveLength(2);
		expect(files.multiple).toBe(true);
	});

	it('is no longer "multiple" when the search leaves a single picked row', () => {
		const files = ten();
		files.selectAll();
		files.query = 'red-2';
		expect(files.targets.map((e) => e.id)).toEqual(['red-2']);
		expect(files.multiple).toBe(false);
	});

	it('has no target when the search hides every picked row', () => {
		const files = ten();
		files.selectAll();
		files.query = 'zzz';
		expect(files.targets).toEqual([]);
		expect(files.multiple).toBe(false);
	});

	it('brings the hidden rows back when the search is cleared', () => {
		const files = ten();
		files.selectAll();
		files.query = 'red';
		files.query = '';
		expect(files.targets).toHaveLength(10);
		expect(files.multiple).toBe(true);
	});
});
