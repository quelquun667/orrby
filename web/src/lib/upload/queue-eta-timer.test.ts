import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import type { UploadItem, UploadTarget } from './contract.ts';
import type { EngineEvents, EngineHandle, EngineJob, UploadEngine } from './engine.ts';
import { UploadQueueState } from './queue.svelte.ts';

/*
 * The time left for the whole queue, on a clock the test moves: it is looked
 * at every second (so a network that stopped is noticed), it is hidden after
 * 10 s with no byte, and clearing the finished rows does not start it over.
 */

class FakeEngine implements UploadEngine {
	events: EngineEvents[] = [];
	create(_job: EngineJob, events: EngineEvents): EngineHandle {
		this.events.push(events);
		return { start: () => {}, pause: () => {}, cancel: async () => {} };
	}
}

const TARGET: UploadTarget = { spaceId: 1, parentId: 'root' };
const SIZE = 100_000;

function items(count: number): UploadItem[] {
	return Array.from({ length: count }, (_, i) => ({
		file: new File([new Uint8Array(SIZE)], `f${i}.bin`),
		relativePath: `f${i}.bin`
	}));
}

beforeEach(() => {
	vi.useFakeTimers();
	vi.setSystemTime(1_000_000);
});

afterEach(() => {
	vi.useRealTimers();
});

/** Files sending 1,000 bytes a second each, seen for `seconds` seconds. */
function sending(seconds: number, count = 2) {
	const engine = new FakeEngine();
	const queue = new UploadQueueState({ engine, createFolder: async () => ({ id: 'f' }) });
	queue.enqueue(items(count), TARGET);
	let loaded = 0;
	const tick = () => {
		vi.advanceTimersByTime(1000);
		loaded += 1000;
		engine.events.forEach((events) => events.onProgress(loaded, SIZE));
	};
	for (let i = 0; i < seconds; i++) tick();
	return { engine, queue, tick, progress: () => loaded };
}

describe('the time left of the whole queue', () => {
	it('appears once the rate is measured', () => {
		const { queue, tick } = sending(3);
		expect(queue.timeLeft).toBeNull();
		tick();
		tick();
		expect(queue.timeLeft).not.toBeNull();
	});

	it('is hidden after 10 s without a byte, with no event at all, and back with the next byte', () => {
		const { engine, queue, progress } = sending(6);
		expect(queue.timeLeft).not.toBeNull();
		// The network is down: no progress event comes, only the clock moves.
		vi.advanceTimersByTime(9000);
		expect(queue.timeLeft).not.toBeNull();
		vi.advanceTimersByTime(2000);
		expect(queue.timeLeft).toBeNull();
		// A byte comes back (the time is looked at again within the second).
		vi.advanceTimersByTime(600);
		engine.events.forEach((events) => events.onProgress(progress() + 1000, SIZE));
		expect(queue.timeLeft).not.toBeNull();
	});

	it('stops looking at the clock once nothing is sending', () => {
		const { queue } = sending(6);
		expect(vi.getTimerCount()).toBeGreaterThan(0);
		void queue.cancelAll();
		expect(vi.getTimerCount()).toBe(0);
	});

	it('is not started over by clearing the finished rows while others send', () => {
		const { engine, queue, tick } = sending(2, 4);
		// Two files end; the two others go on.
		engine.events[0].onDone('n0');
		engine.events[1].onDone('n1');
		tick();
		tick();
		tick();
		expect(queue.timeLeft).not.toBeNull();
		queue.clearFinished();
		expect(queue.tasks).toHaveLength(2);
		tick();
		// What was sent is what counts, not the rows left: the measure goes on.
		expect(queue.timeLeft).not.toBeNull();
	});
});
