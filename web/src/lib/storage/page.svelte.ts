import { api as realApi } from '#lib/api/index.ts';
import type {
	Api,
	DuplicateGroup,
	HistoryUsage,
	StorageAge,
	StorageFolderResponse,
	StorageReport
} from '#lib/api/types.ts';
import { loadFailure, type LoadFailure } from '#lib/files/errors.ts';
import { spaces as realSpaces, type SpacesStore } from '#lib/files/spaces.svelte.ts';
import { canPick, groupKey, keepOnly, prunePicks, safePicks } from './page-model.ts';

type Status = 'loading' | 'ready' | 'error';

/** What a trash action did: the ids that went, the first refusal, and how to put them back. */
export interface TrashOutcome {
	trashed: string[];
	error: unknown;
	undo: () => Promise<void>;
}

/**
 * The Storage page: the report of one space, the folder being looked into,
 * the duplicates and the copies ticked for the trash. Answers can arrive out
 * of order (a space chosen twice in a row, a trash while a reload runs): each
 * kind of request keeps a counter, and only the newest is shown.
 */
export class StoragePageStore {
	status = $state<Status>('loading');
	failure = $state<LoadFailure>('other');
	report = $state.raw<StorageReport | null>(null);
	/** A look again is running while the old numbers stay on screen. */
	refreshing = $state(false);
	olderThan = $state<StorageAge>('1y');

	/** The folder being looked into, null at the root of the space. */
	folder = $state.raw<StorageFolderResponse | null>(null);
	folderStatus = $state<'idle' | 'loading' | 'error'>('idle');

	duplicatesStatus = $state<Status>('loading');
	groups = $state.raw<DuplicateGroup[]>([]);
	wastedBytes = $state(0);
	hashing = $state(0);
	nextCursor = $state<string | null>(null);
	loadingMoreGroups = $state(false);
	/** The ticked copies by group (`groupKey`). */
	picks = $state.raw<Record<string, string[]>>({});
	/** The room the old versions take, once asked (History component added); null before, or when it cannot be told. */
	historyUsage = $state.raw<HistoryUsage | null>(null);

	readonly #api: Api;
	readonly #spaces: SpacesStore;
	/** The space asked for; undefined is the personal one. */
	#space: number | undefined;
	#reportSeq = 0;
	#folderSeq = 0;
	#dupSeq = 0;
	#historySeq = 0;
	/** The History component is added: the room of the old versions is asked with the rest. */
	#historyOn = false;

	constructor(api: Api, spaces: SpacesStore) {
		this.#api = api;
		this.#spaces = spaces;
	}

	/** Starts on a space (undefined: the personal one): every section is read again from the top. */
	open(space?: number): void {
		this.#space = space;
		this.olderThan = '1y';
		this.folder = null;
		this.folderStatus = 'idle';
		this.picks = {};
		this.groups = [];
		this.nextCursor = null;
		this.status = 'loading';
		this.duplicatesStatus = 'loading';
		void this.#loadReport(true);
		void this.#loadDuplicates();
	}

	/** Reads everything again, the old numbers staying on screen until the new ones are there. */
	async refresh(): Promise<void> {
		await Promise.all([
			this.#loadReport(false),
			this.folder ? this.#loadFolder(this.folder.folder.id, false) : Promise.resolve(),
			this.#loadDuplicates(),
			this.#loadHistoryUsage()
		]);
	}

	/**
	 * Says whether the History component is added: only then is the room of
	 * the old versions asked (and shown). Turned off, what was read is dropped.
	 */
	async showHistory(on: boolean): Promise<void> {
		this.#historyOn = on;
		await this.#loadHistoryUsage();
	}

	async setOlderThan(age: StorageAge): Promise<void> {
		if (age === this.olderThan) return;
		this.olderThan = age;
		await this.#loadReport(false);
	}

	/** Goes down into a folder (or back up to one of the breadcrumb: null is the root). */
	async goTo(id: string | null): Promise<void> {
		if (id === null) {
			this.#folderSeq += 1;
			this.folder = null;
			this.folderStatus = 'idle';
			return;
		}
		await this.#loadFolder(id, true);
	}

