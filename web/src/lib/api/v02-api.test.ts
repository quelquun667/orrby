import { readFileSync } from 'node:fs';
import { describe, expect, it } from 'vitest';
import { createHttpApi, query } from './client.ts';
import { createMockApi, mockAddFile } from './mock.ts';
import { emptyV02, escapeEntryName, fold, listFavorites, nodeLinks, search } from './mock-v02.ts';
import type { Caller } from './mock-v02.ts';
import type { MockNode } from './mock-files.ts';
import type { Api, FileNode, Space } from './types.ts';

/*
 * The first v0.2 contract wave (#113): the client's paths, and the mock's
 * answers to every new route, with the rules written in types.ts.
 */

function mock(): Api {
	let saved: string | null = null;
	return createMockApi({
		latencyMs: 0,
		preset: 'ready',
		storage: { getItem: () => saved, setItem: (_key, value) => (saved = value) }
	});
}

async function rootOf(api: Api): Promise<FileNode[]> {
	const { spaces } = await api.listSpaces();
	return (await api.listRoot(spaces[0].id)).children as FileNode[];
}

async function nodeNamed(api: Api, name: string, folder?: string): Promise<FileNode> {
	let nodes = await rootOf(api);
	if (folder)
		nodes = (await api.listFolder(nodes.find((n) => n.name === folder)!.id))
			.children as FileNode[];
	const node = nodes.find((n) => n.name === name);
	if (!node) throw new Error(`no ${name}`);
	return node;
}

/** Signs Alex out and Sam, a new non-admin, in. */
async function asSam(api: Api): Promise<void> {
	await api.createUser({ username: 'sam', password: 'Tr0ub4dor&3xyz', isAdmin: false });
	await api.logout();
	await api.login({ username: 'sam', password: 'Tr0ub4dor&3xyz', remember: false });
}

describe('client paths of the v0.2 routes', () => {
	it('sends each call to its route', async () => {
		const calls: string[] = [];
		const api = createHttpApi(((url: string, init: RequestInit) => {
			calls.push(`${init.method} ${url}${init.body ? ` ${String(init.body)}` : ''}`);
			return Promise.resolve(new Response(null, { status: 204 }));
		}) as typeof fetch);
		await api.adminAddons();
		await api.addonImpact('notes');
		await api.applyAddons({ changes: [{ id: 'notes', action: 'add' }] });
		await api.search('École & co', { limit: 20 });
		await api.search('fa', { cursor: 'o:20' });
		await api.listFavorites();
		await api.addFavorite('n 1');
		await api.removeFavorite('n1');
		await api.listRecent();
		await api.listRecent({ cursor: 'o:50', limit: 10 });
		await api.nodeLinks('n1');
		await api.listArchive('n1');
		expect(calls).toEqual([
			'GET /api/v1/admin/addons',
			'GET /api/v1/admin/addons/notes/impact',
			'POST /api/v1/admin/addons/apply {"changes":[{"id":"notes","action":"add"}]}',
			'GET /api/v1/search?q=%C3%89cole+%26+co&limit=20',
			'GET /api/v1/search?q=fa&cursor=o%3A20',
			'GET /api/v1/favorites',
			'PUT /api/v1/favorites/n%201',
			'DELETE /api/v1/favorites/n1',
			'GET /api/v1/recent',
			'GET /api/v1/recent?cursor=o%3A50&limit=10',
			'GET /api/v1/nodes/n1/links',
			'GET /api/v1/nodes/n1/archive'
		]);
	});

	it('builds a query string from the set parameters only', () => {
		expect(query({})).toBe('');
		expect(query({ cursor: undefined, limit: 5 })).toBe('?limit=5');
	});
});

