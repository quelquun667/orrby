/*
 * The version history part of the in-memory API (types.ts, "Version
 * history"): a log of node states per managed space, like the core's
 * node_history table, with the rules of the contract (floor, rebuild of a
 * folder at a date, versions, activity, restores with their plan).
 *
 * The first call on a space writes a week of fictional history that ends on
 * the space's current tree: the demo files created, changed three times,
 * renamed, moved, trashed, a folder trashed and restored, and items deleted
 * for good. After that, each call first records what changed in the tree
 * since the last one (as the core's triggers would), so the changes made in
 * the explorer show on the timeline. Pure functions over plain state, kept
 * in sessionStorage by mock.ts.
 *
 * Rights: the mock's spaces have no access entries, so `HistoryContext.hidden`
 * stands for them; every answer follows the rule of the contract (nothing the
 * caller could not reach today by browsing), and the errors come in its
 * order (validation, then 404, then the history's own).
 *
 * Content identity: the mock has no bytes, so a file's content is its
 * `sha256` here, and a change of size or type in the tree is a new content.
 */
import { ApiError } from './client.ts';
import { freeName, liveNode, pathOf, toFileNode, trashNode, usedBytes } from './mock-files.ts';
import type { FilesState, MockNode } from './mock-files.ts';
import { HISTORY_QUOTA_SHARE_PERCENT, MAX_RESTORE_CHANGES } from './types.ts';
import type {
	FileNode,
	FileVersion,
	FileVersionsResponse,
	HistoryActivity,
	HistoryChildren,
	HistoryCount,
	HistoryUsage,
	HistoryItem,
	HistoryRestoreRequest,
	HistoryRestoreResponse,
	HistoryState,
	PathItem,
	RestorePlan
} from './types.ts';

/**
 * Owner's decision, 2026-11-19: deleting a file for good erases its old
 * versions too; the timeline still shows its name, not restorable.
 */
export const DELETE_ERASES_VERSIONS = true;

const DAY_S = 24 * 60 * 60;
const HOUR_S = 60 * 60;

export type HistoryKind = 'baseline' | 'create' | 'content' | 'move' | 'trash' | 'restore' | 'gone';

/** One state of a node, valid from `at` until the node's next row (node_history). */
export interface HistoryRow {
	id: number;
	nodeId: string;
	spaceId: number;
	/** Unix seconds. */
	at: number;
	kind: HistoryKind;
	parentId: string | null;
	/** `move` only: the parent before. */
	prevParentId: string | null;
	name: string;
	isDir: boolean;
	size: number;
	mime: string;
	/** The content (files); null for a folder. */
	sha256: string | null;
	/** False once the content of this row is no longer kept. */
	kept: boolean;
	trashed: boolean;
	createdAt: string;
	modifiedAt: string;
	/** The account that made the change; null for a starting state. */
	by: number | null;
}

export interface MockHistory {
	rows: HistoryRow[];
	nextRow: number;
	/** Per space id: the oldest instant it can rebuild. */
	floors: Record<string, number>;
	nextSha: number;
	/**
	 * Spaces a restore is applying to (409 `restore_busy`). The mock applies
	 * a restore at once, so only a test or a demo sets it.
	 */
	busy?: number[];
}

/** What each call needs of the mock: the tree, the space, the caller, the clock. */
export interface HistoryContext {
	files: FilesState;
	spaceId: number;
	userId: number;
	/** The username of an account, for `FileVersion.by`. */
	username: (id: number) => string | undefined;
	nowMs: number;
	/**
	 * Nodes an access entry hides from the caller today (the mock has no
	 * access entries; tests and dev set some). What hangs below one is out of
	 * the caller's reach too, today by its folders now, at a past date by its
	 * folders then.
	 */
	hidden: ReadonlySet<string>;
	/** The quota of the space, for restores; null or absent: none. */
	quotaBytes?: number | null;
}

export function emptyHistory(): MockHistory {
	return { rows: [], nextRow: 1, floors: {}, nextSha: 1 };
}

type NodeState = Omit<HistoryRow, 'id' | 'at' | 'kind' | 'prevParentId' | 'by'>;

const iso = (s: number) => new Date(s * 1000).toISOString();
const secs = (date: string) => Math.floor(Date.parse(date) / 1000);

/** A made-up but stable SHA-256 looking digest. */
function fakeSha(history: MockHistory): string {
	let x = (history.nextSha++ * 2654435761) >>> 0;
	let out = '';
	while (out.length < 64) {
		x = (x * 1103515245 + 12345) >>> 0;
		out += x.toString(16).padStart(8, '0');
	}
	return out.slice(0, 64);
}

function stateOf(node: MockNode, sha: string | null): NodeState {
	return {
		nodeId: node.id,
		spaceId: node.spaceId,
		parentId: node.parentId,
		name: node.name,
		isDir: node.isDir,
		size: node.size,
		mime: node.mime,
		sha256: node.isDir ? null : sha,
		kept: true,
		trashed: node.trashedAt !== null,
		createdAt: node.createdAt,
		modifiedAt: node.modifiedAt
	};
}

