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
	return {
		onProgress: vi.fn(),
		onDone: vi.fn(),
		onError: vi.fn(),
		onRetrying: vi.fn()
	};
}

/** A real engine stand-in that records what its handles were asked. */
function fake() {
	const calls: string[] = [];
	const engine: UploadEngine = {
		create: () => {
			calls.push('create');
			return {
				start: () => void calls.push('start'),
				pause: () => void calls.push('pause'),
				cancel: async () => void calls.push('cancel')
			};
		}
	};
	return { engine, calls };
}

/** A load the test resolves or rejects by hand. */
function deferred() {
	let resolve!: (engine: UploadEngine) => void;
	let reject!: (error: unknown) => void;
	const promise = new Promise<UploadEngine>((ok, fail) => {
		resolve = ok;
		reject = fail;
	});
	return { promise, resolve, reject };
}

const flush = () => new Promise((done) => setTimeout(done, 0));

describe('the engine fetched on first use', () => {
	it('starts once its code is there, even when start was called twice meanwhile', async () => {
		const { engine, calls } = fake();
		const load = deferred();
		const handle = lazyEngine(() => load.promise).create(job, events());
		handle.start();
		handle.start();
		expect(calls).toEqual([]);
		load.resolve(engine);
		await flush();
		expect(calls).toEqual(['create', 'start']);
	});

	it('does not start a file paused or cancelled while the code was coming', async () => {
		const { engine, calls } = fake();
		const load = deferred();
		const lazy = lazyEngine(() => load.promise);
		const paused = lazy.create(job, events());
		const cancelled = lazy.create(job, events());
		paused.start();
		cancelled.start();
		paused.pause();
		await cancelled.cancel();
		load.resolve(engine);
		await flush();
		expect(calls).toEqual([]);
		// Resumed later: it goes.
		paused.start();
		await flush();
		expect(calls).toEqual(['create', 'start']);
	});

	it('passes pause and cancel on once started', async () => {
		const { engine, calls } = fake();
		const handle = lazyEngine(async () => engine).create(job, events());
		handle.start();
		await flush();
		handle.pause();
		handle.start();
		await handle.cancel();
		expect(calls).toEqual(['create', 'start', 'pause', 'start', 'cancel']);
	});

	it('reports a code that cannot be fetched as a network failure, and fetches again on retry', async () => {
		const { engine, calls } = fake();
		const load = vi
			.fn<() => Promise<UploadEngine>>()
			.mockRejectedValueOnce(new Error('offline'))
			.mockResolvedValue(engine);
		const on = events();
		const handle = lazyEngine(load).create(job, on);
		handle.start();
		await flush();
		expect(on.onError).toHaveBeenCalledWith({ kind: 'network', status: 0 });
		handle.start();
		await flush();
		expect(load).toHaveBeenCalledTimes(2);
		expect(calls).toEqual(['create', 'start']);
	});

	it('fetches the code once for every file, and preload shares it', async () => {
		const { engine } = fake();
		const load = vi.fn(async () => engine);
		const lazy = lazyEngine(load);
		lazy.preload();
		lazy.create(job, events()).start();
		lazy.create(job, events()).start();
		await flush();
		expect(load).toHaveBeenCalledTimes(1);
	});
});
