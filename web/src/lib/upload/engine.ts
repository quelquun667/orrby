import type { Failure } from './failure.ts';

/*
 * What the queue needs from the thing that really sends bytes: tus-js-client
 * in the app (tus-engine.ts), a simulation under `dev:mock` (mock-engine.ts),
 * a fake in the tests.
 */

/** One file to send, with the folder it goes into already resolved. */
export interface EngineJob {
	file: File;
	/** The name the file gets on the server. */
	filename: string;
	spaceId: number;
	parentId: string | null;
	/** The file this one replaces in place (`UploadItem.replaceId`). */
	replaceId?: string;
	/**
	 * Set for a file sent through a drop link (v0.5, #246): the link's own tus
	 * endpoint, and the name the visitor gave (empty when none). The destination
	 * is the link's folder, so `spaceId` and `parentId` are not sent.
	 */
	drop?: { endpoint: string; uploaderName: string };
}

export interface EngineEvents {
	onProgress(loaded: number, total: number): void;
	/** The file is on the server; `nodeId` is the id of the new file when the server says it. */
	onDone(nodeId: string | null): void;
	onError(failure: Failure): void;
	/** The network failed and the engine tries again by itself. */
	onRetrying(): void;
	/**
	 * Every byte is on the server, which is finishing the file (sending it to
	 * S3 can take minutes): the engine waits and says so, instead of failing.
	 */
	onFinalizing?(): void;
}

export interface EngineHandle {
	/** Starts, or continues after `pause`. */
	start(): void;
	/** Stops sending but keeps what the server already has, so `start` continues. */
	pause(): void;
	/**
	 * Stops for good and asks the server to forget the upload. An upload that
	 * turns out to be finished on the server (its last bytes had arrived
	 * before the stop) is reported through `onDone`, not forgotten.
	 *
	 * With `letCreationFinish`, a creation request that carries the whole
	 * file and is on its way is not cut: it ends by itself, through `onDone`
	 * or `onError`, and is not tried again after a failure.
	 */
	cancel(options?: { letCreationFinish?: boolean }): Promise<void>;
	/**
	 * True while the creation request that carries the whole file is on its
	 * way: the server may finish the file without the page ever learning its
	 * address, so there is nothing to ask afterwards.
	 */
	creating?(): boolean;
}

export interface UploadEngine {
	create(job: EngineJob, events: EngineEvents): EngineHandle;
}