function push(
	history: MockHistory,
	state: NodeState,
	at: number,
	kind: HistoryKind,
	by: number | null,
	prevParentId: string | null = null
): HistoryRow {
	// A state is as it was at `at`: no date of it is later (the tree only keeps
	// today's dates; an earlier state keeps the content date of the node's
	// previous row, or `at` itself).
	const atIso = iso(at);
	const prev = history.rows.findLast((r) => r.nodeId === state.nodeId);
	const fixed = { ...state };
	if (Date.parse(fixed.createdAt) > at * 1000) fixed.createdAt = atIso;
	if (Date.parse(fixed.modifiedAt) > at * 1000) {
		fixed.modifiedAt =
			prev && prev.sha256 === fixed.sha256 && Date.parse(prev.modifiedAt) <= at * 1000
				? prev.modifiedAt
				: atIso;
	}
	const row: HistoryRow = { ...fixed, id: history.nextRow++, at, kind, prevParentId, by };
	history.rows.push(row);
	return row;
}

/** The state of each node of the space at `at` (the last row at or before it). */
function statesAt(history: MockHistory, spaceId: number, at: number): Map<string, HistoryRow> {
	const out = new Map<string, HistoryRow>();
	for (const row of history.rows) {
		if (row.spaceId === spaceId && row.at <= at) out.set(row.nodeId, row);
	}
	return out;
}

const alive = (row: HistoryRow | undefined): row is HistoryRow =>
	row !== undefined && row.kind !== 'gone' && !row.trashed;

/**
 * Writes a week of history ending on the space's current tree. Rows are
 * written in time order, so a node's rows are also in id order.
 */
