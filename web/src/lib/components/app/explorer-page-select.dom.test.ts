import { flushSync, mount, unmount } from 'svelte';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { replaceState } from '$app/navigation';
import type { Space } from '#lib/api/types.ts';
import { explorer, files } from '#lib/files/explorer.svelte.ts';
import type { FileEntry } from '#lib/files/model.ts';
import ExplorerPage from './ExplorerPage.svelte';

/*
 * "Show" on a finished task leads to `?select=<id>`: once the folder is on
 * screen the result is selected and marked for a moment; a result the list
 * does not have yet (the folder was kept from before) makes it look again.
 */
vi.mock('$app/state', () => ({
	page: {
		route: { id: '/(app)/files/[id]' },
		url: new URL('http://localhost/files/b?select=result'),
		params: { id: 'b' },
		state: {}
	}
}));
vi.mock('$app/navigation', () => ({ replaceState: vi.fn(), goto: vi.fn() }));

const personal = { id: 1, kind: 'personal', name: 'Alex' } as unknown as Space;

function entry(id: string): FileEntry {
	return {
		id,
		spaceId: 1,
		parentId: 'b',
		mime: 'image/webp',
		thumbnail: 'none',
		kind: 'image',
		name: `${id}.webp`,
		bytes: 1,
		format: 'WebP',
		modifiedAt: new Date(0),
		createdAt: new Date(0)
	};
}

let mounted: object[] = [];

beforeEach(() => {
	vi.mocked(replaceState).mockReset();
	explorer.space = personal;
	explorer.access = 'write';
	explorer.status = 'ready';
	files.query = '';
	files.select(null);
	// The page asks for its place when it mounts: the folder is already in the store.
	vi.spyOn(explorer, 'open').mockImplementation(async () => {
		explorer.status = 'ready';
	});
});

afterEach(() => {
	for (const component of mounted) void unmount(component);
	mounted = [];
	document.body.innerHTML = '';
	files.setEntries([]);
	files.arrivedId = null;
	vi.restoreAllMocks();
});

const marked = () =>
	[...document.querySelectorAll<HTMLElement>('[data-arrived]')].map(
		(row) => row.querySelector<HTMLElement>('[data-entry-id]')?.dataset.entryId
	);

function mountPage() {
	mounted.push(mount(ExplorerPage, { target: document.body, props: { folderId: 'b' } }));
	flushSync();
}

describe('?select= on the explorer page', () => {
	it('selects the result and marks its row, then drops the parameter from the address', () => {
		files.setEntries([entry('other'), entry('result')]);
		const reload = vi.spyOn(explorer, 'reload').mockResolvedValue();
		mountPage();
		expect(files.selectedId).toBe('result');
		expect(marked()).toEqual(['result']);
		expect(reload).not.toHaveBeenCalled();
		expect(replaceState).toHaveBeenCalledTimes(1);
		const url = vi.mocked(replaceState).mock.calls[0][0] as URL;
		expect(url.searchParams.has('select')).toBe(false);
	});

	it('looks at the folder again when the result is not in the list yet', async () => {
		files.setEntries([entry('other')]);
		const reload = vi.spyOn(explorer, 'reload').mockImplementation(async () => {
			files.setEntries([entry('other'), entry('result')]);
		});
		mountPage();
		await vi.waitFor(() => expect(files.selectedId).toBe('result'));
		flushSync();
		expect(reload).toHaveBeenCalledTimes(1);
		expect(marked()).toEqual(['result']);
	});

	it('marks nothing when the result is not there even after looking again', async () => {
		files.setEntries([entry('other')]);
		const reload = vi.spyOn(explorer, 'reload').mockResolvedValue();
		mountPage();
		await vi.waitFor(() => expect(reload).toHaveBeenCalledTimes(1));
		flushSync();
		expect(files.selectedId).toBeNull();
		expect(marked()).toEqual([]);
	});
});
