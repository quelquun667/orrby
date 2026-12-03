import { describe, expect, it } from 'vitest';
import { ApiError } from '#lib/api/client.ts';
import type { CreateFolderRequest } from '#lib/api/types.ts';
import type { UploadItem, UploadTarget } from './contract.ts';
import type { EngineEvents, EngineHandle, EngineJob, UploadEngine } from './engine.ts';
import { FOLDER_CONCURRENCY, UploadQueueState } from './queue.svelte.ts';

/*
 * Folders of a drop are created in parallel (siblings together, a child as
 * soon as its parent exists) and a file goes as soon as its own folder exists.
 */

class FakeEngine implements UploadEngine {
	jobs: { job: EngineJob; events: EngineEvents }[] = [];
	create(job: EngineJob, events: EngineEvents): EngineHandle {
		this.jobs.push({ job, events });
		return { start: () => {}, pause: () => {}, cancel: async () => {} };
	}
	get names(): string[] {
		return this.jobs.map((entry) => entry.job.filename);
	}
}

/** A createFolder the test settles by hand, folder by folder. */
function harness(maxConcurrent = 3) {
	const engine = new FakeEngine();
	const pending = new Map<
		string,
		{ request: CreateFolderRequest; ok(id: string): void; fail(error: ApiError): void }
	>();
	const order: string[] = [];
	let inFlight = 0;
	let peak = 0;
	let counter = 0;
	const queue = new UploadQueueState({
		engine,
		maxConcurrent,
		createFolder: (request) =>
			new Promise((resolve, reject) => {
				order.push(request.name);
				inFlight++;
				peak = Math.max(peak, inFlight);
				pending.set(request.name, {
					request,
					ok: (id = `folder-${++counter}`) => {
						inFlight--;
						pending.delete(request.name);
						resolve({ id });
					},
					fail: (error) => {
						inFlight--;
						pending.delete(request.name);
						reject(error);
					}
				});
			})
	});
	return {
		engine,
		queue,
		pending,
		order,
		get peak() {
			return peak;
		},
		get inFlight() {
			return inFlight;
		}
	};
}

const TARGET: UploadTarget = { spaceId: 1, parentId: 'root' };
const flush = () => new Promise((resolve) => setTimeout(resolve, 0));

function item(path: string): UploadItem {
	const name = path.split('/').at(-1) as string;
	return { file: new File([new Uint8Array(10)], name), relativePath: path };
}

describe('parallel folders', () => {
	it('asks for the sibling folders together, up to the limit, and the rest as they finish', async () => {
		const h = harness();
		const names = Array.from({ length: 10 }, (_, i) => `d${i}`);
		h.queue.enqueue(
			names.map((name) => item(`${name}/f.txt`)),
			TARGET
		);
		expect(h.order).toEqual(names.slice(0, FOLDER_CONCURRENCY));
		expect(FOLDER_CONCURRENCY).toBeGreaterThan(1);
		h.pending.get('d0')!.ok('id-0');
		await flush();
		expect(h.order).toHaveLength(FOLDER_CONCURRENCY + 1);
		// Settle whatever is asked until none is left.
		while (h.pending.size > 0) {
			for (const entry of [...h.pending.values()]) entry.ok(`id-${entry.request.name}`);
			await flush();
		}
		expect(h.order).toEqual(names);
		expect(h.peak).toBe(FOLDER_CONCURRENCY);
	});

	it('does not ask for a folder before its parent exists', async () => {
		const h = harness();
		h.queue.enqueue([item('A/B/C/f.txt'), item('X/g.txt')], TARGET);
		expect(h.order).toEqual(['A', 'X']);
		h.pending.get('A')!.ok('id-a');
		await flush();
		expect(h.order).toEqual(['A', 'X', 'B']);
		expect(h.pending.get('B')!.request.parentId).toBe('id-a');
		h.pending.get('B')!.ok('id-b');
		await flush();
		expect(h.pending.get('C')!.request.parentId).toBe('id-b');
	});

	it('sends a file while the folders of other files are still being created', async () => {
		const h = harness();
		h.queue.enqueue([item('Fast/a.txt'), item('Slow/b.txt'), item('top.txt')], TARGET);
		// A file with no folder needs nothing: it goes at once.
		expect(h.engine.names).toEqual(['top.txt']);
		h.pending.get('Fast')!.ok('id-fast');
		await flush();
		expect(h.engine.names).toEqual(['top.txt', 'a.txt']);
		expect(h.engine.jobs[1].job.parentId).toBe('id-fast');
		expect(h.queue.tasks.find((task) => task.name === 'b.txt')?.status).toBe('queued');
		h.pending.get('Slow')!.ok('id-slow');
		await flush();
		expect(h.engine.names).toEqual(['top.txt', 'a.txt', 'b.txt']);
		expect(h.engine.jobs[2].job.parentId).toBe('id-slow');
	});

	it('creates the 40 x 7 folders of a deep drop in 7 rounds, not 280 in series', async () => {
		const h = harness();
		// 40 top folders, each with a chain of 6 more below it: 7 levels, 280 folders (names
		// are unique because the harness keys its pending requests by name).
		const items = Array.from({ length: 40 }, (_, d) =>
			item(`t${d}/a${d}/b${d}/c${d}/d${d}/e${d}/f${d}/file${d}.txt`)
		);
		h.queue.enqueue(items, TARGET);
		let rounds = 0;
		let created = 0;
		while (h.pending.size > 0) {
			rounds++;
			for (const entry of [...h.pending.values()]) {
				created++;
				entry.ok(`id-${created}`);
			}
			await flush();
		}
		expect(created).toBe(40 * 7);
		// Each round settles at most 6 folders: far fewer rounds than one per folder level
		// times 40 siblings would need in series (280), and never more than 6 asked at once.
		expect(h.peak).toBeLessThanOrEqual(FOLDER_CONCURRENCY);
		expect(rounds).toBeLessThan(280 / 2);
		// Three files are sending (the limit); the other 37 wait for a slot, none failed.
		expect(h.engine.names).toHaveLength(3);
		expect(h.queue.tasks.filter((task) => task.status === 'failed')).toHaveLength(0);
	});
});