function seed(history: MockHistory, ctx: HistoryContext): void {
	const nowS = Math.floor(ctx.nowMs / 1000);
	const base = nowS - (nowS % HOUR_S);
	const floor = base - 7 * DAY_S;
	history.floors[ctx.spaceId] = floor;
	const t = (daysAgo: number, hours: number) =>
		Math.min(base - daysAgo * DAY_S + hours * HOUR_S, nowS);
	const me = ctx.userId;
	const nodes = ctx.files.nodes.filter((n) => n.spaceId === ctx.spaceId);
	const byName = (name: string) => nodes.find((n) => n.name === name);
	const drafts: {
		state: NodeState;
		at: number;
		kind: HistoryKind;
		by: number | null;
		prev?: string | null;
	}[] = [];
	const add = (
		state: NodeState,
		at: number,
		kind: HistoryKind,
		by: number | null = me,
		prev?: string | null
	) => drafts.push({ state: { ...state }, at, kind, by, prev });
	const handled = new Set<string>();
	const story = (name: string, write: (now: NodeState, node: MockNode) => void) => {
		const node = byName(name);
		if (!node || handled.has(node.id)) return;
		handled.add(node.id);
		write(stateOf(node, fakeSha(history)), node);
	};
	const older = (now: NodeState, ratio: number, at: number): NodeState => ({
		...now,
		size: Math.round(now.size * ratio),
		sha256: fakeSha(history),
		modifiedAt: iso(at),
		trashed: false
	});
	// A node starts at the floor, or at its creation, never before its folder.
	const starts = new Map<string, number>();
	const start = (node: MockNode, depth = 0): number => {
		const known = starts.get(node.id);
		if (known !== undefined) return known;
		const parent =
			node.parentId === null ? undefined : nodes.find((n) => n.id === node.parentId);
		const own = Math.max(floor, Math.min(secs(node.createdAt), nowS));
		const at = parent && depth < 64 ? Math.max(own, start(parent, depth + 1)) : own;
		starts.set(node.id, at);
		return at;
	};
	const first = (at: number): HistoryKind => (at === floor ? 'baseline' : 'create');
	const firstBy = (at: number) => (at === floor ? null : me);

	// Changed three times this week.
	// The current version is dated as the file is in the tree, and the older ones come before it.
	const current = (node: MockNode) => Math.min(Math.max(secs(node.modifiedAt), floor + 1), nowS);
	story('budget-2026.xlsx', (now, node) => {
		const at = current(node);
		add(older(now, 0.84, floor - 2 * DAY_S), floor, 'baseline', null);
		add(
			older(now, 0.9, floor + (at - floor) / 3),
			floor + Math.floor((at - floor) / 3),
			'content'
		);
		add(
			older(now, 0.94, floor + (2 * (at - floor)) / 3),
			floor + Math.floor((2 * (at - floor)) / 3),
			'content'
		);
		add(now, at, 'content');
	});
	// An old version whose content is no longer kept (shown greyed).
	story('rapport-annuel-2026.pdf', (now, node) => {
		add({ ...older(now, 0.875, floor - DAY_S), kept: false }, floor, 'baseline', null);
		add(now, current(node), 'content');
	});
	story('accueil-v3.png', (now, node) => {
		add(older(now, 0.85, floor - DAY_S), start(node), first(start(node)), firstBy(start(node)));
		add(now, Math.max(current(node), start(node) + 1), 'content');
	});
	// Renamed.
	story('notes-reunion.md', (now, node) => {
		add(
			{ ...now, name: 'compte-rendu-reunion.md' },
			start(node),
			first(start(node)),
			firstBy(start(node))
		);
		add(now, t(4, 3), 'move', me, now.parentId);
	});
	// Moved from the root into its folder.
	story('planning-2026.xlsx', (now) => {
		add(
			{ ...now, parentId: null, createdAt: iso(floor - 30 * DAY_S) },
			floor,
			'baseline',
			null
		);
		add(now, t(2, 4), 'move', me, null);
	});
	// Created this week.
	story('explorateur-v2.png', (now, node) => add(now, Math.max(t(1, 3), start(node)), 'create'));
	// A folder trashed with its files, restored twenty minutes later.
	const photos = byName('Photos Lisbonne');
	if (photos && !handled.has(photos.id)) {
		const inside = nodes.filter((n) => n.parentId === photos.id && n.trashedAt === null);
		for (const node of [photos, ...inside]) {
			handled.add(node.id);
			const now = stateOf(node, fakeSha(history));
			const created = Math.max(node.name === 'tramway.jpg' ? t(5, 6) : 0, start(node));
			add(now, created, first(created), firstBy(created));
			add({ ...now, trashed: true }, t(2, 8), 'trash');
			add(now, t(2, 8) + 20 * 60, 'restore');
		}
	}
	// In the trash with two older versions: "Empty trash" has something to say.
	story('ancien-devis.pdf', (now, node) => {
		const trashedAt = node.trashedAt === null ? t(3, 0) : secs(node.trashedAt);
		add(older(now, 0.8, floor - DAY_S), floor, 'baseline', null);
		add(older(now, 0.9, t(5, 4)), t(5, 4), 'content');
		add({ ...now, trashed: false, modifiedAt: iso(t(4, 2)) }, t(4, 2), 'content');
		add(now, Math.min(trashedAt, nowS), 'trash');
	});
	// Everything else: its state at the floor (or its creation), then its trash.
	for (const node of nodes) {
		if (handled.has(node.id)) continue;
		const now = stateOf(node, fakeSha(history));
		const at = start(node);
		const trashedAt = node.trashedAt === null ? null : secs(node.trashedAt);
		add({ ...now, trashed: trashedAt !== null && trashedAt <= at }, at, first(at), firstBy(at));
		if (trashedAt !== null && trashedAt > at) add(now, Math.min(trashedAt, nowS), 'trash');
	}
	// Deleted for good this week: they exist only in the history.
	const gone = (state: NodeState, created: number, trashed: number, deleted: number) => {
		add(state, created, first(created), firstBy(created));
		add({ ...state, trashed: true }, trashed, 'trash');
		add({ ...state, trashed: true }, deleted, 'gone');
	};
	const historyOnly = (
		id: string,
		parentId: string | null,
		name: string,
		size?: number
	): NodeState => ({
		nodeId: id,
		spaceId: ctx.spaceId,
		parentId,
		name,
		isDir: size === undefined,
		size: size ?? 0,
		mime:
			size === undefined
				? ''
				: name.endsWith('.png')
					? 'image/png'
					: 'application/vnd.openxmlformats-officedocument.wordprocessingml.document',
		sha256: size === undefined ? null : fakeSha(history),
		kept: true,
		trashed: false,
		createdAt: iso(floor - 20 * DAY_S),
		modifiedAt: iso(floor - 20 * DAY_S)
	});
	const invoices = byName('Factures');
	if (invoices) {
		const draft = historyOnly(
			'hist-contrat',
			invoices.id,
			'contrat-location-brouillon.docx',
			46_000
		);
		gone(
			{ ...draft, createdAt: iso(t(6, 1)), modifiedAt: iso(t(6, 1)) },
			t(6, 1),
			t(5, 3),
			t(4, 6)
		);
	}
	const shots = historyOnly('hist-captures', null, 'Anciennes captures');
	gone(shots, floor, t(6, 2), t(2, 1));
	gone(
		historyOnly('hist-capture-1', shots.nodeId, 'capture-01.png', 840_000),
		floor,
		t(6, 2),
		t(2, 1)
	);
	gone(
		historyOnly('hist-capture-2', shots.nodeId, 'capture-02.png', 910_000),
		floor,
		t(6, 2),
		t(2, 1)
	);

	drafts.sort((a, b) => a.at - b.at);
	for (const d of drafts) push(history, d.state, d.at, d.kind, d.by, d.prev ?? null);
	if (DELETE_ERASES_VERSIONS) {
		for (const row of history.rows)
			if (row.nodeId.startsWith('hist-') && !row.isDir) row.kept = false;
	}
}

/**
 * Records what changed in the tree since the last call, one row per changed
 * node, as the core's triggers would. `shas` gives the content of nodes a
 * restore set back to an old version.
 */
