/*
 * The v0.2 part of the in-memory API (mock.ts), second contract wave (#133):
 * the Storage page (report, folders, duplicates) and the home layout, with
 * the rules written in types.ts. Pure functions over plain state, like
 * mock-v02.ts. The demo data is fictional: Alex's old archives.
 */
import { categoryOfMime } from '#lib/home/model.ts';
import { ApiError } from './client.ts';
import * as tree from './mock-files.ts';
import { openSpace, placed, reachable } from './mock-v02.ts';
import type { Caller } from './mock-v02.ts';
import { FILE_CATEGORIES, HOME_BLOCKS, HOME_TEMPLATES } from './types.ts';
import type {
	CategoryUsage,
	DuplicateGroup,
	DuplicatesResponse,
	ExtensionUsage,
	FieldErrors,
	HomeBlock,
	HomeBlockId,
	HomeLayout,
	HomeTemplate,
	Space,
	StorageAge,
	StorageFolderResponse,
	StorageItem,
	StorageReport,
	StorageSpace
} from './types.ts';

const KB = 1024;
const MB = 1024 * KB;
const GB = 1024 * MB;
const DAY_MS = 24 * 60 * 60 * 1000;
const YEAR_MS = 365.25 * DAY_MS;
const PAGE = 50;
const MAX_LAYOUT_BLOCKS = 50;

export interface SavedLayout {
	userId: number;
	layout: HomeLayout;
}

export interface V02bState {
	/** The layouts saved with PUT /home/layout (`user_prefs`, key `home.layout`). */
	layouts: SavedLayout[];
	/**
	 * Content hashes by node id: a string once known, null while the file
	 * waits for its hash. A file left out has a content of its own (the
	 * mock never compares bytes).
	 */
	hashes: Record<string, string | null>;
}

export function emptyV02b(): V02bState {
	return { layouts: [], hashes: {} };
}

const badRequest = (message: string) => new ApiError(400, 'bad_request', message);
const notFound = () => new ApiError(404, 'not_found', 'No such file or folder');
const offline = () => new ApiError(503, 'space_offline', 'The folder is not available');

/**
 * Adds Alex's old archives to a personal space: files not modified for 2 to
 * 6 years, copies of files kept elsewhere, and a big video still waiting
 * for its hash. Only `npm run dev:mock` calls it (MockOptions.demoCleanup).
 */
export function seedCleanupDemo(
	files: tree.FilesState,
	v02b: V02bState,
	spaceId: number,
	nowMs: number
): void {
	const at = (ms: number) => new Date(nowMs - ms).toISOString();
	const make = (
		parentId: string | null,
		name: string,
		ageMs: number,
		size?: number,
		mime = ''
	): string => {
		const id = `n${files.nextId++}`;
		files.nodes.push({
			id,
			spaceId,
			parentId,
			name,
			isDir: size === undefined,
			size: size ?? 0,
			mime,
			createdAt: at(ageMs + DAY_MS),
			modifiedAt: at(ageMs),
			trashedAt: null,
			trashRootId: null
		});
		return id;
	};
	/** Gives `copy` the content of the live file `name`, when the space has one. */
	const sameAs = (copy: string, name: string, hash: string) => {
		const original = files.nodes.find(
			(n) => n.spaceId === spaceId && n.name === name && !n.isDir && !n.trashedAt
		);
		v02b.hashes[copy] = hash;
		if (original) v02b.hashes[original.id] = hash;
	};

	const archives = make(null, 'Archives 2021', 3 * YEAR_MS);
	make(archives, 'photos-lisbonne-2021.zip', 3 * YEAR_MS, 640 * MB, 'application/zip');
	sameAs(
		make(archives, 'tramway.jpg', 3 * YEAR_MS, 4.4 * MB, 'image/jpeg'),
		'tramway.jpg',
		'9f2c4e1a7b3d5f60812a4c6e8b0d2f4a6c8e0b2d4f6a8c0e2b4d6f8a0c2e4b6d'
	);
	sameAs(
		make(
			archives,
			'sauvegarde-photos-2025 (2).zip',
			1.5 * YEAR_MS,
			380 * MB,
			'application/zip'
		),
		'sauvegarde-photos-2025.zip',
		'3b5d7f9a1c3e5b7d9f1a3c5e7b9d1f3a5c7e9b1d3f5a7c9e1b3d5f7a9c1e3b5d'
	);
	make(archives, 'rapport-annuel-2020.pdf', 6 * YEAR_MS, 2.1 * MB, 'application/pdf');
	make(archives, 'film-vacances-2020.mp4', 5.5 * YEAR_MS, 1.2 * GB, 'video/mp4');
	const contract = make(
		archives,
		'contrat-location.pdf',
		2.5 * YEAR_MS,
		860 * KB,
		'application/pdf'
	);
	const scans = make(archives, 'Scans', 2.5 * YEAR_MS);
	const copy = make(
		scans,
		'contrat-location-scan.pdf',
		2.4 * YEAR_MS,
		860 * KB,
		'application/pdf'
	);
	const hash = 'c0ffee11d2e3f4a5b6c7d8e9f0a1b2c3d4e5f6a7b8c9d0e1f2a3b4c5d6e7f8a9';
	v02b.hashes[contract] = hash;
	v02b.hashes[copy] = hash;
	const video = files.nodes.find((n) => n.name === 'film-vacances-2020.mp4')!;
	v02b.hashes[video.id] = null;
}

