import { afterEach, describe, expect, it, vi } from 'vitest';
import { explorer, files } from './explorer.svelte.ts';
import type { FileEntry } from './model.ts';
import { toggleFavorite, trash } from './quick-actions.ts';
import { shell } from '#lib/shell/shell.svelte.ts';

/*
 * The gestures that act at once, on the click, without fetching the file
 * actions (#166): the bottom sheet closes and the server is asked.
 */
function entry(id: string, starred = false): FileEntry {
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
		createdAt: new Date(0),
		starred
	};
}

afterEach(() => {
	shell.sheetOpen = false;
	files.setEntries([]);
	vi.restoreAllMocks();
});

describe('trash', () => {
	it('closes the bottom sheet on the click, before the server answers', () => {
		files.setEntries([entry('a'), entry('b')]);
		shell.sheetOpen = true;
		const ask = vi.spyOn(explorer, 'trash').mockReturnValue(new Promise(() => {}));
		void trash('a');
		expect(shell.sheetOpen).toBe(false);
		expect(ask).toHaveBeenCalledWith('a');
	});
});

describe('toggleFavorite', () => {
	it('stars rows that are not all starred, and unstars when all are', async () => {
		const set = vi.spyOn(explorer, 'setFavorite').mockResolvedValue(undefined as never);
		await toggleFavorite([entry('a', true), entry('b')]);
		expect(set).toHaveBeenLastCalledWith(['a', 'b'], true);
		await toggleFavorite([entry('a', true), entry('b', true)]);
		expect(set).toHaveBeenLastCalledWith(['a', 'b'], false);
		await toggleFavorite([]);
		expect(set).toHaveBeenCalledTimes(2);
	});
});
