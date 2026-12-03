import { describe, expect, it } from 'vitest';
import type { EngineEvents, EngineHandle, EngineJob, UploadEngine } from './engine.ts';
import {
	canRetryDrop,
	coolDownMs,
	DROP_CONCURRENT,
	dropReasonOf,
	DropQueueState
} from './drop-queue.svelte.ts';
import { classifyFailure } from './failure.ts';

interface FakeUpload {
	job: EngineJob;
	events: EngineEvents;
	starts: number;
	cancelled: boolean;
}

class FakeEngine implements UploadEngine {
	uploads: FakeUpload[] = [];

	create(job: EngineJob, events: EngineEvents): EngineHandle {
		const upload: FakeUpload = { job, events, starts: 0, cancelled: false };
		this.uploads.push(upload);
		return {
			start: () => void upload.starts++,
			pause: () => {},
			cancel: async () => {
				upload.cancelled = true;
			}
		};
	}

	named(name: string): FakeUpload {
		const found = this.uploads.filter((u) => u.job.filename === name).at(-1);
		if (!found) throw new Error(`no upload named ${name}`);
		return found;
	}
}

const file = (name: string, size = 100) => new File([new Uint8Array(size)], name);

function setup(options: { maxFileBytes?: number | null; filesLeft?: number | null } = {}) {
	const engine = new FakeEngine();
	const queue = new DropQueueState({
		engine,
		endpoint: '/api/v1/public/tok/upload',
		maxFileBytes: options.maxFileBytes ?? null,
		filesLeft: options.filesLeft ?? null
	});
	return { engine, queue };
}

describe('dropReasonOf', () => {
	it('says in the visitor terms what the engine reported', () => {
		expect(dropReasonOf(classifyFailure(413, 'too_large'))).toBe('too_large');
		expect(dropReasonOf(classifyFailure(413, 'quota_exceeded'))).toBe('quota');
		expect(dropReasonOf(classifyFailure(413))).toBe('quota');
		expect(dropReasonOf(classifyFailure(404, 'link_unavailable'))).toBe('gone');
		expect(dropReasonOf(classifyFailure(404, 'link_unavailable', true))).toBe('gone');
		expect(dropReasonOf(classifyFailure(403))).toBe('gone');
		expect(dropReasonOf(classifyFailure(404, undefined, true))).toBe('expired');
		expect(dropReasonOf(classifyFailure(429, 'rate_limited'))).toBe('busy');
		expect(dropReasonOf(classifyFailure(0, 'network'))).toBe('network');
		expect(dropReasonOf(classifyFailure(500))).toBe('other');
	});

	it('offers "try again" except for a file the link refuses or a link that stopped', () => {
		expect(canRetryDrop('too_large')).toBe(false);
		expect(canRetryDrop('gone')).toBe(false);
		expect(canRetryDrop('limit')).toBe(false);
		for (const reason of ['quota', 'expired', 'busy', 'network', 'other'] as const) {
			expect(canRetryDrop(reason)).toBe(true);
		}
	});
});

describe('sending', () => {
	it('sends each file to the link with the name the visitor gave, and says when it is done', () => {
		const { engine, queue } = setup();
		queue.add([file('a.txt', 200)], 'Alex');
		const upload = engine.named('a.txt');
		expect(upload.job.drop).toEqual({
			endpoint: '/api/v1/public/tok/upload',
			uploaderName: 'Alex'
		});
		expect(upload.starts).toBe(1);
		upload.events.onProgress(100, 200);
		expect(queue.items[0]).toMatchObject({ status: 'running', loaded: 100 });
		upload.events.onDone(null);
		expect(queue.items[0]).toMatchObject({ status: 'done', loaded: 200, reason: null });
	});

	it('sends a few files at once and starts the next when one ends', () => {
		const { engine, queue } = setup();
		const names = ['a', 'b', 'c', 'd', 'e'];
		queue.add(
			names.map((n) => file(n)),
			''
		);
		expect(engine.uploads).toHaveLength(DROP_CONCURRENT);
		engine.named('a').events.onDone(null);
		expect(engine.uploads).toHaveLength(DROP_CONCURRENT + 1);
		expect(queue.items.map((i) => i.status)).toEqual([
			'done',
			'running',
			'running',
			'running',
			'queued'
		]);
	});

	it('reports the retries and the finishing of the engine', () => {
		const { engine, queue } = setup();
		queue.add([file('a')], '');
		const { events } = engine.named('a');
		events.onRetrying();
		expect(queue.items[0].retrying).toBe(true);
		events.onProgress(10, 100);
		expect(queue.items[0].retrying).toBe(false);
		events.onFinalizing?.();
		expect(queue.items[0].finalizing).toBe(true);
	});
});