/** The space a Storage call is about: `space`, or the caller's personal space. */
function storageSpace(caller: Caller, spaceId: number | undefined): Space {
	const space =
		spaceId === undefined
			? // The caller's spaces hold one personal space: their own.
				caller.spaces.find((s) => s.kind === 'personal')
			: caller.spaces.find((s) => s.id === spaceId);
	if (!space) throw notFound();
	if (!openSpace(caller, space.id)) throw offline();
	return space;
}

function spaceRef(space: Space): StorageSpace {
	return { id: space.id, name: space.name, kind: space.kind };
}

/** The live files and folders of the space that the caller can reach. */
function liveIn(caller: Caller, space: Space): tree.MockNode[] {
	return reachable(caller).filter((n) => n.spaceId === space.id);
}

function extensionOf(name: string): string {
	const dot = name.lastIndexOf('.');
	return dot <= 0 ? '' : name.slice(dot + 1).toLowerCase();
}

/** Recursive sizes of every live folder the caller can reach, by id. */
function totals(nodes: readonly tree.MockNode[]): Map<string, { bytes: number; files: number }> {
	const byId = new Map(nodes.map((n) => [n.id, n]));
	const sums = new Map<string, { bytes: number; files: number }>();
	for (const n of nodes) if (n.isDir) sums.set(n.id, { bytes: 0, files: 0 });
	for (const n of nodes) {
		if (n.isDir) continue;
		for (let p = n.parentId; p !== null; p = byId.get(p)?.parentId ?? null) {
			const sum = sums.get(p);
			if (!sum) break;
			sum.bytes += n.size;
			sum.files += 1;
		}
	}
	return sums;
}

function item(
	caller: Caller,
	node: tree.MockNode,
	sums: Map<string, { bytes: number; files: number }>
): StorageItem {
	const sum = node.isDir ? (sums.get(node.id) ?? { bytes: 0, files: 0 }) : null;
	return {
		...tree.toFileNode(caller.files, node),
		totalBytes: sum ? sum.bytes : node.size,
		totalFiles: sum ? sum.files : 1
	};
}

const bySizeDesc = (
	a: { totalBytes: number; name: string },
	b: { totalBytes: number; name: string }
) => b.totalBytes - a.totalBytes || a.name.localeCompare(b.name);