describe('addons in the mock', () => {
	it('lists Notes in GET /auth/me with its menu entry', async () => {
		const api = mock();
		const me = await api.me();
		expect(me.user.username).toBe('alex');
		expect(me.addons.filter((a) => a.id === 'notes')).toEqual([
			{
				id: 'notes',
				state: 'added',
				menu: [
					{
						id: 'notes',
						labelKey: 'addon_notes_menu',
						path: '/a/notes',
						icon: 'notebook-pen'
					}
				]
			}
		]);
	});

	it('lists every compiled-in addon for the admin', async () => {
		const { addons, toolsAvailable } = await mock().adminAddons();
		expect(toolsAvailable).toBe(false);
		expect(addons.map((a) => [a.id, a.state])).toEqual([
			['caldav', null],
			['notes', 'added'],
			['history', 'added'],
			['videopreviews', null],
			['devices', null],
			['ntfsimport', null]
		]);
		expect(addons.find((a) => a.id === 'videopreviews')).toMatchObject({
			nameKey: 'addon_videopreviews_name',
			needsTools: true,
			addedAt: null,
			lastError: null
		});
	});

	it('counts what an erase deletes, and 404 for an unknown addon', async () => {
		const api = mock();
		const impact = await api.addonImpact('notes');
		expect(impact.counts).toEqual([
			{ labelKey: 'addon_notes_impact_notes', count: 6 },
			{ labelKey: 'addons_impact_links', count: 4 }
		]);
		await expect(api.addonImpact('calendar')).rejects.toMatchObject({
			status: 404,
			code: 'addon_not_found'
		});
	});

	it('adds, removes with data kept, and refuses an erase with the wrong name', async () => {
		const api = mock();
		const added = await api.applyAddons({ changes: [{ id: 'videopreviews', action: 'add' }] });
		expect(added.addons.find((a) => a.id === 'videopreviews')?.state).toBe('waiting_tools');

		await expect(
			api.applyAddons({
				changes: [
					{ id: 'videopreviews', action: 'remove' },
					{
						id: 'notes',
						action: 'remove',
						data: 'erase',
						confirmName: 'Notes',
						from: 'added'
					}
				]
			})
		).rejects.toMatchObject({ status: 422, code: 'addon_confirm_mismatch' });
		// Nothing changed, not even the first change of the list.
		expect((await api.adminAddons()).addons.map((a) => a.state)).toEqual([
			null,
			'added',
			'added',
			'waiting_tools',
			null,
			null
		]);

		await api.applyAddons({ changes: [{ id: 'notes', action: 'remove', data: 'keep' }] });
		expect((await api.me()).addons.map((a) => a.id)).toEqual(['history', 'videopreviews']);
		const notes = async () => (await api.adminAddons()).addons.find((a) => a.id === 'notes')!;
		expect((await notes()).state).toBe('removed');

		const { addedAt } = await notes();
		await api.applyAddons({
			changes: [
				{
					id: 'notes',
					action: 'remove',
					data: 'erase',
					confirmName: 'notes',
					from: 'removed',
					addedAt: addedAt!
				}
			]
		});
		expect(await notes()).toMatchObject({ state: null, addedAt: null });
	});

	it('refuses an empty, repeated or malformed list, and an unknown id', async () => {
		const api = mock();
		const bad = { status: 400, code: 'bad_request' };
		await expect(api.applyAddons({ changes: [] })).rejects.toMatchObject(bad);
		await expect(
			api.applyAddons({
				changes: [
					{ id: 'notes', action: 'add' },
					{ id: 'notes', action: 'remove' }
				]
			})
		).rejects.toMatchObject(bad);
		await expect(
			api.applyAddons({ changes: [{ id: 'notes', action: 'add', data: 'keep' }] })
		).rejects.toMatchObject(bad);
		await expect(
			api.applyAddons({ changes: [{ id: 'notes', action: 'remove', confirmName: 'notes' }] })
		).rejects.toMatchObject(bad);
		await expect(
			api.applyAddons({ changes: [{ id: 'calendar', action: 'add' }] })
		).rejects.toMatchObject({ status: 404, code: 'addon_not_found' });
	});

	it('answers 403 to a non-admin on every admin route', async () => {
		const api = mock();
		await asSam(api);
		const forbidden = { status: 403, code: 'forbidden' };
		await expect(api.adminAddons()).rejects.toMatchObject(forbidden);
		await expect(api.addonImpact('notes')).rejects.toMatchObject(forbidden);
		await expect(
			api.applyAddons({ changes: [{ id: 'videopreviews', action: 'add' }] })
		).rejects.toMatchObject(forbidden);
		expect((await api.me()).addons.map((a) => a.id)).toEqual(['notes', 'history']);
	});
});

