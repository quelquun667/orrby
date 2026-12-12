import type { Task } from '#lib/api/types.ts';
import { isActive } from '#lib/tasks/model.ts';
import type { UploadTarget } from '#lib/upload/contract.ts';
import { explorer } from './explorer.svelte.ts';
import { spaces } from './spaces.svelte.ts';

/*
 * The large copies (#98) that run as a task: copy.ts notes where each goes,
 * and the Activity panel, which follows the tasks, calls `watchCopyTasks`.
 * Apart from copy.ts so that the panel does not fetch the whole copy.
 */

/** The copies of large copies being followed: each is looked at again when it ends (`watchCopyTasks`). */
export const following = new Map<number, UploadTarget>();

/**
 * Looks at the large copies being followed: one that ended makes the folder
 * it went to show its new items, without moving the focus. Called with the
 * tasks of the Activity panel each time they change.
 */
export function watchCopyTasks(tasks: readonly Task[]): void {
	for (const task of tasks) {
		const target = following.get(task.id);
		if (!target || isActive(task.state)) continue;
		following.delete(task.id);
		if (task.state !== 'done') continue;
		explorer.invalidate(target);
		spaces.changed();
		if (explorer.isShowing(target)) void explorer.reload();
	}
}
