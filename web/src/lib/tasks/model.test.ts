import { describe, expect, it } from 'vitest';
import type { Task } from '#lib/api/types.ts';
import {
	mergeTasks,
	quarter,
	resultName,
	retryDelay,
	shouldPoll,
	taskActions,
	taskPercent,
	taskSummary
} from './model.ts';

function task(id: number, state: Task['state'], extra: Partial<Task> = {}): Task {
	return {
		id,
		kind: 'test.fake',
		state,
		progress: 0,
		errorCode: null,
		createdAt: 0,
		startedAt: null,
		finishedAt: null,
		input: null,
		output: null,
		...extra
	};
}

describe('tasks model', () => {
	it('polls only while a task is queued or running', () => {
		expect(shouldPoll([])).toBe(false);
		expect(shouldPoll([task(1, 'done'), task(2, 'failed'), task(3, 'cancelled')])).toBe(false);
		expect(shouldPoll([task(1, 'done'), task(2, 'queued')])).toBe(true);
		expect(shouldPoll([task(2, 'running')])).toBe(true);
	});

	it('merges a poll: replaced by id, new ones added, newest first', () => {
		const merged = mergeTasks(
			[task(1, 'done'), task(2, 'running', { progress: 0.2 })],
			[task(2, 'running', { progress: 0.6 }), task(3, 'queued')]
		);
		expect(merged.map((t) => [t.id, t.progress])).toEqual([
			[3, 0],
			[2, 0.6],
			[1, 0]
		]);
	});

	it('offers the buttons that fit the state', () => {
		const out = { id: 'n', name: 'a.webp', parentId: null, spaceId: 1 };
		expect(taskActions(task(1, 'running'))).toEqual({
			cancel: true,
			retry: false,
			show: false,
			clear: false
		});
		expect(taskActions(task(1, 'queued')).cancel).toBe(true);
		expect(taskActions(task(1, 'failed'))).toEqual({
			cancel: false,
			retry: true,
			show: false,
			clear: true
		});
		expect(taskActions(task(1, 'done', { output: out })).show).toBe(true);
		// A copy to a space root: no output, the space in its result (C7).
		const root = { kind: 'files.copy', result: { copied: 1, spaceId: 3 } };
		expect(taskActions(task(1, 'done', root)).show).toBe(true);
		expect(taskActions(task(1, 'done', { ...root, result: { copied: 1 } })).show).toBe(false);
		expect(taskActions(task(1, 'failed', root)).show).toBe(false);
		// A result gone (trash, rights) has nothing to show.
		expect(taskActions(task(1, 'done')).show).toBe(false);
		expect(taskActions(task(1, 'cancelled'))).toEqual({
			cancel: false,
			retry: false,
			show: false,
			clear: true
		});
	});

	it('sums up the tasks still moving', () => {
		expect(taskPercent(task(1, 'running', { progress: 0.999 }))).toBe(99);
		expect(taskPercent(task(1, 'running', { progress: 2 }))).toBe(100);
		expect(
			taskSummary([
				task(1, 'running', { progress: 0.5 }),
				task(2, 'queued'),
				task(3, 'failed'),
				task(4, 'done')
			])
		).toEqual({ active: 2, failed: 1, done: 1, percent: 25 });
		expect(taskSummary([task(4, 'done')]).percent).toBe(100);
	});
});

describe('tasks model: waits, quarters and results', () => {
	it('waits 2 s, 4 s, 8 s after failures, at most 60 s', () => {
		expect([1, 2, 3, 4].map(retryDelay)).toEqual([2000, 4000, 8000, 16000]);
		expect(retryDelay(5)).toBe(32000);
		expect(retryDelay(6)).toBe(60000);
		expect(retryDelay(40)).toBe(60000);
	});

	it('rounds a percent down to the quarter', () => {
		expect([0, 24, 25, 43, 44, 49, 50, 99, 100].map(quarter)).toEqual([
			0, 0, 25, 25, 25, 25, 50, 75, 100
		]);
	});

	it('names the result, not the input', () => {
		const node = (name: string) => ({ id: name, name, parentId: null, spaceId: 1 });
		expect(
			resultName(task(1, 'done', { input: node('Plage.png'), output: node('Plage.webp') }))
		).toBe('Plage.webp');
		expect(resultName(task(2, 'running', { input: node('Plage.png') }))).toBe('Plage.png');
		expect(resultName(task(3, 'queued'))).toBeNull();
	});
});
