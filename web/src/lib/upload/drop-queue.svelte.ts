import type { EngineHandle, UploadEngine } from './engine.ts';
import type { Failure } from './failure.ts';

/*
 * The uploads of a visitor of a drop link (v0.5, #246): their own files only,
 * sent into the link's folder by the same engine as the app's upload queue
 * (tus, resumed after a cut), at the link's endpoint. The visitor sees
 * nothing of the folder: this queue knows only what they chose.
 */

/** Files sent at once by one visitor. */
export const DROP_CONCURRENT = 3;

/** Why a file is not sent, in terms of what the visitor can do about it. */
export type DropReason =
	/** Bigger than the link allows. */
	| 'too_large'
	/** The folder's owner has no room left. */
	| 'quota'
	/** The link stopped working on the way (disabled, expired, full): nothing more can be sent. */
	| 'gone'
	/** The link takes no more files than it has left. */
	| 'limit'
	/** The server forgot the unfinished file: it starts again from the beginning. */
	| 'expired'
	/** Too many sends in a short time. */
	| 'busy'
	/** The connection failed and did not come back in time. */
	| 'network'
	| 'other';

/** The visitor's reading of a failure of the engine. */
export function dropReasonOf(failure: Failure): DropReason {
	if (failure.status === 429) return 'busy';
	switch (failure.kind) {
		case 'too_large':
			return 'too_large';
		case 'quota':
		case 'disk_full': // the server tells a visitor the quota; told the same if it ever says the disk
			return 'quota';
		case 'folder_gone':
		case 'forbidden':
		case 'session':
		case 'unsupported':
		case 'link_gone':
			return 'gone';
		case 'expired':
			return 'expired';
		case 'network':
			return 'network';
		default:
			return 'other';
	}
}

/** Whether "Try again" can work: not for a file the link refuses or a link that stopped. */
export function canRetryDrop(reason: DropReason | null): boolean {
	return reason !== 'too_large' && reason !== 'gone' && reason !== 'limit';
}

/** How long "Try again" stays off after a 429, in ms: the server's `Retry-After`, kept within bounds. */
export const COOL_DEFAULT_MS = 30_000;
export const COOL_MIN_MS = 1000;
export const COOL_MAX_MS = 10 * 60 * 1000;

export function coolDownMs(retryAfter: string | undefined): number {
	if (retryAfter === undefined || !/^\d+$/.test(retryAfter.trim())) return COOL_DEFAULT_MS;
	return Math.min(COOL_MAX_MS, Math.max(COOL_MIN_MS, Number(retryAfter) * 1000));
}

export type DropStatus = 'queued' | 'running' | 'done' | 'failed';

/** One file the visitor chose, as the page shows it. */
export interface DropItem {
	id: number;
	name: string;
	size: number;
	/** What the visitor typed in "Your name" when they chose the file. */
	uploaderName: string;
	status: DropStatus;
	loaded: number;
	/** The connection dropped and the upload tries again by itself. */
	retrying: boolean;
	/** Every byte is sent and the server is finishing the file. */
	finalizing: boolean;
	reason: DropReason | null;
	/** Too many sends: "Try again" waits until the time the server asked for has passed. */
	cooling: boolean;
}

export interface DropQueueDeps {
	engine: UploadEngine;
	/** The link's tus endpoint (`api.publicUploadEndpoint(token)`). */
	endpoint: string;
	/** The most bytes in one file; null without a limit. */
	maxFileBytes: number | null;
	/** The files the link may still receive when the page opened; null without a limit. */
	filesLeft: number | null;
	maxConcurrent?: number;
}

export class DropQueueState {
	items = $state<DropItem[]>([]);
	// Kept apart from the rows: closing a failed row must not bring the drop zone back.
	#gone = $state(false);
	#deps: DropQueueDeps;
	#max: number;
	#next = 1;
	// eslint-disable-next-line svelte/prefer-svelte-reactivity -- bookkeeping, no view reads it
	#handles = new Map<number, EngineHandle>();
	// eslint-disable-next-line svelte/prefer-svelte-reactivity -- bookkeeping, no view reads it
	#files = new Map<number, File>();
	// eslint-disable-next-line svelte/prefer-svelte-reactivity -- bookkeeping, no view reads it
	#cooldowns = new Map<number, ReturnType<typeof setTimeout>>();

	constructor(deps: DropQueueDeps) {
		this.#deps = deps;
		this.#max = deps.maxConcurrent ?? DROP_CONCURRENT;
	}

