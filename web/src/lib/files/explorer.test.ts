import { readFileSync } from 'node:fs';
import { beforeEach, describe, expect, it, vi } from 'vitest';
import { ApiError, createHttpApi } from '#lib/api/client.ts';
import { createMockApi, MOCK_SETUP_CODE } from '#lib/api/mock.ts';
import type { Api } from '#lib/api/types.ts';
import { Explorer } from './explorer.svelte.ts';
import { FilesStore, LEAVE_MS } from './files.svelte.ts';
import { moveBlock } from './model.ts';
import { FolderPicker } from './picker.svelte.ts';
import { SpacesStore } from './spaces.svelte.ts';
import { TrashStore, trashLocation } from './trash.svelte.ts';

/** The calls the UI made, by Api method name, with their arguments. */
type Call = { name: string; args: unknown[] };

/** Wraps an Api so every call is written down. */
function recording(inner: Api, calls: Call[]): Api {
	return new Proxy(inner, {
		get(target, name: string) {
			const value = target[name as keyof Api] as (...args: unknown[]) => unknown;
			return (...args: unknown[]) => {
				calls.push({ name, args });
				return value.apply(target, args);
			};
		}
	});
}

function memoryStorage() {
	const data = new Map<string, string>();
	return {
		getItem: (key: string) => data.get(key) ?? null,
		setItem: (key: string, value: string) => void data.set(key, value)
	};
}

async function setup() {
	const calls: Call[] = [];
	const mock = createMockApi({ storage: memoryStorage(), latencyMs: 0 });
	await mock.setup(MOCK_SETUP_CODE, {
		admin: { username: 'alex', password: 'correct-horse-9' },
		audience: 'personal',
		storage: { mode: 'managed', backend: 'local', mounts: [] }
	});
	const api = recording(mock, calls);
	const files = new FilesStore([], () => 'en');
	const spaces = new SpacesStore(api);
	const explorer = new Explorer(api, files, spaces);
	return { api, calls, files, spaces, explorer };
}

