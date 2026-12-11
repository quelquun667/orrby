import {
	activity_error_bad_option,
	activity_error_cleanup,
	activity_error_disk_full,
	activity_error_failed,
	activity_error_forbidden,
	activity_error_internal,
	activity_error_not_found,
	activity_error_quota,
	activity_error_timeout,
	activity_error_too_large,
	activity_error_too_long,
	activity_error_tools_missing,
	activity_error_unavailable,
	activity_error_unreadable,
	activity_error_unsupported,
	task_files_copy_err_no_space,
	task_files_copy_err_offline,
	task_files_copy_err_source_gone,
	task_files_copy_err_storage,
	task_files_copy_err_target_gone,
	task_files_copy_err_too_large,
	task_files_copy_err_interrupted
} from '#lib/paraglide/messages.js';

/*
 * Why a task failed, in words: the Activity panel reads `errorCode` of a task
 * (GET /tasks) here. The codes are the core queue's (`failed`, `unavailable`,
 * `cleanup`) and those a component sets: Convert's are listed in its routes
 * (internal/addons/convert), and the dialog of Convert shows the same texts
 * for a refusal.
 */
const TEXT: Readonly<Record<string, () => string>> = {
	cleanup: activity_error_cleanup,
	internal: activity_error_internal,
	unavailable: activity_error_unavailable,
	tools_missing: activity_error_tools_missing,
	unsupported: activity_error_unsupported,
	too_large: activity_error_too_large,
	too_long: activity_error_too_long,
	quota: activity_error_quota,
	disk_full: activity_error_disk_full,
	not_found: activity_error_not_found,
	forbidden: activity_error_forbidden,
	unreadable: activity_error_unreadable,
	timeout: activity_error_timeout,
	bad_option: activity_error_bad_option,
	// `files.copy` (#98): the codes of the server's task (internal/api, files_copy_task.go).
	source_gone: task_files_copy_err_source_gone,
	target_gone: task_files_copy_err_target_gone,
	quota_exceeded: activity_error_quota,
	no_space: task_files_copy_err_no_space,
	storage_unavailable: task_files_copy_err_storage,
	space_offline: task_files_copy_err_offline,
	copy_too_large: task_files_copy_err_too_large,
	interrupted: task_files_copy_err_interrupted
};

/** The sentence for a task's `errorCode`; a word this version does not know says it failed. */
export function taskErrorText(code: string | null): string {
	return (Object.hasOwn(TEXT, code ?? '') ? TEXT[code ?? ''] : activity_error_failed)();
}
