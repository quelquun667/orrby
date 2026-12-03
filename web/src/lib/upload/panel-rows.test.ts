import { describe, expect, it } from 'vitest';
import { PANEL_ROW_LIMIT, panelRows } from './panel-rows.ts';
import type { TaskStatus, UploadTask } from './summary.ts';

function task(id: number, status: TaskStatus): UploadTask {
	return {
		id: `t${id}`,
		name: `f${id}`,
		path: `f${id}`,
		size: 1,
		type: '',
		status,
		loaded: 0,
		speed: 0,
		remaining: null,
		retrying: false,
		failure: null
	};
}

const ids = (tasks: UploadTask[]) => tasks.map((t) => t.id);

describe('panelRows', () => {
	it('lists every file up to the limit, done ones included', () => {
		const tasks = Array.from({ length: PANEL_ROW_LIMIT }, (_, i) =>
			task(i, i % 2 === 0 ? 'done' : 'queued')
		);
		const out = panelRows(tasks);
		expect(ids(out.rows)).toEqual(ids(tasks));
		expect(out.doneHidden).toBe(0);
		expect(out.moreHidden).toBe(0);
	});

	it('folds the done files of a big drop into a count', () => {
		const tasks = [
			...Array.from({ length: 1800 }, (_, i) => task(i, 'done')),
			task(1800, 'running'),
			task(1801, 'running'),
			task(1802, 'running'),
			...Array.from({ length: 197 }, (_, i) => task(1803 + i, 'queued'))
		];
		const out = panelRows(tasks);
		expect(out.doneHidden).toBe(1800);
		// Three running, then the next ones in line up to the limit.
		expect(out.rows).toHaveLength(PANEL_ROW_LIMIT);
		expect(ids(out.rows).slice(0, 4)).toEqual(['t1800', 't1801', 't1802', 't1803']);
		expect(out.moreHidden).toBe(197 - (PANEL_ROW_LIMIT - 3));
	});

	it('always shows the failed, paused and cancelled files, before the waiting ones', () => {
		const tasks = [
			...Array.from({ length: 100 }, (_, i) => task(i, 'queued')),
			task(100, 'failed'),
			task(101, 'paused'),
			task(102, 'cancelled')
		];
		const out = panelRows(tasks);
		expect(ids(out.rows)).toContain('t100');
		expect(ids(out.rows)).toContain('t101');
		expect(ids(out.rows)).toContain('t102');
		expect(out.rows).toHaveLength(PANEL_ROW_LIMIT);
		// The rows keep the order of the queue.
		expect(ids(out.rows).slice(-3)).toEqual(['t100', 't101', 't102']);
		expect(out.moreHidden).toBe(100 - (PANEL_ROW_LIMIT - 3));
	});

	it('bounds the rows when a whole big drop failed, and counts the rest', () => {
		const tasks = Array.from({ length: 500 }, (_, i) => task(i, 'failed'));
		const out = panelRows(tasks);
		expect(out.rows).toHaveLength(PANEL_ROW_LIMIT);
		expect(out.moreHidden).toBe(500 - PANEL_ROW_LIMIT);
		expect(out.doneHidden).toBe(0);
	});

	it('draws a file again as soon as it is not done any more', () => {
		const tasks = Array.from({ length: 200 }, (_, i) => task(i, 'done'));
		tasks[7].status = 'running';
		const out = panelRows(tasks);
		expect(ids(out.rows)).toEqual(['t7']);
		expect(out.doneHidden).toBe(199);
	});
});
