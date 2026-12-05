import * as tus from 'tus-js-client';
import { SETUP_CODE_HEADER } from '#lib/api/client.ts';
import { codeFromBody, RETRY_DELAYS_MS, shouldRetry } from '#lib/upload/failure.ts';
import type { RestoreJob, RestoreSource, RestoreState, RestoreUpload } from './types.ts';

/*
 * The restore at setup without Svelte: the tus upload of an archive, the
 * wait for the server to answer again once it restarted, and the small rules
 * of the screens. Nothing here knows the words of the screens.
 */

/** The size of each PATCH of the archive's upload. */
export const RESTORE_CHUNK = 50 * 1024 * 1024;

/** What the screen shows of an upload that went wrong. */
export interface UploadFailure {
	status: number;
	/** The server's error code, when its body had one (`backup_no_space`, `setup_code_invalid`...). */
	code: string | undefined;
}

export interface RestoreUploadEvents {
	onProgress(received: number, total: number): void;
	/** The archive is on the server; `id` is the upload's id for the source of the summary. */
	onDone(id: string): void;
	onError(failure: UploadFailure): void;
}

export interface RestoreUploadHandle {
	/** Continues an interrupted upload of the same file, or starts it. */
	start(): void;
	/** Stops for good and asks the server to forget it. */
	cancel(): Promise<void>;
	/**
	 * Stops sending, and keeps the upload and its address: the screen is left
	 * (a code lost to a restart, Back), and the same file chosen later continues.
	 */
	stop(): Promise<void>;
}