/** GET /storage/report. */
export function storageReport(
	caller: Caller,
	options: { space?: number; olderThan?: StorageAge } = {}
): StorageReport {
	const olderThan = options.olderThan ?? '1y';
	if (olderThan !== '1y' && olderThan !== '2y' && olderThan !== '5y') {
		throw badRequest('Invalid olderThan');
	}
	const space = storageSpace(caller, options.space);
	const live = liveIn(caller, space);
	const files = live.filter((n) => !n.isDir);

	const categories: CategoryUsage[] = FILE_CATEGORIES.map((category) => ({
		category,
		bytes: 0,
		files: 0
	}));
	const add = (category: CategoryUsage['category'], bytes: number) => {
		const row = categories.find((c) => c.category === category)!;
		row.bytes += bytes;
		row.files += 1;
	};
	for (const n of files) add(categoryOfMime(n.mime), n.size);
	if (space.kind === 'personal') {
		for (const n of caller.files.nodes) {
			if (n.spaceId === space.id && n.trashedAt && !n.isDir) add('trash', n.size);
		}
	}

	const extensions = new Map<string, ExtensionUsage>();
	for (const n of files) {
		const extension = extensionOf(n.name);
		const row = extensions.get(extension) ?? { extension, files: 0, bytes: 0 };
		row.files += 1;
		row.bytes += n.size;
		extensions.set(extension, row);
	}

	const biggest = files.toSorted((a, b) => b.size - a.size || a.name.localeCompare(b.name));
	const sums = totals(live);
	const cutoff = caller.now - Number(olderThan[0]) * YEAR_MS;
	const old = biggest.filter((n) => Date.parse(n.modifiedAt) < cutoff);
	const atRoot = files.filter((n) => n.parentId === null);

	return {
		space: spaceRef(space),
		categories,
		totalBytes: categories.reduce((sum, c) => sum + c.bytes, 0),
		totalFiles: categories.reduce((sum, c) => sum + c.files, 0),
		extensions: [...extensions.values()].toSorted(
			(a, b) => b.bytes - a.bytes || a.extension.localeCompare(b.extension)
		),
		biggestFiles: biggest.slice(0, PAGE).map((n) => placed(caller, n)),
		folders: live
			.filter((n) => n.isDir && n.parentId === null)
			.map((n) => item(caller, n, sums))
			.toSorted(bySizeDesc),
		rootFiles: { files: atRoot.length, bytes: atRoot.reduce((sum, n) => sum + n.size, 0) },
		old: {
			olderThan,
			files: old.length,
			bytes: old.reduce((sum, n) => sum + n.size, 0),
			biggest: old.slice(0, PAGE).map((n) => placed(caller, n))
		},
		partial: false,
		computedAt: new Date(caller.now).toISOString()
	};
}

/** GET /storage/folders/{id}. */
export function storageFolder(caller: Caller, id: string): StorageFolderResponse {
	const node = caller.files.nodes.find((n) => n.id === id);
	const space = node && caller.spaces.find((s) => s.id === node.spaceId);
	if (!node || !space || !node.isDir || node.trashedAt) throw notFound();
	if (!openSpace(caller, space.id)) throw offline();
	const live = liveIn(caller, space);
	if (!live.includes(node)) throw notFound();
	const sums = totals(live);
	return {
		space: spaceRef(space),
		folder: item(caller, node, sums),
		path: tree.pathOf(caller.files, node),
		children: live
			.filter((n) => n.parentId === node.id)
			.map((n) => item(caller, n, sums))
			.toSorted(bySizeDesc),
		partial: false
	};
}

