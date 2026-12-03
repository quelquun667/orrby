import { readFileSync } from 'node:fs';
import { describe, expect, it } from 'vitest';
import { ApiError, createHttpApi } from './client.ts';
import { createMockApi } from './mock.ts';
import { emptyV02 } from './mock-v02.ts';
import type { Caller } from './mock-v02.ts';
import type { MockNode } from './mock-files.ts';
import { normalizeLayout, storageFolder, storageReport } from './mock-v02b.ts';
import { HOME_BLOCKS, HOME_TEMPLATES } from './types.ts';
import type { Api, PlacedNode, Space, SpaceKind } from './types.ts';

/*
 * The second v0.2 contract wave (#133): the client's paths, and the mock's
 * answers to the Storage routes and the home layout, with the rules written
 * in types.ts.
 */

function mock(demoCleanup = true): Api {
	let saved: string | null = null;
	return createMockApi({
		latencyMs: 0,
		preset: 'ready',
		demoCleanup,
		storage: { getItem: () => saved, setItem: (_key, value) => (saved = value) }
	});
}

async function failure(promise: Promise<unknown>): Promise<ApiError> {
	try {
		await promise;
	} catch (error) {
		if (error instanceof ApiError) return error;
		throw error;
	}
	throw new Error('the call did not fail');
}

const names = (nodes: readonly PlacedNode[]) => nodes.map((n) => n.name);

describe('client paths of the second wave', () => {
	it('sends each call to its route', async () => {
		const calls: string[] = [];
		const api = createHttpApi(((url: string, init: RequestInit) => {
			calls.push(`${init.method} ${url}${init.body ? ` ${String(init.body)}` : ''}`);
			return Promise.resolve(new Response(null, { status: 204 }));
		}) as typeof fetch);
		await api.storageReport();
		await api.storageReport({ space: 3, olderThan: '5y' });
		await api.storageFolder('n 1');
		await api.storageDuplicates({ space: 3, cursor: 'o:50' });
		await api.saveHomeLayout({ template: 'team', blocks: [{ id: 'quota', hidden: true }] });
		expect(calls).toEqual([
			'GET /api/v1/storage/report',
			'GET /api/v1/storage/report?space=3&olderThan=5y',
			'GET /api/v1/storage/folders/n%201',
			'GET /api/v1/storage/duplicates?space=3&cursor=o%3A50',
			'PUT /api/v1/home/layout {"template":"team","blocks":[{"id":"quota","hidden":true}]}'
		]);
	});
});

describe('home templates', () => {
	it('list every block once, as the server does (home_layout.go)', () => {
		for (const blocks of Object.values(HOME_TEMPLATES)) {
			expect(blocks.map((b) => b.id).toSorted()).toEqual([...HOME_BLOCKS].toSorted());
		}
		// The same text as TestHomeSendsDefaultLayout in v02_routes_test.go.
		expect(JSON.stringify({ template: 'personal', blocks: HOME_TEMPLATES.personal })).toBe(
			'{"template":"personal","blocks":[{"id":"space","hidden":false},{"id":"devices","hidden":false},{"id":"recent","hidden":false},{"id":"favorites","hidden":false},{"id":"teamSpaces","hidden":true},{"id":"quota","hidden":true}]}'
		);
		expect(JSON.stringify({ template: 'team', blocks: HOME_TEMPLATES.team })).toBe(
			'{"template":"team","blocks":[{"id":"teamSpaces","hidden":false},{"id":"quota","hidden":false},{"id":"recent","hidden":false},{"id":"favorites","hidden":false},{"id":"space","hidden":true},{"id":"devices","hidden":true}]}'
		);
	});
});

describe('home templates against the Go side', () => {
	it('equal the one shared file that TestHomeTemplatesMatchTheSharedFile reads', () => {
		const shared = JSON.parse(
			readFileSync(
				new URL('../../../../internal/api/testdata/home-templates.json', import.meta.url),
				'utf8'
			)
		) as Record<string, { template: string; blocks: unknown[] }>;
		expect(Object.keys(shared).toSorted()).toEqual(Object.keys(HOME_TEMPLATES).toSorted());
		for (const [name, blocks] of Object.entries(HOME_TEMPLATES)) {
			expect(shared[name]).toEqual({ template: name, blocks });
		}
	});
});

