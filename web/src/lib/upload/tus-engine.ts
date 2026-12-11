import * as tus from 'tus-js-client';
import { UPLOAD_ENDPOINT, UPLOAD_NODE_HEADER } from '#lib/api/types.ts';
import type { EngineEvents, EngineHandle, EngineJob, UploadEngine } from './engine.ts';
import { RETRY_DELAYS_MS, classifyFailure, codeFromBody, shouldRetry } from './failure.ts';
import { isFinalizing, realDeps, waitForFinalize, type FinalizeDeps } from './finalize.ts';

/** The size of each PATCH. A chunk is sent whole again after a failure, so not too big a risk. */
export const CHUNK_SIZE = 50 * 1024 * 1024;

/**
 * A file up to this size goes in its creation request (tus
 * creation-with-upload): one request instead of two. Measured on a folder of
 * 1,100 small files, the second request was a fifth of each file's time. A
 * bigger file is created first, so a cut resumes where it stopped.
 */
export const DATA_IN_CREATION_MAX = 2 * 1024 * 1024;

/**
 * The upload a failed request points to, when tus-js-client has none yet: a
 * creation that carried the file and whose finish failed without a refusal
 * gives the Location of the upload the server kept, to finish it with HEAD
 * instead of sending the file again as a second upload.
 */
export function keptUploadUrl(error: Error, endpoint: string, base: string): string | null {
	const location = (error as tus.DetailedError).originalResponse?.getHeader('Location');
	if (!location) return null;
	try {
		return new URL(location, new URL(endpoint, base)).href;
	} catch {
		return null;
	}
}

/** The server forgets an unfinished upload after this long (types.ts). */
export const UPLOAD_LIFETIME_MS = 24 * 60 * 60 * 1000;

/**
 * The tus metadata of a job: `spaceId`, `parentId` (left out at the space
 * root), `filename`, `filetype`, and `replaceId` for a file replaced in place.
 */
export function metadataOf(job: EngineJob): Record<string, string> {
	if (job.drop) {
		// A drop link knows its folder: the visitor names the file and, if they wish, themselves.
		const dropped: Record<string, string> = { filename: job.filename };
		if (job.file.type) dropped.filetype = job.file.type;
		if (job.drop.uploaderName) dropped.uploaderName = job.drop.uploaderName;
		return dropped;
	}
	const metadata: Record<string, string> = {
		spaceId: String(job.spaceId),
		filename: job.filename
	};
	if (job.parentId) metadata.parentId = job.parentId;
	if (job.file.type) metadata.filetype = job.file.type;
	if (job.replaceId) metadata.replaceId = job.replaceId;
	return metadata;
}

/**
 * The stored upload to continue, if any: the same destination and name (the
 * file itself is already matched by tus-js-client's fingerprint), and not
 * older than the 24 hours the server keeps it.
 */
export function pickPreviousUpload(
	previous: readonly tus.PreviousUpload[],
	expected: Record<string, string>,
	now: number
): tus.PreviousUpload | undefined {
	const keys = Object.keys(expected);
	return previous
		.filter((upload) => {
			const age = now - new Date(upload.creationTime).getTime();
			return (
				Number.isFinite(age) &&
				age < UPLOAD_LIFETIME_MS &&
				keys.every((key) => upload.metadata[key] === expected[key]) &&
				Object.keys(upload.metadata).every((key) => key in expected)
			);
		})
		.sort((a, b) => new Date(b.creationTime).getTime() - new Date(a.creationTime).getTime())[0];
}

/** The server answered 503 `busy` or with `Retry-After`: it is finishing the file. */
function busyOf(error: Error): boolean {
	const response = (error as tus.DetailedError).originalResponse;
	if (!response) return false;
	return isFinalizing(
		response.getStatus(),
		codeFromBody(response.getBody()),
		response.getHeader('Retry-After') ?? null
	);
}

function statusOf(error: Error): number {
	return (error as tus.DetailedError).originalResponse?.getStatus() ?? 0;
}

/**
 * The real engine: tus 1.0 with tus-js-client. Unfinished uploads are kept in
 * localStorage (its default), so a file sent again after a page reload
 * continues where the server stopped.
 */