describe('search in the mock', () => {
	it('refuses fewer than 2 characters', async () => {
		await expect(mock().search(' f ')).rejects.toMatchObject({
			status: 400,
			code: 'search_query_too_short'
		});
	});

	it('finds files, folders and notes, accents and case ignored, never in the trash', async () => {
		const api = mock();
		const found = await api.search('FACTURE');
		expect(found.folders.map((n) => n.name)).toEqual(['Factures']);
		expect(found.files.map((n) => [n.name, n.path.map((p) => p.name)])).toEqual([
			['facture-2026-03.pdf', ['Factures']],
			['facture-2026-04.pdf', ['Factures']]
		]);
		expect(found.files[0]).toMatchObject({ spaceKind: 'personal', spaceName: 'alex' });

		const ideas = await api.search('idees');
		expect(ideas.files).toEqual([]); // idees.txt is in the trash
		expect(ideas.addons).toEqual([
			{
				addon: 'notes',
				items: [
					{ id: '4', title: 'Idées pour Lisbonne', detail: 'Voyages', path: '/a/notes/4' }
				]
			}
		]);
		expect(ideas.unavailable).toEqual([]);
	});

	it('puts exact names first, then prefixes, then the rest', async () => {
		const found = await mock().search('photos lisbonne');
		expect(found.folders[0].name).toBe('Photos Lisbonne');
		const pdf = await mock().search('2026');
		const names = [...pdf.folders, ...pdf.files].map((n) => n.name);
		expect(names.indexOf('budget-2026.xlsx')).toBeGreaterThan(-1);
	});

	it('pages with a cursor, addon groups on the first page only', async () => {
		const api = mock();
		const first = await api.search('.pdf', { limit: 2 });
		expect(first.files).toHaveLength(2);
		expect(first.nextCursor).toBe('o:2');
		const second = await api.search('.pdf', { limit: 2, cursor: first.nextCursor! });
		expect(second.files.map((n) => n.name)).toEqual(['rapport-annuel-2026.pdf']);
		expect(second.addons).toEqual([]);
		expect(second.nextCursor).toBeNull();
		await expect(api.search('.pdf', { limit: 51 })).rejects.toMatchObject({ status: 400 });
		await expect(api.search('.pdf', { cursor: 'x' })).rejects.toMatchObject({ status: 400 });
	});

	it('needs a session', async () => {
		const api = mock();
		await api.logout();
		await expect(api.search('factures')).rejects.toMatchObject({ status: 401 });
	});
});

describe('favorites and recent files in the mock', () => {
	it('stars a file, hides it while trashed, and unstars it', async () => {
		const api = mock();
		const report = await nodeNamed(api, 'rapport-annuel-2026.pdf');
		expect(report.favorite).toBeUndefined();
		await api.addFavorite(report.id);
		await api.addFavorite(report.id); // twice: still one
		const { favorites } = await api.listFavorites();
		expect(favorites.map((f) => [f.name, f.favorite])).toEqual([
			['rapport-annuel-2026.pdf', true]
		]);
		expect(favorites[0].favoritedAt).toMatch(/^\d{4}-\d\d-\d\dT/);
		expect((await nodeNamed(api, 'rapport-annuel-2026.pdf')).favorite).toBe(true);

		await api.trashNode(report.id);
		expect((await api.listFavorites()).favorites).toEqual([]);
		await api.restoreNode(report.id);
		expect((await api.listFavorites()).favorites).toHaveLength(1);

		await api.removeFavorite(report.id);
		expect((await api.listFavorites()).favorites).toEqual([]);
		await expect(api.addFavorite('n999')).rejects.toMatchObject({
			status: 404,
			code: 'not_found'
		});
	});

	it('keeps favorites per account', async () => {
		const api = mock();
		await api.addFavorite((await nodeNamed(api, 'Factures')).id);
		await asSam(api);
		expect((await api.listFavorites()).favorites).toEqual([]);
	});

	it('pages the recent files, the first ones being the home block', async () => {
		const api = mock();
		const home = await api.home(8);
		const first = await api.listRecent({ limit: 8 });
		expect(first.items.map((n) => n.id)).toEqual(home.recent.map((n) => n.id));
		expect(first.nextCursor).toBe('o:8');
		const rest = await api.listRecent({ cursor: 'o:8' });
		expect(rest.nextCursor).toBeNull();
		expect(rest.items.every((n) => !n.isDir)).toBe(true);
		await expect(api.listRecent({ limit: 0 })).rejects.toMatchObject({ status: 400 });
		await expect(api.listRecent({ limit: 101 })).rejects.toMatchObject({ status: 400 });
	});
});

