import { describe, expect, it } from 'vitest';
import type { UploadItem, UploadTarget } from './contract.ts';
import type { EngineEvents, EngineHandle, EngineJob, UploadEngine } from './engine.ts';
import { MAX_CONCURRENT, TERMINATE_CONCURRENCY, UploadQueueState } from './queue.svelte.ts';

/*
 * "Cancel all" (issue #101): the files waiting never start, the ones sending
 * stop, every upload made on the server is ended there 5 at a time, and a
 * file that finishes while it happens stays a sent file.
 */

interface FakeUpload {
	job: EngineJob;
	events: EngineEvents;
	started: boolean;
	cancelCalls: number;
	release: (() => void) | null;
	/** The creation request that carries the whole file is on its way. */
	creating: boolean;
	/** The options of the cancel calls. */
	options: ({ letCreationFinish?: boolean } | undefined)[];
	/** What the server turns out to have finished: told through `onDone` from `cancel`, as the engine does. */
	finishedAs: string | null;
}

/** An engine whose terminations wait until the test lets them go, to count how many overlap. */
class FakeEngine implements UploadEngine {
	uploads: FakeUpload[] = [];
	terminating = 0;
	mostTerminating = 0;
	hold = false;

	create(job: EngineJob, events: EngineEvents): EngineHandle {
		const upload: FakeUpload = {
			job,
			events,
			started: false,
			cancelCalls: 0,
			release: null,
			creating: false,
			options: [],
			finishedAs: null
		};
		this.uploads.push(upload);
		return {
			start: () => void (upload.started = true),
			pause: () => {},
			creating: () => upload.creating,
			cancel: async (options) => {
				upload.cancelCalls++;
				upload.options.push(options);
				if (options?.letCreationFinish && upload.creating) return;
				this.terminating++;
				this.mostTerminating = Math.max(this.mostTerminating, this.terminating);
				if (this.hold) await new Promise<void>((resolve) => (upload.release = resolve));
				this.terminating--;
				if (upload.finishedAs) events.onDone(upload.finishedAs);
			}
		};
	}
}

const TARGET: UploadTarget = { spaceId: 1, parentId: 'root' };

function items(count: number): UploadItem[] {
	return Array.from({ length: count }, (_, i) => ({
		file: new File([new Uint8Array(10)], `f${i}.txt`),
		relativePath: `f${i}.txt`
	}));
}

function setup() {
	const engine = new FakeEngine();
	const clock = { now: 0 };
	const queue = new UploadQueueState({
		engine,
		now: () => clock.now,
		createFolder: async () => ({ id: 'folder' })
	});
	return { engine, queue, clock };
}

const flush = () => new Promise((resolve) => setTimeout(resolve, 0));

