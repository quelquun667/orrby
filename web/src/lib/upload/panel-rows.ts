import type { UploadTask } from './summary.ts';

/*
 * What the upload panel draws. A drop of 2,000 files must not be 2,000 live
 * rows: up to `PANEL_ROW_LIMIT` files the panel lists every file; above that
 * the files done are one line ("1,800 files done"), and the rows drawn are
 * the ones that need a look (running, paused, failed, cancelled), then the
 * next files in line, up to the limit.
 */

/** The most rows the panel draws one by one. */
export const PANEL_ROW_LIMIT = 40;

export interface PanelRows {
	/** The rows to draw, in the order of the queue. */
	rows: UploadTask[];
	/** Files done and folded into one line; 0 while every file is listed. */
	doneHidden: number;
	/** Files not listed (waiting for a slot, or past the limit); 0 when every one is. */
	moreHidden: number;
}

export function panelRows(tasks: readonly UploadTask[], limit = PANEL_ROW_LIMIT): PanelRows {
	if (tasks.length <= limit) return { rows: [...tasks], doneHidden: 0, moreHidden: 0 };
	let doneHidden = 0;
	const attention: UploadTask[] = [];
	const queued: UploadTask[] = [];
	for (const task of tasks) {
		if (task.status === 'done') doneHidden++;
		else if (task.status === 'queued') queued.push(task);
		else attention.push(task);
	}
	// Running, paused and failed files always show, unless there are more than the
	// limit (a whole drop failed): then the first of them, and the count says the rest.
	const shownAttention = attention.slice(0, limit);
	const room = Math.max(0, limit - shownAttention.length);
	const shownQueued = queued.slice(0, room);
	const shown = new Set<UploadTask>([...shownAttention, ...shownQueued]);
	return {
		rows: tasks.filter((task) => shown.has(task)),
		doneHidden,
		moreHidden: queued.length - shownQueued.length + (attention.length - shownAttention.length)
	};
}
