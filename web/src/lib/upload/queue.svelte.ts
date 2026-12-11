import type { CreateFolderRequest } from '#lib/api/types.ts';
import type { UploadItem, UploadQueue, UploadTarget } from './contract.ts';
import type { EngineHandle, UploadEngine } from './engine.ts';
import { failureFromError, type Failure } from './failure.ts';
import { planUpload, type PlannedFolder } from './plan.ts';
import { ETA_START, stepEta, type EtaState } from './eta.ts';
import { SpeedMeter, secondsLeft } from './speed.ts';
import { isActive, isFinished, summarize, type UploadSummary, type UploadTask } from './summary.ts';

/**
 * How many files are sent at the same time. Each small file waits on fixed
 * costs (its requests, the server finishing it) more than on its bytes, so
 * more files at once hide them: measured on 1,100 small files, 5 at once
 * beat 3. A browser opens at most 6 connections to a server over HTTP/1.1:
 * the sixth stays free for the rest of the page.
 */
export const MAX_CONCURRENT = 5;

/**
 * How many uploads are ended on the server at the same time when everything
 * is cancelled at once: a thousand files left do not open a thousand requests.
 */
export const TERMINATE_CONCURRENCY = 5;

/** How many folders of a drop are created at the same time. */
export const FOLDER_CONCURRENCY = 6;

/** The speed and time left on screen change at most this often (ms). */
const DISPLAY_INTERVAL_MS = 500;

/** While files are sending, the time left is looked at again this often (ms), progress or not. */
const ETA_TICK_MS = 1000;

export interface QueueDeps {
	engine: UploadEngine;
	/** Creates a folder and returns its id. Rejects with an ApiError. */
	createFolder(request: CreateFolderRequest): Promise<{ id: string }>;
	/**
	 * The name a finished file has on the server (it may be "name (2).ext"),
	 * read from its node id. Rejects when it cannot be read: the panel then
	 * keeps the name the person sent.
	 */
	readName?(nodeId: string): Promise<string>;
	now?: () => number;
	maxConcurrent?: number;
}

/** What one `enqueue` call made: the folders to create once for all its files. */
interface Batch {
	target: UploadTarget;
	folders: PlannedFolder[];
	/** The ids of the folders created so far, by key. */
	ids: Map<string, string>;
	/** Why a folder could not be created, by key; its children share it. */
	failures: Map<string, Failure>;
	/** Folders are being created: a file whose folder failed is not failed yet. */
	preparing: boolean;
	/** The batch has files; when not, it only creates the dropped folders that hold none. */
	hasFiles: boolean;
	/** Keys of the folders asked for with no file in them, to say so when one fails. */
	bare: Set<string>;
	/** A retry came while the folders were being created: go over them once more. */
	again: boolean;
}

/** What the queue keeps of a task besides what the panel shows. */
interface Runtime {
	task: UploadTask;
	file: File;
	replaceId?: string;
	batch: Batch;
	folderKey: string;
	handle: EngineHandle | null;
	meter: SpeedMeter;
	shownAt: number;
	/**
	 * It was sending when "Cancel all" came: its last bytes may already be on
	 * the server, and a file that finishes then stays a finished file.
	 */
	cancelledWhileSending: boolean;
	/**
	 * "Cancel all" came while its creation request carried the whole file: it
	 * is left to end, and what it ends in is what the panel shows (a failure
	 * is then a cancelled file, not an error the person never asked for).
	 */
	cancelling: boolean;
}

/**
 * The upload queue: folders first, then the files, at most `maxConcurrent` at
 * once. Each task goes through queued, running, paused, done, failed or
 * cancelled. The bytes are sent by the engine; this class only decides what
 * runs, and keeps what the panel shows in `$state`.
 */
export class UploadQueueState implements UploadQueue {
	tasks = $state<UploadTask[]>([]);
	/** Seconds left for every file of the queue together, null while unknown (eta.ts). */
	timeLeft = $state<number | null>(null);

