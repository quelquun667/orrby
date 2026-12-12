import { describe, expect, it } from 'vitest';
import { ApiError } from '#lib/api/client.ts';
import type { CreateFolderRequest } from '#lib/api/types.ts';
import type { UploadItem, UploadTarget } from './contract.ts';
import type { EngineEvents, EngineHandle, EngineJob, UploadEngine } from './engine.ts';
import { MAX_CONCURRENT, UploadQueueState } from './queue.svelte.ts';

interface FakeUpload {
	job: EngineJob;
	events: EngineEvents;
	starts: number;
	pauses: number;
	cancelled: boolean;
	finished: boolean;
}

/** An engine that sends nothing: the test says what happens to each upload. */
class FakeEngine implements UploadEngine {
	uploads: FakeUpload[] = [];

	create(job: EngineJob, events: EngineEvents): EngineHandle {
		const upload: FakeUpload = {
			job,
			events: {
				...events,
				onDone: (nodeId) => {
					upload.finished = true;
					events.onDone(nodeId);
				},
				onError: (failure) => {
					upload.finished = true;
					events.onError(failure);
				}
			},
			starts: 0,
			pauses: 0,
			cancelled: false,
			finished: false
		};
		this.uploads.push(upload);
		return {
			start: () => void upload.starts++,
			pause: () => void upload.pauses++,
			cancel: async () => {
				upload.cancelled = true;
			}
		};
	}

	/** The uploads that were started and not paused or cancelled since. */
	get live(): FakeUpload[] {
		return this.uploads.filter((u) => u.starts > u.pauses && !u.cancelled && !u.finished);
	}

	named(name: string): FakeUpload {
		const found = this.uploads.find((u) => u.job.filename === name);
		if (!found) throw new Error(`no upload named ${name}`);
		return found;
	}
}

const TARGET: UploadTarget = { spaceId: 1, parentId: 'root-folder' };

function item(relativePath: string, size = 1000): UploadItem {
	const name = relativePath.split('/').at(-1) as string;
	return { file: new File([new Uint8Array(size)], name), relativePath };
}

function setup(
	options: { failFolder?: (name: string) => ApiError | undefined; gate?: Promise<void> } = {}
) {
	const engine = new FakeEngine();
	const folderCalls: CreateFolderRequest[] = [];
	const clock = { now: 0 };
	let counter = 0;
	const queue = new UploadQueueState({
		engine,
		// The tests count slots of 3; the default (MAX_CONCURRENT) is checked on its own.
		maxConcurrent: 3,
		now: () => clock.now,
		createFolder: async (request) => {
			folderCalls.push(request);
			await options.gate;
			const error = options.failFolder?.(request.name);
			if (error) throw error;
			return { id: `folder-${++counter}` };
		}
	});
	const changed: UploadTarget[] = [];
	queue.onChanged((target) => changed.push(target));
	return { engine, queue, folderCalls, changed, clock };
}

const flush = () => new Promise((resolve) => setTimeout(resolve, 0));

function statuses(queue: UploadQueueState): string[] {
	return queue.tasks.map((task) => task.status);
}

describe('concurrency', () => {
	it('sends at most 3 files at a time and starts the next when one ends', () => {
		const { engine, queue } = setup();
		queue.enqueue(
			['a', 'b', 'c', 'd', 'e'].map((name) => item(name)),
			TARGET
		);
		expect(MAX_CONCURRENT).toBe(5);
		expect(engine.live.map((u) => u.job.filename)).toEqual(['a', 'b', 'c']);
		expect(statuses(queue)).toEqual(['running', 'running', 'running', 'queued', 'queued']);

		engine.named('a').events.onDone(null);
		expect(engine.live.map((u) => u.job.filename)).toEqual(['b', 'c', 'd']);
		engine.named('b').events.onError({ kind: 'network', status: 0 });
		expect(engine.live.map((u) => u.job.filename)).toEqual(['c', 'd', 'e']);
		expect(statuses(queue)).toEqual(['done', 'failed', 'running', 'running', 'running']);
	});

	it('counts the files of several enqueue calls together', () => {
		const { engine, queue } = setup();
		queue.enqueue([item('a'), item('b')], TARGET);
		queue.enqueue([item('c'), item('d')], TARGET);
		expect(engine.live).toHaveLength(3);
		expect(queue.summary.active).toBe(4);
	});

	it('hands the engine the name, the space and the folder of each file', () => {
		const { engine, queue } = setup();
		queue.enqueue([item('a.txt')], TARGET);
		expect(engine.uploads[0].job).toMatchObject({
			filename: 'a.txt',
			spaceId: 1,
			parentId: 'root-folder'
		});
		const root = setup();
		root.queue.enqueue([item('b.txt')], { spaceId: 2, parentId: null });
		expect(root.engine.uploads[0].job).toMatchObject({ spaceId: 2, parentId: null });
	});
});

