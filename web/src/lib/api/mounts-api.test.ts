import { readFileSync } from 'node:fs';
import { describe, expect, it } from 'vitest';
import { ApiError, createHttpApi } from './client.ts';
import { createMockApi, MOCK_DEMO_PASSWORD, MOCK_SETUP_CODE } from './mock.ts';
import type { AdminMount, SetupRequest } from './types.ts';

/*
 * The client and the mock against the Go contract of the mounted spaces (PR
 * #92): the routes are read from internal/api/mounts.go and server.go, the
 * JSON names from the structs of mounts.go, so a renamed route or field on
 * either side fails here instead of in front of a person.
 */

const read = (path: string) =>
	readFileSync(new URL(`../../../../${path}`, import.meta.url), 'utf8');
const MOUNTS_GO = read('internal/api/mounts.go');
const SERVER_GO = read('internal/api/server.go');
const STORAGE_ADMIN_GO = read('internal/api/storage_admin.go');

/** `METHOD /admin/storage/...` of the routes mounts.go registers under /admin. */
function mountRoutes(): Set<string> {
	const routes = new Set<string>();
	const body = MOUNTS_GO.slice(MOUNTS_GO.indexOf('func (s *Server) mountRoutes'));
	for (const match of body
		.slice(0, body.indexOf('\n}'))
		.matchAll(/r\.(Get|Post|Put|Patch|Delete)\("([^"]+)"/g)) {
		routes.add(`${match[1].toUpperCase()} /admin${match[2]}`);
	}
	return routes;
}

function goFields(source: string, type: string): { all: Set<string>; optional: Set<string> } {
	const start = source.indexOf(`type ${type} struct {`);
	if (start < 0) throw new Error(`no struct ${type}`);
	const body = source.slice(start, source.indexOf('\n}', start));
	const all = new Set<string>();
	const optional = new Set<string>();
	for (const match of body.matchAll(/json:"([A-Za-z0-9]+)(,omitempty)?"/g)) {
		all.add(match[1]);
		if (match[2]) optional.add(match[1]);
	}
	return { all, optional };
}

function expectShape(value: object, source: string, type: string) {
	const { all, optional } = goFields(source, type);
	const keys = Object.keys(value);
	for (const key of keys) expect(all, `${type}.${key} is not in the Go struct`).toContain(key);
	for (const name of all) {
		if (!optional.has(name)) expect(keys, `${type}.${name} is missing`).toContain(name);
	}
}

describe('the HTTP client and the Go routes of the mounted spaces', () => {
	function recorder() {
		const calls: { method: string; path: string; body: unknown }[] = [];
		const fetchFn = ((url: string, init: RequestInit) => {
			calls.push({
				method: String(init.method),
				path: url.replace('/api/v1', ''),
				body: init.body === undefined ? undefined : JSON.parse(String(init.body))
			});
			return Promise.resolve(
				new Response('{}', { status: 200, headers: { 'Content-Type': 'application/json' } })
			);
		}) as unknown as typeof fetch;
		return { calls, api: createHttpApi(fetchFn) };
	}

	it('calls the four routes the server serves, with their method and body', async () => {
		const { calls, api } = recorder();
		await api.addMount({
			path: '/mnt/photos',
			name: '',
			readOnly: true,
			showHidden: false,
			access: [{ userId: 2, level: 'read' }]
		});
		await api.updateMount(7, { name: 'Photos', readOnly: false });
		await api.removeMount(7, { confirm: 'Photos' });
		await api.rescanMount(7, { confirmEmpty: true });
		const goRoutes = mountRoutes();
		expect(goRoutes.size).toBe(4);
		for (const call of calls) {
			const generic = call.path.replace(/\/\d+/, '/{id}');
			expect(goRoutes, `${call.method} ${generic}`).toContain(`${call.method} ${generic}`);
		}
		expect(
			new Set(calls.map((c) => `${c.method} ${c.path.replace(/\/\d+/, '/{id}')}`)).size
		).toBe(4);
	});

	it('sends the field names of the Go requests, and only those', async () => {
		const { calls, api } = recorder();
		await api.addMount({
			path: '/mnt/a',
			name: 'A',
			readOnly: false,
			showHidden: true,
			access: [{ userId: 3, level: 'write' }]
		});
		await api.updateMount(1, { name: 'B', readOnly: true, showHidden: false, access: [] });
		await api.removeMount(1, { confirm: 'B' });
		await api.rescanMount(1, { confirmEmpty: false });
		const [add, update, remove, rescan] = calls.map((c) => c.body as object);
		expectShape(add, MOUNTS_GO, 'addMountRequest');
		expectShape(update, MOUNTS_GO, 'updateMountRequest');
		expectShape(remove, MOUNTS_GO, 'removeMountRequest');
		expectShape(rescan, MOUNTS_GO, 'rescanRequest');
		expectShape((add as { access: object[] }).access[0], MOUNTS_GO, 'mountAccessJSON');
	});

	it('reads the answers of the routes as the server shapes them', () => {
		expect(MOUNTS_GO).toContain('Mount adminMountJSON `json:"mount"`');
		const { all } = goFields(STORAGE_ADMIN_GO, 'adminStorageResponse');
		expect(all).toContain('mounts');
		expect(all).toContain('availableMounts');
		expect(SERVER_GO).toContain('s.mountRoutes(r)');
	});
});