function sync(history: MockHistory, ctx: HistoryContext, shas = new Map<string, string>()): void {
	const nowS = Math.floor(ctx.nowMs / 1000);
	const last = statesAt(history, ctx.spaceId, Number.POSITIVE_INFINITY);
	const present = new Set<string>();
	for (const node of ctx.files.nodes) {
		if (node.spaceId !== ctx.spaceId) continue;
		present.add(node.id);
		const prev = last.get(node.id);
		if (!prev || prev.kind === 'gone') {
			push(
				history,
				stateOf(node, shas.get(node.id) ?? fakeSha(history)),
				nowS,
				'create',
				ctx.userId
			);
			continue;
		}
		const trashed = node.trashedAt !== null;
		const content =
			!node.isDir &&
			(node.size !== prev.size || node.mime !== prev.mime || shas.has(node.id));
		const place = node.parentId !== prev.parentId || node.name !== prev.name;
		if (!content && !place && trashed === prev.trashed) continue;
		const sha = content ? (shas.get(node.id) ?? fakeSha(history)) : prev.sha256;
		const kind: HistoryKind =
			trashed !== prev.trashed
				? trashed
					? 'trash'
					: 'restore'
				: content
					? 'content'
					: 'move';
		push(history, stateOf(node, sha), nowS, kind, ctx.userId, place ? prev.parentId : null);
	}
	for (const prev of last.values()) {
		if (prev.kind === 'gone' || present.has(prev.nodeId)) continue;
		push(history, { ...prev, trashed: true }, nowS, 'gone', ctx.userId);
		if (DELETE_ERASES_VERSIONS) {
			for (const row of history.rows) if (row.nodeId === prev.nodeId) row.kept = false;
		}
	}
}

/** Seeds the space on its first call, then records what changed since the last one; returns its floor. */
function prepare(history: MockHistory, ctx: HistoryContext): number {
	if (history.floors[ctx.spaceId] === undefined) seed(history, ctx);
	sync(history, ctx);
	return history.floors[ctx.spaceId];
}

const invalid = (field: string, message: string) =>
	new ApiError(422, 'validation', message, { fields: { [field]: 'invalid' } });

/** Reads a future date as now, and refuses one before the floor (422 before_floor). */
function dateIn(at: number, floor: number, nowMs: number): number {
	const s = Math.min(at, Math.floor(nowMs / 1000));
	if (s < floor)
		throw new ApiError(422, 'before_floor', 'Before the start of the history', { floor });
	return s;
}

/** `at` of a route: a whole number of seconds above 0, or 422 validation (checked before anything else). */
export function checkAt(at: number): void {
	if (!Number.isInteger(at) || at <= 0) throw invalid('at', 'Invalid date');
}

/** Whether no folder of `id`'s chain in `states` (itself included) hides it from the caller. */
function seenIn(states: Map<string, HistoryRow>, id: string, hidden: ReadonlySet<string>): boolean {
	for (let at: string | null = id, d = 0; at !== null && d < 64; d++) {
		if (hidden.has(at)) return false;
		at = states.get(at)?.parentId ?? null;
	}
	return true;
}

/** Whether the caller can reach the node today by browsing (live or in their trash). */
function reachNow(ctx: HistoryContext, id: string): boolean {
	const node = ctx.files.nodes.find((n) => n.id === id && n.spaceId === ctx.spaceId);
	if (!node) return false;
	for (let at: MockNode | undefined = node, d = 0; at && d < 64; d++) {
		if (ctx.hidden.has(at.id)) return false;
		const parent: string | null = at.parentId;
		at = parent === null ? undefined : ctx.files.nodes.find((n) => n.id === parent);
	}
	return true;
}

function compare(then: HistoryRow, now: HistoryRow | undefined, reach: boolean): HistoryState {
	if (!now || now.kind === 'gone') return 'gone';
	if (!reach) return 'elsewhere';
	if (now.trashed) return 'trashed';
	if (now.parentId !== then.parentId) return 'moved';
	if (now.name !== then.name) return 'renamed';
	if (!then.isDir && now.sha256 !== then.sha256) return 'content';
	return 'same';
}

function asFileNode(row: HistoryRow, ctx: HistoryContext, now: HistoryRow | undefined): FileNode {
	const live = ctx.files.nodes.find((n) => n.id === row.nodeId && n.trashedAt === null);
	const same =
		live !== undefined &&
		now !== undefined &&
		now.sha256 === row.sha256 &&
		reachNow(ctx, row.nodeId);
	return {
		id: row.nodeId,
		spaceId: row.spaceId,
		parentId: row.parentId,
		name: row.name,
		isDir: row.isDir,
		size: row.size,
		mime: row.mime,
		thumbnail: same && !row.isDir ? toFileNode(ctx.files, live).thumbnail : 'none',
		createdAt: row.createdAt,
		modifiedAt: row.modifiedAt
	};
}

/** The path at that date, without the folders the caller may not see then. */
function pathAt(
	states: Map<string, HistoryRow>,
	parentId: string | null,
	hidden: ReadonlySet<string>
): PathItem[] {
	const path: PathItem[] = [];
	for (let id = parentId, d = 0; id !== null && d < 64; d++) {
		const row = states.get(id);
		if (!row) break;
		if (seenIn(states, id, hidden)) path.unshift({ id: row.nodeId, name: row.name });
		id = row.parentId;
	}
	return path;
}