describe('folders with no file', () => {
	it('creates a dropped empty folder with nothing to upload', async () => {
		const { queue, folderCalls, changed } = setup();
		queue.enqueue([], TARGET, ['Empty']);
		await flush();
		expect(folderCalls).toEqual([
			{ spaceId: 1, parentId: 'root-folder', name: 'Empty', onConflict: 'rename' }
		]);
		expect(queue.tasks).toEqual([]);
		expect(changed).toEqual([{ spaceId: 1, parentId: 'root-folder' }]);
	});

	it('creates an empty subfolder under the renamed parent of the files', async () => {
		const { queue, folderCalls } = setup();
		queue.enqueue([item('Trip/a.jpg')], TARGET, ['Trip/Empty']);
		await flush();
		expect(folderCalls.map((c) => [c.name, c.parentId])).toEqual([
			['Trip', 'root-folder'],
			['Empty', 'folder-1']
		]);
	});

	it('tells the listeners when an empty folder cannot be created', async () => {
		const { queue } = setup({
			failFolder: () => new ApiError(501, 'not_implemented', 'no')
		});
		const failures: unknown[] = [];
		queue.onFolderFailed((failure) => failures.push(failure));
		queue.enqueue([], TARGET, ['Empty']);
		await flush();
		expect(failures).toHaveLength(1);
		expect(queue.tasks).toEqual([]);
	});
});

describe('folders', () => {
	// Owner's decision on #97: a file goes as soon as its own folder exists, it does not
	// wait for the rest of the tree (it used to wait for every folder of the drop).
	it('creates each folder once, and sends each file once its own folder exists', async () => {
		const { engine, queue, folderCalls } = setup();
		queue.enqueue(
			[item('Trip/2026/a.jpg'), item('Trip/2026/b.jpg'), item('Trip/c.jpg'), item('top.txt')],
			TARGET
		);
		// Only the file that needs no folder has started.
		expect(engine.uploads.map((u) => u.job.filename)).toEqual(['top.txt']);
		await flush();
		expect(folderCalls).toEqual([
			{ spaceId: 1, parentId: 'root-folder', name: 'Trip', onConflict: 'rename' },
			{ spaceId: 1, parentId: 'folder-1', name: '2026', onConflict: 'error' }
		]);
		// Three slots: top.txt needs no folder, Trip exists first (c.jpg), then 2026 (a.jpg).
		expect(engine.live.map((u) => [u.job.filename, u.job.parentId])).toEqual([
			['top.txt', 'root-folder'],
			['c.jpg', 'folder-1'],
			['a.jpg', 'folder-2']
		]);
		engine.named('c.jpg').events.onDone(null);
		expect(engine.named('b.jpg').job.parentId).toBe('folder-2');
	});

	it('keeps the files of a folder waiting while its folders are being created', async () => {
		let open!: () => void;
		const gate = new Promise<void>((resolve) => (open = resolve));
		const { engine, queue } = setup({ gate });
		queue.enqueue([item('Trip/a.jpg')], TARGET);
		queue.enqueue([item('other.txt')], TARGET);
		// Something else ends and frees a slot: the file of Trip must still wait.
		engine.named('other.txt').events.onDone(null);
		expect(engine.uploads.map((u) => u.job.filename)).toEqual(['other.txt']);
		open();
		await flush();
		expect(engine.named('a.jpg').job.parentId).toBe('folder-1');
	});

	it('tells the listeners about each folder created and each file done', async () => {
		const { engine, queue, changed } = setup();
		queue.enqueue([item('Trip/2026/a.jpg')], TARGET);
		await flush();
		expect(changed).toEqual([
			{ spaceId: 1, parentId: 'root-folder' },
			{ spaceId: 1, parentId: 'folder-1' }
		]);
		engine.named('a.jpg').events.onDone('node-1');
		expect(changed.at(-1)).toEqual({ spaceId: 1, parentId: 'folder-2' });
		expect(changed).toHaveLength(3);
	});

	it('stops telling a listener that unsubscribed, and survives one that throws', () => {
		const { engine, queue, changed } = setup();
		const stop = queue.onChanged(() => {
			throw new Error('boom');
		});
		queue.enqueue([item('a')], TARGET);
		engine.named('a').events.onDone(null);
		expect(changed).toHaveLength(1);
		stop();
	});

	it('fails the files of a folder that could not be created, with the reason', async () => {
		const { engine, queue } = setup({
			failFolder: (name) =>
				name === 'Trip'
					? new ApiError(413, 'quota_exceeded', 'The space is full')
					: undefined
		});
		queue.enqueue([item('Trip/a.jpg'), item('top.txt')], TARGET);
		await flush();
		expect(statuses(queue)).toEqual(['failed', 'running']);
		expect(queue.tasks[0].failure?.kind).toBe('quota');
		expect(engine.live.map((u) => u.job.filename)).toEqual(['top.txt']);
	});

	it('gives the subfolders the failure of their parent without trying them', async () => {
		const { queue, folderCalls } = setup({
			failFolder: () => new ApiError(404, 'not_found', 'gone')
		});
		queue.enqueue([item('A/B/c.txt')], TARGET);
		await flush();
		expect(folderCalls.map((call) => call.name)).toEqual(['A']);
		expect(queue.tasks[0]).toMatchObject({
			status: 'failed',
			failure: { kind: 'folder_gone' }
		});
	});

	it('creates the folders again on retry, then sends the file', async () => {
		let failing = true;
		const { engine, queue, folderCalls } = setup({
			failFolder: () => (failing ? new ApiError(0, 'network', 'down') : undefined)
		});
		queue.enqueue([item('A/b.txt')], TARGET);
		await flush();
		expect(queue.tasks[0].failure?.kind).toBe('network');
		failing = false;
		queue.retry(queue.tasks[0].id);
		await flush();
		expect(folderCalls).toHaveLength(2);
		expect(engine.live.map((u) => u.job.filename)).toEqual(['b.txt']);
	});
});

