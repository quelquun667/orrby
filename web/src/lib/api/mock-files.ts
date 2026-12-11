/*
 * The files part of the in-memory API (mock.ts): a tree of nodes per space,
 * with the rules of the real server (types.ts, "Files"): 404 for what the
 * caller cannot see, 422 on names and targets, trash stamping a whole
 * subtree, restore to the root when the parent is gone. Pure functions over
 * a plain state object, so mock.ts can keep it in sessionStorage and the
 * tests can run it without a browser.
 */
import { validateName } from '#lib/files/names.ts';
import { ApiError } from './client.ts';
import type {
	CopyChoice,
	CopyConflict,
	CopyRequest,
	FieldErrors,
	FileNode,
	PathItem,
	SpaceKind,
	TrashItem,
	UpdateNodeRequest
} from './types.ts';

/** A node as stored: the public fields plus where it is in the trash. */
export interface MockNode extends Omit<FileNode, 'childCount' | 'thumbnail'> {
	/** Set on a trashed node, and on everything inside a trashed folder. */
	trashedAt: string | null;
	/** The node that was trashed by itself (this one, or an ancestor); null when live. */
	trashRootId: string | null;
}

export interface FilesState {
	nodes: MockNode[];
	nextId: number;
}

export function emptyFiles(): FilesState {
	return { nodes: [], nextId: 1 };
}

const notFound = () => new ApiError(404, 'not_found', 'No such file or folder');

function validation(fields: FieldErrors): ApiError {
	return new ApiError(422, 'validation', 'Some fields are invalid', { fields });
}

/** "name (2).ext": the counter goes before the extension; a leading dot is not one. */
export function numberedName(name: string, counter: number): string {
	const dot = name.lastIndexOf('.');
	if (dot <= 0) return `${name} (${counter})`;
	return `${name.slice(0, dot)} (${counter})${name.slice(dot)}`;
}

/** The name itself if free, else the first free "name (2)", "name (3)"... */
export function freeName(name: string, taken: ReadonlySet<string>): string {
	if (!taken.has(name)) return name;
	for (let counter = 2; ; counter++) {
		const candidate = numberedName(name, counter);
		if (!taken.has(candidate)) return candidate;
	}
}

function liveIn(files: FilesState, spaceId: number, parentId: string | null): MockNode[] {
	return files.nodes.filter(
		(n) => n.spaceId === spaceId && n.parentId === parentId && n.trashedAt === null
	);
}

function namesIn(
	files: FilesState,
	spaceId: number,
	parentId: string | null,
	except?: string
): Set<string> {
	return new Set(
		liveIn(files, spaceId, parentId)
			.filter((n) => n.id !== except)
			.map((n) => n.name)
	);
}

/** A live node of the caller's space; anything else is a 404, like the server. */
export function liveNode(files: FilesState, spaceId: number, id: string): MockNode {
	const node = files.nodes.find((n) => n.id === id);
	if (!node || node.spaceId !== spaceId || node.trashedAt !== null) throw notFound();
	return node;
}

/** A live folder, or a 404. */
function liveFolder(files: FilesState, spaceId: number, id: string): MockNode {
	const node = liveNode(files, spaceId, id);
	if (!node.isDir) throw notFound();
	return node;
}

/** The images the server makes a thumbnail of (the real list is the server's). */
function hasThumbnail(mime: string): boolean {
	return ['image/png', 'image/jpeg', 'image/gif', 'image/webp', 'image/avif'].includes(mime);
}

/** What the API shows of a node: no trash fields, and a folder's live item count. */
export function toFileNode(files: FilesState, node: MockNode): FileNode {
	const { trashedAt, trashRootId, ...pub } = node;
	void trashRootId;
	if (!node.isDir) return { ...pub, thumbnail: hasThumbnail(node.mime) ? 'ready' : 'none' };
	const childCount = files.nodes.filter(
		(n) => n.parentId === node.id && n.trashedAt === trashedAt
	).length;
	return { ...pub, thumbnail: 'none', childCount };
}

/** The folders from the space root down to the node's parent. */
export function pathOf(files: FilesState, node: MockNode): PathItem[] {
	const path: PathItem[] = [];
	let parentId = node.parentId;
	while (parentId !== null) {
		const parent = files.nodes.find((n) => n.id === parentId);
		if (!parent) break;
		path.unshift({ id: parent.id, name: parent.name });
		parentId = parent.parentId;
	}
	return path;
}