const byFolderThenName = (
	a: { isDir: boolean; name: string },
	b: { isDir: boolean; name: string }
) => (a.isDir === b.isDir ? a.name.localeCompare(b.name) : a.isDir ? -1 : 1);

const notFound = () => new ApiError(404, 'not_found', 'No such file or folder');

/** GET /addons/history/{spaces/{id}|nodes/{id}}/children?at=. The caller checked `at` and that the folder is live. */
export function children(
	history: MockHistory,
	ctx: HistoryContext,
	folderId: string | null,
	at: number
): HistoryChildren {
	if (folderId !== null && !reachNow(ctx, folderId)) throw notFound();
	const floor = prepare(history, ctx);
	const when = dateIn(at, floor, ctx.nowMs);
	const then = statesAt(history, ctx.spaceId, when);
	const now = statesAt(history, ctx.spaceId, Number.POSITIVE_INFINITY);
	const current = ctx.files.nodes.filter(
		(n) =>
			n.spaceId === ctx.spaceId &&
			n.parentId === folderId &&
			n.trashedAt === null &&
			reachNow(ctx, n.id)
	);
	let folderRow: HistoryRow | undefined;
	let path: PathItem[] = [];
	if (folderId !== null) {
		const row = then.get(folderId);
		if (!alive(row) || !row.isDir) {
			const live = liveNode(ctx.files, ctx.spaceId, folderId);
			return {
				at: when,
				floor,
				folder: toFileNode(ctx.files, live),
				path: pathOf(ctx.files, live).filter((p) => !ctx.hidden.has(p.id)),
				items: [],
				addedSince: current.map((n) => n.id)
			};
		}
		folderRow = row;
		path = pathAt(then, row.parentId, ctx.hidden);
	}
	const items: HistoryItem[] = [...then.values()]
		.filter(
			(row) => alive(row) && row.parentId === folderId && seenIn(then, row.nodeId, ctx.hidden)
		)
		.map((row) => {
			const nowRow = now.get(row.nodeId);
			const state = compare(row, nowRow, reachNow(ctx, row.nodeId));
			return {
				...asFileNode(row, ctx, nowRow),
				now: state,
				...(state === 'renamed' || state === 'moved' ? { nowName: nowRow!.name } : {}),
				restorable: row.isDir || row.kept
			};
		})
		.toSorted(byFolderThenName);
	const folder: FileNode | null = folderRow
		? { ...asFileNode(folderRow, ctx, undefined), childCount: items.length }
		: null;
	const shown = new Set(items.map((item) => item.id));
	return {
		at: when,
		floor,
		folder,
		path,
		items,
		addedSince: current.filter((n) => !shown.has(n.id)).map((n) => n.id)
	};
}

/** The rows of a file that gave it a content, oldest first. */
function contentRows(history: MockHistory, nodeId: string): HistoryRow[] {
	const rows = history.rows.filter((row) => row.nodeId === nodeId && row.kind !== 'gone');
	return rows.filter((row, i) => i === 0 || row.sha256 !== rows[i - 1].sha256);
}

/** A short FNV-1a digest of `text`, in hex. */
function digest(text: string, seed = 0x811c9dc5): string {
	let h = seed >>> 0;
	for (let i = 0; i < text.length; i++) {
		h ^= text.charCodeAt(i);
		h = Math.imul(h, 0x01000193) >>> 0;
	}
	return h.toString(16).padStart(8, '0');
}

/**
 * The opaque id of a version, as the server seals it: bound to its file, so
 * it names nothing on another file, and it shows no row number.
 */
export function versionIdOf(nodeId: string, rowId: number): string {
	const text = `${nodeId}\u0000${rowId}`;
	return `v${digest(text)}${digest(text, 0x01234567)}`;
}

/** GET /addons/history/nodes/{id}/versions: a file live or in the trash. */
export function versions(
	history: MockHistory,
	ctx: HistoryContext,
	nodeId: string
): FileVersionsResponse {
	const node = ctx.files.nodes.find((n) => n.id === nodeId && n.spaceId === ctx.spaceId);
	if (!node || node.isDir || !reachNow(ctx, nodeId)) throw notFound();
	const floor = prepare(history, ctx);
	const rows = contentRows(history, nodeId);
	const list: FileVersion[] = rows.map((row, i) => {
		const name = row.by === null ? undefined : ctx.username(row.by);
		return {
			id: versionIdOf(nodeId, row.id),
			at: row.at,
			until: i + 1 < rows.length ? rows[i + 1].at : null,
			size: row.size,
			sha256: row.sha256,
			by: row.by !== null && name !== undefined ? { id: row.by, name } : null,
			current: i === rows.length - 1,
			available: row.kept
		};
	});
	return { floor, versions: list.toReversed() };
}