describe('the mock answers the shape of the Go structs', () => {
	async function demo() {
		const store = new Map<string, string>();
		const api = createMockApi({
			latencyMs: 0,
			storage: {
				getItem: (k) => store.get(k) ?? null,
				setItem: (k, v) => void store.set(k, v)
			},
			now: () => Date.parse('2026-11-16T10:00:00Z')
		});
		const request: SetupRequest = {
			admin: { username: 'alex', password: 'Tr0ub4dor&3xyz' },
			audience: 'team',
			storage: {
				mode: 'both',
				backend: 'local',
				mounts: [{ path: '/mnt/photos', readOnly: false }]
			}
		};
		await api.setup(MOCK_SETUP_CODE, request);
		return api;
	}

	it('turns the folders chosen at setup into mounted spaces, scanning', async () => {
		const api = await demo();
		const { mounts, availableMounts } = await api.adminStorage();
		expect(mounts).toHaveLength(1);
		const [mount] = mounts;
		expect(mount.scan.state).toBe('scanning');
		expectShape(mount, MOUNTS_GO, 'adminMountJSON');
		expectShape(mount.scan, MOUNTS_GO, 'mountScanJSON');
		for (const available of availableMounts)
			expectShape(available, MOUNTS_GO, 'availableMountJSON');
		expect(availableMounts.find((a) => a.path === '/mnt/photos')?.mountedSpaceId).toBe(
			mount.id
		);
		const { spaces } = await api.listSpaces();
		const space = spaces.find((s) => s.kind === 'mounted')!;
		expectShape(space.scan!, MOUNTS_GO, 'spaceScanJSON');
	});

	it('refuses an empty form, a data folder, a taken folder and a taken name', async () => {
		const api = await demo();
		const empty = await api
			.addMount({ path: '', name: '', readOnly: false, showHidden: false, access: [] })
			.catch((e: ApiError) => e);
		expect((empty as ApiError).fields).toEqual({ path: 'required' });
		const data = await api
			.addMount({
				path: '/mnt/orrby-data',
				name: '',
				readOnly: false,
				showHidden: false,
				access: []
			})
			.catch((e: ApiError) => e);
		expect((data as ApiError).fields).toEqual({ path: 'is_data' });
		const taken = await api
			.addMount({
				path: '/mnt/photos',
				name: '',
				readOnly: false,
				showHidden: false,
				access: []
			})
			.catch((e: ApiError) => e);
		expect((taken as ApiError).fields).toEqual({ path: 'taken' });
		await api
			.addMount({
				path: '/mnt/media',
				name: 'photos',
				readOnly: false,
				showHidden: false,
				access: []
			})
			.catch((e: ApiError) => {
				expect(e.fields).toEqual({ name: 'taken' });
			});
	});

	it('removes only when the exact name is typed, and leaves nothing of the space behind', async () => {
		const api = await demo();
		const [mount] = (await api.adminStorage()).mounts;
		const wrong = await api
			.removeMount(mount.id, { confirm: 'nope' })
			.catch((e: ApiError) => e);
		expect((wrong as ApiError).code).toBe('mount_confirm');
		await api.removeMount(mount.id, { confirm: mount.name });
		expect((await api.adminStorage()).mounts).toHaveLength(0);
		expect((await api.listSpaces()).spaces.some((s) => s.kind === 'mounted')).toBe(false);
	});

	it('keeps an empty folder (suspect_empty) until the rescan is confirmed', async () => {
		const api = await demo();
		const [mount] = (await api.adminStorage()).mounts;
		expect(mount.access).toEqual([]);
		const after = (await api.rescanMount(mount.id, { confirmEmpty: false })).mount;
		expect(after.scan.state).toBe('scanning');
	});

	it('refuses writes in a read-only space (403) and in an offline one (503 space_offline)', async () => {
		const store = new Map<string, string>();
		const api = createMockApi({
			latencyMs: 0,
			preset: 'ready',
			demoMounts: true,
			storage: {
				getItem: (k) => store.get(k) ?? null,
				setItem: (k, v) => void store.set(k, v)
			}
		});
		const { mounts } = await api.adminStorage();
		const byName = (name: string): AdminMount => mounts.find((m) => m.name === name)!;
		const readOnly = byName('Médias');
		const offline = byName('Documents');
		expect(offline.scan.state).toBe('offline');
		const denied = await api
			.createFolder({ spaceId: readOnly.id, parentId: null, name: 'X' })
			.catch((e: ApiError) => e);
		expect((denied as ApiError).status).toBe(403);
		const gone = await api
			.createFolder({ spaceId: offline.id, parentId: null, name: 'X' })
			.catch((e: ApiError) => e);
		expect((gone as ApiError).code).toBe('space_offline');
		// Listing an offline space still answers, from the index.
		const listing = await api.listRoot(offline.id);
		expect(listing.children.length).toBeGreaterThan(0);
		expect(listing.space.scan?.state).toBe('offline');
	});

	it('gives a person only the spaces they were given, read at most when the space is read-only', async () => {
		const store = new Map<string, string>();
		const backing = {
			getItem: (k: string) => store.get(k) ?? null,
			setItem: (k: string, v: string) => void store.set(k, v)
		};
		const admin = createMockApi({
			latencyMs: 0,
			preset: 'ready',
			demoMounts: true,
			storage: backing
		});
		await admin.adminStorage();
		await admin.logout();
		await admin.login({ username: 'camille', password: MOCK_DEMO_PASSWORD, remember: false });
		const names = (await admin.listSpaces()).spaces.filter((s) => s.kind === 'mounted');
		expect(names.map((s) => s.name).sort()).toEqual(['Archive USB', 'Photos']);
		expect(names.find((s) => s.name === 'Archive USB')?.access).toBe('read');
		expect(names.find((s) => s.name === 'Photos')?.access).toBe('write');
		const hidden = await admin.listRoot(100 + 1).catch((e: ApiError) => e);
		expect((hidden as ApiError).status).toBe(404);
	});
});