describe('failures with parallel folders', () => {
	it('fails what is below a failed folder, and only that', async () => {
		const h = harness();
		h.queue.enqueue([item('Bad/Child/a.txt'), item('Good/b.txt')], TARGET);
		h.pending.get('Bad')!.fail(new ApiError(413, 'quota_exceeded', 'full'));
		h.pending.get('Good')!.ok('id-good');
		await flush();
		const [a, b] = h.queue.tasks;
		expect(a.status).toBe('failed');
		expect(a.failure?.kind).toBe('quota');
		expect(h.order).toEqual(['Bad', 'Good']);
		expect(b.status).toBe('running');
	});

	it('fails a file resumed after its folder failed instead of sending it to the root', async () => {
		const h = harness();
		h.queue.enqueue([item('Bad/a.txt'), item('Good/b.txt')], TARGET);
		const a = h.queue.tasks[0];
		h.queue.pause(a.id);
		h.pending.get('Bad')!.fail(new ApiError(404, 'not_found', 'gone'));
		h.pending.get('Good')!.ok('id-good');
		await flush();
		expect(a.status).toBe('paused');
		h.queue.resume(a.id);
		expect(a.status).toBe('failed');
		expect(a.failure?.kind).toBe('folder_gone');
		expect(h.engine.names).toEqual(['b.txt']);
	});

	it('retries only the failed folder, then sends its file', async () => {
		const h = harness();
		h.queue.enqueue([item('A/a.txt'), item('B/b.txt')], TARGET);
		h.pending.get('A')!.fail(new ApiError(0, 'network', 'down'));
		h.pending.get('B')!.ok('id-b');
		await flush();
		expect(h.queue.tasks[0].status).toBe('failed');
		h.queue.retry(h.queue.tasks[0].id);
		expect(h.order).toEqual(['A', 'B', 'A']);
		h.pending.get('A')!.ok('id-a');
		await flush();
		expect(h.engine.names).toEqual(['b.txt', 'a.txt']);
		expect(h.engine.jobs[1].job.parentId).toBe('id-a');
	});

	it('stops asking for folders once every file of the drop was cancelled', async () => {
		const h = harness();
		const names = Array.from({ length: 10 }, (_, i) => `d${i}`);
		const ids = h.queue.enqueue(
			names.map((name) => item(`${name}/f.txt`)),
			TARGET
		);
		for (const id of ids) h.queue.cancel(id);
		for (const name of names) h.pending.get(name)?.ok(`id-${name}`);
		await flush();
		expect(h.order).toHaveLength(FOLDER_CONCURRENCY);
		expect(h.engine.names).toEqual([]);
	});
});

