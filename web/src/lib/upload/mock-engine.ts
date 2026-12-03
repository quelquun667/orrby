import { mockAddFile } from '#lib/api/mock.ts';
import type { EngineEvents, EngineHandle, EngineJob, UploadEngine } from './engine.ts';
import { classifyFailure, failureFromError, type Failure } from './failure.ts';

/*
 * The uploader of `npm run dev:mock`: the same interface as the tus engine,
 * but the bytes go nowhere. Progress, speed and a short stall are simulated;
 * at the end the file is added to the mock API (`mockAddFile`), whose error
 * answers are shown like any other.
 *
 * Names that trigger a failure (for trying the panel by hand):
 *   "quota"   the space is full, at the start (413)
 *   "offline" the network drops at about half way, then gives up
 *   "gone"    the folder was deleted, at the start (404)
 *   "denied"  no right to send here, at the start (403)
 *   "refused" the name is refused, at the start (422)
 *   "toolarge" a drop link refuses the size, at the start (413)
 *   "busy"    a drop link: too many sends in a short time, at the start (429)
 *
 * A file sent through a drop link (`job.drop`) goes nowhere either: the mock
 * has no folder to put it in.
 */

const TICK_MS = 150;
/** A file takes at least this long, so there is time to see it, pause it, cancel it. */
const MIN_DURATION_MS = 4000;
const MAX_DURATION_MS = 20000;
/** Simulated throughput, used to scale the duration with the size. */
const BYTES_PER_SECOND = 3 * 1024 * 1024;
const STALL_MS = 1800;

const START_FAILURES: [RegExp, Failure][] = [
	[/quota/i, classifyFailure(413, 'quota_exceeded')],
	[/gone/i, classifyFailure(404, 'not_found')],
	[/denied/i, classifyFailure(403, 'forbidden')],
	[/refused/i, classifyFailure(422, 'validation')],
	[/toolarge/i, classifyFailure(413, 'too_large')],
	[/busy/i, classifyFailure(429, 'rate_limited')]
];

export function createMockEngine(): UploadEngine {
	return {
		create(job: EngineJob, events: EngineEvents): EngineHandle {
			const total = job.file.size;
			const duration = Math.min(
				MAX_DURATION_MS,
				Math.max(MIN_DURATION_MS, (total / BYTES_PER_SECOND) * 1000)
			);
			const startFailure = START_FAILURES.find(([pattern]) =>
				pattern.test(job.filename)
			)?.[1];
			const offline = /offline/i.test(job.filename);
			let loaded = 0;
			let elapsed = 0;
			let stalledFor = 0;
			let stalled = false;
			let stallDone = false;
			let timer: ReturnType<typeof setInterval> | null = null;

			function stop(): void {
				if (timer !== null) clearInterval(timer);
				timer = null;
			}

			async function finish(): Promise<void> {
				if (job.drop) {
					events.onProgress(total, total);
					events.onDone(null);
					return;
				}
				try {
					const node = await mockAddFile(
						{ spaceId: job.spaceId, parentId: job.parentId },
						{
							name: job.filename,
							size: total,
							type: job.file.type,
							replaceId: job.replaceId
						}
					);
					events.onProgress(total, total);
					events.onDone(node.id);
				} catch (error) {
					events.onError(failureFromError(error));
				}
			}

			function tick(): void {
				if (startFailure) {
					stop();
					events.onError(startFailure);
					return;
				}
				if (stalled) {
					stalledFor += TICK_MS;
					if (stalledFor < STALL_MS) return;
					stalled = false;
					stallDone = true;
					if (offline) {
						stop();
						events.onError(classifyFailure(0, 'network'));
						return;
					}
				}
				elapsed += TICK_MS;
				// The speed wobbles around the average; the sum still reaches the end.
				const wobble = 1 + 0.4 * Math.sin(elapsed / 700);
				loaded = Math.min(total, loaded + (total * TICK_MS * wobble) / duration);
				events.onProgress(Math.floor(loaded), total);
				if (!stallDone && total > 0 && loaded >= total / 2) {
					stalled = true;
					if (offline) events.onRetrying();
					return;
				}
				if (loaded >= total) {
					stop();
					void finish();
				}
			}

			return {
				start() {
					if (timer === null) timer = setInterval(tick, TICK_MS);
				},
				pause() {
					stop();
				},
				async cancel() {
					stop();
				}
			};
		}
	};
}