export function createTusEngine(finalizeDeps: FinalizeDeps = realDeps): UploadEngine {
	return {
		create(job: EngineJob, events: EngineEvents): EngineHandle {
			const metadata = metadataOf(job);
			// 'idle', then 'looking' while the stored uploads are read, then 'begun'.
			let phase: 'idle' | 'looking' | 'begun' = 'idle';
			// False once paused or cancelled: a start still waiting for the stored uploads gives up.
			let wanted = false;
			// The stored upload this one continues, if any: a 404 on it means it expired.
			let resumed: tus.PreviousUpload | undefined;
			// Set while the server finishes the file: aborting it stops the wait.
			let finalizing: AbortController | null = null;

			/** The server is finishing the file: wait for it instead of failing. */
			async function finalize(url: string) {
				const controller = new AbortController();
				finalizing = controller;
				const result = await waitForFinalize(
					url,
					controller.signal,
					finalizeDeps,
					() => events.onFinalizing?.(),
					job.drop !== undefined
				);
				if (finalizing === controller) finalizing = null;
				// A drop link gives the visitor no node id: done with null.
				if (result.kind === 'done') events.onDone(result.nodeId || null);
				else if (result.kind === 'failed') events.onError(result.failure);
				else if (result.kind === 'resume') upload.start();
			}

			const endpoint = job.drop?.endpoint ?? UPLOAD_ENDPOINT;
			/** Takes the kept upload of a failed creation as this one's, if there is one. */
			const adoptKept = (error: Error): void => {
				if (upload.url) return;
				const kept = keptUploadUrl(
					error,
					endpoint,
					globalThis.location?.href ?? 'http://localhost/'
				);
				if (kept) upload.url = kept;
			};
			const upload = new tus.Upload(job.file, {
				endpoint,
				chunkSize: CHUNK_SIZE,
				uploadDataDuringCreation: job.file.size <= DATA_IN_CREATION_MAX,
				retryDelays: [...RETRY_DELAYS_MS],
				metadata,
				storeFingerprintForResuming: true,
				removeFingerprintOnSuccess: true,
				onShouldRetry(error) {
					adoptKept(error);
					// Finishing the file, or the storage down for a while, is not a failure: the
					// wait in onError takes over, with no limit on the count of tries (the
					// retryDelays of tus-js-client stop after a handful). Before the upload
					// exists (its creation), there is nothing to wait for: tus-js-client retries.
					if (busyOf(error) && upload.url) return false;
					const retry = shouldRetry(statusOf(error));
					if (retry) events.onRetrying();
					return retry;
				},
				onProgress: (loaded, total) => events.onProgress(loaded, total),
				onSuccess(payload) {
					events.onDone(payload.lastResponse.getHeader(UPLOAD_NODE_HEADER) ?? null);
				},
				onError(error) {
					adoptKept(error);
					const response = (error as tus.DetailedError).originalResponse;
					if (busyOf(error) && upload.url) {
						void finalize(upload.url);
						return;
					}
					const failure = classifyFailure(
						statusOf(error),
						codeFromBody(response?.getBody()),
						resumed !== undefined,
						response?.getHeader('Retry-After')
					);
					// Forget it, so starting again begins with a new upload.
					if (failure.kind === 'expired' && resumed) {
						void upload.options.urlStorage?.removeUpload(resumed.urlStorageKey);
					}
					events.onError(failure);
				}
			});
			return {
				start() {
					wanted = true;
					if (phase === 'begun') upload.start();
					if (phase !== 'idle') return;
					phase = 'looking';
					upload
						.findPreviousUploads()
						.then(
							(previous) => pickPreviousUpload(previous, metadata, Date.now()),
							() => undefined
						)
						.then((match) => {
							phase = 'begun';
							if (!wanted) return;
							resumed = match;
							if (match) upload.resumeFromPreviousUpload(match);
							upload.start();
						});
				},
				pause() {
					wanted = false;
					finalizing?.abort();
					finalizing = null;
					void upload.abort(false);
				},
				async cancel() {
					wanted = false;
					finalizing?.abort();
					finalizing = null;
					await upload.abort(true).catch(() => {});
				}
			};
		}
	};
}