/** Folders first, then by name. */
export function sortedChildren(
	files: FilesState,
	spaceId: number,
	parentId: string | null
): FileNode[] {
	return liveIn(files, spaceId, parentId)
		.toSorted((a, b) => {
			if (a.isDir !== b.isDir) return a.isDir ? -1 : 1;
			return a.name.localeCompare(b.name, 'en', { numeric: true, sensitivity: 'base' });
		})
		.map((n) => toFileNode(files, n));
}

/** The folder listed (404 if it is not a live folder of the space) and the path down to it. */
export function folderListing(
	files: FilesState,
	spaceId: number,
	id: string | null
): { folder: FileNode | null; path: PathItem[] } {
	if (id === null) return { folder: null, path: [] };
	const folder = liveFolder(files, spaceId, id);
	return {
		folder: toFileNode(files, folder),
		path: [...pathOf(files, folder), { id: folder.id, name: folder.name }]
	};
}

function checkName(name: string): void {
	const code = validateName(name);
	if (code) throw validation({ name: code });
}

function newNode(
	files: FilesState,
	fields: Pick<MockNode, 'spaceId' | 'parentId' | 'name' | 'isDir' | 'size' | 'mime'>,
	now: string
): MockNode {
	const node: MockNode = {
		id: `n${files.nextId++}`,
		...fields,
		createdAt: now,
		modifiedAt: now,
		trashedAt: null,
		trashRootId: null
	};
	files.nodes.push(node);
	return node;
}

export function createFolder(
	files: FilesState,
	spaceId: number,
	parentId: string | null,
	name: string,
	onConflict: 'error' | 'rename' | undefined,
	now: string
): MockNode {
	if (parentId !== null) liveFolder(files, spaceId, parentId);
	checkName(name);
	const taken = namesIn(files, spaceId, parentId);
	if (taken.has(name) && onConflict !== 'rename') throw validation({ name: 'taken' });
	return newNode(
		files,
		{ spaceId, parentId, name: freeName(name, taken), isDir: true, size: 0, mime: '' },
		now
	);
}

/** Adds a finished upload; a name already used gets "name (2).ext". */
export function addFile(
	files: FilesState,
	spaceId: number,
	parentId: string | null,
	file: { name: string; size: number; type: string },
	now: string
): MockNode {
	if (parentId !== null) liveFolder(files, spaceId, parentId);
	checkName(file.name);
	return newNode(
		files,
		{
			spaceId,
			parentId,
			name: freeName(file.name, namesIn(files, spaceId, parentId)),
			isDir: false,
			size: file.size,
			mime: file.type
		},
		now
	);
}

/**
 * "Replace" at upload in a space that keeps versions: the live file `id`,
 * when it is the file of that name in that folder, gets the new content and
 * keeps its id. Null when it is not (the upload then creates a new file).
 */
export function replaceFile(
	files: FilesState,
	spaceId: number,
	parentId: string | null,
	id: string,
	file: { name: string; size: number; type: string },
	now: string
): MockNode | null {
	const node = files.nodes.find((n) => n.id === id);
	if (
		!node ||
		node.isDir ||
		node.trashedAt !== null ||
		node.spaceId !== spaceId ||
		node.parentId !== parentId ||
		node.name !== file.name
	) {
		return null;
	}
	node.size = file.size;
	node.mime = file.type;
	node.modifiedAt = now;
	return node;
}

/** True when `id` is `ancestorId` or lies somewhere inside it. */
function isInside(files: FilesState, id: string | null, ancestorId: string): boolean {
	let current = id;
	while (current !== null) {
		if (current === ancestorId) return true;
		current = files.nodes.find((n) => n.id === current)?.parentId ?? null;
	}
	return false;
}