describe('state machine', () => {
	it('pauses a running file, frees its slot, and resumes it on the same upload', () => {
		const { engine, queue } = setup();
		queue.enqueue(
			['a', 'b', 'c', 'd'].map((name) => item(name)),
			TARGET
		);
		const [a] = queue.tasks;
		queue.pause(a.id);
		expect(a.status).toBe('paused');
		expect(engine.named('a').pauses).toBe(1);
		expect(engine.live.map((u) => u.job.filename)).toEqual(['b', 'c', 'd']);

		// All 3 slots are taken again: the resumed file waits its turn.
		queue.resume(a.id);
		expect(a.status).toBe('queued');
		engine.named('b').events.onDone(null);
		expect(a.status).toBe('running');
		expect(engine.uploads).toHaveLength(4);
		expect(engine.named('a').starts).toBe(2);
	});

	it('pauses a file that has not started, and starts it only once resumed', () => {
		const { engine, queue } = setup();
		queue.enqueue(
			['a', 'b', 'c', 'd'].map((name) => item(name)),
			TARGET
		);
		const d = queue.tasks[3];
		queue.pause(d.id);
		expect(d.status).toBe('paused');
		engine.named('a').events.onDone(null);
		expect(statuses(queue)).toEqual(['done', 'running', 'running', 'paused']);
		queue.resume(d.id);
		expect(d.status).toBe('running');
	});

	it('cancels a running file and asks the engine to forget it', () => {
		const { engine, queue } = setup();
		queue.enqueue(
			['a', 'b', 'c', 'd'].map((name) => item(name)),
			TARGET
		);
		queue.cancel(queue.tasks[0].id);
		expect(queue.tasks[0].status).toBe('cancelled');
		expect(engine.named('a').cancelled).toBe(true);
		expect(engine.live.map((u) => u.job.filename)).toEqual(['b', 'c', 'd']);
	});

	it('cancels a queued file without ever starting it', () => {
		const { engine, queue } = setup();
		queue.enqueue(
			['a', 'b', 'c', 'd'].map((name) => item(name)),
			TARGET
		);
		queue.cancel(queue.tasks[3].id);
		engine.named('a').events.onDone(null);
		expect(queue.tasks[3].status).toBe('cancelled');
		expect(engine.uploads.map((u) => u.job.filename)).toEqual(['a', 'b', 'c']);
	});

	it('ignores events that arrive after a pause or a cancel', () => {
		const { engine, queue } = setup();
		queue.enqueue([item('a'), item('b')], TARGET);
		queue.pause(queue.tasks[0].id);
		engine.named('a').events.onProgress(900, 1000);
		expect(queue.tasks[0].loaded).toBe(0);
		queue.cancel(queue.tasks[1].id);
		engine.named('b').events.onError({ kind: 'network', status: 0 });
		expect(queue.tasks[1].status).toBe('cancelled');
		expect(queue.tasks[1].failure).toBeNull();
	});

	it('keeps done files done and does not pause, resume or cancel them', () => {
		const { engine, queue } = setup();
		queue.enqueue([item('a')], TARGET);
		engine.named('a').events.onDone(null);
		const [a] = queue.tasks;
		queue.pause(a.id);
		queue.resume(a.id);
		queue.cancel(a.id);
		queue.retry(a.id);
		expect(a.status).toBe('done');
		expect(a.loaded).toBe(a.size);
	});

	it('fails with the reason, then retries on a new upload', () => {
		const { engine, queue } = setup();
		queue.enqueue([item('a')], TARGET);
		engine.named('a').events.onProgress(400, 1000);
		engine.named('a').events.onError({ kind: 'quota', status: 413 });
		const [a] = queue.tasks;
		expect(a).toMatchObject({ status: 'failed', failure: { kind: 'quota' }, speed: 0 });
		queue.retry(a.id);
		expect(a).toMatchObject({ status: 'running', failure: null, loaded: 0 });
		expect(engine.uploads).toHaveLength(2);
		engine.uploads[1].events.onDone(null);
		expect(a.status).toBe('done');
	});

	it('shows that the network failed while the engine retries, until progress comes back', () => {
		const { engine, queue } = setup();
		queue.enqueue([item('a')], TARGET);
		engine.named('a').events.onRetrying();
		expect(queue.tasks[0].retrying).toBe(true);
		engine.named('a').events.onProgress(10, 1000);
		expect(queue.tasks[0].retrying).toBe(false);
	});

	it('shows "finalizing" while the server finishes the file, then done, never failed', () => {
		const { engine, queue } = setup();
		queue.enqueue([item('a')], TARGET);
		engine.named('a').events.onProgress(1000, 1000);
		engine.named('a').events.onFinalizing?.();
		expect(queue.tasks[0]).toMatchObject({ status: 'running', finalizing: true, speed: 0 });
		engine.named('a').events.onDone('node-1');
		expect(queue.tasks[0]).toMatchObject({ status: 'done', finalizing: false });
	});

	it('clears finished rows only', () => {
		const { engine, queue } = setup();
		queue.enqueue(
			['a', 'b', 'c'].map((name) => item(name)),
			TARGET
		);
		engine.named('a').events.onDone(null);
		engine.named('b').events.onError({ kind: 'unknown', status: 500 });
		expect(queue.hasActive).toBe(true);
		expect(queue.hasFinished).toBe(true);
		queue.clear(queue.tasks[2].id);
		expect(queue.tasks).toHaveLength(3);
		queue.clearFinished();
		expect(statuses(queue)).toEqual(['running']);
		expect(queue.hasFinished).toBe(false);
	});

	it('has nothing active once everything is done or failed', () => {
		const { engine, queue } = setup();
		queue.enqueue([item('a')], TARGET);
		expect(queue.hasActive).toBe(true);
		engine.named('a').events.onDone(null);
		expect(queue.hasActive).toBe(false);
	});
});

describe('speed', () => {
	it('shows the speed and time left, refreshed every half second at most', () => {
		const { engine, queue, clock } = setup();
		queue.enqueue([item('a', 10_000)], TARGET);
		const events = engine.named('a').events;
		const [a] = queue.tasks;
		clock.now = 1000;
		events.onProgress(0, 10_000);
		clock.now = 2000;
		events.onProgress(2000, 10_000);
		expect(a.speed).toBe(2000);
		expect(a.remaining).toBe(4);
		clock.now = 2200;
		events.onProgress(9000, 10_000);
		expect(a.loaded).toBe(9000);
		expect(a.speed).toBe(2000);
	});
});
