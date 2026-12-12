import { ApiError } from './client.ts';
import type { CopyReport, Task, TaskNode, TasksResponse } from './types.ts';

/*
 * The task queue in `npm run dev:mock` (#228). Empty, unless the address has
 * `&tasks=demo`: then a conversion runs (a little further at each poll), one
 * failed and one is done, so the Activity panel can be seen without a real
 * task kind.
 */

function demoTasks(now: number): Task[] {
	const base = { kind: 'convert.image', createdAt: now - 60_000, startedAt: now - 50_000 };
	const copy = {
		...base,
		kind: 'files.copy',
		input: null,
		output: null,
		finishedAt: now - 10_000
	};
	const head = {
		items: [],
		skipped: [],
		more: 0,
		spaceId: 1,
		planned: 2500,
		count: 1,
		source: 'Gros'
	};
	return [
		// 1.8 (#98): a copy done, one cancelled before its first chunk, one a restart cut.
		{
			...copy,
			id: 6,
			state: 'done',
			progress: 1,
			errorCode: null,
			result: {
				...head,
				copied: 2500,
				bytes: 75_700_000,
				items: [{ id: 'demo-big', name: 'Gros (6)' }]
			}
		},
		{
			...copy,
			id: 5,
			state: 'cancelled',
			progress: 0.02,
			errorCode: null,
			result: { ...head, copied: 0, bytes: 0 }
		},
		{
			...copy,
			id: 4,
			state: 'failed',
			progress: 0.76,
			errorCode: 'interrupted',
			result: { ...head, copied: 1900, bytes: 57_500_000, kept: ['Gros (2)'] }
		},
		{
			...base,
			id: 3,
			state: 'running',
			progress: 0.42,
			errorCode: null,
			finishedAt: null,
			input: { id: 'demo-video', name: 'Vacances 2026.mov', parentId: null, spaceId: 1 },
			output: null
		},
		{
			...base,
			id: 2,
			state: 'failed',
			progress: 0.1,
			errorCode: 'failed',
			finishedAt: now - 30_000,
			input: { id: 'demo-sound', name: 'Interview.flac', parentId: null, spaceId: 1 },
			output: null
		},
		{
			...base,
			id: 1,
			state: 'done',
			progress: 1,
			errorCode: null,
			finishedAt: now - 20_000,
			input: { id: 'demo-photo', name: 'Plage.png', parentId: null, spaceId: 1 },
			output: { id: 'demo-photo-webp', name: 'Plage.webp', parentId: null, spaceId: 1 }
		}
	];
}

class MockTasks {
	#tasks: Task[] | null = null;

	get #all(): Task[] {
		if (this.#tasks === null) {
			const demo = new URLSearchParams(globalThis.location?.search).get('tasks') === 'demo';
			this.#tasks = demo ? demoTasks(Date.now()) : [];
		}
		return this.#tasks;
	}

	/** 1.3 (account/data/mock.ts): a task another mock queues (an import); returns its id. */
	add(task: Omit<Task, 'id'>): number {
		const id = Math.max(0, ...this.#all.map((t) => t.id)) + 1;
		this.#all.push({ ...task, id });
		return id;
	}

	/** Called when a queued copy ends: makes its nodes, returns its report. */
	#copies = new Map<number, () => CopyReport>();

	/**
	 * 1.8 (#98): a large copy, a `files.copy` task. It moves a third more at each poll;
	 * its nodes are made when it ends, all at once, as the server shows a copy only whole.
	 */
	queueCopy(input: TaskNode, output: TaskNode | null, finish: () => CopyReport): Task {
		const now = Date.now();
		const id = this.add({
			kind: 'files.copy',
			state: 'running',
			progress: 0,
			errorCode: null,
			createdAt: now,
			startedAt: now,
			finishedAt: null,
			input,
			output
		});
		this.#copies.set(id, finish);
		return structuredClone(this.#find(id));
	}

	#find(id: number): Task {
		const task = this.#all.find((t) => t.id === id);
		if (!task) throw new ApiError(404, 'not_found', 'No such task.');
		return task;
	}

	list(since?: number): TasksResponse {
		const now = Date.now();
		for (const task of this.#all) {
			// A slow conversion: it moves a little at each poll, never quite ends.
			const finish = this.#copies.get(task.id);
			if (finish && task.state === 'running') {
				task.progress = Math.min(1, task.progress + 0.34);
				if (task.progress >= 1) {
					this.#copies.delete(task.id);
					Object.assign(task, { state: 'done', result: finish(), finishedAt: now });
				}
			} else if (task.state === 'running') {
				task.progress = Math.min(0.95, task.progress + 0.01);
			}
		}
		const tasks = this.#all.filter(
			(t) =>
				!since ||
				t.state === 'queued' ||
				t.state === 'running' ||
				(t.finishedAt ?? t.createdAt) >= since
		);
		return { tasks: structuredClone(tasks), cursor: now };
	}

	cancel(id: number): void {
		const task = this.#find(id);
		if (task.state !== 'queued' && task.state !== 'running') {
			throw new ApiError(409, 'conflict', 'The task can no longer do that.');
		}
		this.#copies.delete(id);
		Object.assign(task, { state: 'cancelled', finishedAt: Date.now() });
	}

	retry(id: number): Task {
		const task = this.#find(id);
		if (task.state !== 'failed')
			throw new ApiError(409, 'conflict', 'The task can no longer do that.');
		Object.assign(task, {
			state: 'running',
			progress: 0,
			errorCode: null,
			startedAt: Date.now(),
			finishedAt: null
		});
		return structuredClone(task);
	}
}

export const mockTasks = new MockTasks();
