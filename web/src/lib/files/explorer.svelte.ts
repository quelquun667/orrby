/* eslint-disable svelte/prefer-svelte-reactivity -- the sets, maps and dates here are bookkeeping: no view reads them, the views read `files` and `status` */
import { ApiError } from '#lib/api/client.ts';
import { api as realApi } from '#lib/api/index.ts';
import type {
	Api,
	ChildrenResponse,
	EntryLevel,
	FileNode,
	PassageNode,
	PathItem,
	PlacedNode,
	Space,
	SpaceKind,
	UpdateNodeRequest
} from '#lib/api/types.ts';
import { session } from '#lib/auth/session.svelte.ts';
import { getLocale } from '#lib/i18n/locale.ts';
import { nav_favorites, nav_my_files, nav_recent } from '#lib/paraglide/messages.js';
import { writeBlock } from '#lib/storage/mounts.ts';
import type { UploadTarget } from '#lib/upload/contract.ts';
import { ViewCache } from './cache.ts';
import { loadFailure, type LoadFailure } from './errors.ts';
import { timeMachine } from '#lib/history/mode.svelte.ts';
import { FilesStore } from './files.svelte.ts';
import {
	changeEntry,
	fromNode,
	renamedEntry,
	restoreEntry,
	sameEntries,
	type FileEntry,
	type RemovedEntry
} from './model.ts';
import { spaces as realSpaces, type SpacesStore } from './spaces.svelte.ts';

/** A list of files from many places: the recently modified files, or the favorites. */
export type Collection = 'recent' | 'favorites';

/**
 * What is on screen: a folder, a space root, a collection, or (nothing
 * given) the root of the personal space.
 */
export interface Location {
	spaceId?: number;
	folderId?: string;
	collection?: Collection;
}

/** Where an entry of a collection is: its space and the folders down to it. */
export interface Place {
	spaceKind: SpaceKind;
	spaceName: string;
	/** The folders it is in, from the space root down; [] at the root. */
	path: PathItem[];
}

/** What one load puts on screen; the cache keeps the same. */
interface View {
	space: Space | null;
	folder: FileNode | PassageNode | null;
	path: PathItem[];
	access: EntryLevel;
	entries: FileEntry[];
	places: Places;
	nextCursor: string | null;
	/** The collection it lists, null for a folder or a space root. */
	collection: Collection | null;
}

/** A change on its way to the server: what is on screen already shows it. */
interface Op {
	/** The place that was on screen when it started. */
	place: number;
}

/** What a field of a row was before an optimistic change, to put it back if the server refuses. */
interface Write {
	before: unknown;
}

/** The key of a place in the cache, and the one that tells two `open` calls apart. */
function keyOf({ collection, spaceId, folderId }: Location): string {
	return `${collection ?? ''}:${spaceId ?? ''}/${folderId ?? ''}`;
}

/** True when the folder (or space root) `view` lists is the one a node sits in. */
function listsParentOf(view: View, node: Pick<FileEntry, 'spaceId' | 'parentId'>): boolean {
	return (
		view.collection === null &&
		view.space?.id === node.spaceId &&
		(view.folder?.id ?? null) === node.parentId
	);
}

/** True when the place `view` lists is the folder `id` or one inside it. */
function within(view: Pick<View, 'folder' | 'path'>, id: string): boolean {
	return view.folder?.id === id || view.path.some((item) => item.id === id);
}

/** How many invalidated folders are remembered for the lists on their way. */
const INVALIDATIONS_KEPT = 256;

function invalidatedKey({ spaceId, parentId }: UploadTarget): string {
	return `${spaceId}/${parentId ?? ''}`;
}

/** The state of a created folder that the server has not confirmed. */
let provisionalCount = 0;
const PROVISIONAL = 'provisional-';

/**
 * True for the row of a new folder the server has not made yet: its id means
 * nothing to the server, so it is not opened, prefetched, starred, renamed,
 * moved or trashed until the real row takes its place.
 */
export function isProvisional(id: string): boolean {
	return id.startsWith(PROVISIONAL);
}

/** The provisional id each new folder's real row took the place of. */
const rowKeys = new Map<string, string>();

/**
 * The key a list draws a row under: a new folder's real row keeps the key of
 * its provisional row, so the element (and its focus) stays when it comes.
 */
export function rowKey(id: string): string {
	return rowKeys.get(id) ?? id;
}

