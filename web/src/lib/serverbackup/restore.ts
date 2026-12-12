import * as tus from 'tus-js-client';
import { SETUP_CODE_HEADER } from '#lib/api/client.ts';
import { codeFromBody, RETRY_DELAYS_MS, shouldRetry } from '#lib/upload/failure.ts';
import type { S3Values } from '#lib/components/storage/S3Fields.svelte';
import type {
	BackupErrorBody,
	RestoreJob,
	RestoreSource,
	RestoreState,
	RestoreUpload
} from './types.ts';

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
	/**
	 * Stops sending and deletes the upload on the server (tus termination,
	 * `DELETE`): null once the server no longer holds it (204, or 404 for an
	 * upload already gone), and then the kept address is forgotten. A refusal
	 * (409 `upload_busy` or `restore_running`, a lost code, no answer) is
	 * returned: the upload stays on the server and its address stays kept.
	 */
	cancel(): Promise<UploadFailure | null>;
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

/**
 * The address to continue for this file, or null to start a new upload. The
 * upload this tab kept wins when it is the same file (name, size, date), and
 * a kept upload of another file means a new one. With nothing kept (another
 * tab, a browser opened again), the unfinished upload the server reports is
 * continued only when both its name and its size are the file's: the server
 * does not know the file's date, and a size alone would let another archive
 * of the same size write after the first one's bytes. An upload the server
 * holds without a name is never continued.
 */
export function resumeUrlFor(
	file: FileId,
	kept: KeptUpload | null,
	server: RestoreUpload | null,
	endpoint: string
): string | null {
	if (kept) {
		const same =
			kept.name === file.name &&
			kept.size === file.size &&
			kept.lastModified === file.lastModified;
		return same ? kept.url : null;
	}
	// An upload the server fills from a bucket is never continued by a file: its bytes are the bucket's.
	const match =
		server &&
		server.source !== 's3' &&
		server.received < server.size &&
		server.size === file.size &&
		server.name !== '' &&
		server.name === file.name
			? server
			: null;
	return match ? `${endpoint.replace(/\/+$/, '')}/${encodeURIComponent(match.id)}` : null;
}

/** The waits between the tries of a cancel: a PATCH cut on this side may hold the server for a moment. */
export const CANCEL_RETRY_DELAYS_MS: readonly number[] = [0, 1000, 2000];

/** Whether a refused cancel may be tried again: the network, the server's trouble, a PATCH still writing. */
export function retryCancel(status: number, code: string | undefined): boolean {
	return status === 0 || status >= 500 || code === 'upload_busy';
}

/** Whether a failed request of the upload may be tried again. */
export function retryUpload(status: number): boolean {
	// A refused setup code (403 `setup_code_invalid`, Orrby restarted with a new one) is a 4xx:
	// shouldRetry never tries it again, so it waits for the person.
	return status !== 507 && shouldRetry(status);
}