describe('home layout in the mock', () => {
	it('sends the default, then the saved layout, to this account only', async () => {
		const api = mock(false);
		expect((await api.home()).layout).toEqual({
			template: 'personal',
			blocks: HOME_TEMPLATES.personal
		});
		const saved = await api.saveHomeLayout({
			template: 'team',
			blocks: [
				{ id: 'recent', hidden: false },
				{ id: 'space', hidden: false }
			]
		});
		expect((await api.home()).layout).toEqual(saved);

		await api.createUser({ username: 'sam', password: 'Tr0ub4dor&3xyz', isAdmin: false });
		await api.logout();
		await api.login({ username: 'sam', password: 'Tr0ub4dor&3xyz', remember: false });
		expect((await api.home()).layout?.template).toBe('personal');
	});

	it('ignores unknown ids, keeps the first of a duplicate, puts back what is left out', () => {
		const layout = normalizeLayout({
			template: 'team',
			blocks: [
				{ id: 'recent', hidden: true },
				{ id: 'weather', hidden: false },
				{ id: 'recent', hidden: false },
				{ id: 'teamSpaces', hidden: false }
			]
		});
		// quota follows teamSpaces, favorites follows recent... in the template's
		// order once placed: each missing block goes after its template predecessor.
		expect(layout.template).toBe('team');
		expect(layout.blocks.map((b) => `${b.id}${b.hidden ? '-' : ''}`)).toEqual([
			'recent-',
			'favorites',
			'space-',
			'devices-',
			'teamSpaces',
			'quota'
		]);
		// A layout saved before a block existed still loads with every block.
		const old = normalizeLayout({
			template: 'personal',
			blocks: [{ id: 'quota', hidden: false }]
		});
		expect(old.blocks.map((b) => b.id).toSorted()).toEqual([...HOME_BLOCKS].toSorted());
		expect(old.blocks[0]).toEqual({ id: 'space', hidden: false });
	});

	it('refuses a bad shape with 422 and the field', async () => {
		const api = mock(false);
		const cases: [unknown, Record<string, string>][] = [
			[{ blocks: [] }, { template: 'required' }],
			[{ template: 'company', blocks: [] }, { template: 'invalid' }],
			[{ template: 'team' }, { blocks: 'invalid' }],
			[{ template: 'team', blocks: [{ id: 'space' }] }, { blocks: 'invalid' }],
			[{ template: 'team', blocks: [{ id: 3, hidden: false }] }, { blocks: 'invalid' }],
			[
				{
					template: 'team',
					blocks: Array.from({ length: 51 }, () => ({ id: 'x', hidden: false }))
				},
				{ blocks: 'invalid' }
			]
		];
		for (const [request, fields] of cases) {
			const error = await failure(api.saveHomeLayout(request as never));
			expect(error.status).toBe(422);
			expect(error.fields).toEqual(fields);
		}
		expect((await api.home()).layout?.blocks).toEqual(HOME_TEMPLATES.personal);
	});
});

