import type { Failure } from './failure.ts';

export type TaskStatus = 'queued' | 'running' | 'paused' | 'done' | 'failed' | 'cancelled';

/** What the panel shows of a file. */
export interface UploadTask {
	id: string;
	/** The file name the person sent. */
	name: string;
	/** The name the server gave it once it arrived ("name (2).ext"), when it is not the same. */
	finalName?: string;
	/** Its path from the drop, for folders ("Holidays/2026/beach.jpg"). */
	path: string;
	size: number;
	type: string;
	status: TaskStatus;
	loaded: number;
	/** Bytes per second, 0 while unknown. */
	speed: number;
	/** Seconds left, null while unknown. */
	remaining: number | null;
	/** The network failed and the upload tries again by itself. */
	retrying: boolean;
	/** All bytes are sent and the server is finishing the file ("Finalizing..."). */
	finalizing?: boolean;
	failure: Failure | null;
}

/** The states that still need the person's browser to be open. */
export function isActive(status: TaskStatus): boolean {
	return status === 'queued' || status === 'running' || status === 'paused';
}

/** The states a row can be cleared from. */
export function isFinished(status: TaskStatus): boolean {
	return status === 'done' || status === 'failed' || status === 'cancelled';
}

export interface UploadSummary {
	/** Files queued, running or paused. */
	active: number;
	running: number;
	paused: number;
	done: number;
	failed: number;
	/** 0 to 100, of the bytes of every file that was not cancelled. */
	percent: number;
}

export function summarize(tasks: readonly UploadTask[]): UploadSummary {
	const summary: UploadSummary = {
		active: 0,
		running: 0,
		paused: 0,
		done: 0,
		failed: 0,
		percent: 0
	};
	let loaded = 0;
	let total = 0;
	for (const task of tasks) {
		if (isActive(task.status)) summary.active++;
		if (task.status === 'running') summary.running++;
		if (task.status === 'paused') summary.paused++;
		if (task.status === 'done') summary.done++;
		if (task.status === 'failed') summary.failed++;
		if (task.status === 'cancelled') continue;
		total += task.size;
		loaded += task.status === 'done' ? task.size : Math.min(task.loaded, task.size);
	}
	if (total > 0) summary.percent = Math.floor((loaded / total) * 100);
	else summary.percent = summary.active === 0 && summary.done > 0 ? 100 : 0;
	return summary;
}