describe('what the link refuses', () => {
	it('refuses a file over the size limit without sending it', () => {
		const { engine, queue } = setup({ maxFileBytes: 150 });
		queue.add([file('big', 151), file('ok', 150)], '');
		expect(queue.items[0]).toMatchObject({ status: 'failed', reason: 'too_large' });
		expect(engine.uploads.map((u) => u.job.filename)).toEqual(['ok']);
	});

	it('takes no more files than the link has left, and gives a slot back when a file fails', () => {
		const { engine, queue } = setup({ filesLeft: 2 });
		queue.add([file('a'), file('b'), file('c')], '');
		expect(queue.items[2]).toMatchObject({ status: 'failed', reason: 'limit' });
		expect(queue.left).toBe(0);
		engine.named('a').events.onError(classifyFailure(0, 'network'));
		expect(queue.left).toBe(1);
		queue.retry(queue.items[0].id);
		expect(queue.items[0].status).toBe('running');
		expect(queue.left).toBe(0);
		// The refused third is not retried: its reason is the link's, not the network.
		queue.retry(queue.items[2].id);
		expect(queue.items[2].status).toBe('failed');
	});

	it('stops everything when the link stops working on the way', () => {
		const { engine, queue } = setup();
		queue.add([file('a'), file('b'), file('c'), file('d'), file('e')], '');
		engine.named('a').events.onError(classifyFailure(404, 'link_unavailable'));
		expect(queue.gone).toBe(true);
		// The file that waited for a slot is not sent, and says why.
		expect(queue.items[4]).toMatchObject({ status: 'failed', reason: 'gone' });
		expect(engine.uploads).toHaveLength(DROP_CONCURRENT);
		queue.add([file('f')], '');
		expect(queue.items[5]).toMatchObject({ status: 'failed', reason: 'gone' });
		expect(engine.uploads).toHaveLength(DROP_CONCURRENT);
	});
});

describe('a link that stopped stays stopped', () => {
	it('is still gone when the failed rows are closed, and refuses new files', () => {
		const { engine, queue } = setup();
		queue.add([file('a'), file('b')], '');
		engine.named('a').events.onError(classifyFailure(404, 'link_unavailable'));
		for (const item of [...queue.items]) queue.remove(item.id);
		expect(queue.items).toHaveLength(0);
		expect(queue.gone).toBe(true);
		queue.add([file('c')], '');
		expect(queue.items[0]).toMatchObject({ status: 'failed', reason: 'gone' });
		expect(engine.uploads.map((u) => u.job.filename)).not.toContain('c');
	});

	it('is still gone after "clear"', () => {
		const { engine, queue } = setup();
		queue.add([file('a')], '');
		engine.named('a').events.onError(classifyFailure(404, 'link_unavailable', true));
		queue.clearFinished();
		expect(queue.gone).toBe(true);
	});
});

describe('the pace of the retries after a 429', () => {
	it('reads Retry-After within 1 second and 10 minutes, and 30 seconds without it', () => {
		expect(coolDownMs('90')).toBe(90_000);
		expect(coolDownMs('0')).toBe(1000);
		expect(coolDownMs('999999')).toBe(10 * 60 * 1000);
		expect(coolDownMs(undefined)).toBe(30_000);
		expect(coolDownMs('soon')).toBe(30_000);
	});
});

describe('retry, cancel and clear', () => {
	it('starts a failed file again from the same engine, which resumes it', () => {
		const { engine, queue } = setup();
		queue.add([file('a')], 'Alex');
		engine.named('a').events.onError(classifyFailure(0, 'network'));
		expect(queue.items[0]).toMatchObject({ status: 'failed', reason: 'network' });
		queue.retry(queue.items[0].id);
		expect(engine.uploads).toHaveLength(2);
		expect(engine.uploads[1].job.drop?.uploaderName).toBe('Alex');
		expect(queue.items[0]).toMatchObject({ status: 'running', reason: null, loaded: 0 });
	});

	it('cancels a file on its way and forgets it', () => {
		const { engine, queue } = setup();
		queue.add([file('a'), file('b')], '');
		queue.remove(queue.items[0].id);
		expect(engine.named('a').cancelled).toBe(true);
		expect(queue.items.map((i) => i.name)).toEqual(['b']);
		// What it said after being cancelled changes nothing.
		engine.named('a').events.onError(classifyFailure(0, 'network'));
		expect(queue.items.map((i) => i.name)).toEqual(['b']);
	});

	it('keeps a file that is done in the list and clears the finished ones on request', () => {
		const { engine, queue } = setup();
		queue.add([file('a'), file('b')], '');
		engine.named('a').events.onDone(null);
		queue.remove(queue.items[0].id);
		expect(queue.items).toHaveLength(2);
		queue.clearFinished();
		expect(queue.items.map((i) => i.name)).toEqual(['b']);
	});

	it('says whether closing the page would lose something', () => {
		const { engine, queue } = setup();
		expect(queue.active).toBe(false);
		queue.add([file('a')], '');
		expect(queue.active).toBe(true);
		engine.named('a').events.onDone(null);
		expect(queue.active).toBe(false);
	});
});