	readonly #deps: QueueDeps;
	readonly #now: () => number;
	readonly #max: number;
	// eslint-disable-next-line svelte/prefer-svelte-reactivity -- bookkeeping, no view reads it
	readonly #runtimes = new Map<string, Runtime>();
	// eslint-disable-next-line svelte/prefer-svelte-reactivity -- bookkeeping, no view reads it
	readonly #listeners = new Set<(target: UploadTarget) => void>();
	// eslint-disable-next-line svelte/prefer-svelte-reactivity -- bookkeeping, no view reads it
	readonly #folderListeners = new Set<(failure: Failure) => void>();
	#nextId = 1;
	#eta: EtaState = ETA_START;
	#etaAt = -Infinity;
	#etaTimer: ReturnType<typeof setInterval> | null = null;
	/**
	 * What the rows cleared from the list had sent. The time left counts what was
	 * sent, not what the list holds: clearing the finished rows must not start it over.
	 */
	#clearedBytes = 0;
	#clearedFiles = 0;
	/** "Cancel all" calls still ending uploads on the server. */
	#terminating = 0;

	constructor(deps: QueueDeps) {
		this.#deps = deps;
		this.#now = deps.now ?? (() => Date.now());
		this.#max = deps.maxConcurrent ?? MAX_CONCURRENT;
	}

	get summary(): UploadSummary {
		return summarize(this.tasks);
	}

	/**
	 * Files that are lost if the page closes now: the ones not sent, and the
	 * uploads of a "Cancel all" the server has not been told to end yet.
	 */
	get hasActive(): boolean {
		return this.#terminating > 0 || this.tasks.some((task) => isActive(task.status));
	}

	get hasFinished(): boolean {
		return this.tasks.some((task) => isFinished(task.status));
	}

	onChanged(listener: (target: UploadTarget) => void): () => void {
		this.#listeners.add(listener);
		return () => {
			this.#listeners.delete(listener);
		};
	}