/** The checks of the activity route that come before any lookup (422 validation). */
export function checkActivity(options: { from?: number; to?: number; limit?: number }): void {
	for (const key of ['from', 'to'] as const) {
		const v = options[key];
		if (v !== undefined && (!Number.isInteger(v) || v < 0)) throw invalid(key, 'Invalid date');
	}
	const { from, to, limit } = options;
	if (limit !== undefined && (!Number.isInteger(limit) || limit < 1 || limit > 10_000))
		throw invalid('limit', 'Give a limit of 1 to 10000');
	if (from !== undefined && to !== undefined && to < from)
		throw invalid('to', 'to is before from');
}

/** GET /addons/history/spaces/{id}/activity: the instants the folder's listing changed. */
export function activity(
	history: MockHistory,
	ctx: HistoryContext,
	options: { folder?: string; from?: number; to?: number; limit?: number } = {}
): HistoryActivity {
	checkActivity(options);
	const folder = options.folder ?? null;
	if (folder !== null && !reachNow(ctx, folder)) throw notFound();
	const floor = prepare(history, ctx);
	// A from before the floor starts at the floor: this route never answers before_floor.
	const from = Math.max(options.from ?? floor, floor);
	const to = Math.min(options.to ?? Number.POSITIVE_INFINITY, Math.floor(ctx.nowMs / 1000));
	const limit = options.limit ?? 10_000;
	const counts = new Map<number, number>();
	const statesCache = new Map<number, Map<string, HistoryRow>>();
	for (const row of history.rows) {
		if (row.spaceId !== ctx.spaceId || row.kind === 'baseline' || row.at < from || row.at > to)
			continue;
		if (row.parentId !== folder && row.prevParentId !== folder) continue;
		let states = statesCache.get(row.at);
		if (!states) {
			states = statesAt(history, ctx.spaceId, row.at);
			statesCache.set(row.at, states);
		}
		// Only an item the caller may see at that instant counts (its own row is the state then).
		const seen = new Map(states).set(row.nodeId, row);
		if (!seenIn(seen, row.nodeId, ctx.hidden)) continue;
		counts.set(row.at, (counts.get(row.at) ?? 0) + 1);
	}
	const all = [...counts].sort((a, b) => a[0] - b[0]).map(([at, n]) => ({ at, n }));
	return { floor, changes: all.slice(0, limit), more: all.length > limit };
}

/** POST /addons/history/nodes/{id}/versions/{v}/restore: a live file gets an old content back. */
export function restoreVersion(
	history: MockHistory,
	ctx: HistoryContext,
	nodeId: string,
	versionId: string
): { node: FileNode; at: number | null } {
	const node = ctx.files.nodes.find((n) => n.id === nodeId && n.spaceId === ctx.spaceId);
	if (!node || node.isDir || !reachNow(ctx, nodeId)) throw notFound();
	prepare(history, ctx);
	const rows = contentRows(history, nodeId);
	const version = rows.find((row) => versionIdOf(nodeId, row.id) === versionId);
	if (!version) throw notFound();
	if (node.trashedAt !== null)
		throw new ApiError(409, 'in_trash', 'Restore the file from the trash first');
	if (!version.kept) throw new ApiError(410, 'version_gone', 'This version is no longer kept');
	if (version === rows.at(-1)) return { node: toFileNode(ctx.files, node), at: null };
	const quota = ctx.quotaBytes ?? null;
	if (quota !== null && usedBytes(ctx.files, ctx.spaceId) - node.size + version.size > quota) {
		throw new ApiError(413, 'quota_exceeded', 'The space quota would be exceeded');
	}
	node.size = version.size;
	node.mime = version.mime;
	node.modifiedAt = new Date(ctx.nowMs).toISOString();
	sync(history, ctx, new Map([[nodeId, version.sha256!]]));
	return { node: toFileNode(ctx.files, node), at: Math.floor(ctx.nowMs / 1000) };
}

/** The checks of POST /addons/history/restore that come before any lookup (422 validation). */
export function checkRestore(request: HistoryRestoreRequest): void {
	if ((request.nodeId === undefined) === (request.spaceId === undefined)) {
		throw new ApiError(422, 'validation', 'Give nodeId or spaceId', {
			fields: { nodeId: 'required' }
		});
	}
	if (
		request.spaceId !== undefined &&
		(!Number.isInteger(request.spaceId) || request.spaceId < 1)
	)
		throw invalid('spaceId', 'Invalid space');
	if (request.nodeId !== undefined && request.nodeId.length === 0)
		throw invalid('nodeId', 'Invalid id');
	checkAt(request.at);
	if (!request.dryRun && !request.expect) {
		throw new ApiError(422, 'validation', 'Send the fingerprint of the plan shown', {
			fields: { expect: 'required' }
		});
	}
}

