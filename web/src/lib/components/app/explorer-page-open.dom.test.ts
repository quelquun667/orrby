import { flushSync, mount, unmount } from 'svelte';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { explorer, files } from '#lib/files/explorer.svelte.ts';
import type { FileEntry } from '#lib/files/model.ts';
import type { Space } from '#lib/api/types.ts';
import { timeMachine } from '#lib/history/mode.svelte.ts';
import type { ExplorerPlace } from '#lib/files/nav.ts';
import ExplorerPage from './ExplorerPage.svelte';
import ExplorerHost from './ExplorerHost.test-host.svelte';
import { mounts } from './HistoryStub.test-host.svelte';

vi.mock('#lib/history/HistoryView.svelte', async () => ({
	default: (await import('./HistoryStub.test-host.svelte')).default
}));

/*
 * Opening a folder (#174): the page asks for its place before it is drawn,
 * so the rows of the place left, still in the store, are never drawn only
 * to be thrown away.
 */

vi.mock('$app/state', () => ({
	page: {
		route: { id: '/(app)/files/[id]' },
		url: new URL('http://localhost/files/b'),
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

const place = (prefix: string) => Array.from({ length: 5 }, (_, n) => entry(`${prefix}-${n}`));

let mounted: object[] = [];

beforeEach(() => {
	explorer.space = personal;
	explorer.access = 'write';
	explorer.status = 'ready';
	files.query = '';
	files.setEntries(place('left'));
});

afterEach(() => {
	for (const component of mounted) void unmount(component);
	mounted = [];
	document.body.innerHTML = '';
	files.setEntries([]);
	vi.restoreAllMocks();
});

const rowIds = () =>
	[...document.querySelectorAll<HTMLElement>('[data-entry-id]')].map(
		(row) => row.dataset.entryId
	);

describe('opening a place', () => {
	it('asks for the new place before drawing a row, so the rows of the place left are never drawn', () => {
		let drawnAtOpen: (string | undefined)[] | null = null;
		// A place seen before: the store shows it at once, as the cache does.
		const open = vi.spyOn(explorer, 'open').mockImplementation(async () => {
			drawnAtOpen = rowIds();
			files.setEntries(place('new'));
			explorer.status = 'ready';
		});
		mounted.push(mount(ExplorerPage, { target: document.body, props: { folderId: 'b' } }));
		flushSync();
		expect(open).toHaveBeenCalledTimes(1);
		expect(open).toHaveBeenCalledWith({
			folderId: 'b',
			spaceId: undefined,
			collection: undefined
		});
		expect(drawnAtOpen).toEqual([]);
		expect(rowIds()).toEqual(place('new').map((e) => e.id));
	});
});

describe('one page for the explorer routes (#199)', () => {
	/** A place seen before: the store shows it at once, as the cache does. */
	function cached(record: (string | undefined)[][] = []) {
		return vi.spyOn(explorer, 'open').mockImplementation(async (location) => {
			record.push(rowIds());
			const name = location.folderId ?? location.collection ?? `space-${location.spaceId}`;
			explorer.folder = location.folderId
				? ({ id: location.folderId, name } as typeof explorer.folder)
				: null;
			files.setEntries(place(name));
			explorer.status = 'ready';
		});
	}

	function host(initial: ExplorerPlace) {
		const instance = mount(ExplorerHost, { target: document.body, props: { initial } });
		mounted.push(instance);
		flushSync();
		return instance as unknown as { go(next: ExplorerPlace): void };
	}

	it('keeps the page and opens the next place before its rows are drawn', () => {
		const drawnAtOpen: (string | undefined)[][] = [];
		const open = cached(drawnAtOpen);
		const page = host({ folderId: 'a' });
		const section = document.querySelector('section');
		expect(rowIds()).toEqual(place('a').map((e) => e.id));

		page.go({ spaceId: 2 });
		flushSync();
		expect(open).toHaveBeenCalledTimes(2);
		expect(open).toHaveBeenLastCalledWith({
			folderId: undefined,
			spaceId: 2,
			collection: undefined
		});
		// Opened before anything was drawn again: the rows on screen were still those of the place left.
		expect(drawnAtOpen[1]).toEqual(place('a').map((e) => e.id));
		expect(rowIds()).toEqual(place('space-2').map((e) => e.id));
		expect(document.querySelector('section')).toBe(section);

		// Back: the same page again.
		page.go({ folderId: 'a' });
		flushSync();
		expect(open).toHaveBeenCalledTimes(3);
		expect(rowIds()).toEqual(place('a').map((e) => e.id));
		expect(document.querySelector('section')).toBe(section);
	});

	it('does not open the place again when the route gives the same one', () => {
		const open = cached();
		const page = host({ collection: 'recent' });
		page.go({ collection: 'recent' });
		flushSync();
		expect(open).toHaveBeenCalledTimes(1);
	});

	it('starts the time machine again on each place, as when the page was drawn anew', async () => {
		cached();
		mounts.length = 0;
		timeMachine.open = true;
		try {
			const page = host({ folderId: 'a' });
			await vi.waitFor(() => expect(mounts).toEqual(['a']));
			page.go({ folderId: 'b' });
			flushSync();
			await vi.waitFor(() => expect(mounts).toEqual(['a', 'b']));
		} finally {
			timeMachine.close();
		}
	});

	it('starts the time machine on the place on screen, not on the one left while the new one loads', async () => {
		// A place not seen before: the store keeps the old folder until the answer comes.
		const pending: (() => void)[] = [];
		vi.spyOn(explorer, 'open').mockImplementation((location) => {
			if (location.folderId === 'a') {
				explorer.folder = { id: 'a', name: 'a' } as typeof explorer.folder;
				files.setEntries(place('a'));
				explorer.status = 'ready';
				return Promise.resolve();
			}
			explorer.status = 'loading';
			files.setEntries([]);
			return new Promise<void>((resolve) =>
				pending.push(() => {
					explorer.folder = { id: 'b', name: 'b' } as typeof explorer.folder;
					files.setEntries(place('b'));
					explorer.status = 'ready';
					resolve();
				})
			);
		});
		mounts.length = 0;
		timeMachine.open = true;
		try {
			const page = host({ folderId: 'a' });
			await vi.waitFor(() => expect(mounts).toEqual(['a']));
			page.go({ folderId: 'b' });
			flushSync();
			// Loading: the time machine is not drawn, and nothing of the folder left shows in it.
			await new Promise((resolve) => setTimeout(resolve, 20));
			expect(mounts).toEqual(['a']);
			pending[0]();
			await vi.waitFor(() => expect(mounts).toEqual(['a', 'b']));
		} finally {
			timeMachine.close();
		}
	});
});
