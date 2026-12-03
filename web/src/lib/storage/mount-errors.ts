import { ApiError } from '#lib/api/client.ts';
import * as m from '#lib/paraglide/messages.js';
import { nameMessage, pathMessage } from './mounts.ts';

/*
 * Why a call on a mounted space failed, in the UI's words: the 422 of the
 * add and update routes (`path`, `name`, `access.<i>.*`), the 409
 * `mount_confirm` of a removal, a space that is gone, the network.
 */
export function mountSaveError(error: unknown): string {
	if (!(error instanceof ApiError)) return m.err_generic();
	if (error.code === 'network') return m.err_network();
	if (error.code === 'validation' && error.fields) {
		const fields = error.fields;
		if (fields.path) return pathMessage(fields.path);
		if (fields.name) return nameMessage(fields.name);
		if (Object.keys(fields).some((field) => field.startsWith('access.'))) {
			return m.admin_mounts_save_error_access();
		}
	}
	if (error.code === 'mount_confirm') return m.admin_mounts_save_error_confirm();
	if (error.status === 404) return m.admin_mounts_save_error_gone();
	if (error.code === 'forbidden') return m.err_file_forbidden();
	return m.err_generic();
}