describe('storage report in the mock', () => {
	it('adds up, lists the big and old files, and keeps the trash line', async () => {
		const api = mock();
		const report = await api.storageReport({ olderThan: '2y' });
		expect(report.space.kind).toBe('personal');
		const sum = (key: 'bytes' | 'files') => report.categories.reduce((s, c) => s + c[key], 0);
		expect(report.totalBytes).toBe(sum('bytes'));
		expect(report.totalFiles).toBe(sum('files'));
		const trash = report.categories.find((c) => c.category === 'trash')!;
		expect(trash.files).toBe(2);
		// Folders and root files add up to the live part.
		const live = report.folders.reduce((s, f) => s + f.totalBytes, 0) + report.rootFiles.bytes;
		expect(live).toBe(report.totalBytes - trash.bytes);
		expect(report.folders[0].name).toBe('Archives 2021');
		expect(report.biggestFiles[0].name).toBe('film-vacances-2020.mp4');
		expect(report.biggestFiles[0].path.map((p) => p.name)).toEqual(['Archives 2021']);
		expect(report.extensions[0].extension).toBe('mp4');
		expect(report.old.olderThan).toBe('2y');
		expect(names(report.old.biggest)).toEqual([
			'film-vacances-2020.mp4',
			'photos-lisbonne-2021.zip',
			'tramway.jpg',
			'rapport-annuel-2020.pdf',
			// Same size: by name.
			'contrat-location-scan.pdf',
			'contrat-location.pdf'
		]);
		expect(names((await api.storageReport({ olderThan: '5y' })).old.biggest)).toEqual([
			'film-vacances-2020.mp4',
			'rapport-annuel-2020.pdf'
		]);
	});

	it('refuses a bad age, an unknown space and another account’s space', async () => {
		const api = mock();
		expect((await failure(api.storageReport({ olderThan: '3y' as never }))).status).toBe(400);
		expect((await failure(api.storageReport({ space: 999 }))).status).toBe(404);
		const alexSpace = (await api.storageReport()).space.id;
		await api.createUser({ username: 'sam', password: 'Tr0ub4dor&3xyz', isAdmin: false });
		await api.logout();
		await api.login({ username: 'sam', password: 'Tr0ub4dor&3xyz', remember: false });
		expect((await failure(api.storageReport({ space: alexSpace }))).status).toBe(404);
		const own = await api.storageReport();
		expect(own.totalFiles).toBe(0);
		expect((await api.storageDuplicates()).groups).toEqual([]);
	});

	it('goes down into a folder with recursive sizes', async () => {
		const api = mock();
		const report = await api.storageReport();
		const archives = report.folders.find((f) => f.name === 'Archives 2021')!;
		const answer = await api.storageFolder(archives.id);
		expect(answer.folder.totalBytes).toBe(archives.totalBytes);
		expect(answer.children.reduce((s, c) => s + c.totalBytes, 0)).toBe(archives.totalBytes);
		const scans = answer.children.find((c) => c.name === 'Scans')!;
		expect(scans).toMatchObject({ isDir: true, totalFiles: 1, totalBytes: 860 * 1024 });
		const inside = await api.storageFolder(scans.id);
		expect(inside.path.map((p) => p.name)).toEqual(['Archives 2021']);
		// A file, a trashed folder and an unknown id are all 404.
		const file = answer.children.find((c) => !c.isDir)!;
		expect((await failure(api.storageFolder(file.id))).status).toBe(404);
		const trashed = (await api.listTrash()).items.find((i) => i.isDir)!;
		expect((await failure(api.storageFolder(trashed.id))).status).toBe(404);
		expect((await failure(api.storageFolder('nope'))).status).toBe(404);
	});

	it('groups duplicates, most wasted first, and counts the files being hashed', async () => {
		const api = mock();
		const dups = await api.storageDuplicates();
		expect(dups.groups.map((g) => names(g.copies))).toEqual([
			['sauvegarde-photos-2025 (2).zip', 'sauvegarde-photos-2025.zip'],
			['tramway.jpg', 'tramway.jpg'],
			['contrat-location.pdf', 'contrat-location-scan.pdf']
		]);
		for (const g of dups.groups) {
			expect(g.wastedBytes).toBe(g.size * (g.copies.length - 1));
			expect(g.copies.every((c) => c.size === g.size)).toBe(true);
		}
		expect(dups.wastedBytes).toBe(dups.groups.reduce((s, g) => s + g.wastedBytes, 0));
		expect(dups.hashing).toBe(1);
		expect(dups.nextCursor).toBeNull();
		expect((await failure(api.storageDuplicates({ cursor: 'x' }))).status).toBe(400);
		expect((await api.storageDuplicates({ cursor: 'o:50' })).groups).toEqual([]);
	});

	it('leaves a trashed copy out of its group', async () => {
		const api = mock();
		const first = (await api.storageDuplicates()).groups[1];
		await api.trashNode(first.copies[0].id);
		const after = await api.storageDuplicates();
		expect(after.groups.map((g) => g.sha256)).not.toContain(first.sha256);
	});
});

/**
 * A caller built by hand over one space of `kind`, with the nodes given as
 * [id, parent, name, size, modified year, trashed]; a node without a size is
 * a folder. The API cannot build a mounted space with dot folders.
 */
