import { describe, expect, it, vi } from 'vitest';
import type { EngineEvents, EngineJob, UploadEngine } from './engine.ts';
import { lazyEngine } from './lazy-engine.ts';

/*
 * The engine's code that cannot be fetched (the tab outlived an update) is
 * told to the page, once per failed fetch; one that is fetched is told too.
 */
const job: EngineJob = {
	file: new File(['x'], 'a.txt'),
	filename: 'a.txt',
	spaceId: 1,
	parentId: null
};

const events = (): EngineEvents => ({
	onProgress: vi.fn(),
	onDone: vi.fn(),
	onError: vi.fn(),
	onRetrying: vi.fn()
});

const engine: UploadEngine = {
	create: () => ({ start: () => {}, pause: () => {}, cancel: async () => {} })
};

const later = () => new Promise((resolve) => setTimeout(resolve, 0));

describe('lazyEngine hooks', () => {
	it('tells a failed fetch each time it is tried, and still reports a network error', async () => {
		const onLoadFailed = vi.fn();
		const load = vi.fn<() => Promise<UploadEngine>>().mockRejectedValue(new Error('404'));
		const lazy = lazyEngine(load, { onLoadFailed });
		const first = events();
		lazy.create(job, first).start();
		await later();
		expect(onLoadFailed).toHaveBeenCalledTimes(1);
		expect(first.onError).toHaveBeenCalledWith({ kind: 'network', status: 0 });

		// "Retry" fetches again, and fails again: that is the second miss.
		lazy.create(job, events()).start();
		await later();
		expect(load).toHaveBeenCalledTimes(2);
		expect(onLoadFailed).toHaveBeenCalledTimes(2);
	});

	it('tells a fetch that worked, once', async () => {
		const onLoaded = vi.fn();
		const onLoadFailed = vi.fn();
		const lazy = lazyEngine(() => Promise.resolve(engine), { onLoaded, onLoadFailed });
		lazy.create(job, events()).start();
		lazy.create(job, events()).start();
		await later();
		expect(onLoaded).toHaveBeenCalledTimes(1);
		expect(onLoadFailed).not.toHaveBeenCalled();
	});
});