export function updateNode(
	files: FilesState,
	spaceId: number,
	id: string,
	request: UpdateNodeRequest,
	now: string
): MockNode {
	const node = liveNode(files, spaceId, id);
	const fields: FieldErrors = {};
	const name = request.name ?? node.name;
	const parentId = request.parentId === undefined ? node.parentId : request.parentId;
	if (request.name !== undefined) {
		const code = validateName(request.name);
		if (code) fields.name = code;
	}
	if (request.parentId !== undefined && request.parentId !== null) {
		const target = files.nodes.find((n) => n.id === request.parentId);
		const usable =
			target !== undefined &&
			target.spaceId === spaceId &&
			target.isDir &&
			target.trashedAt === null &&
			!isInside(files, target.id, node.id);
		if (!usable) fields.parentId = 'invalid';
	}
	const moved = parentId !== node.parentId;
	const choice = request.onConflict === 'replace' || request.onConflict === 'keep_both';
	if (choice && !moved) fields.onConflict = 'invalid';
	if (Object.keys(fields).length > 0) throw validation(fields);
	let finalName = name;
	const taken = namesIn(files, spaceId, parentId, node.id);
	if (taken.has(name)) {
		const there = liveIn(files, spaceId, parentId).find((n) => n.name === name)!;
		if (moved && request.onConflict === 'keep_both') finalName = freeName(name, taken);
		else if (moved && request.onConflict === 'replace') {
			// Like the server: never a folder the moved node is in.
			if (isInside(files, node.id, there.id)) throw validation({ onConflict: 'invalid' });
			// "Replace" names the item the question showed; another one holds the name now.
			if (request.replaceId !== undefined && request.replaceId !== there.id) {
				throw new ApiError(409, 'conflict_changed', 'The item with this name changed.', {
					conflict: {
						id: there.id,
						name: there.name,
						isDir: there.isDir,
						size: there.isDir ? 0 : there.size
					}
				});
			}
			trashNode(files, spaceId, there.id, now);
		} else {
			const conflict = {
				id: there.id,
				name: there.name,
				isDir: there.isDir,
				size: there.isDir ? 0 : there.size
			};
			throw new ApiError(
				422,
				'validation',
				'A file or folder with this name already exists here.',
				{
					fields: { name: 'taken' },
					conflict
				}
			);
		}
	}
	if (finalName !== node.name || moved) node.modifiedAt = now;
	node.name = finalName;
	node.parentId = parentId;
	return node;
}

/** What a copy would do, as the server plans it before writing anything (#98). */
export interface CopyPlan {
	sources: MockNode[];
	spaceId: number;
	parentId: string | null;
	files: number;
	bytes: number;
	/** The choice made for each source, by id (the one for a source copied in its own folder is `keep_both`). */
	choices: Map<string, CopyChoice>;
}

/** The limits of a copy request (the server's: R1 and R6 of the contract). */
export const COPY_MAX_IDS = 80;
export const COPY_MAX_NODES = 20_000;
export const COPY_SYNC_FILES = 100;
export const COPY_SYNC_BYTES = 128 * 1024 * 1024;
/** The mock has no quota: a copy above this size is refused as one would be. */
export const COPY_MOCK_QUOTA = 50 * 1024 ** 3;

function under(files: FilesState, root: MockNode): MockNode[] {
	const found: MockNode[] = [];
	const queue = [root];
	while (queue.length > 0) {
		const current = queue.shift()!;
		found.push(current);
		queue.push(...files.nodes.filter((n) => n.parentId === current.id && n.trashedAt === null));
	}
	return found;
}

/** The checks of POST /nodes/copy, in the server's order; nothing is written. */
export function planCopy(files: FilesState, request: CopyRequest): CopyPlan {
	const { ids, spaceId, parentId } = request;
	if (ids.length === 0 || ids.length > COPY_MAX_IDS || new Set(ids).size !== ids.length) {
		throw new ApiError(400, 'bad_request', 'Between 1 and 80 different ids are expected.');
	}
	const asked = request.onConflict ?? {};
	for (const [key, value] of Object.entries(asked)) {
		if (!ids.includes(key) || (value !== 'replace' && value !== 'keep_both')) {
			throw validation({ onConflict: 'invalid' });
		}
	}
	if (parentId !== null) {
		const target = files.nodes.find((n) => n.id === parentId);
		if (!target || target.spaceId !== spaceId || !target.isDir || target.trashedAt !== null) {
			throw validation({ parentId: 'invalid' });
		}
	}
	const sources = ids.map((id) => {
		const node = files.nodes.find((n) => n.id === id);
		if (!node || node.trashedAt !== null) throw notFound();
		return node;
	});
	if (sources.some((source) => parentId !== null && isInside(files, parentId, source.id))) {
		throw validation({ parentId: 'inside_source' });
	}
	const all = sources.flatMap((source) => under(files, source));
	if (all.length > COPY_MAX_NODES) {
		throw new ApiError(422, 'copy_too_large', 'Too many items to copy at once.', {
			details: { limit: COPY_MAX_NODES }
		});
	}
	const fileNodes = all.filter((n) => !n.isDir);
	const bytes = fileNodes.reduce((sum, n) => sum + n.size, 0);
	const choices = new Map<string, CopyChoice>();
	const conflicts: CopyConflict[] = [];
	for (const source of sources) {
		const there = liveIn(files, spaceId, parentId).find((n) => n.name === source.name);
		if (!there) continue;
		// Copied in its own folder: the name is taken by the source itself, "name (2)" without a question.
		if (there.id === source.id) choices.set(source.id, 'keep_both');
		else if (asked[source.id]) choices.set(source.id, asked[source.id]);
		else {
			conflicts.push({
				sourceId: source.id,
				conflict: {
					id: there.id,
					name: there.name,
					isDir: there.isDir,
					size: there.isDir ? 0 : there.size
				}
			});
		}
	}
	if (conflicts.length > 0) {
		throw new ApiError(422, 'validation', 'Some names are already taken.', {
			fields: { name: 'taken' },
			conflicts
		});
	}
	for (const [id, choice] of choices) {
		const source = sources.find((n) => n.id === id)!;
		const there = liveIn(files, spaceId, parentId).find((n) => n.name === source.name)!;
		if (choice === 'replace' && parentId !== null && isInside(files, parentId, there.id)) {
			throw new ApiError(403, 'forbidden', 'A folder cannot replace the folder it is in.');
		}
	}
	if (bytes > COPY_MOCK_QUOTA) throw new ApiError(413, 'quota_exceeded', 'Not enough space.');
	return { sources, spaceId, parentId, files: fileNodes.length, bytes, choices };
}