describe('links and archives in the mock', () => {
	it('lists the notes linked to a node and badges it', async () => {
		const api = mock();
		const report = await nodeNamed(api, 'rapport-annuel-2026.pdf');
		expect(report.linkedByMe).toBe(true);
		expect((await nodeNamed(api, 'budget-2026.xlsx')).linkedByMe).toBeUndefined();
		expect(await api.nodeLinks(report.id)).toEqual({
			groups: [
				{
					addon: 'notes',
					items: [{ id: '1', title: 'Points à revoir avant envoi', path: '/a/notes/1' }]
				}
			],
			unavailable: []
		});
		const budget = await nodeNamed(api, 'budget-2026.xlsx');
		expect(await api.nodeLinks(budget.id)).toEqual({
			groups: [{ addon: 'notes', items: [] }],
			unavailable: []
		});
		await expect(api.nodeLinks('n999')).rejects.toMatchObject({ status: 404 });
	});

	it('lists no group once Notes is removed', async () => {
		const api = mock();
		await api.applyAddons({ changes: [{ id: 'notes', action: 'remove' }] });
		const report = await nodeNamed(api, 'rapport-annuel-2026.pdf');
		expect(report.linkedByMe).toBeUndefined();
		expect(await api.nodeLinks(report.id)).toEqual({ groups: [], unavailable: [] });
		expect((await api.search('lisbonne')).addons).toEqual([]);
	});

	it('lists a ZIP with escaped names and encrypted entries, 415 otherwise', async () => {
		const api = mock();
		const zip = await nodeNamed(api, 'sauvegarde-photos-2025.zip');
		const listing = await api.listArchive(zip.id);
		expect(listing).toMatchObject({ format: 'zip', truncated: false, encrypted: true });
		expect(listing.entries.map((e) => e.name)).toContain('Documents/facture\\u202efdp.exe');
		expect(listing.entries.find((e) => e.name === 'Photos 2025')).toMatchObject({
			isDir: true,
			size: 0
		});
		const pdf = await nodeNamed(api, 'rapport-annuel-2026.pdf');
		await expect(api.listArchive(pdf.id)).rejects.toMatchObject({
			status: 415,
			code: 'archive_unsupported'
		});
	});
});

describe('mock helpers', () => {
	it('folds case and accents', () => {
		expect(fold('École Été')).toBe('ecole ete');
	});

	it('escapes control and bidirectional characters only', () => {
		expect(escapeEntryName('a\u202eb\u0007c/é')).toBe('a\\u202eb\\u0007c/é');
	});
});

/*
 * Review of #113: the mock follows the privacy rules of types.ts, and its
 * guards are each pinned by a test.
 */

function memoryStorage(): Pick<Storage, 'getItem' | 'setItem'> {
	let saved: string | null = null;
	return { getItem: () => saved, setItem: (_key, value) => (saved = value) };
}

const read = (path: string) =>
	readFileSync(new URL(`../../../../${path}`, import.meta.url), 'utf8');