describe('cancel all', () => {
	it('starts nothing more once 1,100 files wait and 5 are sending', async () => {
		const { engine, queue } = setup();
		queue.enqueue(items(1105), TARGET);
		expect(MAX_CONCURRENT).toBe(5);
		expect(engine.uploads).toHaveLength(5);

		await queue.cancelAll();
		expect(queue.tasks.every((task) => task.status === 'cancelled')).toBe(true);
		expect(queue.summary.active).toBe(0);
		expect(engine.uploads).toHaveLength(5);

		// The sending ones ending in error afterwards changes nothing.
		engine.uploads[0].events.onError({ kind: 'network', status: 0 });
		expect(queue.tasks[0].status).toBe('cancelled');
		expect(engine.uploads).toHaveLength(5);
	});

	it('ends each upload made on the server, 5 at a time', async () => {
		const { engine, queue } = setup();
		engine.hold = true;
		queue.enqueue(items(40), TARGET);
		// More uploads than slots exist on the server: paused ones keep theirs.
		for (let i = 0; i < 5; i++) queue.pause(queue.tasks[i].id);
		queue.enqueue([], TARGET);
		expect(engine.uploads.length).toBeGreaterThan(MAX_CONCURRENT);
		const made = engine.uploads.length;

		const done = queue.cancelAll();
		await flush();
		expect(engine.terminating).toBe(TERMINATE_CONCURRENCY);
		// Letting them go one by one keeps the count at 5 until none is left.
		for (let round = 0; round < made; round++) {
			const upload = engine.uploads.find((u) => u.release);
			if (!upload) break;
			const release = upload.release;
			upload.release = null;
			release?.();
			await flush();
			expect(engine.terminating).toBeLessThanOrEqual(TERMINATE_CONCURRENCY);
		}
		await done;
		expect(engine.mostTerminating).toBe(TERMINATE_CONCURRENCY);
		expect(engine.uploads.map((u) => u.cancelCalls)).toEqual(Array(made).fill(1));
	});

	it('shows as sent a file the server turns out to have finished (reported by the engine after the ending)', async () => {
		// Adapted: this test called `onDone` by hand while the cancel ran, which a real
		// engine never does (tus-js-client says nothing after an abort). The engine now
		// reports it from `cancel`, after looking at the upload; queue-real-engine.dom.test.ts
		// runs the real one.
		const { engine, queue } = setup();
		queue.enqueue(items(8), TARGET);
		const changes: UploadTarget[] = [];
		queue.onChanged((target) => changes.push(target));
		engine.uploads[0].events.onDone('node-0');
		await flush();
		expect(queue.tasks[0].status).toBe('done');

		// Its last bytes were already on the server when the cancel came.
		engine.uploads[1].finishedAs = 'node-1';
		await queue.cancelAll();
		expect(queue.tasks[1].status).toBe('done');
		expect(queue.tasks[1].loaded).toBe(queue.tasks[1].size);
		expect(queue.tasks[0].status).toBe('done');
		expect(queue.summary.done).toBe(2);
		expect(queue.tasks.filter((task) => task.status === 'cancelled')).toHaveLength(6);
		expect(changes.length).toBeGreaterThan(0);
	});

	it('keeps the page from closing while the server is still being asked to end the uploads', async () => {
		// Adapted ("clears the time left and the unload warning"): the warning is not lifted
		// at the click, it stays until every ending has been asked for.
		const { engine, queue } = setup();
		engine.hold = true;
		queue.enqueue(items(12), TARGET);
		const done = queue.cancelAll();
		await flush();
		expect(queue.summary.active).toBe(0);
		expect(queue.hasActive).toBe(true);
		for (let round = 0; round < 12; round++) {
			const upload = engine.uploads.find((u) => u.release);
			if (!upload) break;
			const release = upload.release;
			upload.release = null;
			release?.();
			await flush();
		}
		await done;
		expect(queue.hasActive).toBe(false);
	});

	it('does not cut a creation that carries the whole file: it ends by itself, and shows how', async () => {
		const { engine, queue } = setup();
		queue.enqueue(items(7), TARGET);
		engine.uploads[0].creating = true;
		engine.uploads[1].creating = true;
		await queue.cancelAll();
		// The others were ended and are cancelled; these two go on, and the page still warns.
		expect(queue.tasks.map((task) => task.status)).toEqual([
			'running',
			'running',
			...Array(5).fill('cancelled')
		]);
		expect(queue.hasActive).toBe(true);
		expect(engine.uploads[0].options).toEqual([{ letCreationFinish: true }]);
		expect(engine.uploads[2].options).toEqual([undefined]);

		engine.uploads[0].events.onDone('node-0');
		engine.uploads[1].events.onError({ kind: 'network', status: 0 });
		expect(queue.tasks[0].status).toBe('done');
		// A failure of what the person cancelled is a cancelled file, not an error.
		expect(queue.tasks[1].status).toBe('cancelled');
		expect(queue.tasks[1].failure).toBeNull();
		expect(queue.summary.done).toBe(1);
		expect(queue.hasActive).toBe(false);
	});

	it('never turns a file that was only waiting into a sent one', async () => {
		const { engine, queue } = setup();
		queue.enqueue(items(8), TARGET);
		await queue.cancelAll();
		// A waiting file has no upload: nothing can finish for it.
		expect(engine.uploads).toHaveLength(5);
		expect(queue.tasks[6].status).toBe('cancelled');
		expect(queue.summary.done).toBe(0);
	});

	it('clears the time left and the unload warning, and a new upload starts', async () => {
		const { engine, queue, clock } = setup();
		queue.enqueue(items(30), TARGET);
		for (let i = 0; i < 5; i++) {
			clock.now += 1000;
			engine.uploads[i].events.onProgress(5, 10);
		}
		expect(queue.hasActive).toBe(true);
		await queue.cancelAll();
		expect(queue.timeLeft).toBeNull();
		expect(queue.hasActive).toBe(false);

		queue.enqueue(items(2), TARGET);
		expect(engine.uploads).toHaveLength(7);
		expect(engine.uploads[5].started).toBe(true);
		expect(queue.summary.active).toBe(2);
	});

	it('keeps the failed ones failed and does nothing when nothing is left', async () => {
		const { engine, queue } = setup();
		queue.enqueue(items(2), TARGET);
		engine.uploads[0].events.onError({ kind: 'network', status: 0 });
		await queue.cancelAll();
		expect(queue.tasks.map((task) => task.status)).toEqual(['failed', 'cancelled']);
		await queue.cancelAll();
		expect(engine.uploads.map((u) => u.cancelCalls)).toEqual([0, 1]);
	});
});
