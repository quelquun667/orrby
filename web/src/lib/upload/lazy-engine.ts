import type { EngineEvents, EngineHandle, EngineJob, UploadEngine } from './engine.ts';

/**
 * An engine whose code is fetched when it is first needed (the tus client is
 * not part of the first screen). `preload` fetches it ahead, when the browser
 * is idle, so the first upload does not wait for it. Each handle keeps the
 * engine's contract: start once the code is there unless paused or cancelled
 * in between, and a code that cannot be fetched is a network failure, which
 * "Retry" fetches again. `onLoadFailed` and `onLoaded` tell the page how the
 * fetch went (a code that keeps failing means the page is out of date).
 */
export interface LazyEngine extends UploadEngine {
	preload(): void;
}

export function lazyEngine(
	load: () => Promise<UploadEngine>,
	hooks: { onLoadFailed?: () => void; onLoaded?: () => void } = {}
): LazyEngine {
	let loading: Promise<UploadEngine> | null = null;
	const get = (): Promise<UploadEngine> =>
		(loading ??= load().then(
			(engine) => {
				hooks.onLoaded?.();
				return engine;
			},
			(error: unknown) => {
				// Forget the failure: the next start fetches again.
				loading = null;
				hooks.onLoadFailed?.();
				throw error;
			}
		));

	return {
		preload() {
			void get().catch(() => {});
		},
		create(job: EngineJob, events: EngineEvents): EngineHandle {
			let inner: EngineHandle | null = null;
			let wanted = false;
			let cancelled = false;
			let waiting = false;
			return {
				start() {
					if (cancelled) return;
					wanted = true;
					if (inner) {
						inner.start();
						return;
					}
					if (waiting) return;
					waiting = true;
					get().then(
						(engine) => {
							waiting = false;
							if (cancelled || !wanted) return;
							inner = engine.create(job, events);
							inner.start();
						},
						() => {
							waiting = false;
							if (cancelled || !wanted) return;
							wanted = false;
							events.onError({ kind: 'network', status: 0 });
						}
					);
				},
				pause() {
					wanted = false;
					inner?.pause();
				},
				async cancel(options) {
					cancelled = true;
					wanted = false;
					if (inner) await inner.cancel(options);
				},
				creating() {
					return inner?.creating?.() ?? false;
				}
			};
		}
	};
}