	enqueue(items: UploadItem[], target: UploadTarget, folders: string[] = []): string[] {
		if (items.length === 0 && folders.length === 0) return [];
		const plan = planUpload(
			items.map((item) => item.relativePath),
			items.map((item) => item.file.name),
			folders
		);
		const batch: Batch = {
			target: { spaceId: target.spaceId, parentId: target.parentId },
			folders: plan.folders,
			// eslint-disable-next-line svelte/prefer-svelte-reactivity -- bookkeeping, no view reads it
			ids: new Map(),
			// eslint-disable-next-line svelte/prefer-svelte-reactivity -- bookkeeping, no view reads it
			failures: new Map(),
			preparing: false,
			hasFiles: items.length > 0,
			// eslint-disable-next-line svelte/prefer-svelte-reactivity -- bookkeeping, no view reads it
			bare: new Set(planUpload([], [], folders).folders.map((folder) => folder.key)),
			again: false
		};
		const created: UploadTask[] = plan.files.map((planned) => {
			const item = items[planned.index];
			return {
				id: `upload-${this.#nextId++}`,
				name: planned.name,
				path: item.relativePath,
				size: item.file.size,
				type: item.file.type,
				status: 'queued',
				loaded: 0,
				speed: 0,
				remaining: null,
				retrying: false,
				finalizing: false,
				failure: null
			};
		});
		const start = this.tasks.length;
		this.tasks.push(...created);
		created.forEach((_, offset) => {
			// Read back through the proxy so later changes are seen by the panel.
			const task = this.tasks[start + offset];
			this.#runtimes.set(task.id, {
				task,
				file: items[plan.files[offset].index].file,
				replaceId: items[plan.files[offset].index].replaceId,
				batch,
				folderKey: plan.files[offset].folderKey,
				handle: null,
				meter: new SpeedMeter(),
				shownAt: 0,
				cancelledWhileSending: false,
				cancelling: false
			});
		});
		if (plan.folders.length > 0) void this.#prepare(batch);
		// Files that need no folder created go at once.
		this.#pump();
		return created.map((task) => task.id);
	}

	pause(id: string): void {
		const rt = this.#runtimes.get(id);
		if (!rt || (rt.task.status !== 'running' && rt.task.status !== 'queued')) return;
		if (rt.task.status === 'running') rt.handle?.pause();
		this.#setIdle(rt.task, 'paused');
		this.#pump();
	}

	resume(id: string): void {
		const rt = this.#runtimes.get(id);
		if (!rt || rt.task.status !== 'paused') return;
		rt.task.status = 'queued';
		this.#pump();
	}

	cancel(id: string): void {
		const rt = this.#runtimes.get(id);
		if (!rt || !isActive(rt.task.status)) return;
		const handle = rt.handle;
		rt.handle = null;
		// Its last bytes may be on the server already: a file that turns out finished is sent.
		if (rt.task.status === 'running') rt.cancelledWhileSending = true;
		this.#setIdle(rt.task, 'cancelled');
		void handle?.cancel();
		this.#pump();
	}

	/**
	 * Stops everything that is left: the files waiting never start, the ones
	 * sending stop, and every upload already made on the server is ended there
	 * (tus termination), `TERMINATE_CONCURRENCY` at a time, so no half-written
	 * file stays. Files already sent and folders already made stay. Resolves
	 * once the server has been asked for all of them.
	 */
	async cancelAll(): Promise<void> {
		const handles: EngineHandle[] = [];
		// eslint-disable-next-line svelte/prefer-svelte-reactivity -- bookkeeping, no view reads it
		const touched = new Map<string, UploadTarget>();
		this.#terminating++;
		try {
			for (const task of this.tasks) {
				if (!isActive(task.status)) continue;
				const rt = this.#runtimes.get(task.id);
				if (!rt) continue;
				if (task.status === 'running') {
					rt.cancelledWhileSending = true;
					const target = this.#targetOf(rt);
					touched.set(`${target.spaceId}/${target.parentId ?? ''}`, target);
					if (rt.handle?.creating?.()) {
						// The whole file is on its way in its creation request: the server may
						// finish it without the page learning its address, so it is not cut. It
						// ends by itself and the panel shows what it ended in.
						rt.cancelling = true;
						void rt.handle.cancel({ letCreationFinish: true }).catch(() => {});
						continue;
					}
				}
				if (rt.handle) handles.push(rt.handle);
				rt.handle = null;
				this.#setIdle(task, 'cancelled');
			}
			this.#pump();
			let next = 0;
			const worker = async (): Promise<void> => {
				while (next < handles.length) {
					const handle = handles[next++];
					try {
						// Ends the upload, then looks at it: a file that finished meanwhile is
						// reported as done by the engine.
						await handle.cancel();
					} catch {
						// The server is asked for the others; an upload left there is cleaned later.
					}
				}
			};
			await Promise.all(
				Array.from({ length: Math.min(TERMINATE_CONCURRENCY, handles.length) }, worker)
			);
			// A file may have reached the server just before it stopped: look again.
			for (const target of touched.values()) this.#emit(target);
		} finally {
			this.#terminating--;
		}
	}

	retry(id: string): void {
		const rt = this.#runtimes.get(id);
		if (!rt || rt.task.status !== 'failed') return;
		const folderFailed = rt.batch.failures.has(rt.folderKey);
		rt.handle = null;
		rt.meter.reset();
		rt.task.status = 'queued';
		rt.task.failure = null;
		rt.task.loaded = 0;
		if (folderFailed) {
			if (rt.batch.preparing) rt.batch.again = true;
			else void this.#prepare(rt.batch);
		} else {
			this.#pump();
		}
	}

	/** Removes a finished row from the list. */
	clear(id: string): void {
		const rt = this.#runtimes.get(id);
		if (!rt || !isFinished(rt.task.status)) return;
		this.#forget(rt.task);
		this.#runtimes.delete(id);
		this.tasks = this.tasks.filter((task) => task.id !== id);
	}

	clearFinished(): void {
		for (const task of this.tasks) {
			if (!isFinished(task.status)) continue;
			this.#forget(task);
			this.#runtimes.delete(task.id);
		}
		this.tasks = this.tasks.filter((task) => !isFinished(task.status));
	}

	/** What a task has sent, for the time left: bytes, and 1 when it is done. */
	#sentBy(task: UploadTask): { bytes: number; files: number } {
		if (task.status === 'done') return { bytes: task.size, files: 1 };
		if (task.status === 'cancelled') return { bytes: 0, files: 0 };
		return { bytes: Math.min(task.loaded, task.size), files: 0 };
	}

	/** A row leaves the list: what it sent stays counted. */
	#forget(task: UploadTask): void {
		const sent = this.#sentBy(task);
		this.#clearedBytes += sent.bytes;
		this.#clearedFiles += sent.files;
	}

	/** Puts a task in a state where nothing is sent, and forgets its speed. */
	#setIdle(task: UploadTask, status: 'paused' | 'cancelled' | 'failed' | 'done'): void {
		task.status = status;
		task.speed = 0;
		task.remaining = null;
		task.retrying = false;
		task.finalizing = false;
	}

	onFolderFailed(listener: (failure: Failure) => void): () => void {
		this.#folderListeners.add(listener);
		return () => {
			this.#folderListeners.delete(listener);
		};
	}

	#emitFolderFailed(failure: Failure): void {
		for (const listener of this.#folderListeners) {
			try {
				listener(failure);
			} catch {
				// A listener that throws must not stop the others.
			}
		}
	}

	#emit(target: UploadTarget): void {
		for (const listener of this.#listeners) {
			try {
				listener(target);
			} catch {
				// A listener that throws must not stop the others, nor the uploads.
			}
		}
	}

	/**
	 * Creates the folders of a batch, a few at a time: the folders of one level
	 * go together, a folder's children as soon as it exists. A file goes when
	 * its own folder exists, without waiting for the rest of the tree.
	 */
	async #prepare(batch: Batch): Promise<void> {
		batch.preparing = true;
		do {
			batch.again = false;
			await this.#createFolders(batch);
		} while (batch.again);
		batch.preparing = false;
		for (const key of batch.bare) {
			const failure = batch.failures.get(key);
			if (failure) {
				this.#emitFolderFailed(failure);
				break;
			}
		}
		this.#pump();
	}

	/** One pass over the folders of a batch that do not exist yet. */
	async #createFolders(batch: Batch): Promise<void> {
		const pending = batch.folders.filter((folder) => !batch.ids.has(folder.key));
		// A failure of an earlier pass is tried again; what lies below a folder that
		// fails again gets that failure below.
		for (const folder of pending) batch.failures.delete(folder.key);
		// eslint-disable-next-line svelte/prefer-svelte-reactivity -- bookkeeping, no view reads it
		const children = new Map<string, PlannedFolder[]>();
		for (const folder of pending) {
			const siblings = children.get(folder.parentKey);
			if (siblings) siblings.push(folder);
			else children.set(folder.parentKey, [folder]);
		}
		/** The folders whose parent exists, in the order to create them. */
		const queue: PlannedFolder[] = pending.filter(
			(folder) => folder.parentKey === '' || batch.ids.has(folder.parentKey)
		);
		let next = 0;
		let inFlight = 0;
		/** Gives a folder's failure to everything below it, which is not tried. */
		const failBelow = (key: string, failure: Failure, failed: Set<string>): void => {
			for (const child of children.get(key) ?? []) {
				batch.failures.set(child.key, failure);
				failed.add(child.key);
				failBelow(child.key, failure, failed);
			}
		};

		await new Promise<void>((resolve) => {
			const create = async (folder: PlannedFolder): Promise<void> => {
				const parentId =
					folder.parentKey === ''
						? batch.target.parentId
						: (batch.ids.get(folder.parentKey) ?? null);
				try {
					const node = await this.#deps.createFolder({
						spaceId: batch.target.spaceId,
						parentId,
						name: folder.name,
						onConflict: folder.onConflict
					});
					batch.ids.set(folder.key, node.id);
					queue.push(...(children.get(folder.key) ?? []));
					this.#emit({ spaceId: batch.target.spaceId, parentId });
				} catch (error) {
					const failure = failureFromError(error);
					batch.failures.set(folder.key, failure);
					// Only the folders that failed just now: a file retried under an
					// older failure must not be failed again by this one.
					// eslint-disable-next-line svelte/prefer-svelte-reactivity -- bookkeeping, no view reads it
					const failed = new Set([folder.key]);
					failBelow(folder.key, failure, failed);
					this.#failQueuedUnder(batch, failed);
					return;
				}
				// Its files may go now. Outside the try above: a throw from the engine is
				// not a failure of the folder, which exists.
				try {
					this.#pump();
				} catch {
					// Nothing to record for the folder; the other folders go on.
				}
			};
			const fill = (): void => {
				// Nothing more to create when every file of the batch was cancelled.
				if (next < queue.length && !this.#hasLiveTask(batch)) next = queue.length;
				while (inFlight < FOLDER_CONCURRENCY && next < queue.length) {
					const folder = queue[next++];
					inFlight++;
					void create(folder).finally(() => {
						inFlight--;
						fill();
					});
				}
				if (inFlight === 0 && next >= queue.length) resolve();
			};
			fill();
		});
	}

	/** Fails, at once, the queued files of a batch under the folders that just failed. */
	#failQueuedUnder(batch: Batch, keys: ReadonlySet<string>): void {
		for (const rt of this.#runtimes.values()) {
			if (rt.batch !== batch || rt.task.status !== 'queued' || !keys.has(rt.folderKey))
				continue;
			const failure = batch.failures.get(rt.folderKey);
			if (!failure) continue;
			this.#setIdle(rt.task, 'failed');
			rt.task.failure = failure;
		}
	}

	#hasLiveTask(batch: Batch): boolean {
		if (!batch.hasFiles) return true;
		for (const rt of this.#runtimes.values()) {
			if (rt.batch === batch && isActive(rt.task.status)) return true;
		}
		return false;
	}

	/** Learns the name the server gave the file ("name (2).ext"), for the panel to show. */
	#readFinalName(task: UploadTask, nodeId: string | null): void {
		const read = this.#deps.readName;
		if (!read || !nodeId) return;
		void read(nodeId).then(
			(name) => {
				task.finalName = name;
			},
			() => {}
		);
	}

	/**
	 * Looks at the whole queue for the time left: on progress at most every
	 * DISPLAY_INTERVAL_MS, and whenever a file ends or the queue changes.
	 */
	#tickEta(force: boolean): void {
		const now = this.#now();
		if (!force && now - this.#etaAt < DISPLAY_INTERVAL_MS) return;
		this.#etaAt = now;
		let bytesDone = this.#clearedBytes;
		let filesDone = this.#clearedFiles;
		let bytesLeft = 0;
		let filesLeft = 0;
		let moving = false;
		for (const task of this.tasks) {
			const loaded = task.status === 'done' ? task.size : Math.min(task.loaded, task.size);
			const sent = this.#sentBy(task);
			bytesDone += sent.bytes;
			filesDone += sent.files;
			// A paused file waits for the person, not for the line: it is left out.
			if (task.status === 'queued' || task.status === 'running') {
				filesLeft++;
				bytesLeft += task.size - loaded;
			}
			if (task.status === 'running') moving = true;
		}
		this.#eta = stepEta(this.#eta, { now, bytesDone, filesDone, bytesLeft, filesLeft, moving });
		const shown = this.#eta.shown === null ? null : Math.ceil(this.#eta.shown);
		if (shown !== this.timeLeft) this.timeLeft = shown;
	}

	/** Starts queued files while there is a free slot. */
	#pump(): void {
		this.#fill();
		this.#tickEta(true);
		this.#syncEtaTimer();
	}

	/**
	 * While a file is sending, the time left is looked at every second, so a
	 * network that stopped is noticed without waiting for progress that will
	 * not come (eta.ts hides the time after a while with none).
	 */
	#syncEtaTimer(): void {
		const sending = this.tasks.some((task) => task.status === 'running');
		if (sending && this.#etaTimer === null) {
			this.#etaTimer = setInterval(() => {
				this.#tickEta(true);
				this.#syncEtaTimer();
			}, ETA_TICK_MS);
		} else if (!sending && this.#etaTimer !== null) {
			clearInterval(this.#etaTimer);
			this.#etaTimer = null;
		}
	}

	#fill(): void {
		let running = 0;
		for (const task of this.tasks) if (task.status === 'running') running++;
		for (const task of this.tasks) {
			if (running >= this.#max) return;
			if (task.status !== 'queued') continue;
			const rt = this.#runtimes.get(task.id);
			if (!rt) continue;
			const { batch, folderKey } = rt;
			if (folderKey !== '' && !batch.ids.has(folderKey)) {
				// Its folder does not exist: it waits, or fails if it never will (a file
				// resumed after its folder failed).
				const failure = batch.failures.get(folderKey);
				if (failure && !batch.preparing) {
					this.#setIdle(task, 'failed');
					task.failure = failure;
				}
				continue;
			}
			this.#start(rt);
			running++;
		}
	}

	/** The folder a task sends into, as the explorer knows it. */
	#targetOf(rt: Runtime): UploadTarget {
		const parentId =
			rt.folderKey === ''
				? rt.batch.target.parentId
				: (rt.batch.ids.get(rt.folderKey) ?? null);
		return { spaceId: rt.batch.target.spaceId, parentId };
	}

	#start(rt: Runtime): void {
		const { task } = rt;
		task.status = 'running';
		task.speed = 0;
		task.remaining = null;
		task.retrying = false;
		task.finalizing = false;
		rt.meter.reset();
		rt.shownAt = 0;
		const parentId =
			rt.folderKey === ''
				? rt.batch.target.parentId
				: (rt.batch.ids.get(rt.folderKey) ?? null);
		const target = { spaceId: rt.batch.target.spaceId, parentId };
		rt.handle ??= this.#deps.engine.create(
			{
				file: rt.file,
				filename: task.name,
				spaceId: target.spaceId,
				parentId,
				replaceId: rt.replaceId
			},
			{
				onProgress: (loaded, total) => {
					if (task.status !== 'running') return;
					const now = this.#now();
					task.loaded = loaded;
					task.retrying = false;
					task.finalizing = false;
					rt.meter.add(now, loaded);
					if (now - rt.shownAt >= DISPLAY_INTERVAL_MS) {
						rt.shownAt = now;
						task.speed = rt.meter.speed;
						task.remaining = secondsLeft(total, loaded, task.speed);
					}
					this.#tickEta(false);
				},
				onDone: (nodeId) => {
					// "Cancel all" came while its last bytes were on their way: the file is
					// on the server, so it is a sent file, not a cancelled one.
					const late = task.status === 'cancelled' && rt.cancelledWhileSending;
					if (task.status !== 'running' && task.status !== 'paused' && !late) return;
					task.loaded = task.size;
					this.#setIdle(task, 'done');
					rt.handle = null;
					rt.cancelledWhileSending = false;
					this.#readFinalName(task, nodeId);
					this.#emit(target);
					this.#pump();
				},
				onError: (failure) => {
					if (task.status !== 'running') return;
					if (rt.cancelling) {
						// "Cancel all" let it go on and it did not make it: cancelled, as asked.
						this.#setIdle(task, 'cancelled');
						rt.handle = null;
					} else {
						this.#setIdle(task, 'failed');
						task.failure = failure;
					}
					this.#pump();
				},
				onFinalizing: () => {
					if (task.status !== 'running') return;
					task.finalizing = true;
					task.retrying = false;
					task.speed = 0;
					task.remaining = null;
					rt.meter.reset();
				},
				onRetrying: () => {
					if (task.status !== 'running') return;
					task.retrying = true;
					task.speed = 0;
					task.remaining = null;
					rt.meter.reset();
				}
			}
		);
		rt.handle.start();
	}
}