type Row = [string, string | null, string, number | null, number, boolean?];

function handCaller(kind: SpaceKind, rows: Row[]): Caller {
	const space: Space = {
		id: 9,
		kind,
		name: 'Space',
		readOnly: false,
		access: 'write',
		usedBytes: 0,
		quotaBytes: null,
		history: false
	};
	const nodes: MockNode[] = rows.map(([id, parentId, name, size, year, trashed]) => ({
		id,
		spaceId: 9,
		parentId,
		name,
		isDir: size === null,
		size: size ?? 0,
		mime: 'application/octet-stream',
		createdAt: `${year}-01-01T00:00:00.000Z`,
		modifiedAt: `${year}-01-01T00:00:00.000Z`,
		trashedAt: trashed ? '2026-11-01T00:00:00.000Z' : null,
		trashRootId: trashed ? id : null
	}));
	const now = Date.parse('2026-11-16T00:00:00Z');
	return {
		userId: 1,
		isAdmin: false,
		spaces: [space],
		files: { nodes, nextId: 100 },
		v02: emptyV02(now),
		now,
		notesOwnerId: 1
	};
}

describe('the Storage rules about what the caller cannot reach (#133)', () => {
	// .cache is a hidden folder of a mounted space; everything below it is hidden too.
	const mounted = () =>
		handCaller('mounted', [
			['a', null, 'notes.txt', 10, 2026],
			['d', null, 'docs', null, 2026],
			['d1', 'd', 'plan.txt', 20, 2026],
			['h', null, '.cache', null, 2019],
			['h1', 'h', 'gros.bin', 1000, 2019],
			['h2', 'h', 'deep', null, 2019],
			['h3', 'h2', 'more.bin', 5000, 2019]
		]);

	it('never counts what sits below a hidden folder of a mounted space', () => {
		const report = storageReport(mounted(), { space: 9 });
		expect(report.totalBytes).toBe(30);
		expect(report.totalFiles).toBe(2);
		expect(report.extensions.map((e) => e.extension)).toEqual(['txt']);
		expect(names(report.biggestFiles)).toEqual(['plan.txt', 'notes.txt']);
		expect(report.old).toMatchObject({ files: 0, bytes: 0, biggest: [] });
		// Folders and root files still add up to the whole live part.
		expect(report.folders.map((f) => f.name)).toEqual(['docs']);
		const live = report.folders.reduce((s, f) => s + f.totalBytes, 0) + report.rootFiles.bytes;
		expect(live).toBe(report.totalBytes);
	});

	it('answers 404 for a hidden folder of a mounted space, and for the one below it', () => {
		const caller = mounted();
		for (const id of ['h', 'h2']) {
			expect(() => storageFolder(caller, id)).toThrowError(
				expect.objectContaining({ status: 404, code: 'not_found' })
			);
		}
		expect(storageFolder(caller, 'd').folder.totalBytes).toBe(20);
	});

	it('answers 404 for a folder of another account', async () => {
		const api = mock();
		const archives = (await api.storageReport()).folders.find(
			(f) => f.name === 'Archives 2021'
		)!;
		await api.createUser({ username: 'sam', password: 'Tr0ub4dor&3xyz', isAdmin: false });
		await api.logout();
		await api.login({ username: 'sam', password: 'Tr0ub4dor&3xyz', remember: false });
		const refused = await failure(api.storageFolder(archives.id));
		expect([refused.status, refused.code]).toEqual([404, 'not_found']);
	});

	it('keeps the trash line at 0 outside the caller’s personal space', () => {
		const rows: Row[] = [
			['a', null, 'notes.txt', 10, 2026],
			['t', null, 'old.bin', 700, 2026, true]
		];
		for (const kind of ['shared', 'mounted'] as const) {
			const report = storageReport(handCaller(kind, rows), { space: 9 });
			const trash = report.categories.find((c) => c.category === 'trash')!;
			expect([kind, trash.bytes, trash.files]).toEqual([kind, 0, 0]);
			expect(report.totalBytes).toBe(10);
		}
		const own = storageReport(handCaller('personal', rows), { space: 9 });
		expect(own.categories.find((c) => c.category === 'trash')!.bytes).toBe(700);
	});
});
