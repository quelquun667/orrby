import { describe, expect, it, vi } from 'vitest';
import type { EngineEvents, EngineJob, UploadEngine } from './engine.ts';
import { lazyEngine } from './lazy-engine.ts';

const job: EngineJob = {
	file: new File(['x'], 'a.txt'),
	filename: 'a.txt',
	spaceId: 1,
	parentId: null
};

function events(): EngineEvents {
	return { onProgress: vi.fn(), onDone: vi.fn(), onError: vi.fn(), onRetrying: vi.fn() };
}

const flush = () => new Promise((done) => setTimeout(done, 0));

describe('the engine fetched on first use, after cancelling and pausing', () => {
	it('never starts a cancelled upload again, even once its code is loaded', async () => {
		const calls: string[] = [];
		const engine: UploadEngine = {
			create: () => ({
				start: () => void calls.push('start'),
				pause: () => void calls.push('pause'),
				cancel: async () => void calls.push('cancel')
			})
		};
		const handle = lazyEngine(() => Promise.resolve(engine)).create(job, events());
		handle.start();
		await flush();
		await handle.cancel();
		handle.start();
		await flush();
		expect(calls).toEqual(['start', 'cancel']);
	});

	it('says nothing of a failed fetch to an upload paused while it was coming', async () => {
		const ev = events();
		let fail!: (error: unknown) => void;
		const loading = new Promise<UploadEngine>((_, reject) => (fail = reject));
		const handle = lazyEngine(() => loading).create(job, ev);
		handle.start();
		handle.pause();
		fail(new Error('gone'));
		await flush();
		expect(ev.onError).not.toHaveBeenCalled();
	});
});