/** The places of a collection's entries, by entry id. */
export type Places = Readonly<Record<string, Place>>;

function placesOf(nodes: PlacedNode[]): Places {
	return Object.fromEntries(
		nodes.map((n) => [n.id, { spaceKind: n.spaceKind, spaceName: n.spaceName, path: n.path }])
	);
}

/** True when two targets are the same folder (or the same space root). */
export function sameTarget(a: UploadTarget, b: UploadTarget): boolean {
	return a.spaceId === b.spaceId && a.parentId === b.parentId;
}

/** What decides, besides the person's level, whether a space can be changed. */
type SpaceState = Pick<Space, 'readOnly' | 'scan'>;

/**
 * Whether the person can change things (rename, move, delete, create) here:
 * their level allows it, and a mounted space is neither read-only nor
 * offline. A mounted space whose state is not known yet offers nothing.
 */
export function canChange(access: EntryLevel, kind?: SpaceKind, space?: SpaceState): boolean {
	if (kind === 'mounted') return space !== undefined && writeBlock(space, access) === null;
	return access === 'write' || access === 'full';
}

/**
 * Whether the person can send files in: a drop box can, a reader cannot, a
 * closed mounted space cannot, nor can a folder they only pass through (#321).
 */
export function canUpload(access: EntryLevel, kind?: SpaceKind, space?: SpaceState): boolean {
	if (kind === 'mounted') {
		return (
			space !== undefined && writeBlock(space, access === 'drop' ? 'write' : access) === null
		);
	}
	return access === 'drop' || access === 'write' || access === 'full';
}

/**
 * The folder on screen and what can be done to it. It loads a folder through
 * the API, keeps the entries in the FilesStore (selection, sort, search), and
 * wraps the changes (create, rename, move, star, trash) so a screen only deals
 * with the outcome.
 *
 * A change shows on screen at once and is put back, with the server's error
 * passed on, if the server refuses it. When the server accepts, only the row
 * it concerns is replaced by the server's version: the folder is not loaded
 * again. A refresh that was on its way while a change was being made is
 * dropped (it may predate the change) and asked again once the changes are
 * done, so an old state never comes back on screen.
 *
 * The lists of the places already seen are kept (see cache.ts): a place seen
 * before opens from there at once and is then refreshed in the background.
 */
export class Explorer {
	status = $state<'loading' | 'ready' | 'error'>('loading');
	failure = $state<LoadFailure>('other');
	space = $state.raw<Space | null>(null);
	folder = $state.raw<FileNode | PassageNode | null>(null);
	/** The folders from the space root down to `folder` included. */
	path = $state.raw<PathItem[]>([]);
	access = $state<EntryLevel>('write');
	/**
	 * The collection on screen, or null in a folder. A collection mixes
	 * places: nothing is created, sent, renamed, moved or deleted from it
	 * (its access is "read"); its entries are opened, downloaded, starred.
	 */
	collection = $state<Collection | null>(null);
	/** Where each entry of the collection is; empty in a folder. */
	places = $state.raw<Places>({});
	/** The cursor of the next page of recent files; null when there is none. */
	nextCursor = $state<string | null>(null);
	loadingMore = $state(false);

	/** Called when a reload fails while a list is shown; the list stays. The shell says so in a toast. */
	onReloadFailed: (error: unknown) => void = () => {};

	readonly api: Api;
	readonly files: FilesStore;
	readonly spaces: SpacesStore;
	/** The places already seen. */
	readonly cache = new ViewCache<View>();
	#location: Location = {};
	#key = '';
	/** The sort of the folders, put back when leaving the recent files (sorted by date). */
	#folderSort: FilesStore['sort'] | null = null;
	#token = 0;
	/** A refresh failed and none worked since: the toast was shown once, the next failures stay quiet. */
	#failing = false;
	/** Counts the places shown: a change tells whether it is still about the one on screen. */
	#place = $state(0);
	/** Changes on their way to the server. */
	readonly #ops = new Set<Op>();
	/** Counts the changes begun or finished in the place on screen: a refresh that spans one is dropped. */
	#epoch = 0;
	/** A refresh was dropped and must be asked again when the changes are done. */
	#dirty = false;
	/** The pending optimistic writes of each field of each row, oldest first. */
	readonly #writes = new Map<string, Write[]>();
	/** The list on screen came from the cache and the server has not confirmed it yet. */
	#fromCache = false;
	/** The lists being fetched ahead, by place. */
	readonly #prefetching = new Set<string>();
	/** Counts the changes made to the cache: a list fetched ahead before one is not kept. */
	#cacheEpoch = 0;
	/** Counts the calls to `invalidate`. */
	#invalidations = 0;
	/** The last invalidation of each folder (or space root) invalidated lately, by `invalidatedKey`. */
	readonly #invalidatedAt = new Map<string, number>();
	/** The invalidations up to this one were forgotten (the map is bounded): a list asked for before is out of date. */
	#forgottenUpTo = 0;
	readonly #who: () => number | null;
	#owner: number | null = null;

