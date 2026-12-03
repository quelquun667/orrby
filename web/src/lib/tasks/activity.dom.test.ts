import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import type { Task } from '#lib/api/types.ts';

const listTasks = vi.hoisted(() => vi.fn());
vi.mock('#lib/api/index.ts', () => ({
	api: { listTasks, cancelTask: vi.fn(), retryTask: vi.fn() }
}));

const { activity } = await import('./activity.svelte.ts');

function task(id: number, state: Task['state']): Task {
	return {
		id,
		kind: 'test.fake',
		state,
		progress: 0.3,
		errorCode: null,
		createdAt: 0,
		startedAt: null,
		finishedAt: null,
		input: null,
		output: null
	};
}

let visibility: 'visible' | 'hidden' = 'visible';
function setVisibility(value: 'visible' | 'hidden'): void {
	visibility = value;
	document.dispatchEvent(new Event('visibilitychange'));
}

/** Lets the pending promise of a refresh settle (timers are faked, promises are not). */
const settle = async (ms = 0): Promise<void> => {
	await vi.advanceTimersByTimeAsync(ms);
};

describe('activity polling', () => {
	beforeEach(() => {
		vi.useFakeTimers();
		visibility = 'visible';
		vi.spyOn(document, 'visibilityState', 'get').mockImplementation(() => visibility);
		listTasks.mockReset();
	});
	afterEach(() => {
		activity.stop();
		vi.restoreAllMocks();
		vi.useRealTimers();
	});

	it('asks every 2 s while a task moves, and stops once it is done', async () => {
		listTasks
			.mockResolvedValueOnce({ tasks: [task(1, 'running')], cursor: 1 })
			.mockResolvedValueOnce({ tasks: [task(1, 'running')], cursor: 2 })
			.mockResolvedValue({ tasks: [task(1, 'done')], cursor: 3 });
		activity.start();
		await settle();
		expect(listTasks).toHaveBeenCalledTimes(1);
		await settle(2000);
		expect(listTasks).toHaveBeenCalledTimes(2);
		await settle(2000);
		expect(listTasks).toHaveBeenCalledTimes(3);
		await settle(60_000);
		expect(listTasks).toHaveBeenCalledTimes(3);
	});

	it('does not poll in a hidden tab, and looks again when the tab comes back', async () => {
		listTasks.mockResolvedValue({ tasks: [task(1, 'running')], cursor: 1 });
		activity.start();
		await settle();
		expect(listTasks).toHaveBeenCalledTimes(1);

		setVisibility('hidden');
		await settle(30_000);
		expect(listTasks).toHaveBeenCalledTimes(1);

		setVisibility('visible');
		await settle();
		expect(listTasks).toHaveBeenCalledTimes(2);
		await settle(2000);
		expect(listTasks).toHaveBeenCalledTimes(3);
	});

	it('does not poll when the tab hides while a look is on its way', async () => {
		let answer: (value: { tasks: Task[]; cursor: number }) => void = () => {};
		listTasks.mockReturnValueOnce(new Promise((resolve) => (answer = resolve)));
		activity.start();
		await settle();
		setVisibility('hidden');
		answer({ tasks: [task(1, 'running')], cursor: 1 });
		await settle(30_000);
		expect(listTasks).toHaveBeenCalledTimes(1);
	});

	it('shows a task queued elsewhere when the tab comes back, with nothing moving before', async () => {
		listTasks.mockResolvedValueOnce({ tasks: [], cursor: 0 });
		activity.start();
		await settle();
		await settle(30_000);
		expect(listTasks).toHaveBeenCalledTimes(1);

		listTasks.mockResolvedValueOnce({ tasks: [task(5, 'queued')], cursor: 5 });
		setVisibility('hidden');
		setVisibility('visible');
		await settle();
		expect(listTasks).toHaveBeenCalledTimes(2);
		expect(activity.tasks.map((t) => t.id)).toEqual([5]);
	});

	it('stops listening to the tab when it stops', async () => {
		listTasks.mockResolvedValue({ tasks: [], cursor: 0 });
		activity.start();
		await settle();
		activity.stop();
		setVisibility('hidden');
		setVisibility('visible');
		await settle();
		expect(listTasks).toHaveBeenCalledTimes(1);
	});

	it('retries a failed first look after 2 s, 4 s, 8 s, up to 60 s, and starts over after an answer', async () => {
		listTasks.mockRejectedValue(new Error('down'));
		activity.start();
		await settle();
		expect(listTasks).toHaveBeenCalledTimes(1);
		await settle(1999);
		expect(listTasks).toHaveBeenCalledTimes(1);
		await settle(1);
		expect(listTasks).toHaveBeenCalledTimes(2);
		await settle(3999);
		expect(listTasks).toHaveBeenCalledTimes(2);
		await settle(1);
		expect(listTasks).toHaveBeenCalledTimes(3);
		await settle(8000);
		expect(listTasks).toHaveBeenCalledTimes(4);
		await settle(16_000 + 32_000);
		expect(listTasks).toHaveBeenCalledTimes(6);
		await settle(59_999);
		expect(listTasks).toHaveBeenCalledTimes(6);
		await settle(1);
		expect(listTasks).toHaveBeenCalledTimes(7);

		listTasks.mockResolvedValueOnce({ tasks: [], cursor: 0 });
		await settle(60_000);
		expect(listTasks).toHaveBeenCalledTimes(8);
		await settle(120_000);
		expect(listTasks).toHaveBeenCalledTimes(8);
	});

	it('does not retry a failed look when nothing moves and an answer was seen', async () => {
		listTasks.mockResolvedValueOnce({ tasks: [task(1, 'done')], cursor: 1 });
		activity.start();
		await settle();
		listTasks.mockRejectedValue(new Error('down'));
		const done = activity.refresh();
		await settle();
		await done;
		await settle(120_000);
		expect(listTasks).toHaveBeenCalledTimes(2);
	});

	it('keeps retrying with a growing delay while a task is known to move', async () => {
		listTasks.mockResolvedValueOnce({ tasks: [task(1, 'running')], cursor: 1 });
		activity.start();
		await settle();
		listTasks.mockRejectedValue(new Error('down'));
		// The poll at 2 s fails (wait 2 s), the one at 4 s fails (wait 4 s), then 8 s.
		await settle(2000);
		expect(listTasks).toHaveBeenCalledTimes(2);
		await settle(2000);
		expect(listTasks).toHaveBeenCalledTimes(3);
		await settle(3999);
		expect(listTasks).toHaveBeenCalledTimes(3);
		await settle(1);
		expect(listTasks).toHaveBeenCalledTimes(4);
		await settle(7999);
		expect(listTasks).toHaveBeenCalledTimes(4);
		await settle(1);
		expect(listTasks).toHaveBeenCalledTimes(5);
	});
});
