import type { Task, TaskState } from '#lib/api/types.ts';

/*
 * The rules of the Activity panel's tasks (#228), without Svelte or the
 * network: which tasks are still moving (the panel polls only then), how a
 * poll's answer merges into what is shown, and what a row offers.
 */

/** How often the panel asks again while a task of the account is queued or running. */
export const POLL_MS = 2000;

/** The longest wait between two looks after failures. */
export const RETRY_MAX_MS = 60_000;

/** The wait before the next look after `failures` failed ones in a row: 2 s, 4 s, 8 s, ... at most 60 s. */
export function retryDelay(failures: number): number {
	return Math.min(RETRY_MAX_MS, POLL_MS * 2 ** Math.max(0, failures - 1));
}

/** A percent rounded down to the quarter: what a screen reader hears, not every percent. */
export function quarter(percent: number): number {
	return Math.floor(percent / 25) * 25;
}

/** What "Show" is about: the result when there is one, else the input. */
export function resultName(task: Pick<Task, 'input' | 'output'>): string | null {
	return task.output?.name ?? task.input?.name ?? null;
}

export function isActive(state: TaskState): boolean {
	return state === 'queued' || state === 'running';
}

/** True while the panel must keep asking: a task is queued or running. */
export function shouldPoll(tasks: readonly Pick<Task, 'state'>[]): boolean {
	return tasks.some((task) => isActive(task.state));
}

/** A poll's answer over what is shown: same id replaced, new ones added, newest first. */
export function mergeTasks(current: readonly Task[], changed: readonly Task[]): Task[] {
	const byId = new Map(current.map((task) => [task.id, task]));
	for (const task of changed) byId.set(task.id, task);
	return [...byId.values()].toSorted((a, b) => b.id - a.id);
}

export function taskPercent(task: Pick<Task, 'progress'>): number {
	return Math.min(100, Math.max(0, Math.floor(task.progress * 100)));
}

/**
 * The space a copy (`files.copy`) to a space root went to: such a copy has no
 * `output` (a root is no folder), its result names the space. Null otherwise.
 */
export function copyRootSpace(task: Pick<Task, 'kind' | 'output' | 'result'>): number | null {
	if (task.kind !== 'files.copy' || task.output) return null;
	const result = task.result as { spaceId?: unknown; target?: unknown } | null | undefined;
	// A target named but not given as output: a folder the person may not open.
	if (typeof result?.target === 'string' && result.target !== '') return null;
	const id = result?.spaceId;
	return typeof id === 'number' ? id : null;
}

/** The buttons of a row: Cancel while it moves, Retry once failed, Show once done with a result. */
export function taskActions(task: Pick<Task, 'state' | 'output' | 'kind' | 'result'>): {
	cancel: boolean;
	retry: boolean;
	show: boolean;
	clear: boolean;
} {
	const active = isActive(task.state);
	return {
		cancel: active,
		retry: task.state === 'failed',
		show: task.state === 'done' && (task.output !== null || copyRootSpace(task) !== null),
		clear: !active
	};
}

export interface TaskSummary {
	active: number;
	failed: number;
	done: number;
	/** The mean progress of the tasks still moving, 0 to 100. */
	percent: number;
}

export function taskSummary(tasks: readonly Task[]): TaskSummary {
	const moving = tasks.filter((task) => isActive(task.state));
	const sum = moving.reduce((total, task) => total + taskPercent(task), 0);
	return {
		active: moving.length,
		failed: tasks.filter((task) => task.state === 'failed').length,
		done: tasks.filter((task) => task.state === 'done').length,
		percent: moving.length ? Math.floor(sum / moving.length) : 100
	};
}
