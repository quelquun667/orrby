import { ApiError } from '#lib/api/client.ts';
import type { FieldCode } from '#lib/api/types.ts';
import * as m from '#lib/paraglide/messages.js';

/** The text for a name the rules or the server refused. */
export function nameMessage(code: FieldCode): string {
	switch (code) {
		case 'required':
			return m.err_name_required();
		case 'too_long':
			return m.err_name_too_long();
		case 'taken':
			return m.err_name_taken();
		case 'hidden':
			return m.err_name_hidden();
		default:
			return m.err_name_invalid();
	}
}

/** Why an action on a file or folder failed, in the UI's words. */
export function fileErrorMessage(error: unknown): string {
	if (!(error instanceof ApiError)) return m.err_generic();
	if (error.code === 'network') return m.err_network();
	if (error.code === 'file_type_blocked') return m.err_file_type_blocked();
	if (error.code === 'space_offline') return m.err_space_offline();
	if (error.code === 'mount_read_only_fs') return m.err_mount_read_only_fs();
	if (error.code === 'mount_unsafe_fs') return m.err_mount_unsafe_fs();
	if (error.code === 'mount_trash_taken') return m.err_mount_trash_taken();
	if (error.code === 'file_changed') return m.err_file_changed();
	if (error.code === 'zip_too_large') return m.err_zip_too_large();
	if (error.code === 'file_damaged') return m.err_file_damaged();
	if (error.code === 'files_key_unknown') return m.err_files_key_unknown();
	if (error.code === 'files_key_locked') return m.err_files_key_locked();
	if (error.status === 501 || error.code === 'not_implemented') return m.err_unsupported();
	if (error.status === 422) {
		if (error.fields?.name) return nameMessage(error.fields.name);
		if (error.fields?.parentId) return m.err_move_invalid();
		if (error.fields?.ids) return m.err_zip_too_many();
	}
	if (error.code === 'storage_unavailable') return m.err_storage_unavailable();
	if (error.status === 404) return m.err_file_not_found();
	if (error.status === 403) return m.err_file_forbidden();
	if (error.status === 413) return m.err_quota();
	return m.err_generic();
}

/**
 * What a failed restore from the trash says: a folder refused whole (a mounted space,
 * #359) names the file inside it, a single file keeps the plain message.
 */
export function restoreErrorMessage(error: unknown, isDir: boolean): string {
	if (isDir && error instanceof ApiError && error.code === 'file_type_blocked') {
		return m.err_restore_folder_type_blocked();
	}
	return fileErrorMessage(error);
}

/** What a folder or the trash that failed to load shows: a missing one gets its own words. */
export type LoadFailure =
	| 'not_found'
	| 'forbidden'
	| 'storage_unavailable'
	| 'space_offline'
	| 'key_locked'
	| 'other';

export function loadFailure(error: unknown): LoadFailure {
	if (error instanceof ApiError) {
		if (error.status === 404) return 'not_found';
		if (error.status === 403) return 'forbidden';
		if (error.code === 'storage_unavailable') return 'storage_unavailable';
		if (error.code === 'space_offline') return 'space_offline';
		if (error.code === 'files_key_locked') return 'key_locked';
	}
	return 'other';
}