describe('no raw bidirectional character in the sources', () => {
	it('writes them as \\uXXXX, and types.ts says the escaped form', () => {
		const bidi = /[\u061c\u200e\u200f\u202a-\u202e\u2066-\u2069]/u;
		for (const file of [
			'web/src/lib/api/types.ts',
			'web/src/lib/api/mock-v02.ts',
			'web/src/lib/api/mock.ts',
			'web/src/lib/api/v02-api.test.ts'
		]) {
			expect(bidi.test(read(file)), `${file} holds a raw bidirectional character`).toBe(
				false
			);
		}
		const types = read('web/src/lib/api/types.ts');
		expect(types).toContain('U+202E becomes');
		expect(types).toContain('4 lower-case hexadecimal digits');
	});
});

describe('notes are private to their author in the mock', () => {
	it('shows nothing of Alex to another account', async () => {
		const api = mock();
		const report = await nodeNamed(api, 'rapport-annuel-2026.pdf');
		expect((await api.search('points')).addons[0].items).toHaveLength(1);
		await asSam(api);
		expect((await api.search('points')).addons).toEqual([{ addon: 'notes', items: [] }]);
		const { spaces } = await api.listSpaces();
		const { node } = await api.createFolder({
			spaceId: spaces[0].id,
			parentId: null,
			name: 'Factures'
		});
		const root = (await api.listRoot(spaces[0].id)).children;
		expect(root.find((n) => n.id === node.id)?.linkedByMe).toBeUndefined();
		expect(await api.nodeLinks(node.id)).toEqual({
			groups: [{ addon: 'notes', items: [] }],
			unavailable: []
		});
		await expect(api.nodeLinks(report.id)).rejects.toMatchObject({ status: 404 });
	});
});

describe('the mock answers 404 for what the caller cannot read', () => {
	it('refuses another account node on favorites, links and archive', async () => {
		const api = mock();
		const zip = await nodeNamed(api, 'sauvegarde-photos-2025.zip');
		const report = await nodeNamed(api, 'rapport-annuel-2026.pdf');
		await asSam(api);
		for (const call of [
			() => api.addFavorite(report.id),
			() => api.removeFavorite(report.id),
			() => api.nodeLinks(report.id),
			() => api.listArchive(zip.id)
		]) {
			await expect(call()).rejects.toMatchObject({ status: 404, code: 'not_found' });
		}
	});

	it('refuses to star a node in the trash', async () => {
		const api = mock();
		const report = await nodeNamed(api, 'rapport-annuel-2026.pdf');
		await api.trashNode(report.id);
		await expect(api.addFavorite(report.id)).rejects.toMatchObject({ status: 404 });
	});

	it('refuses an archive listing for a folder named like an archive', async () => {
		const api = mock();
		const { spaces } = await api.listSpaces();
		const { node } = await api.createFolder({
			spaceId: spaces[0].id,
			parentId: null,
			name: 'old.zip'
		});
		await expect(api.listArchive(node.id)).rejects.toMatchObject({
			status: 415,
			code: 'archive_unsupported'
		});
	});

	it('lists nothing from a mounted folder that is offline', async () => {
		const api = createMockApi({
			latencyMs: 0,
			preset: 'ready',
			demoMounts: true,
			storage: memoryStorage()
		});
		const { spaces } = await api.listSpaces();
		const documents = spaces.find((s) => s.name === 'Documents')!;
		expect(documents.scan?.state).toBe('offline');
		const root = (await api.listRoot(documents.id)).children;
		expect(root.length).toBeGreaterThan(0);
		const found = await api.search('notes.txt');
		expect(found.files.length).toBeGreaterThan(0);
		expect([...found.files, ...found.folders].some((n) => n.spaceName === 'Documents')).toBe(
			false
		);
		const recent = await api.listRecent({ limit: 100 });
		expect(recent.items.some((n) => n.spaceName === 'Documents')).toBe(false);
		await expect(api.addFavorite(root[0].id)).rejects.toMatchObject({ status: 404 });
		await expect(api.nodeLinks(root[0].id)).rejects.toMatchObject({ status: 404 });
	});
});

