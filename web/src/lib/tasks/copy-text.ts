import type { CopyReport, Space, Task } from '#lib/api/types.ts';
import { formatBytes } from '#lib/i18n/format.ts';
import { getLocale } from '#lib/i18n/locale.ts';
import {
	nav_my_files,
	task_files_copy_cancelled_none,
	task_files_copy_done,
	task_files_copy_err_interrupted,
	task_files_copy_interrupted_kept,
	task_files_copy_kept,
	task_files_copy_part,
	task_files_copy_quoted,
	task_files_copy_skipped,
	task_files_copy_title,
	task_files_copy_title_many,
	task_files_copy_title_one,
	task_files_copy_title_root
} from '#lib/paraglide/messages.js';

/*
 * The words of a copy task (`files.copy`, #98) in the Activity panel: its
 * title, "Copy to "Projects"", and, once done, "1,204 files copied, 3.2 GB"
 * with how many items were left out.
 */

export const COPY_KIND = 'files.copy';

type SpaceRef = Pick<Space, 'id' | 'kind' | 'name'>;

function reportOf(task: Pick<Task, 'result'>): Partial<CopyReport> | null {
	const report = task.result as Partial<CopyReport> | null | undefined;
	return report && typeof report === 'object' ? report : null;
}

/**
 * The title of the row, what goes where: "Copy of “Big” to “My files”",
 * "Copy of 3 items to “Projects”" (ESS98). The server writes the words in the
 * result from the queue on (`count`, `target`, `source`); a space root takes
 * the space's name. A task without them is named by the folder it goes to.
 */
export function copyTaskTitle(
	task: Pick<Task, 'output' | 'result'>,
	spaces: readonly SpaceRef[] = []
): string {
	const report = reportOf(task);
	const count = report?.count ?? 0;
	const space = spaces.find((candidate) => candidate.id === report?.spaceId);
	const target =
		report?.target ||
		task.output?.name ||
		(space ? (space.kind === 'personal' ? nav_my_files() : space.name) : '');
	if (count > 0 && target) {
		return count === 1 && report?.source
			? task_files_copy_title_one({ source: report.source, target })
			: task_files_copy_title_many({ count, target });
	}
	return task.output
		? task_files_copy_title({ name: task.output.name })
		: task_files_copy_title_root();
}

/** What "Show" names: the copy's final name ("Big (6)") when it made one item. */
export function copyTaskShowName(task: Pick<Task, 'kind' | 'result'>): string | null {
	if (task.kind !== COPY_KIND) return null;
	const items = reportOf(task)?.items ?? [];
	return items.length === 1 ? items[0].name : null;
}

/** The status of a cancelled copy: what it kept, or that nothing was copied. */
export function copyTaskCancelled(task: Pick<Task, 'kind' | 'result'>, cancelled: string): string {
	const kept = copyTaskKept(task);
	if (kept) return `${cancelled} · ${kept}`;
	return (reportOf(task)?.copied ?? 0) > 0 ? cancelled : task_files_copy_cancelled_none();
}

/**
 * The status of a copy a restart of Orrby cut (`interrupted`): what it kept,
 * and that "Retry" makes a whole copy. Null for another failure.
 */
export function copyTaskInterrupted(
	task: Pick<Task, 'kind' | 'result' | 'errorCode'>
): string | null {
	if (task.kind !== COPY_KIND || task.errorCode !== 'interrupted') return null;
	const kept = copyTaskKept(task);
	return kept ? task_files_copy_interrupted_kept({ kept }) : task_files_copy_err_interrupted();
}

/** What a finished copy did; null while its report is not in the answer. */
export function copyTaskDone(task: Pick<Task, 'result'>): string | null {
	const report = task.result as Partial<CopyReport> | null | undefined;
	if (!report || typeof report.copied !== 'number') return null;
	const text = task_files_copy_done({
		count: report.copied,
		size: formatBytes(report.bytes ?? 0, getLocale())
	});
	const left = (report.skipped?.length ?? 0) + (report.more ?? 0);
	return left > 0 ? `${text} · ${task_files_copy_skipped({ count: left })}` : text;
}

/**
 * What a copy cancelled or failed kept, as a copy cut on a desktop does:
 * "2 files of 7 copied, kept in “Docs (2)”". Null when it kept nothing, and
 * for another kind of task.
 */
export function copyTaskKept(task: Pick<Task, 'kind' | 'result'>): string | null {
	if (task.kind !== COPY_KIND) return null;
	const report = task.result as Partial<CopyReport> | null | undefined;
	const kept = report?.kept ?? [];
	if (!report || typeof report.copied !== 'number' || report.copied <= 0) return null;
	if (kept.length === 0) {
		// A drop folder: how many, never under which name.
		return report.blind
			? task_files_copy_part({ count: report.copied, total: report.planned ?? report.copied })
			: null;
	}
	return task_files_copy_kept({
		count: report.copied,
		total: report.planned ?? report.copied,
		names: kept.map((name) => task_files_copy_quoted({ name })).join(', ')
	});
}
