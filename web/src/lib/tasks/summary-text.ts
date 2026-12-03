import {
	activity_summary_done,
	activity_summary_failed,
	activity_summary_running,
	upload_summary_failed,
	upload_summary_paused,
	upload_summary_running
} from '#lib/paraglide/messages.js';
import type { UploadSummary } from '#lib/upload/summary.ts';
import { quarter, type TaskSummary } from './model.ts';

/**
 * The panel's headline: uploads moving, then tasks moving, then what is
 * paused, failed or done. `percent` is the uploads' percent as it is to be
 * shown. With `announced`, the tasks' percent is rounded down to the quarter
 * too (a screen reader hears 25, 50, 75 %, not one announcement per poll).
 */
export function panelSummaryText(
	value: UploadSummary,
	percent: number,
	tasks: TaskSummary,
	announced = false
): string {
	const waiting = value.active - value.paused;
	if (waiting > 0) return upload_summary_running({ count: waiting, percent });
	if (tasks.active > 0) {
		return activity_summary_running({
			count: tasks.active,
			percent: announced ? quarter(tasks.percent) : tasks.percent
		});
	}
	if (value.paused > 0) return upload_summary_paused({ count: value.paused });
	if (value.failed + tasks.failed > 0) {
		return value.failed > 0 && tasks.failed === 0
			? upload_summary_failed({ count: value.failed })
			: activity_summary_failed({ count: value.failed + tasks.failed });
	}
	return activity_summary_done({ count: value.done + tasks.done });
}
