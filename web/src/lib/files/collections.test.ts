import { describe, expect, it } from 'vitest';
import { createMockApi, MOCK_SETUP_CODE } from '#lib/api/mock.ts';
import type { Api } from '#lib/api/types.ts';
import * as m from '#lib/paraglide/messages.js';
import { Explorer } from './explorer.svelte.ts';
import { FilesStore } from './files.svelte.ts';
import { placeLabel } from './labels.ts';
import { fromNode } from './model.ts';
import { SpacesStore } from './spaces.svelte.ts';

/*
 * The recent files and the favorites (#131) are explorer collections: many
 * places in one list, nothing changed from it, the stars kept in step.
 */
function memoryStorage() {
	const data = new Map<string, string>();
	return {
		getItem: (key: string) => data.get(key) ?? null,
		setItem: (key: string, value: string) => void data.set(key, value)
	};
}

async function setup(wrap: (api: Api) => Api = (api) => api) {
	const mock = createMockApi({ storage: memoryStorage(), latencyMs: 0 });
	await mock.setup(MOCK_SETUP_CODE, {
		admin: { username: 'alex', password: 'correct-horse-9' },
		audience: 'personal',
		storage: { mode: 'managed', backend: 'local', mounts: [] }
	});
	const api = wrap(mock);
	const files = new FilesStore([], () => 'en');
	const explorer = new Explorer(api, files, new SpacesStore(api));
	return { api, files, explorer };
}

describe('collections', () => {
	it('fromNode keeps the star', () => {
		const node = {
			id: 'a',
			spaceId: 1,
			parentId: null,
			name: 'a.txt',
			isDir: false,
			size: 1,
			mime: 'text/plain',
			createdAt: '2026-11-16T00:00:00Z',
			modifiedAt: '2026-11-16T00:00:00Z',
			thumbnail: 'none' as const
		};
		expect(fromNode({ ...node, favorite: true }).starred).toBe(true);
		expect(fromNode(node).starred).toBeUndefined();
		expect(fromNode({ ...node, favorite: false }).starred).toBeUndefined();
		expect(fromNode({ ...node, linkedByMe: true }).linkedByMe).toBe(true);
		expect(fromNode(node).linkedByMe).toBeUndefined();
		expect(fromNode({ ...node, linkedByMe: false }).linkedByMe).toBeUndefined();
	});

	it('placeLabel names "My files" for a personal space, then the folders', () => {
		const path = [{ id: 'd', name: 'Docs' }];
		expect(placeLabel({ spaceKind: 'personal', spaceName: 'Alex', path }, 'My files')).toBe(
			'My files / Docs'
		);
		expect(placeLabel({ spaceKind: 'shared', spaceName: 'Team', path: [] }, 'My files')).toBe(
			'Team'
		);
	});

	it('stars from a folder, then lists the favorite with its place, read only', async () => {
		const { files, explorer } = await setup();
		await explorer.open({});
		const target = files.entries.find((e) => e.kind !== 'folder')!;
		await explorer.setFavorite([target.id], true);
		expect(files.entries.find((e) => e.id === target.id)!.starred).toBe(true);
		// The folder, loaded again, says so too.
		await explorer.reload();
		expect(files.entries.find((e) => e.id === target.id)!.starred).toBe(true);

		await explorer.open({ collection: 'favorites' });
		expect(explorer.collection).toBe('favorites');
		expect(explorer.title).toBe(m.nav_favorites());
		expect(explorer.mayChange).toBe(false);
		expect(explorer.mayUpload).toBe(false);
		expect(explorer.target).toBeNull();
		expect(files.entries.map((e) => e.id)).toEqual([target.id]);
		expect(explorer.places[target.id]?.spaceKind).toBe('personal');

		// Unstarred from the favorites: it leaves the list.
		await explorer.setFavorite([target.id], false);
		expect(files.entries).toEqual([]);

		// Back to a folder: no places, no collection.
		await explorer.open({});
		expect(explorer.collection).toBeNull();
		expect(explorer.places).toEqual({});
		expect(files.entries.find((e) => e.id === target.id)!.starred).toBeFalsy();
	});

	it('sorts the recent files by date and puts the folder sort back after', async () => {
		const { files, explorer } = await setup();
		await explorer.open({});
		files.sortBy('size');
		const folderSort = { ...files.sort };
		await explorer.open({ collection: 'recent' });
		expect(files.sort).toEqual({ key: 'date', direction: 'desc' });
		expect(explorer.title).toBe(m.nav_recent());
		expect(files.entries.length).toBeGreaterThan(0);
		expect(files.entries.every((e) => e.kind !== 'folder')).toBe(true);
		await explorer.open({ collection: 'favorites' });
		await explorer.open({});
		expect(files.sort).toEqual(folderSort);
	});

	it('pages through the recent files with the cursor', async () => {
		const pages: (string | undefined)[] = [];
		const { files, explorer } = await setup(
			(api) =>
				({
					...api,
					listRecent: async (options: { cursor?: string; limit?: number } = {}) => {
						pages.push(options.cursor);
						const all = await api.listRecent({ limit: 100 });
						const at = options.cursor ? Number(options.cursor) : 0;
						const items = all.items.slice(at, at + 2);
						const next = at + 2 < all.items.length ? String(at + 2) : null;
						return { items, nextCursor: next };
					}
				}) as Api
		);
		await explorer.open({ collection: 'recent' });
		expect(files.entries.length).toBe(2);
		expect(explorer.nextCursor).toBe('2');
		await explorer.loadMore();
		expect(files.entries.length).toBe(4);
		expect(new Set(files.entries.map((e) => e.id)).size).toBe(4);
		expect(Object.keys(explorer.places).length).toBe(4);
		expect(pages).toEqual([undefined, '2']);
	});

	it('keeps the stars the server accepted when another is refused', async () => {
		const { files, explorer } = await setup(
			(api) =>
				({
					...api,
					addFavorite: async (id: string) => {
						if (id === refused) throw new Error('refused');
						return api.addFavorite(id);
					}
				}) as Api
		);
		await explorer.open({});
		const [one, two] = files.entries;
		const refused = two.id;
		await expect(explorer.setFavorite([one.id, two.id], true)).rejects.toThrow('refused');
		expect(files.entries.find((e) => e.id === one.id)!.starred).toBe(true);
		expect(files.entries.find((e) => e.id === two.id)!.starred).toBeFalsy();
	});
});
