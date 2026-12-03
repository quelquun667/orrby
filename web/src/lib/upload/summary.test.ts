import { describe, expect, it } from 'vitest';
import { isActive, isFinished, summarize, type TaskStatus, type UploadTask } from './summary.ts';

function task(status: TaskStatus, size: number, loaded = 0): UploadTask {
	return {
		id: `${status}-${size}-${loaded}`,
		name: 'f',
		path: 'f',
		size,
		type: '',
		status,
		loaded,
		speed: 0,
		remaining: null,
		retrying: false,
		failure: null
	};
}

describe('states', () => {
	it('splits the six states between active and finished', () => {
		const all: TaskStatus[] = ['queued', 'running', 'paused', 'done', 'failed', 'cancelled'];
		expect(all.filter(isActive)).toEqual(['queued', 'running', 'paused']);
		expect(all.filter(isFinished)).toEqual(['done', 'failed', 'cancelled']);
	});
});

describe('summarize', () => {
	it('counts each state and the share of the bytes sent', () => {
		const summary = summarize([
			task('running', 100, 50),
			task('queued', 100),
			task('paused', 100, 25),
			task('done', 100, 100),
			task('failed', 100, 10)
		]);
		expect(summary).toMatchObject({ active: 3, running: 1, paused: 1, done: 1, failed: 1 });
		// 50 + 0 + 25 + 100 + 10 of 500
		expect(summary.percent).toBe(37);
	});

	it('leaves cancelled files out of the percentage', () => {
		const summary = summarize([task('done', 100, 100), task('cancelled', 900, 0)]);
		expect(summary.percent).toBe(100);
	});

	it('is 100 for done empty files and 0 for none', () => {
		expect(summarize([task('done', 0)]).percent).toBe(100);
		expect(summarize([task('running', 0)]).percent).toBe(0);
		expect(summarize([]).percent).toBe(0);
	});
});
