import { flushSync, mount, unmount } from 'svelte';
import { afterEach, describe, expect, it } from 'vitest';
import { files } from '#lib/files/explorer.svelte.ts';
import type { FileEntry } from '#lib/files/model.ts';
import * as m from '#lib/paraglide/messages.js';
import SelectionBar from './SelectionBar.svelte';

/*
 * The selection bar counts the rows the search shows: ten picked with
 * Ctrl+A, two left on screen by the search, "2 selected".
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

let mounted: object[] = [];

afterEach(() => {
	for (const component of mounted) void unmount(component);
	mounted = [];
	document.body.innerHTML = '';
	files.query = '';
	files.clearChecked();
	files.setEntries([]);
});

const status = () => document.querySelector('[role="status"]')?.textContent?.trim();

describe('SelectionBar with a search', () => {
	it('says how many rows are on screen, not how many were picked', () => {
		files.setEntries(['red-1', 'red-2', 'blue-1', 'blue-2', 'blue-3', 'blue-4'].map(entry));
		files.selectAll();
		mounted.push(mount(SelectionBar, { target: document.body }));
		flushSync();
		expect(status()).toBe(m.selection_count({ count: 6 }));

		files.query = 'red';
		flushSync();
		expect(status()).toBe(m.selection_count({ count: 2 }));

		files.query = 'red-1';
		flushSync();
		// One row left: nothing to count, the bar goes away.
		expect(document.querySelector('[role="region"]')).toBeNull();
	});
});
