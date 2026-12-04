import { formatBytes } from '#lib/i18n/format.ts';
import { getLocale } from '#lib/i18n/locale.ts';
import * as m from '#lib/paraglide/messages.js';
import type { ErrorDetails } from '#lib/api/client.ts';
import { ADDON_FILES } from './rules.ts';
import type {
	DataAddonId,
	ImportAddonReport,
	ImportFilesReport,
	ImportSimplified,
	ImportSkipped
} from './types.ts';

/*
 * The words of "My data": the sentence of each refusal the server can give,
 * and the text of a summary. No Svelte and no network: the tests call these
 * with the codes and the fields the server really writes (go-contract.test.ts
 * checks them against the Go files).
 */

/** What the text functions need of an ApiError. */
export interface ErrorLike {
	code: string;
	details?: ErrorDetails;
}

const bytes = (n: number) => formatBytes(n, getLocale());

/** The sentence under the passphrase field, or for the export, for a refusal of POST /account/export. */
export function exportErrorText(error: ErrorLike): string {
	switch (error.code) {
		case 'passphrase_too_short':
			return m.my_data_err_too_short();
		case 'passphrase_invalid':
			return m.my_data_err_invalid();
		case 'busy':
			return m.my_data_err_busy();
		case 'export_running':
			return m.my_data_err_export_running();
		case 'export_disabled':
			return m.my_data_err_export_disabled();
		case 'zip_too_large':
			return m.my_data_err_zip_too_large();
		default:
			return m.my_data_err_generic();
	}
}

/** The reason an archive cannot be read (`import_invalid`, `reason`), in words. */
export function archiveReasonText(reason: string | undefined): string {
	switch (reason) {
		case 'not_zip':
			return m.my_data_reason_not_zip();
		case 'too_many_entries':
			return m.my_data_reason_too_many_entries();
		case 'too_large':
			return m.my_data_reason_too_large();
		case 'compression':
			return m.my_data_reason_compression();
		case 'no_manifest':
			return m.my_data_reason_no_manifest();
		case 'manifest':
			return m.my_data_reason_manifest();
		case 'format':
			return m.my_data_reason_format();
		case 'encryption':
			return m.my_data_reason_encryption();
		case 'encrypted_unsupported':
			return m.my_data_reason_encrypted_unsupported();
		default:
			return '';
	}
}

/** The sentence for a refusal of POST /account/import. */
export function archiveErrorText(error: ErrorLike): string {
	const d = error.details;
	switch (error.code) {
		case 'passphrase_required':
			return m.my_data_err_passphrase_required();
		case 'passphrase_wrong':
			return m.my_data_err_passphrase_wrong();
		case 'import_running':
			return m.my_data_err_import_running();
		case 'not_found':
			return m.my_data_err_not_found();
		case 'import_invalid':
			return `${m.my_data_err_import_invalid()} ${archiveReasonText(d?.reason)}`.trim();
		case 'import_over_quota':
			return m.my_data_err_over_quota({
				need: bytes(d?.need ?? 0),
				free: bytes(Math.max(0, (d?.limit ?? 0) - (d?.used ?? 0)))
			});
		case 'no_room':
			return m.my_data_err_no_room({ need: bytes(d?.need ?? 0) });
		default:
			return m.my_data_err_generic();
	}
}

/** The name of a unit of `import_over_limit` (notes, bytes, events, reminders, notebooks, tags). */
export function unitText(unit: string | undefined): string {
	switch (unit) {
		case 'notes':
			return m.my_data_unit_notes();
		case 'bytes':
			return m.my_data_unit_bytes();
		case 'events':
			return m.my_data_unit_events();
		case 'reminders':
			return m.my_data_unit_reminders();
		case 'notebooks':
			return m.my_data_unit_notebooks();
		case 'tags':
			return m.my_data_unit_tags();
		default:
			return unit ?? '';
	}
}

