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
}

/** The id of an upload: the last segment of the address the server gave. */
export function uploadIdOf(url: string | null | undefined): string {
	const path = (url ?? '').split(/[?#]/)[0].replace(/\/+$/, '');
	return decodeURIComponent(path.slice(path.lastIndexOf('/') + 1));
}

/**
 * Sends the archive by tus 1.0: `X-Setup-Code` on every request, the file
 * continued from where the server stopped after a cut (the same file sent
 * again finds its stored upload), and no retry on a full disk (507) or on a
 * refusal: only the network and the server's own trouble are tried again.
 */
export function startRestoreUpload(
	file: File,
	options: { endpoint: string; code: string },
	events: RestoreUploadEvents
): RestoreUploadHandle {
	const upload = new tus.Upload(file, {
		endpoint: options.endpoint,
		headers: { [SETUP_CODE_HEADER]: options.code },
		chunkSize: RESTORE_CHUNK,
		retryDelays: [...RETRY_DELAYS_MS],
		metadata: { filename: file.name },
		storeFingerprintForResuming: true,
		removeFingerprintOnSuccess: true,
		onShouldRetry(error) {
			const status = (error as tus.DetailedError).originalResponse?.getStatus() ?? 0;
			return status !== 507 && shouldRetry(status);
		},
		onProgress: (received, total) => events.onProgress(received, total),
		onSuccess: () => events.onDone(uploadIdOf(upload.url)),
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
			void upload
				.findPreviousUploads()
				.then(
					(previous) => previous[0],
					() => undefined
				)
				.then((match) => {
					if (match) upload.resumeFromPreviousUpload(match);
					upload.start();
				});
		},
		async cancel() {
			await upload.abort(true).catch(() => {});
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
export function resumable(state: Pick<RestoreState, 'upload'>): RestoreUpload | null {
	const upload = state.upload;
	return upload && upload.received < upload.size ? upload : null;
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
