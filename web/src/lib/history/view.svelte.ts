import { failureOf, type Api, type HistoryChildren } from './contract.ts';
import { timeMachine } from './mode.svelte.ts';
import { instantOf, stopAtOrBefore, stopsOf, type Change } from './timeline.ts';

/** The activity of a folder is asked page by page up to this many pages (10,000 changes each). */
const MAX_PAGES = 5;
/** The pasts already rebuilt are kept per instant, up to this many. */
const CACHE_MAX = 30;

export type PastStatus = 'loading' | 'ready' | 'error';

/*
 * The time machine on one folder of one space: the instants where its listing
 * changed, the position of the cursor among them and the folder as it was at
 * that position. A position is an index into `stops`; `stops.length` is the
 * present. Moving the cursor asks the server once per instant (each instant
 * is a different state, nothing in between is worth asking).
 */
export class PastView {
	status = $state<PastStatus>('loading');
	/** The instants were loaded once: the bar stays on screen while another folder's are asked. */
	loaded = $state(false);
	/** Why it failed: a mounted space, or anything else. */
	failure = $state<'unavailable' | 'other'>('other');
	floor = $state(0);
	nowS = $state(0);
	changes = $state.raw<Change[]>([]);
	position = $state(0);
	/** The folder as it was at the cursor; null at the present. */
	children = $state.raw<HistoryChildren | null>(null);
	/** A request for a past is on its way. */
	loading = $state(false);
	/** The last failure of a request for a past, to be told; null when none. */
	error = $state<unknown>(null);
	/** The folder looked at: null is the space root. */
	folderId = $state<string | null>(null);

	readonly stops = $derived(stopsOf(this.floor, this.changes, this.nowS));
	/** The instant of the cursor; null at the present. */
	readonly at = $derived(instantOf(this.stops, this.position));

	readonly #api: Pick<Api, 'historyChildren' | 'historyActivity'>;
	readonly spaceId: number;
	// eslint-disable-next-line svelte/prefer-svelte-reactivity -- bookkeeping: no view reads it
	#cache = new Map<string, HistoryChildren>();
	#token = 0;
	#now: () => number;

	constructor(
		api: Pick<Api, 'historyChildren' | 'historyActivity'>,
		spaceId: number,
		now: () => number = () => Math.floor(Date.now() / 1000)
	) {
		this.#api = api;
		this.spaceId = spaceId;
		this.#now = now;
		this.nowS = now();
	}

	/** Loads the instants of `folderId` (null: the space root). The cursor goes to the present, or stays at `keepAt` when given. */
	async open(folderId: string | null, keepAt: number | null = null): Promise<void> {
		const token = ++this.#token;
		this.folderId = folderId;
		this.status = 'loading';
		this.error = null;
		this.#cache.clear();
		try {
			const nowS = this.#now();
			let floor = 0;
			const changes: Change[] = [];
			let from: number | undefined;
			for (let page = 0; page < MAX_PAGES; page++) {
				const answer = await this.#api.historyActivity(this.spaceId, {
					...(folderId === null ? {} : { folder: folderId }),
					...(from === undefined ? {} : { from })
				});
				if (token !== this.#token) return;
				floor = answer.floor;
				changes.push(...answer.changes);
				if (!answer.more || answer.changes.length === 0) break;
				from = answer.changes[answer.changes.length - 1].at + 1;
			}
			this.nowS = nowS;
			this.floor = floor;
			this.changes = changes;
			this.status = 'ready';
			this.loaded = true;
			if (keepAt === null) {
				this.position = this.stops.length;
				this.children = null;
				timeMachine.at = null;
			} else {
				await this.go(stopAtOrBefore(this.stops, keepAt));
			}
		} catch (error) {
			if (token !== this.#token) return;
			this.status = 'error';
			this.failure = failureOf(error).kind === 'unavailable' ? 'unavailable' : 'other';
			this.error = error;
		}
	}

	/** Moves the cursor to a position (clamped); the folder at that instant is asked unless it is the present. */
	async go(position: number): Promise<void> {
		const next = Math.min(this.stops.length, Math.max(0, Math.round(position)));
		if (next === this.position && (next === this.stops.length || this.children !== null))
			return;
		this.position = next;
		const at = this.at;
		const token = ++this.#token;
		this.error = null;
		if (at === null) {
			this.children = null;
			this.loading = false;
			timeMachine.at = null;
			return;
		}
		// The list shows the past from the first frame of the move: the folder follows.
		timeMachine.at = at;
		const key = `${this.folderId ?? ''}@${at}`;
		const cached = this.#cache.get(key);
		if (cached) {
			this.children = cached;
			this.loading = false;
			return;
		}
		this.loading = true;
		try {
			const answer = await this.#api.historyChildren(this.spaceId, this.folderId, at);
			if (token !== this.#token) return;
			if (this.#cache.size >= CACHE_MAX) this.#cache.delete(this.#cache.keys().next().value!);
			this.#cache.set(key, answer);
			this.children = answer;
		} catch (error) {
			if (token !== this.#token) return;
			this.error = error;
			// The floor moved on (old versions went): ask the instants again.
			if (failureOf(error).kind === 'before_floor') void this.open(this.folderId, null);
		} finally {
			if (token === this.#token) this.loading = false;
		}
	}

	/** Goes into a folder as it was at the cursor, keeping the date. */
	async enter(folderId: string | null): Promise<void> {
		await this.open(folderId, this.at);
	}

	/** Back to the present: the cursor at its right end. */
	present(): Promise<void> {
		return this.go(this.stops.length);
	}

	/** Asks the instants again (after a restore) and returns the newest one, null when there is none. */
	async refreshChanges(): Promise<number | null> {
		const before = this.at;
		const keep = before;
		await this.open(this.folderId, keep);
		return this.changes.length > 0 ? this.changes[this.changes.length - 1].at : null;
	}

	/** Stops the requests on their way: the view is closing. */
	dispose(): void {
		this.#token++;
	}
}
