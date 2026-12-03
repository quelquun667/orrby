import { afterEach, describe, expect, it, vi } from 'vitest';
import { prefetchOnAim, PREFETCH_DELAY_MS } from './aim.ts';
import { explorer, files } from './explorer.svelte.ts';
import type { FileEntry } from './model.ts';

/*
 * Pointing at a row looks its kind up by id: one lookup, however long the
 * folder (it used to scan every entry at each pointer move).
 */
function entry(n: number, kind: FileEntry['kind']): FileEntry {
	return {
		id: `e${n}`,
		spaceId: 1,
		parentId: null,
		mime: '',
		thumbnail: 'none',
		kind,
		name: `e${n}`,
		bytes: 0,
		format: '',
		modifiedAt: new Date(0),
		createdAt: new Date(0)
	};
}

function rowFor(id: string): HTMLElement {
	const row = document.createElement('button');
	row.setAttribute('data-file-row', '');
	row.dataset.entryId = id;
	document.body.append(row);
	return row;
}

afterEach(() => {
	files.entries = [];
	document.body.innerHTML = '';
	vi.useRealTimers();
	vi.restoreAllMocks();
});

describe('prefetch on aim', () => {
	it('finds the kind of the row without scanning the list, and follows a replaced list', () => {
		vi.useFakeTimers();
		const prefetch = vi.spyOn(explorer, 'prefetch').mockImplementation(() => {});
		const list = Array.from({ length: 10_000 }, (_, n) =>
			entry(n, n === 9_000 ? 'folder' : 'doc')
		);
		const scan = vi.spyOn(list, 'find');
		files.entries = list;
		const stop = prefetchOnAim(document.body);
		try {
			const folder = rowFor('e9000');
			folder.dispatchEvent(new Event('pointerover', { bubbles: true }));
			vi.advanceTimersByTime(PREFETCH_DELAY_MS);
			expect(prefetch).toHaveBeenCalledWith('e9000');
			expect(scan).not.toHaveBeenCalled();

			// A new list: the same id is a file now, another one is the folder.
			prefetch.mockClear();
			files.entries = [entry(9_000, 'doc'), entry(1, 'folder')];
			const other = rowFor('e1');
			other.dispatchEvent(new Event('pointerleave'));
			folder.dispatchEvent(new Event('pointerover', { bubbles: true }));
			vi.advanceTimersByTime(PREFETCH_DELAY_MS);
			expect(prefetch).not.toHaveBeenCalled();
			other.dispatchEvent(new Event('pointerover', { bubbles: true }));
			vi.advanceTimersByTime(PREFETCH_DELAY_MS);
			expect(prefetch).toHaveBeenCalledWith('e1');
		} finally {
			stop();
		}
	});
});