/** The sentence for a refusal of `import/merge` or `import/replace` of a component (400, 413, 422, 409, 503). */
export function fileErrorText(addon: DataAddonId, error: ErrorLike): string {
	const d = error.details;
	switch (error.code) {
		case 'import_invalid':
			return m.my_data_err_file_import_invalid();
		case 'import_too_large':
			return m.my_data_err_file_too_large({ limit: bytes(ADDON_FILES[addon].maxBytes) });
		case 'import_over_limit': {
			const isBytes = d?.unit === 'bytes';
			const n = (v: number | undefined) => (isBytes ? bytes(v ?? 0) : String(v ?? 0));
			return m.my_data_err_over_limit({
				unit: unitText(d?.unit),
				existing: n(d?.existing),
				adding: n(d?.adding),
				limit: n(d?.limit)
			});
		}
		case 'import_running':
			return m.my_data_err_addon_running();
		case 'addon_in_error':
			return m.my_data_err_addon_down();
		default:
			return m.my_data_err_generic();
	}
}

/** The reason an item was left out, in words. A word this version does not know is shown as it is. */
export function skipReasonText(reason: string): string {
	switch (reason) {
		case 'empty':
			return m.my_data_skip_empty();
		case 'invalid':
			return m.my_data_skip_invalid();
		case 'too_large':
			return m.my_data_skip_too_large();
		case 'not_markdown':
			return m.my_data_skip_not_markdown();
		case 'duplicate':
			return m.my_data_skip_duplicate();
		case 'unsafe_name':
			return m.my_data_skip_unsafe_name();
		case 'invalid_name':
			return m.my_data_skip_invalid_name();
		case 'too_deep':
			return m.my_data_skip_too_deep();
		case 'name_taken':
			return m.my_data_skip_name_taken();
		case 'type_refused':
			return m.my_data_skip_type_refused();
		case 'failed':
			return m.my_data_skip_failed();
		default:
			return reason;
	}
}

/** A detail Orrby does not keep (`lost`), in words. */
export function lostText(lost: string): string {
	switch (lost) {
		case 'alarm':
			return m.my_data_lost_alarm();
		case 'attendees':
			return m.my_data_lost_attendees();
		case 'repeat':
			return m.my_data_lost_repeat();
		case 'timezone':
			return m.my_data_lost_timezone();
		case 'nested_folder':
			return m.my_data_lost_nested_folder();
		case 'attachment':
			return m.my_data_lost_attachment();
		case 'priority':
			return m.my_data_lost_priority();
		case 'subtasks':
			return m.my_data_lost_subtasks();
		case 'list':
			return m.my_data_lost_list();
		default:
			return lost;
	}
}

/** Why a part of an import stopped (`reason` of the files part or of a component), in words. */
export function whyText(reason: string): string {
	switch (reason) {
		case 'over_quota':
			return m.my_data_why_over_quota();
		case 'no_room':
			return m.my_data_why_no_room();
		case 'cancelled':
			return m.my_data_why_cancelled();
		case 'interrupted':
			return m.my_data_why_interrupted();
		case 'access_lost':
			return m.my_data_why_access_lost();
		case 'failed':
			return m.my_data_why_failed();
		case 'addon_in_error':
			return m.my_data_why_addon_in_error();
		case 'import_over_limit':
			return m.my_data_why_over_limit();
		case 'import_invalid':
			return m.my_data_why_import_invalid();
		case 'import_too_large':
		case 'too_large':
			return m.my_data_skip_too_large();
		case 'import_running':
			return m.my_data_why_import_running();
		default: {
			const http = /^http_(\d+)$/.exec(reason);
			return http ? m.my_data_why_http({ status: http[1] }) : m.my_data_why_unknown();
		}
	}
}

/** "42 items added, 3 already there, 1 updated, 2 skipped": only the counts that are not zero. */
export function countsText(counts: {
	added: number;
	updated: number;
	unchanged: number;
	skipped: number;
}): string {
	const parts: string[] = [];
	if (counts.added > 0) parts.push(m.my_data_n_added({ n: counts.added }));
	if (counts.unchanged > 0) parts.push(m.my_data_n_unchanged({ n: counts.unchanged }));
	if (counts.updated > 0) parts.push(m.my_data_n_updated({ n: counts.updated }));
	if (counts.skipped > 0) parts.push(m.my_data_n_skipped({ n: counts.skipped }));
	return parts.length > 0 ? parts.join(', ') : m.my_data_report_nothing();
}