/** POST /addons/history/restore: the plan, and with `dryRun: false` the restore itself. The caller ran checkRestore. */
export function restore(
	history: MockHistory,
	ctx: HistoryContext,
	request: HistoryRestoreRequest
): HistoryRestoreResponse {
	const target = request.nodeId ?? null;
	const nodes = ctx.files.nodes.filter((n) => n.spaceId === ctx.spaceId);
	const nodeById = new Map(nodes.map((n) => [n.id, n]));
	const floor = prepare(history, ctx);
	const now = statesAt(history, ctx.spaceId, Number.POSITIVE_INFINITY);
	// 404 first: a node the caller cannot reach today (live or in the trash), or,
	// deleted for good, one whose last state they could not see.
	if (target !== null) {
		const reach = nodeById.has(target)
			? reachNow(ctx, target)
			: now.has(target) && seenIn(now, target, ctx.hidden);
		if (!reach) throw notFound();
	}
	const when = dateIn(request.at, floor, ctx.nowMs);
	const then = statesAt(history, ctx.spaceId, when);
	const seenThen = (id: string) => seenIn(then, id, ctx.hidden);
	if (target !== null && (!alive(then.get(target)) || !seenThen(target))) {
		throw new ApiError(422, 'not_then', 'Nothing there at that date');
	}

	/** The ids under `top` (itself included) in `parentOf`'s tree, with their depth. */
	// parentOf gives undefined for a node that is not there: what hangs below it is not under `top`.
	const under = (
		top: string | null,
		ids: string[],
		parentOf: (id: string) => string | null | undefined
	) => {
		const depth = new Map<string, number>();
		for (const id of ids) {
			let d = 0;
			let at: string | null | undefined = id;
			while (at !== top && at !== null && at !== undefined && d < 64) {
				at = parentOf(at);
				d++;
			}
			if (at === top) depth.set(id, d);
		}
		return depth;
	};
	// What the caller may not see is neither changed nor counted: at that date by
	// its folders then, today by its folders now.
	const thenIds = [...then.values()]
		.filter((row) => alive(row) && seenThen(row.nodeId))
		.map((row) => row.nodeId);
	const thenDepth = under(target, thenIds, (id) => {
		const row = then.get(id);
		return alive(row) ? row.parentId : undefined;
	});
	const liveIds = nodes
		.filter((n) => n.trashedAt === null && reachNow(ctx, n.id))
		.map((n) => n.id);
	const nowDepth = under(target, liveIds, (id) => {
		const node = nodeById.get(id);
		return node && node.trashedAt === null ? node.parentId : undefined;
	});

	const plan: RestorePlan = {
		restored: 0,
		changed: 0,
		moved: 0,
		trashed: 0,
		broughtBack: 0,
		skipped: [],
		fingerprint: ''
	};
	const ops: { row: HistoryRow; content: boolean }[] = [];
	for (const [id] of [...thenDepth].sort((a, b) => a[1] - b[1])) {
		const row = then.get(id)!;
		const node = nodeById.get(id);
		if (node && !reachNow(ctx, id)) continue; // out of reach today: left alone, not told
		const sameContent = row.isDir || now.get(id)?.sha256 === row.sha256;
		const content = !sameContent && row.kept;
		if (!node) {
			if (row.isDir || row.kept) {
				plan.restored++;
				ops.push({ row, content: true });
			} else plan.skipped.push({ id, name: row.name, reason: 'content_gone' });
			continue;
		}
		const place = node.parentId !== row.parentId || node.name !== row.name;
		if (node.trashedAt !== null) plan.restored++;
		else if (id !== target && !nowDepth.has(id)) plan.broughtBack++;
		else if (place) plan.moved++;
		else if (content) plan.changed++;
		else {
			if (!sameContent) plan.skipped.push({ id, name: row.name, reason: 'content_gone' });
			continue;
		}
		ops.push({ row, content });
	}
	// In it now, not then: only the top ones go to the trash, with what they hold.
	const extra = (id: string | null) => id !== null && id !== target && !thenDepth.has(id);
	const extras = [...nowDepth.keys()].filter(
		(id) => extra(id) && !extra(nodeById.get(id)!.parentId)
	);
	plan.trashed = extras.length;
	plan.fingerprint = `p${digest(
		JSON.stringify([
			ctx.spaceId,
			target,
			when,
			ops.map(({ row, content }) => [row.nodeId, row.parentId, row.name, content]),
			liveIds.map((id) => {
				const n = nodeById.get(id)!;
				return [n.id, n.parentId, n.name, n.size];
			}),
			extras,
			plan.skipped
		])
	)}`;
	if (!request.dryRun && history.busy?.includes(ctx.spaceId)) {
		throw new ApiError(409, 'restore_busy', 'Another restore of this space is running');
	}
	if (!request.dryRun && request.expect !== plan.fingerprint) {
		throw new ApiError(409, 'plan_changed', 'The tree changed since the plan was shown');
	}
	const total = plan.restored + plan.changed + plan.moved + plan.trashed + plan.broughtBack;
	if (total > MAX_RESTORE_CHANGES) {
		throw new ApiError(413, 'restore_too_large', 'The restore changes too many items');
	}
	if (request.dryRun) return { plan };

	const nowIso = new Date(ctx.nowMs).toISOString();
	for (const id of extras) trashNode(ctx.files, ctx.spaceId, id, nowIso);
	const shas = new Map<string, string>();
	for (const { row, content } of ops) {
		const parentLive = (id: string | null) =>
			id === null ||
			ctx.files.nodes.some(
				(n) => n.id === id && n.spaceId === ctx.spaceId && n.trashedAt === null
			);
		let node = ctx.files.nodes.find((n) => n.id === row.nodeId);
		if (!node) {
			node = { ...stateFields(row), trashedAt: null, trashRootId: null };
			ctx.files.nodes.push(node);
		}
		const parentId = parentLive(row.parentId) ? row.parentId : null;
		let name = row.name;
		if (row.nodeId === target) {
			// Every live name counts, those the caller may not see too: "name (2)" names none of them.
			const taken = new Set(
				ctx.files.nodes
					.filter(
						(n) =>
							n.spaceId === ctx.spaceId &&
							n.parentId === parentId &&
							n.trashedAt === null &&
							n.id !== row.nodeId
					)
					.map((n) => n.name)
			);
			name = freeName(name, taken);
		}
		node.parentId = parentId;
		node.name = name;
		node.trashedAt = null;
		node.trashRootId = null;
		if (content && !row.isDir) {
			node.size = row.size;
			node.mime = row.mime;
			node.modifiedAt = nowIso;
			shas.set(row.nodeId, row.sha256!);
		}
	}
	sync(history, ctx, shas);
	const node = target === null ? undefined : liveNode(ctx.files, ctx.spaceId, target);
	// The mock applies everything at once: nothing remaining. Undo is the
	// target, or the space root when items came from other folders (the
	// server names the folder holding them all).
	const undo =
		target === null || plan.broughtBack > 0 ? { spaceId: ctx.spaceId } : { nodeId: target };
	return {
		plan,
		at: Math.floor(ctx.nowMs / 1000),
		done: total,
		remaining: 0,
		undo,
		...(node ? { node: toFileNode(ctx.files, node) } : {})
	};
}

