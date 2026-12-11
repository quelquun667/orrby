import type { CopyReport, Task } from '#lib/api/types.ts';
import { formatBytes } from '#lib/i18n/format.ts';
import { getLocale } from '#lib/i18n/locale.ts';
import {
	task_files_copy_done,
	task_files_copy_kept,
	task_files_copy_part,
	task_files_copy_quoted,
	task_files_copy_skipped,
	task_files_copy_title,
	task_files_copy_title_root
} from '#lib/paraglide/messages.js';

/*
 * The words of a copy task (`files.copy`, #98) in the Activity panel: its
 * title, "Copy to "Projects"", and, once done, "1,204 files copied, 3.2 GB"
 * with how many items were left out.
 */

export const COPY_KIND = 'files.copy';

/** The title of the row: the folder the copy goes to (its output); a space root has none. */
export function copyTaskTitle(task: Pick<Task, 'output'>): string {
	return task.output
		? task_files_copy_title({ name: task.output.name })
		: task_files_copy_title_root();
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