describe('Explorer', () => {
	let app: Awaited<ReturnType<typeof setup>>;
	const idOf = (name: string) => app.files.entries.find((e) => e.name === name)!.id;

	beforeEach(async () => {
		app = await setup();
	});

	it('opens My files by itself: the personal space root, folders first', async () => {
		await app.explorer.open({});
		expect(app.explorer.status).toBe('ready');
		expect(app.explorer.space?.kind).toBe('personal');
		expect(app.explorer.folder).toBeNull();
		expect(app.explorer.path).toEqual([]);
		expect(app.explorer.title).toBe('My files');
		expect(app.files.visible[0].kind).toBe('folder');
		expect(app.explorer.target).toEqual({ spaceId: app.explorer.space!.id, parentId: null });
	});

	it('keeps the list when a reload fails, and says so', async () => {
		let down = false;
		const flaky = new Proxy(app.api, {
			get(target, name: string) {
				const value = target[name as keyof Api] as (...args: unknown[]) => unknown;
				return (...args: unknown[]) => {
					if (down && (name === 'listRoot' || name === 'listFolder')) {
						return Promise.reject(new ApiError(500, 'internal', 'down'));
					}
					return value.apply(target, args);
				};
			}
		});
		const explorer = new Explorer(flaky, app.files, app.spaces);
		const seen: unknown[] = [];
		explorer.onReloadFailed = (error) => seen.push(error);
		await explorer.open({});
		const before = app.files.entries.map((e) => e.id);
		expect(before.length).toBeGreaterThan(0);

		down = true;
		await explorer.reload();
		expect(explorer.status).toBe('ready');
		expect(app.files.entries.map((e) => e.id)).toEqual(before);
		expect(seen).toHaveLength(1);

		// Opening another place that fails still shows the error page.
		await explorer.open({ folderId: before[0] });
		expect(explorer.status).toBe('error');
		expect(seen).toHaveLength(1);
	});

	it('says a failed refresh once while the server stays down, and again after it came back', async () => {
		let down = false;
		const flaky = new Proxy(app.api, {
			get(target, name: string) {
				const value = target[name as keyof Api] as (...args: unknown[]) => unknown;
				return (...args: unknown[]) => {
					if (down && (name === 'listRoot' || name === 'listFolder')) {
						return Promise.reject(new ApiError(0, 'network', 'down'));
					}
					return value.apply(target, args);
				};
			}
		});
		const explorer = new Explorer(flaky, app.files, app.spaces);
		const seen: unknown[] = [];
		explorer.onReloadFailed = (error) => seen.push(error);
		await explorer.open({});

		down = true;
		for (let poll = 0; poll < 4; poll++) await explorer.reload();
		expect(seen).toHaveLength(1);

		down = false;
		await explorer.reload();
		down = true;
		await explorer.reload();
		expect(seen).toHaveLength(2);
	});

	it('opens a folder with its path, and says where uploads go', async () => {
		await app.explorer.open({});
		const projects = idOf('Projets');
		await app.explorer.open({ folderId: projects });
		expect(app.explorer.title).toBe('Projets');
		expect(app.explorer.path).toEqual([{ id: projects, name: 'Projets' }]);
		expect(
			app.explorer.isShowing({ spaceId: app.explorer.space!.id, parentId: projects })
		).toBe(true);
		expect(app.explorer.isShowing({ spaceId: app.explorer.space!.id, parentId: null })).toBe(
			false
		);
	});

	it('shows a missing folder as not_found, and keeps no entries from the old one', async () => {
		await app.explorer.open({});
		await app.explorer.open({ folderId: 'nope' });
		expect(app.explorer.status).toBe('error');
		expect(app.explorer.failure).toBe('not_found');
		expect(app.files.entries).toEqual([]);
	});

	it('clears the search and the selection when the place changes', async () => {
		await app.explorer.open({});
		app.files.query = 'lisbo';
		app.files.select(idOf('Photos Lisbonne'));
		await app.explorer.open({ folderId: idOf('Projets') });
		expect(app.files.query).toBe('');
		expect(app.files.selected).toBeNull();
	});

	it('ignores a slow answer for a place the person has already left', async () => {
		await app.explorer.open({});
		const projects = idOf('Projets');
		const photos = idOf('Photos Lisbonne');
		const slow = app.explorer.open({ folderId: projects });
		await app.explorer.open({ folderId: photos });
		await slow;
		expect(app.explorer.title).toBe('Photos Lisbonne');
	});

	it('creates a folder, selects it, and passes the server refusal on', async () => {
		await app.explorer.open({});
		const node = await app.explorer.createFolder('Archives');
		expect(app.files.selectedId).toBe(node.id);
		expect(app.files.entries.some((e) => e.name === 'Archives')).toBe(true);
		await expect(app.explorer.createFolder('Archives')).rejects.toMatchObject({
			status: 422,
			fields: { name: 'taken' }
		});
	});

	it('renames and moves, then shows the folder as the server has it', async () => {
		await app.explorer.open({});
		await app.explorer.rename(idOf('Vide'), 'Vide 2');
		expect(app.files.entries.some((e) => e.name === 'Vide 2')).toBe(true);
		await app.explorer.move(idOf('notes-reunion.md'), idOf('Projets'));
		expect(app.files.entries.some((e) => e.name === 'notes-reunion.md')).toBe(false);
		await expect(app.explorer.move(idOf('Projets'), idOf('Projets'))).rejects.toMatchObject({
			fields: { parentId: 'invalid' }
		});
	});

	describe('trash', () => {
		beforeEach(() => vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout'] }));

		it('slides the row out, trashes it on the server, and the Undo restores it', async () => {
			await app.explorer.open({});
			const id = idOf('budget-2026.xlsx');
			const undo = await app.explorer.trash(id);
			vi.advanceTimersByTime(LEAVE_MS);
			expect(app.files.entries.some((e) => e.id === id)).toBe(false);
			expect((await app.api.listTrash()).items.some((i) => i.id === id)).toBe(true);
			await undo!();
			expect(app.files.entries.some((e) => e.id === id)).toBe(true);
			expect((await app.api.listTrash()).items.some((i) => i.id === id)).toBe(false);
		});

		it('puts the row back when the server refuses', async () => {
			await app.explorer.open({});
			const id = idOf('budget-2026.xlsx');
			await app.api.trashNode(id);
			await expect(app.explorer.trash(id)).rejects.toMatchObject({ status: 404 });
			vi.advanceTimersByTime(LEAVE_MS);
			expect(app.files.entries.some((e) => e.id === id)).toBe(true);
		});
	});
});

describe('FolderPicker', () => {
	it('lists subfolders only, never the node being moved, and follows the path', async () => {
		const { api } = await setup();
		const space = (await api.listSpaces()).spaces[0];
		const root = await api.listRoot(space.id);
		const projects = root.children.find((n) => n.name === 'Projets')!;
		const picker = new FolderPicker(api, projects.id);
		await picker.go(space.id, null);
		expect(picker.status).toBe('ready');
		expect(picker.folders.every((f) => f.isDir)).toBe(true);
		expect(picker.folders.some((f) => f.id === projects.id)).toBe(false);
		const photos = picker.folders.find((f) => f.name === 'Photos Lisbonne')!;
		await picker.go(space.id, photos.id);
		expect(picker.path).toEqual([{ id: photos.id, name: 'Photos Lisbonne' }]);
		expect(picker.target).toEqual({
			id: photos.id,
			spaceId: space.id,
			path: [{ id: photos.id, name: 'Photos Lisbonne' }]
		});
		await picker.go(space.id, 'nope');
		expect([picker.status, picker.failure]).toEqual(['error', 'not_found']);
	});

	it('offers a destination that moveBlock accepts, and none that it refuses', async () => {
		const { api } = await setup();
		const space = (await api.listSpaces()).spaces[0];
		const root = await api.listRoot(space.id);
		const projects = root.children.find((n) => n.name === 'Projets')!;
		const picker = new FolderPicker(api, projects.id);
		const entry = { id: projects.id, spaceId: space.id, parentId: null };
		await picker.go(space.id, null);
		expect(moveBlock(entry, picker.target)).toBe('same_place');
		await picker.go(space.id, picker.folders.find((f) => f.name === 'Factures')!.id);
		expect(moveBlock(entry, picker.target)).toBeNull();
	});
});

describe('TrashStore', () => {
	it('lists, restores, deletes forever and empties, keeping the spaces up to date', async () => {
		const { api, spaces } = await setup();
		await spaces.load();
		const before = spaces.personal!.usedBytes!;
		const store = new TrashStore(api, spaces);
		await store.load();
		expect(store.status).toBe('ready');
		expect(store.items.map((i) => i.name)).toEqual(['ancien-devis.pdf', 'Brouillons']);
		await store.restore(store.items[0].id);
		expect(store.items.map((i) => i.name)).toEqual(['Brouillons']);
		const folder = store.items[0].id;
		await store.deleteForever(folder);
		expect(store.items).toEqual([]);
		await vi.waitFor(() => expect(spaces.personal!.usedBytes).toBe(before - 2 * 1024));
		await store.empty();
		expect(store.items).toEqual([]);
	});

	it('shows a failed load as an error with its kind', async () => {
		const { api, spaces } = await setup();
		await api.logout();
		const store = new TrashStore(api, spaces);
		await store.load();
		expect([store.status, store.failure]).toEqual(['error', 'other']);
	});

	it('writes where an item was from the space root down', () => {
		expect(trashLocation('My files', [])).toBe('My files');
		expect(
			trashLocation('My files', [
				{ id: 'a', name: 'Projets' },
				{ id: 'b', name: 'Maquettes' }
			])
		).toBe('My files / Projets / Maquettes');
	});
});

/* ---- The UI against the contract (types.ts) ---- */

const TYPES = readFileSync(new URL('../api/types.ts', import.meta.url), 'utf8');

/** The route table of types.ts: "GET /nodes/{id} getNode" per Api method. */
function documentedRoutes(): Map<string, { method: string; path: string }> {
	const routes = new Map<string, { method: string; path: string }>();
	for (const line of TYPES.split('\n')) {
		const match = /^ \*\s{2}(GET|POST|PATCH|DELETE)\s+(\S+)\s+(\w+)/.exec(line);
		if (match) routes.set(match[3], { method: match[1], path: match[2] });
	}
	return routes;
}

/** The fields of a request interface of types.ts, and which are required. */
function requestFields(name: string): { all: string[]; required: string[] } {
	const body = new RegExp(`export interface ${name} \\{([^}]*)\\}`).exec(TYPES)?.[1] ?? '';
	const fields = [...body.matchAll(/^\t(\w+)(\?)?:/gm)];
	return {
		all: fields.map((f) => f[1]),
		required: fields.filter((f) => !f[2]).map((f) => f[1])
	};
}

describe('the UI against the contract', () => {
	it('reads the whole files route table of types.ts', () => {
		const routes = documentedRoutes();
		for (const name of [
			'listSpaces',
			'listRoot',
			'getNode',
			'listFolder',
			'createFolder',
			'updateNode',
			'trashNode',
			'listTrash',
			'restoreNode',
			'deleteForever',
			'emptyTrash',
			'downloadUrl',
			'prepareZip',
			'zipUrl'
		]) {
			expect(routes.has(name), name).toBe(true);
		}
	});

	it('sends each call the UI makes to the documented route, with the documented fields', async () => {
		const app = await setup();
		const routes = documentedRoutes();

		// Everything the screens do: browse, create, rename, move, trash, undo, trash page, picker.
		await app.explorer.open({});
		const id = (name: string) => app.files.entries.find((e) => e.name === name)!.id;
		await app.explorer.open({ folderId: id('Projets') });
		await app.explorer.open({});
		await app.explorer.createFolder('Contrat');
		await app.explorer.rename(id('Contrat'), 'Contrats');
		await app.explorer.move(id('Contrats'), id('Projets'));
		const undo = await app.explorer.trash(id('budget-2026.xlsx'));
		await undo!();
		const space = app.explorer.space!;
		await new FolderPicker(app.api, id('Vide')).go(space.id, null);
		const trash = new TrashStore(app.api, app.spaces);
		await trash.load();
		await trash.restore(trash.items[0].id);
		await trash.deleteForever(trash.items[0].id);
		await trash.empty();
		app.api.downloadUrl(id('main.go'));

		const seen = new Set(app.calls.map((c) => c.name));
		for (const name of [
			'listSpaces',
			'listRoot',
			'listFolder',
			'createFolder',
			'updateNode',
			'trashNode',
			'restoreNode',
			'listTrash',
			'deleteForever',
			'emptyTrash',
			'downloadUrl'
		]) {
			expect(seen.has(name), `the UI never called ${name}`).toBe(true);
		}
		for (const call of app.calls) {
			expect(routes.has(call.name), `${call.name} is not in the route table`).toBe(true);
		}

		const body = (name: string) =>
			app.calls.filter((c) => c.name === name).map((c) => c.args.at(-1));
		for (const arg of body('createFolder')) {
			const fields = requestFields('CreateFolderRequest');
			expect(Object.keys(arg as object).every((k) => fields.all.includes(k))).toBe(true);
			expect(fields.required.every((k) => k in (arg as object))).toBe(true);
		}
		for (const arg of body('updateNode')) {
			const fields = requestFields('UpdateNodeRequest');
			expect(Object.keys(arg as object).every((k) => fields.all.includes(k))).toBe(true);
		}
	});

	it('maps every documented files method to the documented method and path in the real client', async () => {
		const sent: { method: string; path: string; body: unknown }[] = [];
		const api = createHttpApi(async (input, init) => {
			sent.push({
				method: init?.method ?? 'GET',
				path: String(input),
				body: init?.body ? JSON.parse(String(init.body)) : undefined
			});
			return new Response('{}', {
				status: 200,
				headers: { 'Content-Type': 'application/json' }
			});
		}, '/api/v1');
		const calls: Record<string, () => unknown> = {
			listSpaces: () => api.listSpaces(),
			listRoot: () => api.listRoot(7),
			getNode: () => api.getNode('n1'),
			listFolder: () => api.listFolder('n1'),
			createFolder: () => api.createFolder({ spaceId: 7, parentId: null, name: 'x' }),
			updateNode: () => api.updateNode('n1', { name: 'y' }),
			trashNode: () => api.trashNode('n1'),
			listTrash: () => api.listTrash(),
			restoreNode: () => api.restoreNode('n1'),
			deleteForever: () => api.deleteForever('n1'),
			emptyTrash: () => api.emptyTrash(),
			prepareZip: () => api.prepareZip(['n1'])
		};
		const routes = documentedRoutes();
		for (const [name, call] of Object.entries(calls)) {
			sent.length = 0;
			await call();
			const route = routes.get(name)!;
			const expected = route.path.replace('{id}', name === 'listRoot' ? '7' : 'n1');
			expect(sent, name).toEqual([
				expect.objectContaining({ method: route.method, path: `/api/v1${expected}` })
			]);
		}
		expect(api.downloadUrl('n1')).toBe(
			`/api/v1${routes.get('downloadUrl')!.path.replace('{id}', 'n1')}`
		);
		// The selection goes in the body, never in the address.
		sent.length = 0;
		await api.prepareZip(['a', 'b']);
		expect(sent[0].body).toEqual({ ids: ['a', 'b'] });
		expect(api.zipUrl('T0K')).toBe(
			`/api/v1${routes.get('zipUrl')!.path.replace('{token}', 'T0K')}`
		);
	});
});