describe('failures and retries inside a drop', () => {
	it('retry runs only what is missing: a stale failure does not fail a queued file', async () => {
		const h = harness();
		h.queue.enqueue(
			['a1', 'a2', 'a3', 'a4'].map((name) => item(`A/${name}.txt`)),
			TARGET
		);
		h.pending.get('A')!.fail(new ApiError(0, 'network', 'down'));
		await flush();
		expect(h.queue.tasks.map((task) => task.status)).toEqual([
			'failed',
			'failed',
			'failed',
			'failed'
		]);
		for (const task of [...h.queue.tasks]) h.queue.retry(task.id);
		h.pending.get('A')!.ok('id-a');
		await flush();
		// Three slots: three files go, the fourth waits its turn and is not failed.
		expect(h.queue.tasks.map((task) => task.status)).toEqual([
			'running',
			'running',
			'running',
			'queued'
		]);
		expect(h.queue.tasks[3].failure).toBeNull();
	});

	it('fails the files under a failed folder at once, without waiting for the rest of the drop', async () => {
		const h = harness();
		h.queue.enqueue([item('Bad/Child/a.txt'), item('Slow/b.txt')], TARGET);
		h.pending.get('Bad')!.fail(new ApiError(0, 'network', 'down'));
		await flush();
		// "Slow" is still being created: the drop is not over, yet the failure shows.
		expect(h.pending.has('Slow')).toBe(true);
		const [a, b] = h.queue.tasks;
		expect(a.status).toBe('failed');
		expect(b.status).toBe('queued');
		// And the failed file can be retried right away.
		h.queue.retry(a.id);
		expect(a.status).toBe('queued');
		h.pending.get('Slow')!.ok('id-slow');
		await flush();
		expect(h.order).toEqual(['Bad', 'Slow', 'Bad']);
		h.pending.get('Bad')!.ok('id-bad');
		await flush();
		h.pending.get('Child')!.ok('id-child');
		await flush();
		expect(h.engine.names).toEqual(['b.txt', 'a.txt']);
	});

	it('does not fail again a file retried under an older failure when another folder fails', async () => {
		const h = harness();
		h.queue.enqueue([item('A/a.txt'), item('B/b.txt'), item('C/c.txt')], TARGET);
		h.pending.get('A')!.fail(new ApiError(0, 'network', 'down'));
		await flush();
		const a = h.queue.tasks[0];
		expect(a.status).toBe('failed');
		// Retried while B and C are still being created.
		h.queue.retry(a.id);
		h.pending.get('B')!.fail(new ApiError(0, 'network', 'down'));
		await flush();
		expect(a.status).toBe('queued');
		expect(h.queue.tasks[1].status).toBe('failed');
	});

	it('forgets the failure of a folder once a retry created it, so it is not announced again', async () => {
		const h = harness();
		const announced: unknown[] = [];
		h.queue.onFolderFailed((failure) => announced.push(failure));
		h.queue.enqueue([item('X/x.txt')], TARGET, ['Empty']);
		h.pending.get('X')!.fail(new ApiError(0, 'network', 'down'));
		h.pending.get('Empty')!.fail(new ApiError(0, 'network', 'down'));
		await flush();
		expect(announced).toHaveLength(1);
		h.queue.retry(h.queue.tasks[0].id);
		h.pending.get('X')!.ok('id-x');
		h.pending.get('Empty')!.ok('id-empty');
		await flush();
		// Both exist now: the second pass has nothing to announce.
		expect(announced).toHaveLength(1);
		expect(h.engine.names).toEqual(['x.txt']);
	});

	it('a throwing engine is not a failure of the folder that exists', async () => {
		const engine = new FakeEngine();
		const create = engine.create.bind(engine);
		engine.create = (job, events) => {
			if (job.filename === 'a1.txt') throw new Error('boom');
			return create(job, events);
		};
		const pending = new Map<string, (id: string) => void>();
		const queue = new UploadQueueState({
			engine,
			maxConcurrent: 3,
			createFolder: (request) =>
				new Promise((resolve) => pending.set(request.name, (id) => resolve({ id })))
		});
		queue.enqueue([item('A/a1.txt'), item('A/a2.txt'), item('B/b.txt')], TARGET);
		pending.get('A')!('id-a');
		await flush();
		pending.get('B')!('id-b');
		await flush();
		const statuses = queue.tasks.map((task) => [task.name, task.status, task.failure]);
		// Nothing recorded against folder A: its other file is not failed with it.
		expect(statuses.find(([name]) => name === 'a2.txt')?.[2]).toBeNull();
		expect(statuses.find(([name]) => name === 'a2.txt')?.[1]).not.toBe('failed');
		expect(statuses.find(([name]) => name === 'b.txt')?.[2]).toBeNull();
	});
});