	/** Files the link can still take, counting those on their way; null without a limit. */
	get left(): number | null {
		if (this.#deps.filesLeft === null) return null;
		const taken = this.items.filter((item) => item.status !== 'failed').length;
		return Math.max(0, this.#deps.filesLeft - taken);
	}

	/** The link stopped working: nothing more can be sent through it, until the page is reloaded. */
	get gone(): boolean {
		return this.#gone;
	}

	/** Some file is waiting or on its way: closing the page would lose it. */
	get active(): boolean {
		return this.items.some((item) => item.status === 'queued' || item.status === 'running');
	}

	add(files: readonly File[], uploaderName: string): void {
		for (const file of files) {
			const { maxFileBytes } = this.#deps;
			let reason: DropReason | null = null;
			if (this.gone) reason = 'gone';
			else if (maxFileBytes !== null && file.size > maxFileBytes) reason = 'too_large';
			else if (this.left !== null && this.left <= 0) reason = 'limit';
			this.items.push({
				id: this.#next++,
				name: file.name,
				size: file.size,
				uploaderName,
				status: reason ? 'failed' : 'queued',
				loaded: 0,
				retrying: false,
				finalizing: false,
				reason,
				cooling: false
			});
			if (!reason) this.#files.set(this.items[this.items.length - 1].id, file);
		}
		this.#pump();
	}

	retry(id: number): void {
		const item = this.#find(id);
		if (!item || item.status !== 'failed' || !canRetryDrop(item.reason)) return;
		if (this.gone || item.cooling) return;
		if (this.left !== null && this.left <= 0) {
			item.reason = 'limit';
			return;
		}
		if (!this.#files.has(id)) return;
		item.status = 'queued';
		item.reason = null;
		item.loaded = 0;
		item.retrying = false;
		item.finalizing = false;
		this.#pump();
	}

	/** Cancels a file that is waiting or on its way, or clears a failed one from the list. */
	remove(id: number): void {
		const item = this.#find(id);
		if (!item || item.status === 'done') return;
		const handle = this.#handles.get(id);
		this.#handles.delete(id);
		this.#files.delete(id);
		this.#stopCooling(id);
		if (handle) void handle.cancel().catch(() => {});
		this.items = this.items.filter((other) => other.id !== id);
		this.#pump();
	}

	/** Clears what is over (done or failed) from the list. */
	clearFinished(): void {
		for (const item of this.items) {
			if (item.status === 'done' || item.status === 'failed') {
				this.#files.delete(item.id);
				this.#stopCooling(item.id);
			}
		}
		this.items = this.items.filter(
			(item) => item.status === 'queued' || item.status === 'running'
		);
	}

	/** Holds "Try again" back for the time the server asked. */
	#cool(id: number, retryAfter: string | undefined): void {
		const item = this.#find(id);
		if (!item) return;
		this.#stopCooling(id);
		item.cooling = true;
		this.#cooldowns.set(
			id,
			setTimeout(() => {
				this.#cooldowns.delete(id);
				const row = this.#find(id);
				if (row) row.cooling = false;
			}, coolDownMs(retryAfter))
		);
	}

	#stopCooling(id: number): void {
		const timer = this.#cooldowns.get(id);
		if (timer !== undefined) clearTimeout(timer);
		this.#cooldowns.delete(id);
	}

	#find(id: number): DropItem | undefined {
		return this.items.find((item) => item.id === id);
	}

	#pump(): void {
		let running = this.items.filter((item) => item.status === 'running').length;
		for (const item of this.items) {
			if (running >= this.#max) return;
			if (item.status !== 'queued') continue;
			running++;
			this.#begin(item.id);
		}
	}

	#begin(id: number): void {
		const item = this.#find(id);
		const file = this.#files.get(id);
		if (!item || !file) return;
		item.status = 'running';
		const handle = this.#deps.engine.create(
			{
				file,
				filename: item.name,
				spaceId: 0,
				parentId: null,
				drop: { endpoint: this.#deps.endpoint, uploaderName: item.uploaderName }
			},
			{
				onProgress: (loaded) => {
					const row = this.#find(id);
					if (!row || row.status !== 'running') return;
					row.loaded = loaded;
					row.retrying = false;
				},
				onRetrying: () => {
					const row = this.#find(id);
					if (row && row.status === 'running') row.retrying = true;
				},
				onFinalizing: () => {
					const row = this.#find(id);
					if (row && row.status === 'running') row.finalizing = true;
				},
				onDone: () => {
					const row = this.#find(id);
					if (!row || row.status !== 'running') return;
					row.status = 'done';
					row.loaded = row.size;
					row.retrying = false;
					row.finalizing = false;
					this.#end(id);
				},
				onError: (failure) => {
					const row = this.#find(id);
					if (!row || row.status !== 'running') return;
					row.status = 'failed';
					row.reason = dropReasonOf(failure);
					if (row.reason === 'busy') this.#cool(id, failure.retryAfter);
					row.retrying = false;
					row.finalizing = false;
					// The files waiting are stopped before the next slot is filled.
					if (row.reason === 'gone') {
						this.#gone = true;
						this.#stopAll();
					}
					this.#end(id);
				}
			}
		);
		this.#handles.set(id, handle);
		handle.start();
	}

	/** The link stopped: what waits will not be sent, and what is on its way ends in the same words. */
	#stopAll(): void {
		for (const item of this.items) {
			if (item.status !== 'queued') continue;
			item.status = 'failed';
			item.reason = 'gone';
		}
	}

	#end(id: number): void {
		this.#handles.delete(id);
		this.#pump();
	}
}