	constructor(
		api: Api,
		files: FilesStore,
		spaces: SpacesStore,
		who: () => number | null = () => session.user?.id ?? null
	) {
		this.api = api;
		this.files = files;
		this.spaces = spaces;
		this.#who = who;
		this.#owner = who();
	}

	/** Nothing can be changed or sent while the folder is loading or failed to load: there is no place to put it. */
	mayChange = $derived(
		this.status === 'ready' &&
			!timeMachine.past &&
			canChange(this.access, this.space?.kind, this.space ?? undefined)
	);
	mayUpload = $derived(
		this.status === 'ready' &&
			!timeMachine.past &&
			canUpload(this.access, this.space?.kind, this.space ?? undefined)
	);

	/** Where files sent now would go; null until the folder is loaded. */
	target = $derived<UploadTarget | null>(
		this.status === 'ready' && this.space
			? { spaceId: this.space.id, parentId: this.folder?.id ?? null }
			: null
	);

	/** The name of the space root: "My files" for a personal space; the collection's name. */
	rootLabel = $derived(
		this.collection === 'recent'
			? nav_recent()
			: this.collection === 'favorites'
				? nav_favorites()
				: this.space && this.space.kind !== 'personal'
					? this.space.name
					: nav_my_files()
	);

	/** The name of the folder on screen. */
	title = $derived(this.folder?.name ?? this.rootLabel);

	/** Changes each time another place is shown (the list draws its first screen first). */
	get place(): number {
		return this.#place;
	}

	/**
	 * Shows a place. One already seen is on screen at once (no skeleton) and
	 * refreshed in the background unless it is fresh; one never seen shows the
	 * skeleton. Loading a place twice in a row only reloads it in the background.
	 */
	async open(location: Location): Promise<void> {
		this.#forgetOtherPeople();
		const key = keyOf(location);
		this.#location = location;
		if (key !== this.#key) {
			this.#key = key;
			this.#place++;
			// The rows a new folder's real row took the key of are gone with the place left.
			rowKeys.clear();
			this.#dirty = false;
			this.#failing = false;
			this.files.query = '';
			this.files.select(null);
			this.#sortFor(location.collection);
			const seen = this.cache.get(key);
			if (seen) {
				this.#show(seen.view);
				this.#fromCache = true;
				if (seen.fresh) {
					// Nothing to ask: an answer still on its way for the place just left is not wanted.
					this.#token++;
					return;
				}
			} else {
				this.#fromCache = false;
				this.status = 'loading';
				this.files.setEntries([]);
			}
		}
		await this.#load(this.#token + 1);
	}

	/** Loads the same place again without the loading state (after a change or an upload). */
	async reload(): Promise<void> {
		await this.#load(this.#token + 1);
	}

	/** Says that what is kept of this folder (or space root) may be out of date: it is asked for again at the next visit. */
	invalidate(target: UploadTarget): void {
		this.cache.markStale((view) =>
			listsParentOf(view, { spaceId: target.spaceId, parentId: target.parentId })
		);
		// A list of it on its way (fetched ahead, or the place being opened) may predate this: it is not kept as fresh.
		const key = invalidatedKey(target);
		this.#invalidatedAt.delete(key);
		this.#invalidatedAt.set(key, ++this.#invalidations);
		if (this.#invalidatedAt.size > INVALIDATIONS_KEPT) {
			const [oldest, at] = this.#invalidatedAt.entries().next().value!;
			this.#invalidatedAt.delete(oldest);
			this.#forgottenUpTo = at;
		}
	}