/** True when the plan is small enough to be done in the request (R6). */
export function copyIsSmall(plan: Pick<CopyPlan, 'files' | 'bytes'>): boolean {
	return plan.files <= COPY_SYNC_FILES && plan.bytes <= COPY_SYNC_BYTES;
}

/** Makes the copy: one node per source node, the top ones in the order of the request. */
export function applyCopy(files: FilesState, plan: CopyPlan, now: string): MockNode[] {
	const made: MockNode[] = [];
	const copyUnder = (source: MockNode, parentId: string | null, name: string): MockNode => {
		const copy = newNode(
			files,
			{
				spaceId: plan.spaceId,
				parentId,
				name,
				isDir: source.isDir,
				size: source.size,
				mime: source.mime
			},
			now
		);
		copy.modifiedAt = source.modifiedAt;
		if (source.isDir) {
			for (const child of files.nodes.filter(
				(n) => n.parentId === source.id && n.trashedAt === null && n !== copy
			)) {
				copyUnder(child, copy.id, child.name);
			}
		}
		return copy;
	};
	for (const source of plan.sources) {
		const taken = namesIn(files, plan.spaceId, plan.parentId);
		const choice = plan.choices.get(source.id);
		let name = source.name;
		if (taken.has(name)) {
			if (choice === 'replace') {
				const there = liveIn(files, plan.spaceId, plan.parentId).find(
					(n) => n.name === name
				)!;
				trashNode(files, plan.spaceId, there.id, now);
			} else name = freeName(name, taken);
		}
		made.push(copyUnder(source, plan.parentId, name));
	}
	return made;
}

/** Moves a node, and everything inside a folder, to the trash, stamped with one date. */
export function trashNode(files: FilesState, spaceId: number, id: string, now: string): void {
	const node = liveNode(files, spaceId, id);
	const queue = [node];
	while (queue.length > 0) {
		const current = queue.shift()!;
		const inside = liveIn(files, spaceId, current.id);
		current.trashedAt = now;
		current.trashRootId = node.id;
		queue.push(...inside);
	}
}

/** A top-level trash item of the space, or a 404. */
function trashRoot(files: FilesState, spaceId: number, id: string): MockNode {
	const node = files.nodes.find((n) => n.id === id);
	if (!node || node.spaceId !== spaceId || node.trashRootId !== id) throw notFound();
	return node;
}

/** Brings a trashed item back with what was trashed with it; the root if its folder is gone. */
export function restoreNode(files: FilesState, spaceId: number, id: string): MockNode {
	const node = trashRoot(files, spaceId, id);
	const parent =
		node.parentId === null ? undefined : files.nodes.find((n) => n.id === node.parentId);
	if (!parent || parent.trashedAt !== null) node.parentId = null;
	node.name = freeName(node.name, namesIn(files, spaceId, node.parentId));
	for (const n of files.nodes) {
		if (n.trashRootId === id) {
			n.trashedAt = null;
			n.trashRootId = null;
		}
	}
	return node;
}

export function deleteForever(files: FilesState, spaceId: number, id: string): void {
	trashRoot(files, spaceId, id);
	files.nodes = files.nodes.filter((n) => n.trashRootId !== id);
}

export function emptyTrash(files: FilesState, spaceId: number): void {
	files.nodes = files.nodes.filter((n) => !(n.spaceId === spaceId && n.trashedAt !== null));
}