/** A caller built by hand, over one mounted space, for the guards the API cannot reach. */
function handCaller(userId: number, over: Partial<Caller> = {}): Caller {
	const space: Space = {
		id: 9,
		kind: 'mounted',
		name: 'Shared',
		readOnly: false,
		access: 'write',
		usedBytes: 0,
		quotaBytes: null,
		history: false
	};
	const node = (id: string, name: string): MockNode => ({
		id,
		spaceId: 9,
		parentId: null,
		name,
		isDir: false,
		size: 10,
		mime: 'text/plain',
		createdAt: '2026-01-01T00:00:00.000Z',
		modifiedAt: '2026-01-01T00:00:00.000Z',
		trashedAt: null,
		trashRootId: null
	});
	return {
		userId,
		isAdmin: false,
		spaces: [space],
		files: { nodes: [node('a', 'visible.txt'), node('b', '.hidden.txt')], nextId: 3 },
		v02: emptyV02(Date.parse('2026-11-16T00:00:00Z')),
		now: Date.parse('2026-11-16T00:00:00Z'),
		notesOwnerId: 1,
		...over
	};
}

describe('guards of the mock that only a hand-built caller reaches', () => {
	it('keeps a favorite to the account that made it, in a shared space', () => {
		const first = handCaller(1);
		first.v02.favorites.push({ userId: 1, nodeId: 'a', at: '2026-11-15T00:00:00.000Z' });
		expect(listFavorites(first).favorites.map((f) => f.id)).toEqual(['a']);
		expect(listFavorites(handCaller(2, { v02: first.v02 })).favorites).toEqual([]);
	});

	it('leaves dot names of a mounted space out of the search', () => {
		const found = search(handCaller(1), 'txt');
		expect(found.files.map((n) => n.name)).toEqual(['visible.txt']);
	});

	it('links a note to its owner personal space only, not to a mounted one', () => {
		const caller = handCaller(1);
		caller.files.nodes.push({ ...caller.files.nodes[0], id: 'c', name: 'Projets' });
		const links = nodeLinks(caller, 'c').groups[0].items;
		expect(links).toEqual([]);
		expect(search(caller, 'projets').files[0].linkedByMe).toBeUndefined();
	});

	it('lists a component that is not running under unavailable', () => {
		const caller = handCaller(1);
		caller.v02.addons[0].state = 'error';
		expect(search(caller, 'txt').unavailable).toEqual(['notes']);
		expect(search(caller, 'txt').addons).toEqual([]);
		expect(nodeLinks(caller, 'a')).toEqual({ groups: [], unavailable: ['notes'] });
	});
});

describe('the demo failures of components', () => {
	const demo = (demoAddons: 'error' | 'busy') =>
		createMockApi({ latencyMs: 0, preset: 'ready', demoAddons, storage: memoryStorage() });

	it('leaves an added component that needs Tools in error with its message', async () => {
		const api = demo('error');
		const { addons } = await api.applyAddons({
			changes: [{ id: 'videopreviews', action: 'add' }]
		});
		const row = addons.find((a) => a.id === 'videopreviews')!;
		expect(row.state).toBe('error');
		expect(row.lastError).toMatch(/failed|failures/);
		expect((await api.me()).addons.map((a) => [a.id, a.state])).toContainEqual([
			'videopreviews',
			'error'
		]);
	});

	it('answers 409 addon_busy once, then goes through', async () => {
		const api = demo('busy');
		const request = { changes: [{ id: 'videopreviews', action: 'add' as const }] };
		await expect(api.applyAddons(request)).rejects.toMatchObject({
			status: 409,
			code: 'addon_busy'
		});
		const { addons } = await api.applyAddons(request);
		expect(addons.find((a) => a.id === 'videopreviews')?.state).toBe('waiting_tools');
	});

	it('answers 413 archive_too_large for an archive named for it', async () => {
		const storage = memoryStorage();
		const api = createMockApi({ latencyMs: 0, preset: 'ready', storage });
		const { spaces } = await api.listSpaces();
		const added = await mockAddFile(
			{ spaceId: spaces[0].id, parentId: null },
			{ name: 'trop-gros.zip', size: 10, type: 'application/zip' },
			{ storage }
		);
		await expect(api.listArchive(added.id)).rejects.toMatchObject({
			status: 413,
			code: 'archive_too_large'
		});
	});
});