	/** True when the folder (or space root) `view` lists was invalidated after `since` (a value of `#invalidations`). */
	#invalidatedSince(view: View, since: number): boolean {
		if (view.collection !== null || !view.space) return false;
		if (since < this.#forgottenUpTo) return true;
		const key = invalidatedKey({ spaceId: view.space.id, parentId: view.folder?.id ?? null });
		return (this.#invalidatedAt.get(key) ?? 0) > since;
	}

	/**
	 * Asks for a folder's list ahead of a click (a pointer on its row) and
	 * keeps it. Nothing is asked when it is on screen, fresh in the cache, or
	 * already being fetched.
	 */
	prefetch(folderId: string): void {
		if (isProvisional(folderId)) return;
		this.#forgetOtherPeople();
		const key = keyOf({ folderId });
		if (key === this.#key || this.cache.isFresh(key) || this.#prefetching.has(key)) return;
		this.#prefetching.add(key);
		const epoch = this.#cacheEpoch;
		const invalidations = this.#invalidations;
		const owner = this.#owner;
		this.api
			.listFolder(folderId)
			.then((response) => {
				// A change made to the lists meanwhile may be missing from this answer.
				if (epoch === this.#cacheEpoch && owner === this.#owner) {
					const view = this.#viewOf(response, null);
					// Something arrived in it meanwhile (an upload): kept, but asked for again at the visit.
					this.cache.set(key, view, !this.#invalidatedSince(view, invalidations));
				}
			})
			.catch(() => {})
			.finally(() => this.#prefetching.delete(key));
	}

	/** What was kept for another person must not show for this one. */
	#forgetOtherPeople(): void {
		const who = this.#who();
		if (who === this.#owner) return;
		this.#owner = who;
		// Whatever was on screen was the other person's: the next open starts from nothing.
		this.#key = '';
		this.cache.clear();
		this.#cacheEpoch++;
	}

	#show(view: View): void {
		this.space = view.space;
		this.folder = view.folder;
		this.path = view.path;
		this.access = view.access;
		this.collection = view.collection;
		this.places = view.places;
		this.nextCursor = view.nextCursor;
		this.files.setEntries(view.entries);
		this.status = 'ready';
	}

	#pendingHere(): boolean {
		for (const op of this.#ops) if (op.place === this.#place) return true;
		return false;
	}

	async #load(token: number, retried = false): Promise<void> {
		this.#token = token;
		const epoch = this.#epoch;
		const invalidations = this.#invalidations;
		const key = this.#key;
		try {
			const view = await this.#fetch(this.#location);
			if (token !== this.#token) return;
			if (epoch !== this.#epoch || this.#pendingHere()) {
				// A change was made, or is on its way, since this was asked: the answer may predate it.
				if (this.#pendingHere()) {
					this.#dirty = true;
					return;
				}
				return await this.#load(this.#token + 1);
			}
			// Invalidated meanwhile (an upload arrived while it loaded): shown, but not kept as fresh.
			const outdated = this.#invalidatedSince(view, invalidations);
			this.cache.set(key, view, !outdated);
			// The same list again (a poll, a refresh after the cache): nothing to redraw.
			this.#show({
				...view,
				entries: sameEntries(this.files.entries, view.entries)
					? this.files.entries
					: view.entries
			});
			this.#fromCache = false;
			this.#failing = false;
			// An upload that ended while the place loaded could not reload the screen (it was not on it yet): once, here.
			if (outdated && !retried) await this.#load(this.#token + 1, true);
		} catch (error) {
			if (token !== this.#token) return;
			// A place that was only in the cache and is gone (or no longer allowed) shows the error page.
			const gone =
				this.#fromCache &&
				error instanceof ApiError &&
				(error.status === 404 || error.status === 403);
			// A list already on screen stays: a failed refresh is only said, not shown as a dead page.
			// Said once: the scan's poll comes every 5 s, and a server that is down must not stack toasts.
			if (this.status === 'ready' && !gone) {
				if (!this.#failing) this.onReloadFailed(error);
				this.#failing = true;
				return;
			}
			this.cache.delete(key);
			this.#fromCache = false;
			// Nothing of the place that failed stays behind the error page (Select all, the palette).
			this.files.setEntries([]);
			this.space = null;
			this.folder = null;
			this.path = [];
			this.places = {};
			this.nextCursor = null;
			this.collection = this.#location.collection ?? null;
			this.failure = loadFailure(error);
			this.status = 'error';
		}
	}

	async #fetch(location: Location): Promise<View> {
		const { spaceId, folderId, collection } = location;
		const many = { space: null, folder: null, path: [], access: 'read' as const };
		if (collection === 'recent') {
			const { items, nextCursor } = await this.api.listRecent();
			return {
				...many,
				entries: items.map(fromNode),
				places: placesOf(items),
				nextCursor,
				collection
			};
		}
		if (collection === 'favorites') {
			const { favorites } = await this.api.listFavorites();
			return {
				...many,
				entries: favorites.map(fromNode),
				places: placesOf(favorites),
				nextCursor: null,
				collection
			};
		}
		return this.#viewOf(await this.#fetchFolder({ spaceId, folderId }), null);
	}

	#viewOf(response: ChildrenResponse, collection: Collection | null): View {
		return {
			space: response.space,
			folder: response.folder,
			path: response.path,
			access: response.access,
			entries: response.children.map(fromNode),
			places: {},
			nextCursor: null,
			collection
		};
	}

	async #fetchFolder({ spaceId, folderId }: Location) {
		if (folderId !== undefined) return this.api.listFolder(folderId);
		if (spaceId !== undefined) return this.api.listRoot(spaceId);
		await this.spaces.load();
		// With existing folders only nobody has a personal space: the home page opens the first space.
		const home = this.spaces.personal ?? this.spaces.list[0];
		if (!home) throw notFound();
		return this.api.listRoot(home.id);
	}