/** The old versions (kept, not current) of the given rows' nodes. */
function oldVersions(
	history: MockHistory,
	ids: ReadonlySet<string>
): { versions: number; bytes: number } {
	let versions = 0;
	let bytes = 0;
	for (const id of ids) {
		const rows = contentRows(history, id);
		for (const row of rows.slice(0, -1)) {
			if (!row.kept) continue;
			versions++;
			bytes += row.size;
		}
	}
	return { versions, bytes };
}

/** The check of POST /addons/history/count `{ nodeIds }` that comes before any lookup (422 validation). */
export function checkCount(nodeIds: string[]): void {
	if (nodeIds.length < 1 || nodeIds.length > 1000) throw invalid('nodeIds', 'Give 1 to 1000 ids');
}

/** The old versions under these items of the space, those the caller may reach. */
function countUnder(
	history: MockHistory,
	ctx: HistoryContext,
	top: Iterable<string>
): HistoryCount {
	prepare(history, ctx);
	const nodes = ctx.files.nodes.filter((n) => n.spaceId === ctx.spaceId);
	const ids = new Set([...top].filter((id) => reachNow(ctx, id)));
	for (let grew = true; grew;) {
		grew = false;
		for (const n of nodes) {
			if (
				n.parentId !== null &&
				ids.has(n.parentId) &&
				!ids.has(n.id) &&
				!ctx.hidden.has(n.id)
			) {
				ids.add(n.id);
				grew = true;
			}
		}
	}
	return oldVersions(history, ids);
}

/** POST /addons/history/count `{ nodeIds }`, for the ids of this space (the caller ran checkCount). */
export function count(history: MockHistory, ctx: HistoryContext, nodeIds: string[]): HistoryCount {
	return countUnder(history, ctx, nodeIds);
}

/** POST /addons/history/count `{ trash: true }`: everything in the space's trash. */
export function countTrash(history: MockHistory, ctx: HistoryContext): HistoryCount {
	const top = ctx.files.nodes.filter((n) => n.spaceId === ctx.spaceId && n.trashRootId === n.id);
	return countUnder(
		history,
		ctx,
		top.map((n) => n.id)
	);
}

/** One line of GET /addons/history/usage; `full` false: an administrator looking at another person's space (bytes only). */
export function usage(
	history: MockHistory,
	ctx: HistoryContext,
	quotaBytes: number | null,
	full = true
): HistoryUsage['spaces'][number] {
	const floor = prepare(history, ctx);
	const ids = new Set(history.rows.filter((r) => r.spaceId === ctx.spaceId).map((r) => r.nodeId));
	const old = oldVersions(history, ids);
	return {
		spaceId: ctx.spaceId,
		bytes: old.bytes,
		versions: full ? old.versions : null,
		floor: full ? floor : null,
		capBytes:
			quotaBytes === null
				? null
				: Math.floor((quotaBytes * HISTORY_QUOTA_SHARE_PERCENT) / 100)
	};
}

function stateFields(row: HistoryRow): Omit<MockNode, 'trashedAt' | 'trashRootId'> {
	return {
		id: row.nodeId,
		spaceId: row.spaceId,
		parentId: row.parentId,
		name: row.name,
		isDir: row.isDir,
		size: row.size,
		mime: row.mime,
		createdAt: row.createdAt,
		modifiedAt: row.modifiedAt
	};
}