/** GET /storage/duplicates. */
export function storageDuplicates(
	caller: Caller,
	hashes: V02bState['hashes'],
	options: { space?: number; cursor?: string } = {}
): DuplicatesResponse {
	let offset = 0;
	if (options.cursor !== undefined) {
		const match = /^o:(\d{1,9})$/.exec(options.cursor);
		if (!match) throw badRequest('Invalid cursor');
		offset = Number(match[1]);
	}
	const space = storageSpace(caller, options.space);
	const files = liveIn(caller, space).filter((n) => !n.isDir);
	const groups = new Map<string, tree.MockNode[]>();
	let hashing = 0;
	for (const n of files) {
		const hash = hashes[n.id];
		if (hash === null) hashing += 1;
		// Empty files are never grouped (types.ts).
		if (typeof hash !== 'string' || n.size === 0) continue;
		const key = `${n.size}:${hash}`;
		groups.set(key, [...(groups.get(key) ?? []), n]);
	}
	const all: DuplicateGroup[] = [...groups.values()]
		.filter((copies) => copies.length > 1)
		.map((copies) => {
			const sorted = copies.toSorted(
				(a, b) => a.modifiedAt.localeCompare(b.modifiedAt) || a.id.localeCompare(b.id)
			);
			return {
				sha256: hashes[sorted[0].id]!,
				size: sorted[0].size,
				wastedBytes: sorted[0].size * (sorted.length - 1),
				copies: sorted.map((n) => placed(caller, n))
			};
		})
		.toSorted((a, b) => b.wastedBytes - a.wastedBytes || a.sha256.localeCompare(b.sha256));
	return {
		space: spaceRef(space),
		groups: all.slice(offset, offset + PAGE),
		wastedBytes: all.reduce((sum, g) => sum + g.wastedBytes, 0),
		hashing,
		nextCursor: offset + PAGE < all.length ? `o:${offset + PAGE}` : null
	};
}

/** The default layout of a template, as a copy. */
export function defaultLayout(template: HomeTemplate): HomeLayout {
	return { template, blocks: HOME_TEMPLATES[template].map((b) => ({ ...b })) };
}

/** The caller's layout as GET /home sends it: the saved one, or the audience's default. */
export function homeLayout(v02b: V02bState, userId: number, audience: HomeTemplate): HomeLayout {
	const saved = v02b.layouts.find((l) => l.userId === userId);
	return saved ? normalizeLayout(saved.layout) : defaultLayout(audience);
}

function isBlockId(id: unknown): id is HomeBlockId {
	return typeof id === 'string' && (HOME_BLOCKS as readonly string[]).includes(id);
}

/**
 * The rules of PUT /home/layout: 422 on a bad shape; unknown ids ignored, a
 * duplicate keeps its first place, known blocks left out put back at their
 * template place.
 */
export function normalizeLayout(request: unknown): HomeLayout {
	const body = (typeof request === 'object' && request !== null ? request : {}) as Record<
		string,
		unknown
	>;
	const fields: FieldErrors = {};
	if (body['template'] === undefined) fields['template'] = 'required';
	else if (body['template'] !== 'personal' && body['template'] !== 'team') {
		fields['template'] = 'invalid';
	}
	const blocks = body['blocks'];
	if (
		!Array.isArray(blocks) ||
		blocks.length > MAX_LAYOUT_BLOCKS ||
		!blocks.every(
			(b) =>
				typeof b === 'object' &&
				b !== null &&
				typeof (b as Record<string, unknown>)['id'] === 'string' &&
				typeof (b as Record<string, unknown>)['hidden'] === 'boolean'
		)
	) {
		fields['blocks'] = 'invalid';
	}
	if (Object.keys(fields).length > 0) {
		throw new ApiError(422, 'validation', 'Some fields are invalid', { fields });
	}
	const template = body['template'] as HomeTemplate;
	const kept: HomeBlock[] = [];
	for (const b of blocks as { id: string; hidden: boolean }[]) {
		if (isBlockId(b.id) && !kept.some((k) => k.id === b.id)) {
			kept.push({ id: b.id, hidden: b.hidden });
		}
	}
	// A block left out goes back after the block that precedes it in the template.
	const result = [...kept];
	const order = HOME_TEMPLATES[template];
	order.forEach((b, index) => {
		if (result.some((k) => k.id === b.id)) return;
		const before = order.slice(0, index).findLast((p) => result.some((k) => k.id === p.id));
		const at = before ? result.findIndex((k) => k.id === before.id) + 1 : 0;
		result.splice(at, 0, { ...b });
	});
	return { template, blocks: result };
}

/** PUT /home/layout. */
export function saveHomeLayout(v02b: V02bState, userId: number, request: unknown): HomeLayout {
	const layout = normalizeLayout(request);
	v02b.layouts = [...v02b.layouts.filter((l) => l.userId !== userId), { userId, layout }];
	return layout;
}