export interface RestoreUploadOptions {
	endpoint: string;
	/** The setup code now: read before every request, so a new code typed after a restart is the one sent. */
	code: () => string | Promise<string>;
	/** The upload of `GET /setup/restore`: continued when nothing is kept and it has the file's name and size. */
	serverUpload?: RestoreUpload | null;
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
		options.serverUpload ?? null,
		options.endpoint
	);
	// The address of this upload: tus forgets its own on a refused HEAD (403 after a restart).
	let ownUrl = resumeUrl;
	async function withCode(req: tus.HttpRequest) {
		req.setHeader(SETUP_CODE_HEADER, await options.code());
	}
	const upload = new tus.Upload(file, {
		endpoint: options.endpoint,
		uploadUrl: resumeUrl,
		chunkSize: RESTORE_CHUNK,
		retryDelays: [...RETRY_DELAYS_MS],
		metadata: { filename: file.name },
		// The address is kept here (`store`), not in tus's storage, which forgets it on a 403.
		storeFingerprintForResuming: false,
		...(options.httpStack ? { httpStack: options.httpStack } : {}),
		onBeforeRequest: withCode,
		onUploadUrlAvailable() {
			if (upload.url) {
				ownUrl = upload.url;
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
			return retryUpload(response?.getStatus() ?? 0);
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
			await upload.abort(false).catch(() => {});
			const url = upload.url ?? ownUrl;
			if (url) {
				try {
					await tus.Upload.terminate(url, {
						retryDelays: [...CANCEL_RETRY_DELAYS_MS],
						onBeforeRequest: withCode,
						onShouldRetry(error) {
							const response = (error as tus.DetailedError).originalResponse;
							return retryCancel(
								response?.getStatus() ?? 0,
								codeFromBody(response?.getBody())
							);
						},
						...(options.httpStack ? { httpStack: options.httpStack } : {})
					});
				} catch (error) {
					const response = (error as tus.DetailedError).originalResponse;
					const status = response?.getStatus() ?? 0;
					// 404: the server no longer holds it (swept, already deleted): what was asked.
					if (status !== 404) return { status, code: codeFromBody(response?.getBody()) };
				}
			}
			store.clear();
			return null;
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

/** The two addresses of the question the restore asks (1.8, Q3): the backup's, and the one of this page. */
export interface AddressChoice {
	/** Orrby's address on the server that made the backup, as its manifest says it. */
	backup: string;
	/** The address this page is open at. */
	page: string;
}

/** The scheme, host and port of an address, as a browser writes them; null when it is not an address. */
function originOf(address: string): string | null {
	try {
		const url = new URL(address);
		return url.protocol === 'http:' || url.protocol === 'https:' ? url.origin : null;
	} catch {
		return null;
	}
}

/**
 * Whether the restore must ask which address to keep: the backup has one
 * (`manifest.base_url`) and the page is open at another. No question with no
 * address in the backup, or when it is the page's own (the same origin,
 * written the way a browser does). Pure.
 */
export function addressChoice(
	baseUrl: string | undefined,
	pageOrigin: string
): AddressChoice | null {
	if (!baseUrl) return null;
	const backup = originOf(baseUrl);
	const page = originOf(pageOrigin);
	if (backup === null || page === null || backup === page) return null;
	return { backup: baseUrl, page };
}

/**
 * The address the restore request carries: the page's, only when the person
 * chose it; nothing otherwise (the server keeps the backup's address).
 */
export function restoreBaseUrl(
	choice: AddressChoice | null,
	chosen: 'keep' | 'page'
): { baseUrl: string } | Record<string, never> {
	return choice !== null && chosen === 'page' ? { baseUrl: choice.page } : {};
}

/**
 * Whether the passphrase step is skipped: the archive was made without one
 * (the server opened it with an empty passphrase and says `none`).
 */
export function skipsPassphrase(summary: { protection: 'passphrase' | 'none' }): boolean {
	return summary.protection === 'none';
}

/** An upload the server still holds that a file chosen again would continue (never one filled from a bucket). */
export function resumable(state: Pick<RestoreState, 'upload'>): RestoreUpload | null {
	const upload = state.upload;
	return upload && upload.source !== 's3' && upload.received < upload.size ? upload : null;
}

/**
 * What the restore from a bucket shows, from what the server says
 * (GET /setup/restore): nothing under way, the download running, the
 * download to resume (Orrby restarted, or it failed: the keys are gone and
 * only they are typed again), or the archive fully there.
 */
export type BucketView =
	| { kind: 'none' }
	| { kind: 'running'; upload: RestoreUpload }
	| {
			kind: 'resume';
			upload: RestoreUpload;
			reason: 'stopped' | 'failed';
			error: BackupErrorBody | null;
	  }
	| { kind: 'done'; upload: RestoreUpload };

export function bucketView(state: Pick<RestoreState, 'upload' | 'download'> | null): BucketView {
	const upload = state?.upload;
	if (!upload || upload.source !== 's3') return { kind: 'none' };
	if (upload.size > 0 && upload.received >= upload.size) return { kind: 'done', upload };
	const download = state?.download ?? null;
	if (download?.state === 'running') return { kind: 'running', upload };
	return {
		kind: 'resume',
		upload,
		reason: download?.state === 'failed' ? 'failed' : 'stopped',
		error: download?.error ?? null
	};
}

/** The fields of the bucket form from the upload's metadata: no key, the server never kept one. */
export function bucketValuesOf(upload: RestoreUpload | null): S3Values {
	const s3 = upload?.s3;
	return {
		endpoint: s3?.endpoint ?? '',
		region: s3?.region ?? '',
		prefix: s3?.prefix ?? '',
		bucket: s3?.bucket ?? '',
		pathStyle: s3?.pathStyle ?? false,
		accessKey: '',
		secretKey: ''
	};
}

/**
 * Deletes an upload of the server by its id (tus termination): the server
 * stops a download that fills it first. Null once the server no longer holds
 * it (204, or 404), a refusal otherwise, as `cancel` of an upload from a file.
 */
export async function terminateRestoreUpload(
	endpoint: string,
	id: string,
	code: () => string | Promise<string>,
	httpStack?: tus.HttpStack
): Promise<UploadFailure | null> {
	try {
		await tus.Upload.terminate(`${endpoint.replace(/\/+$/, '')}/${encodeURIComponent(id)}`, {
			retryDelays: [...CANCEL_RETRY_DELAYS_MS],
			async onBeforeRequest(req) {
				req.setHeader(SETUP_CODE_HEADER, await code());
			},
			onShouldRetry(error) {
				const response = (error as tus.DetailedError).originalResponse;
				return retryCancel(response?.getStatus() ?? 0, codeFromBody(response?.getBody()));
			},
			...(httpStack ? { httpStack } : {})
		});
		return null;
	} catch (error) {
		const response = (error as tus.DetailedError).originalResponse;
		const status = response?.getStatus() ?? 0;
		if (status === 404) return null;
		return { status, code: codeFromBody(response?.getBody()) };
	}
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