/** The id of an upload: the last segment of the address the server gave. */
export function uploadIdOf(url: string | null | undefined): string {
	const path = (url ?? '').split(/[?#]/)[0].replace(/\/+$/, '');
	return decodeURIComponent(path.slice(path.lastIndexOf('/') + 1));
}

/** The upload of this tab, kept so a file chosen again continues it (after a restart of Orrby, a reload). */
export interface KeptUpload {
	/** The address the server gave the upload. */
	url: string;
	/** What tells the same file again: its name, size and date. */
	name: string;
	size: number;
	lastModified: number;
}

/** Where the address of the upload is kept: the tab's sessionStorage, or memory when there is none. */
export interface KeptUploadStore {
	get(): KeptUpload | null;
	set(kept: KeptUpload): void;
	clear(): void;
}

const KEPT_KEY = 'orrby.restore.upload';

/** The store of the tab: sessionStorage (a reload keeps it), with memory under it. */
export function sessionUploadStore(): KeptUploadStore {
	let memory: KeptUpload | null = null;
	const storage = (): Storage | null => {
		try {
			return typeof sessionStorage === 'undefined' ? null : sessionStorage;
		} catch {
			return null;
		}
	};
	return {
		get() {
			try {
				const raw = storage()?.getItem(KEPT_KEY);
				if (raw) {
					const kept = JSON.parse(raw) as KeptUpload;
					if (typeof kept.url === 'string' && typeof kept.size === 'number') return kept;
				}
			} catch {
				// A broken or refused storage: memory still holds it.
			}
			return memory;
		},
		set(kept) {
			memory = kept;
			try {
				storage()?.setItem(KEPT_KEY, JSON.stringify(kept));
			} catch {
				// Memory only.
			}
		},
		clear() {
			memory = null;
			try {
				storage()?.removeItem(KEPT_KEY);
			} catch {
				// Memory only.
			}
		}
	};
}

/** The one store of the page: the wizard's screens come and go (a lost code), the upload stays. */
export const keptUploads: KeptUploadStore = sessionUploadStore();

type FileId = Pick<File, 'name' | 'size' | 'lastModified'>;

/** The uploads the server reports, whichever form its answer has (`uploads`, or the older `upload`). */
export function serverUploads(
	state: Pick<RestoreState, 'uploads' | 'upload'> | null
): RestoreUpload[] {
	if (!state) return [];
	if (Array.isArray(state.uploads)) return state.uploads;
	return state.upload ? [state.upload] : [];
}

/**
 * The address to continue for this file, or null to start a new upload. The
 * upload this tab kept wins when it is the same file (name, size, date), and
 * a kept upload of another file means a new one. With nothing kept (another
 * tab, a browser opened again), an unfinished upload the server reports is
 * continued only when both its name and its size are the file's: the server
 * does not know the file's date, and a size alone would let another archive
 * of the same size write after the first one's bytes. An upload the server
 * holds without a name is never continued.
 */
export function resumeUrlFor(
	file: FileId,
	kept: KeptUpload | null,
	server: readonly RestoreUpload[],
	endpoint: string
): string | null {
	if (kept) {
		const same =
			kept.name === file.name &&
			kept.size === file.size &&
			kept.lastModified === file.lastModified;
		return same ? kept.url : null;
	}
	const match = server.find(
		(upload) =>
			upload.received < upload.size &&
			upload.size === file.size &&
			upload.name !== '' &&
			upload.name === file.name
	);
	return match ? `${endpoint.replace(/\/+$/, '')}/${encodeURIComponent(match.id)}` : null;
}

/** Whether a failed request of the upload may be tried again. */
export function retryUpload(status: number, code: string | undefined): boolean {
	// A refused setup code (Orrby restarted with a new one) waits for the person: never again by itself.
	if (status === 403 || code === 'setup_code_invalid') return false;
	return status !== 507 && shouldRetry(status);
}

export interface RestoreUploadOptions {
	endpoint: string;
	/** The setup code now: read before every request, so a new code typed after a restart is the one sent. */
	code: () => string | Promise<string>;
	/** The uploads of `GET /setup/restore`: one of the same name and size is continued when nothing is kept. */
	serverUploads?: readonly RestoreUpload[];
	/** Where the address is kept (`keptUploads` by default). */
	store?: KeptUploadStore;
	/** Tests only: the HTTP stack tus sends its requests with. */
	httpStack?: tus.HttpStack;
}

/**
 * Sends the archive by tus 1.0, with the setup code read again before every
 * request, and continues an interrupted upload of the same file from where
 * the server stopped. tus-js-client forgets the address of an upload whose
 * HEAD gets a 4xx, and the HEAD after a restart of Orrby carries the old
 * code (403): so this module keeps the address itself (`keptUploads`) and
 * gives it back to tus (`uploadUrl`) when the same file is chosen again with
 * the new code. No retry on a full disk (507) or on a refusal: only the
 * network and the server's own trouble are tried again.
 */
export function startRestoreUpload(
	file: File,
	options: RestoreUploadOptions,
	events: RestoreUploadEvents
): RestoreUploadHandle {
	const store = options.store ?? keptUploads;
	const resumeUrl = resumeUrlFor(
		file,
		store.get(),
		options.serverUploads ?? [],
		options.endpoint
	);
	const upload = new tus.Upload(file, {
		endpoint: options.endpoint,
		uploadUrl: resumeUrl,
		chunkSize: RESTORE_CHUNK,
		retryDelays: [...RETRY_DELAYS_MS],
		metadata: { filename: file.name },
		// The address is kept here (`store`), not in tus's storage, which forgets it on a 403.
		storeFingerprintForResuming: false,
		...(options.httpStack ? { httpStack: options.httpStack } : {}),
		async onBeforeRequest(req) {
			req.setHeader(SETUP_CODE_HEADER, await options.code());
		},
		onUploadUrlAvailable() {
			if (upload.url) {
				store.set({
					url: upload.url,
					name: file.name,
					size: file.size,
					lastModified: file.lastModified
				});
			}
		},
		onShouldRetry(error) {
			const response = (error as tus.DetailedError).originalResponse;
			return retryUpload(response?.getStatus() ?? 0, codeFromBody(response?.getBody()));
		},
		onProgress: (received, total) => events.onProgress(received, total),
		onSuccess: () => {
			store.clear();
			events.onDone(uploadIdOf(upload.url));
		},
		onError(error) {
			const response = (error as tus.DetailedError).originalResponse;
			events.onError({
				status: response?.getStatus() ?? 0,
				code: codeFromBody(response?.getBody())
			});
		}
	});
	return {
		start() {
			upload.start();
		},
		async cancel() {
			store.clear();
			await upload.abort(true).catch(() => {});
		},
		async stop() {
			await upload.abort(false).catch(() => {});
		}
	};
}

/** The source of the summary and of the restore, from what the person picked. */
export function sourceOf(
	pick: { kind: 'folder'; name: string } | { kind: 'upload'; id: string }
): RestoreSource {
	return pick.kind === 'folder' ? { folder: pick.name } : { upload: pick.id };
}

/** An upload the server still holds that a file chosen again would continue. */
export function resumable(state: Pick<RestoreState, 'uploads' | 'upload'>): RestoreUpload | null {
	return serverUploads(state).find((upload) => upload.received < upload.size) ?? null;
}

/** Whether the job is over, one way or the other. */
export function jobEnded(job: RestoreJob | null): boolean {
	return job !== null && job.state !== 'running';
}

/** How long the screen waits between two reads of the job, and between two probes of the server. */
export const JOB_POLL_MS = 2000;
export const SERVER_POLL_MS = 2000;
/** The wait for the restarted server gives up after this long and says so. */
export const SERVER_WAIT_MS = 5 * 60 * 1000;

export interface ServerWaitDeps {
	/** GET /healthz: true when the server answers 200. */
	healthz(): Promise<boolean>;
	/** GET /api/v1/setup/status: `done`, or null while it does not answer. */
	setupDone(): Promise<boolean | null>;
	sleep(ms: number): Promise<void>;
	now(): number;
	/** The wait stops quietly when this says so (the screen was left). */
	cancelled(): boolean;
}

/**
 * Waits until the server answers again after a restore: `/healthz` first,
 * then the setup status, which must say the installation is done (a server
 * that restarted but still reads "not done" is not ready for the sign-in).
 * Returns `ready`, `timeout`, or `cancelled`.
 */
export async function waitForServer(
	deps: ServerWaitDeps,
	options: { pollMs?: number; limitMs?: number } = {}
): Promise<'ready' | 'timeout' | 'cancelled'> {
	const pollMs = options.pollMs ?? SERVER_POLL_MS;
	const limitMs = options.limitMs ?? SERVER_WAIT_MS;
	const started = deps.now();
	for (;;) {
		if (deps.cancelled()) return 'cancelled';
		if (await deps.healthz().catch(() => false)) {
			const done = await deps.setupDone().catch(() => null);
			if (done === true) return 'ready';
		}
		if (deps.now() - started >= limitMs) return 'timeout';
		await deps.sleep(pollMs);
	}
}
