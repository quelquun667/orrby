import { describe, expect, it } from 'vitest';
import { FilesStore } from '#lib/files/files.svelte.ts';
import type { FileEntry } from '#lib/files/model.ts';
import { ViewerState } from './viewer.svelte.ts';

/* `?open=<id>` (a recent file of the home page) meeting a multi-selection left in the folder. */

const entry = (id: string, kind: FileEntry['kind'] = 'image'): FileEntry => ({
	id,
	spaceId: 1,
	parentId: null,
	mime: '',
	thumbnail: 'none',
	kind,
	name: id,
	bytes: 1,
	format: '',
	modifiedAt: new Date(0),
	createdAt: new Date(0)
});

function setup() {
	const files = new FilesStore(
		[entry('a.png'), entry('b.png'), entry('c.png'), entry('dir', 'folder')],
		() => 'en'
	);
	// Two files picked with Ctrl+click before the person went to the home page.
	files.select('a.png');
	files.toggleChecked('b.png');
	return { files, viewer: new ViewerState(files, () => true) };
}

describe('a file asked for by the address', () => {
	it('opens in the viewer and lets the picked files go', () => {
		const { files, viewer } = setup();
		expect(files.checkedIds.size).toBe(2);
		expect(viewer.reveal('c.png')).toBe('viewer');
		expect(viewer.openId).toBe('c.png');
		expect(files.checkedIds.size).toBe(0);
		expect(files.selectedId).toBe('c.png');
		expect(files.targets.map((e) => e.id)).toEqual(['c.png']);
	});

	it('is selected, not opened, when it has no preview', () => {
		const { files, viewer } = setup();
		expect(viewer.reveal('dir')).toBe('selected');
		expect(viewer.openId).toBeNull();
		expect(files.checkedIds.size).toBe(0);
		expect(files.selectedId).toBe('dir');
	});

	it('changes nothing when the file is not in the folder', () => {
		const { files, viewer } = setup();
		expect(viewer.reveal('gone')).toBeNull();
		expect(viewer.openId).toBeNull();
		expect(files.checkedIds.size).toBe(2);
	});
});