	/** The recent files are newest first; leaving them puts the folders' sort back. */
	#sortFor(collection: Collection | undefined): void {
		if (collection === 'recent') {
			this.#folderSort ??= this.files.sort;
			this.files.sort = { key: 'date', direction: 'desc' };
		} else if (this.#folderSort) {
			this.files.sort = this.#folderSort;
			this.#folderSort = null;
		}
	}

	/** Adds the next page of recent files under the list. Rejects with the server's error. */
	async loadMore(): Promise<void> {
		const cursor = this.nextCursor;
		if (this.collection !== 'recent' || cursor === null || this.loadingMore) return;
		const token = this.#token;
		this.loadingMore = true;
		try {
			const { items, nextCursor } = await this.api.listRecent({ cursor });
			if (token !== this.#token) return;
			const known = new Set(this.files.entries.map((entry) => entry.id));
			const added = items.filter((item) => !known.has(item.id));
			this.places = { ...this.places, ...placesOf(added) };
			this.files.setEntries([...this.files.entries, ...added.map(fromNode)]);
			this.nextCursor = nextCursor;
			if (!this.#pendingHere()) this.#remember();
		} finally {
			this.loadingMore = false;
		}
	}

	/** Keeps what is on screen as the list of this place. Not while a change is on its way: it may be put back. */
	#remember(): void {
		if (this.status !== 'ready') return;
		this.cache.set(this.#key, {
			space: this.space,
			folder: this.folder,
			path: this.path,
			access: this.access,
			entries: this.files.entries,
			places: this.places,
			nextCursor: this.nextCursor,
			collection: this.collection
		});
	}

	/* ---- Changes ---- */

	#begin(): Op {
		const op: Op = { place: this.#place };
		this.#ops.add(op);
		this.#epoch++;
		return op;
	}

	#end(op: Op): void {
		this.#ops.delete(op);
		if (op.place !== this.#place) return;
		this.#epoch++;
		if (this.#dirty && !this.#pendingHere()) {
			this.#dirty = false;
			void this.reload();
		}
	}

	#startWrite(id: string, field: string, before: unknown): Write {
		const write: Write = { before };
		const key = `${field}:${id}`;
		const list = this.#writes.get(key);
		if (list) list.push(write);
		else this.#writes.set(key, [write]);
		return write;
	}

	/**
	 * Takes a write off the list. With `failed`, returns true when it was the
	 * newest one on its field: its `before` is then to be put back.
	 */
	#endWrite(id: string, field: string, write: Write, failed: boolean): boolean {
		const key = `${field}:${id}`;
		const list = this.#writes.get(key) ?? [];
		const at = list.indexOf(write);
		if (at >= 0) list.splice(at, 1);
		if (list.length === 0) this.#writes.delete(key);
		if (!failed) return false;
		if (at >= 0 && at < list.length) {
			// A newer write on the same field is still on its way: it now starts from what this one started from.
			list[at].before = write.before;
			return false;
		}
		return true;
	}

	#writing(id: string, field: string): boolean {
		return this.#writes.has(`${field}:${id}`);
	}

	/** The server's version of a row, except for the fields a later change of the person has not been answered for. */
	#withPending(server: FileEntry, shown: FileEntry): FileEntry {
		let entry = server;
		if (this.#writing(server.id, 'name')) {
			entry = { ...entry, name: shown.name, kind: shown.kind, format: shown.format };
		}
		if (this.#writing(server.id, 'starred')) entry = { ...entry, starred: shown.starred };
		return entry;
	}

	/**
	 * Runs `change` on the list on screen and on every kept list. It returns
	 * the same array when it has nothing to do. `live` tells which one it is.
	 */
	#editAll(change: (entries: FileEntry[], where: View, live: boolean) => FileEntry[]): void {
		this.#cacheEpoch++;
		if (this.status === 'ready') {
			const where = {
				space: this.space,
				folder: this.folder,
				collection: this.collection
			} as View;
			const next = change(this.files.entries, where, true);
			if (next !== this.files.entries) this.files.setEntries(next);
		}
		this.cache.edit((entries, view) => change(entries, view, false));
	}

	/**
	 * Puts the server's version of an entry everywhere: replaced where it is
	 * (in a collection too), added to the list of the folder it is in, taken
	 * out of the other folders' lists.
	 */
	#settle(entry: FileEntry): (entries: FileEntry[], where: View, live: boolean) => FileEntry[] {
		return (entries, where, live) => {
			const at = entries.findIndex((e) => e.id === entry.id);
			const here = listsParentOf(where, entry);
			if (at >= 0) {
				if (!here && where.collection === null) {
					return entries.filter((e) => e.id !== entry.id);
				}
				const next = entries.slice();
				next[at] = live ? this.#withPending(entry, entries[at]) : entry;
				return next;
			}
			return here ? [...entries, entry] : entries;
		};
	}

	/** Adds `delta` to the item count of a folder wherever its row is. */
	#count(folderId: string | null, delta: number): void {
		if (folderId === null) return;
		this.#editAll((entries) =>
			changeEntry(entries, folderId, (entry) =>
				entry.kind === 'folder'
					? { ...entry, itemCount: Math.max(0, (entry.itemCount ?? 0) + delta) }
					: entry
			)
		);
	}

	/** Takes a row off the list on screen, at once. Null when it is not there. */
	#takeOut(id: string): { removed: RemovedEntry; wasSelected: boolean } | null {
		const entries = this.files.entries;
		const index = entries.findIndex((entry) => entry.id === id);
		if (index < 0) return null;
		const wasSelected = this.files.selectedId === id;
		this.files.setEntries(entries.filter((_, i) => i !== index));
		return { removed: { entry: entries[index], index }, wasSelected };
	}

	#putBack(taken: { removed: RemovedEntry; wasSelected: boolean }): void {
		this.files.setEntries(restoreEntry(this.files.entries, taken.removed));
		if (taken.wasSelected && this.files.selectedId === null) {
			this.files.select(taken.removed.entry.id);
		}
	}

	/**
	 * Stars (`on`) or unstars entries. The rows change at once and go back if
	 * the server refuses; unstarred ones leave the favorites list at once, and
	 * come back the same way. Rejects with the first refusal.
	 */
	async setFavorite(all: readonly string[], on: boolean): Promise<void> {
		const ids = all.filter((id) => !isProvisional(id));
		if (ids.length === 0) return;
		const op = this.#begin();
		const wanted = new Set(ids);
		const writes = new Map<string, Write>();
		const taken = new Map<string, RemovedEntry>();
		const leaving = !on && this.collection === 'favorites';
		const shown: FileEntry[] = [];
		this.files.entries.forEach((entry, index) => {
			if (!wanted.has(entry.id)) {
				shown.push(entry);
				return;
			}
			writes.set(entry.id, this.#startWrite(entry.id, 'starred', entry.starred));
			if (leaving) taken.set(entry.id, { entry, index });
			else shown.push({ ...entry, starred: on });
		});
		if (writes.size > 0) this.files.setEntries(shown);
		const results = await Promise.allSettled(
			ids.map((id) => (on ? this.api.addFavorite(id) : this.api.removeFavorite(id)))
		);
		const done = ids.filter((_, i) => results[i].status === 'fulfilled');
		const doneSet = new Set(done);
		const same = op.place === this.#place;
		let entries = this.files.entries;
		for (const [id, write] of writes) {
			const refused = !doneSet.has(id);
			const restore = this.#endWrite(id, 'starred', write, refused);
			if (!refused || !same) continue;
			if (restore) {
				entries = changeEntry(entries, id, (entry) => ({
					...entry,
					starred: write.before as boolean | undefined
				}));
			}
			const row = taken.get(id);
			if (row) entries = restoreEntry(entries, row);
		}
		if (entries !== this.files.entries) this.files.setEntries(entries);
		// The star changes wherever the row is (on screen too: the place may have changed meanwhile); a list of
		// favorites loses it, or must be asked for again. On screen, a newer star of the row on its way is kept.
		this.#editAll((list, where, live) => {
			const settles = (e: FileEntry) =>
				doneSet.has(e.id) && !(live && this.#writing(e.id, 'starred'));
			if (!on && where.collection === 'favorites') {
				return list.some(settles) ? list.filter((e) => !settles(e)) : list;
			}
			return list.some((e) => settles(e) && (e.starred ?? false) !== on)
				? list.map((e) => (settles(e) ? { ...e, starred: on } : e))
				: list;
		});
		if (on && done.length > 0) this.cache.markStale((view) => view.collection === 'favorites');
		this.#end(op);
		const refused = results.find((r) => r.status === 'rejected');
		if (refused) throw refused.reason;
	}

	/**
	 * An item came back from the trash page: shows it in the lists kept for the
	 * folder it returned to (the server may have put it at the root, or under
	 * another name) and has those lists, and the restored folder's own, asked
	 * for again at the next visit, so none shows what the trash had taken.
	 */
	restored(node: FileNode): void {
		const entry = fromNode(node);
		this.#editAll(this.#settle(entry));
		this.#count(entry.parentId, 1);
		this.invalidate({ spaceId: entry.spaceId, parentId: entry.parentId });
		if (entry.kind === 'folder')
			this.invalidate({ spaceId: entry.spaceId, parentId: entry.id });
	}

	/** True when `target` is the folder on screen. */
	isShowing(target: UploadTarget): boolean {
		return this.target !== null && sameTarget(this.target, target);
	}

	/**
	 * Creates a folder here and selects it. The row is on screen at once and
	 * is replaced by the server's when it answers. Rejects with the server's error.
	 */
	async createFolder(name: string): Promise<FileNode> {
		const target = this.target;
		if (!target) throw notFound();
		const op = this.#begin();
		const now = new Date();
		const provisional: FileEntry = {
			id: `${PROVISIONAL}${++provisionalCount}`,
			spaceId: target.spaceId,
			parentId: target.parentId,
			mime: '',
			thumbnail: 'none',
			kind: 'folder',
			name,
			bytes: 0,
			format: '',
			modifiedAt: now,
			createdAt: now,
			itemCount: 0
		};
		this.files.setEntries([...this.files.entries, provisional]);
		// Picked at once: a long list draws it and brings it on screen.
		this.files.select(provisional.id);
		let node: FileNode;
		try {
			({ node } = await this.api.createFolder({ ...target, name }));
		} catch (error) {
			if (op.place === this.#place) {
				this.files.setEntries(this.files.entries.filter((e) => e.id !== provisional.id));
			}
			this.#end(op);
			throw error;
		}
		const entry = fromNode(node);
		const same = op.place === this.#place;
		// Still picked (nothing else was meanwhile): the real row takes over the selection.
		const picked = same && this.files.selectedId === provisional.id;
		if (same) {
			rowKeys.set(entry.id, provisional.id);
			this.files.setEntries(
				this.files.entries.map((e) => (e.id === provisional.id ? entry : e))
			);
		}
		this.#editAll(this.#settle(entry));
		this.#count(entry.parentId, 1);
		if (picked) this.files.select(entry.id);
		this.#end(op);
		return node;
	}

	/** Renames at once; the name goes back if the server refuses. Rejects with the server's error. */
	async rename(id: string, name: string): Promise<void> {
		if (isProvisional(id)) return;
		const op = this.#begin();
		const shown = this.files.entries.find((entry) => entry.id === id);
		const write = shown
			? this.#startWrite(id, 'name', {
					name: shown.name,
					kind: shown.kind,
					format: shown.format
				})
			: null;
		if (shown) {
			this.files.setEntries(
				changeEntry(this.files.entries, id, (e) => renamedEntry(e, name))
			);
		}
		let node: FileNode;
		try {
			({ node } = await this.api.updateNode(id, { name }));
		} catch (error) {
			if (write && this.#endWrite(id, 'name', write, true) && op.place === this.#place) {
				const before = write.before as Pick<FileEntry, 'name' | 'kind' | 'format'>;
				this.files.setEntries(
					changeEntry(this.files.entries, id, (e) => ({ ...e, ...before }))
				);
			}
			this.#end(op);
			throw error;
		}
		if (write) this.#endWrite(id, 'name', write, false);
		this.#editAll(this.#settle(fromNode(node)));
		if (node.isDir) this.#retitle(node);
		this.#end(op);
	}

	/** A renamed folder's name in the title and the trail of the places in it, on screen and kept. */
	#retitle(node: FileNode): void {
		const renamed = <T extends Pick<View, 'folder' | 'path'>>(view: T): T =>
			within(view, node.id)
				? {
						...view,
						folder: view.folder?.id === node.id ? node : view.folder,
						path: view.path.map((item) =>
							item.id === node.id ? { ...item, name: node.name } : item
						)
					}
				: view;
		if (this.status === 'ready' && within(this, node.id)) {
			const { folder, path } = renamed({ folder: this.folder, path: this.path });
			this.folder = folder;
			this.path = path;
		}
		this.cache.rewrite(renamed);
	}

	/**
	 * Moves into a folder, or to the space root with `null`. The row leaves the
	 * list at once and comes back if the server refuses. `onConflict` is the
	 * answer to a name taken there (move.ts). Resolves with the moved node.
	 */
	async move(
		id: string,
		parentId: string | null,
		onConflict?: 'replace' | 'keep_both',
		replaceId?: string
	): Promise<FileNode | null> {
		if (isProvisional(id)) return null;
		const op = this.#begin();
		const taken = this.#takeOut(id);
		let node: FileNode;
		try {
			const request: UpdateNodeRequest & { replaceId?: string } = onConflict
				? { parentId, onConflict, ...(replaceId ? { replaceId } : {}) }
				: { parentId };
			({ node } = await this.api.updateNode(id, request));
		} catch (error) {
			if (taken && op.place === this.#place) this.#putBack(taken);
			this.#end(op);
			throw error;
		}
		const entry = fromNode(node);
		this.#editAll(this.#settle(entry));
		this.#count(entry.parentId, 1);
		if (taken) this.#count(taken.removed.entry.parentId, -1);
		// The trail of the places in a moved folder changed: they are asked for again.
		const inside = node.isDir && this.status === 'ready' && within(this, node.id);
		if (node.isDir) this.cache.markStale((view) => within(view, node.id));
		this.#end(op);
		if (inside) void this.reload();
		return node;
	}

	/**
	 * Moves to the trash: the row slides out at once and comes back if the
	 * server refuses. Resolves with the function that restores it (the
	 * toast's Undo), which puts the row back at once too, or null if there is
	 * no such entry on screen.
	 */
	async trash(id: string): Promise<(() => Promise<void>) | null> {
		if (isProvisional(id)) return null;
		const shown = this.files.entries.find((entry) => entry.id === id);
		const putBack = this.files.remove(id);
		if (!putBack || !shown) return null;
		const op = this.#begin();
		try {
			await this.api.trashNode(id);
		} catch (error) {
			if (op.place === this.#place) putBack();
			this.#end(op);
			throw error;
		}
		this.#cacheEpoch++;
		this.cache.edit((entries) =>
			entries.some((e) => e.id === id) ? entries.filter((e) => e.id !== id) : entries
		);
		// A trashed folder and the ones inside it no longer open from the cache (Back would show them alive).
		if (shown.kind === 'folder') this.cache.drop((view) => within(view, id));
		this.#count(shown.parentId, -1);
		this.#end(op);
		this.spaces.changed();
		const place = op.place;
		return async () => {
			const again = this.#begin();
			// Back on screen at once, if the place is still the one it left.
			const here = place === this.#place;
			if (here) putBack();
			let node: FileNode;
			try {
				({ node } = await this.api.restoreNode(id));
			} catch (error) {
				if (here && place === this.#place) void this.files.remove(id);
				this.#end(again);
				throw error;
			}
			// The server may have put it elsewhere (its folder is gone) or under another name.
			const entry = fromNode(node);
			this.#editAll(this.#settle(entry));
			this.#count(entry.parentId, 1);
			this.#end(again);
			this.spaces.changed();
		};
	}
}

function notFound(): ApiError {
	return new ApiError(404, 'not_found', 'No such folder');
}

export const files = new FilesStore([], getLocale);
export const explorer = new Explorer(realApi, files, realSpaces);