/** The space's top-level trash items, newest first. */
export function listTrash(
	files: FilesState,
	spaceId: number,
	space: { name: string; kind: SpaceKind }
): TrashItem[] {
	return files.nodes
		.filter((n) => n.spaceId === spaceId && n.trashRootId === n.id)
		.toSorted((a, b) => (b.trashedAt ?? '').localeCompare(a.trashedAt ?? ''))
		.map((n) => {
			const { trashedAt, trashRootId, ...pub } = n;
			void trashRootId;
			const item: TrashItem = {
				...pub,
				thumbnail: 'none',
				deletedAt: trashedAt ?? '',
				spaceName: space.name,
				spaceKind: space.kind,
				path: pathOf(files, n)
			};
			if (n.isDir) item.childCount = files.nodes.filter((c) => c.parentId === n.id).length;
			return item;
		});
}

/** Bytes of the space's files, trash included (like the server). */
export function usedBytes(files: FilesState, spaceId: number): number {
	return files.nodes.reduce((sum, n) => (n.spaceId === spaceId ? sum + n.size : sum), 0);
}

/* ---- Demo data ---- */

const MINUTE = 60_000;
const HOUR = 60;
const DAY = 24 * HOUR;
const KB = 1024;
const MB = KB * 1024;

const MIME: Record<string, string> = {
	pdf: 'application/pdf',
	heic: 'image/heic',
	jpg: 'image/jpeg',
	svg: 'image/svg+xml',
	png: 'image/png',
	mp4: 'video/mp4',
	xlsx: 'application/vnd.openxmlformats-officedocument.spreadsheetml.sheet',
	go: 'text/x-go',
	zip: 'application/zip',
	md: 'text/markdown',
	txt: 'text/plain',
	json: 'application/json',
	log: 'text/plain'
};

/**
 * Fills a space with a small fictional tree: folders, a file of each kind,
 * and two trashed items (an old file, and a folder trashed with its file).
 */
export function seedDemo(files: FilesState, spaceId: number, nowMs: number): void {
	const at = (minutesAgo: number) => new Date(nowMs - minutesAgo * MINUTE).toISOString();
	/** A folder when `size` is left out. `trash` stamps it as trashed, by itself or inside `root`. */
	const make = (
		parentId: string | null,
		name: string,
		modifiedMinutesAgo: number,
		size?: number,
		trash?: { minutesAgo: number; root?: string }
	): string => {
		const id = `n${files.nextId++}`;
		const ext = name.includes('.') ? name.split('.').pop()!.toLowerCase() : '';
		files.nodes.push({
			id,
			spaceId,
			parentId,
			name,
			isDir: size === undefined,
			size: size ?? 0,
			mime: size === undefined ? '' : (MIME[ext] ?? 'application/octet-stream'),
			createdAt: at(modifiedMinutesAgo + 3 * DAY),
			modifiedAt: at(modifiedMinutesAgo),
			trashedAt: trash ? at(trash.minutesAgo) : null,
			trashRootId: trash ? (trash.root ?? id) : null
		});
		return id;
	};

	const projects = make(null, 'Projets', 120);
	const mockups = make(projects, 'Maquettes', 130);
	make(mockups, 'accueil-v3.png', 200, 1.2 * MB);
	make(mockups, 'explorateur-v2.png', 210, 980 * KB);
	make(projects, 'planning-2026.xlsx', 900, 64 * KB);
	const photos = make(null, 'Photos Lisbonne', 1500);
	make(photos, 'IMG_4821.heic', 2900, 3.1 * MB);
	make(photos, 'IMG_4822.heic', 2905, 2.9 * MB);
	make(photos, 'tramway.jpg', 2950, 4.4 * MB);
	const invoices = make(null, 'Factures', 15000);
	make(invoices, 'facture-2026-03.pdf', 15100, 112 * KB);
	make(invoices, 'facture-2026-04.pdf', 15200, 108 * KB);
	make(null, 'Vide', 18000);
	make(null, 'rapport-annuel-2026.pdf', 1600, 2.4 * MB);
	make(null, 'logo-orrby.svg', 2950, 18 * KB);
	make(null, 'interview-montage-version-longue-v3.mp4', 4300, 412 * MB);
	make(null, 'budget-2026.xlsx', 5800, 96 * KB);
	make(null, 'main.go', 7200, 4 * KB);
	make(null, 'sauvegarde-photos-2025.zip', 21000, 380 * MB);
	make(null, 'notes-reunion.md', 24000, 3 * KB);
	make(null, 'config.json', 25000, 1 * KB);
	make(null, 'journal-serveur.log', 26000, 1.4 * MB);

	make(invoices, 'ancien-devis.pdf', 6000, 75 * KB, { minutesAgo: 3 * DAY });
	const drafts = make(projects, 'Brouillons', 20000, undefined, { minutesAgo: 10 * DAY });
	make(drafts, 'idees.txt', 20100, 2 * KB, { minutesAgo: 10 * DAY, root: drafts });
}