	async moreGroups(): Promise<void> {
		const cursor = this.nextCursor;
		if (cursor === null || this.loadingMoreGroups) return;
		const seq = this.#dupSeq;
		this.loadingMoreGroups = true;
		try {
			const page = await this.#api.storageDuplicates({ space: this.#space, cursor });
			if (seq !== this.#dupSeq) return;
			const known = this.groups.map(groupKey);
			this.groups = [
				...this.groups,
				...page.groups.filter((g) => !known.includes(groupKey(g)))
			];
			this.nextCursor = page.nextCursor;
			this.wastedBytes = page.wastedBytes;
			this.hashing = page.hashing;
		} catch {
			// The button stays: a second click asks again.
		} finally {
			if (seq === this.#dupSeq) this.loadingMoreGroups = false;
		}
	}

	pickedIn(group: DuplicateGroup): string[] {
		return this.picks[groupKey(group)] ?? [];
	}

	/** Ticks or unticks a copy. The last copy that is not ticked cannot be. */
	togglePick(group: DuplicateGroup, id: string): void {
		const picked = this.pickedIn(group);
		if (!canPick(group, picked, id)) return;
		const next = picked.includes(id) ? picked.filter((p) => p !== id) : [...picked, id];
		this.#setPicks(group, next);
	}

	/** "Keep this one": ticks every other copy of the group. */
	keep(group: DuplicateGroup, id: string): void {
		this.#setPicks(group, keepOnly(group, id));
	}

	#setPicks(group: DuplicateGroup, ids: string[]): void {
		const key = groupKey(group);
		const next = { ...this.picks };
		if (ids.length === 0) delete next[key];
		else next[key] = ids;
		this.picks = next;
	}

	/** Moves the ticked copies of a group to the trash (never all of them). */
	trashPicked(group: DuplicateGroup): Promise<TrashOutcome> {
		return this.trash(safePicks(group, this.pickedIn(group)));
	}

	/**
	 * Moves files to the trash, one by one, then reads the page again so the
	 * numbers follow. A refusal stops nothing: the others still go, and the
	 * first refusal is in `error`.
	 */
	async trash(ids: readonly string[]): Promise<TrashOutcome> {
		const trashed: string[] = [];
		let error: unknown = null;
		for (const id of ids) {
			try {
				await this.#api.trashNode(id);
				trashed.push(id);
			} catch (caught) {
				error ??= caught;
			}
		}
		if (trashed.length > 0) {
			this.#spaces.changed();
			await this.refresh();
		}
		const undo = async () => {
			await Promise.all(trashed.map((id) => this.#api.restoreNode(id)));
			this.#spaces.changed();
			await this.refresh();
		};
		return { trashed, error, undo };
	}

	async #loadReport(first: boolean): Promise<void> {
		const seq = ++this.#reportSeq;
		if (!first) this.refreshing = true;
		try {
			const report = await this.#api.storageReport({
				space: this.#space,
				olderThan: this.olderThan
			});
			if (seq !== this.#reportSeq) return;
			this.report = report;
			this.status = 'ready';
		} catch (error) {
			if (seq !== this.#reportSeq) return;
			// A look again that fails keeps the numbers that are there; only a first read is an error.
			if (first || this.report === null) {
				this.failure = loadFailure(error);
				this.status = 'error';
			}
		} finally {
			if (seq === this.#reportSeq) this.refreshing = false;
		}
	}

	async #loadFolder(id: string, entering: boolean): Promise<void> {
		const seq = ++this.#folderSeq;
		if (entering) this.folderStatus = 'loading';
		try {
			const response = await this.#api.storageFolder(id);
			if (seq !== this.#folderSeq) return;
			this.folder = response;
			this.folderStatus = 'idle';
		} catch (error) {
			if (seq !== this.#folderSeq) return;
			if (loadFailure(error) === 'not_found' && !entering) {
				// The folder went away under us (trashed from elsewhere): back to the root.
				this.folder = null;
				this.folderStatus = 'idle';
			} else {
				this.folderStatus = 'error';
			}
		}
	}

	async #loadHistoryUsage(): Promise<void> {
		const seq = ++this.#historySeq;
		if (!this.#historyOn) {
			this.historyUsage = null;
			return;
		}
		try {
			const usage = await this.#api.historyUsage();
			if (seq === this.#historySeq) this.historyUsage = usage;
		} catch {
			// The line is an extra: when it cannot be told (the component was removed, a busy server), the page shows none.
			if (seq === this.#historySeq) this.historyUsage = null;
		}
	}

	async #loadDuplicates(): Promise<void> {
		const seq = ++this.#dupSeq;
		this.loadingMoreGroups = false;
		try {
			const page = await this.#api.storageDuplicates({ space: this.#space });
			if (seq !== this.#dupSeq) return;
			this.groups = page.groups;
			this.wastedBytes = page.wastedBytes;
			this.hashing = page.hashing;
			this.nextCursor = page.nextCursor;
			this.picks = prunePicks(page.groups, this.picks);
			this.duplicatesStatus = 'ready';
		} catch {
			if (seq !== this.#dupSeq) return;
			if (this.duplicatesStatus !== 'ready') this.duplicatesStatus = 'error';
		}
	}
}

export const storagePage = new StoragePageStore(realApi, realSpaces);