/** The counts of a component's answer, the skipped ones counting the `more` it did not list. */
export function resultCountsText(result: {
	added: number;
	updated: number;
	unchanged: number;
	skipped: readonly ImportSkipped[];
	more: number;
}): string {
	return countsText({ ...result, skipped: result.skipped.length + result.more });
}

/** One skipped item as a line: "name: reason". */
export function skipLine(item: ImportSkipped): string {
	return m.my_data_report_skip_line({ name: item.name, reason: skipReasonText(item.reason) });
}

/** One simplified item as a line: "name: without alarms, attendees". */
export function lostLine(item: ImportSimplified): string {
	return m.my_data_report_lost_line({
		name: item.name,
		lost: item.lost.map(lostText).join(', ')
	});
}

/** The line that says the lists are longer than what is shown, or "". */
export function moreText(more: number): string {
	return more > 0 ? m.my_data_report_more({ n: more }) : '';
}

/** The name of a component in the summary (an id this version does not know is shown as it is). */
export function addonName(id: string): string {
	switch (id) {
		case 'notes':
			return m.my_data_addon_notes();
		case 'calendar':
			return m.my_data_addon_calendar();
		case 'reminders':
			return m.my_data_addon_reminders();
		default:
			return id;
	}
}

/** The one line a component's part of an archive import comes to. */
export function addonLine(part: ImportAddonReport): string {
	switch (part.state) {
		case 'imported':
			return resultCountsText(part);
		case 'not_in_archive':
			return m.my_data_addon_state_not_in_archive();
		case 'not_added':
			return m.my_data_addon_state_not_added();
		case 'error':
			return m.my_data_addon_state_error({ reason: addonErrorText(part) });
		case 'not_done':
			return m.my_data_addon_state_not_done({ reason: whyText(part.reason) });
	}
}

/** Why a component failed in an archive import: its own error when it sent one with numbers, else the reason. */
export function addonErrorText(part: ImportAddonReport): string {
	const e = part.error;
	if (e && e.code === 'import_over_limit') {
		return fileErrorText(
			part.id === 'calendar' || part.id === 'reminders' ? part.id : 'notes',
			{
				code: e.code,
				details: { unit: e.unit, existing: e.existing, adding: e.adding, limit: e.limit }
			}
		);
	}
	return whyText(part.reason || e?.code || '');
}

/** The one line the files part of an archive import comes to. */
export function filesLine(files: ImportFilesReport): string {
	const parts: string[] = [];
	if (files.added > 0) parts.push(m.my_data_n_added({ n: files.added }));
	if (files.unchanged > 0) parts.push(m.my_data_n_unchanged({ n: files.unchanged }));
	if (files.updated > 0) parts.push(m.my_data_n_updated({ n: files.updated }));
	if (files.replaced > 0) parts.push(m.my_data_n_replaced({ n: files.replaced }));
	if (files.folders > 0) parts.push(m.my_data_n_folders({ n: files.folders }));
	if (files.skipped.length + files.more > 0) {
		parts.push(m.my_data_n_skipped({ n: files.skipped.length + files.more }));
	}
	if (files.trashed > 0) parts.push(m.my_data_n_trashed({ n: files.trashed }));
	return parts.length > 0 ? parts.join(', ') : m.my_data_report_nothing();
}

/** The state of the files part: done, or stopped on the way, or not done, with the reason. */
export function filesState(files: ImportFilesReport): string {
	switch (files.state) {
		case 'done':
			return m.my_data_report_files_done();
		case 'partial':
			return m.my_data_report_files_partial({ reason: whyText(files.reason) });
		case 'not_done':
			return m.my_data_report_files_not_done({ reason: whyText(files.reason) });
	}
}

/** Why a task of the Activity panel failed, for the codes of an archive import (the core ones are in tasks/error-text.ts); "" when it is not one of them. */
export function importTaskErrorText(code: string | null): string {
	switch (code) {
		case 'import_interrupted':
			return m.my_data_task_err_interrupted();
		case 'passphrase_needed':
			return m.my_data_task_err_passphrase();
		case 'archive_gone':
			return m.my_data_task_err_gone();
		case 'import_invalid':
			return m.my_data_task_err_invalid();
		default:
			return '';
	}
}
