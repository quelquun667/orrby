import { ApiError } from '#lib/api/client.ts';
import type { FieldCode } from '#lib/api/types.ts';
import * as m from '#lib/paraglide/messages.js';
import { accountRule, MIN_DISTINCT, PASSWORD_MAX, USERNAME_MAX, USERNAME_MIN } from './rules.ts';
import { passwordKindsMessage } from './kinds.ts';

/**
 * The text for a field error, whether it came from the rules in the browser
 * or from a 422 of the server. `field` is the API's dotted name
 * (`admin.username`, `password`, `storage.s3.bucket`, ...). `value` is the
 * typed password: `weak` then says which kinds it lacks.
 */
export function fieldMessage(field: string, code: FieldCode, value?: string): string {
	const name = field.split('.').at(-1);
	if (name === 'username') {
		switch (code) {
			case 'required':
				return m.err_username_required();
			case 'too_short':
				return m.err_username_too_short({ min: USERNAME_MIN });
			case 'too_long':
				return m.err_username_too_long({ max: USERNAME_MAX });
			case 'taken':
				return m.err_username_taken();
			default:
				return m.err_username_invalid();
		}
	}
	if (name === 'password' || name === 'newPassword') {
		switch (code) {
			case 'required':
				return m.err_password_required();
			case 'too_short':
				return m.err_password_too_short({ min: accountRule().minLength });
			case 'too_long':
				return m.err_password_too_long({ max: PASSWORD_MAX });
			case 'weak':
				return passwordKindsMessage(accountRule(), value);
			case 'has_username':
				return m.err_password_has_username();
			case 'repetitive':
				return m.err_password_repetitive({ min: MIN_DISTINCT });
			case 'common':
				return m.err_password_common();
			default:
				return m.err_invalid();
		}
	}
	if (field === 'code') {
		return code === 'required' ? m.err_setup_code_required() : m.err_setup_code_invalid();
	}
	if (field === 'storage.backend') {
		return code === 'required' ? m.err_required() : m.err_backend_unavailable();
	}
	if (field === 'storage.mounts') {
		return code === 'required' ? m.err_mounts_required() : m.err_invalid();
	}
	if (code !== 'required') {
		if (name === 'endpoint') return m.err_s3_endpoint_invalid();
		if (name === 'bucket') return m.err_s3_bucket_invalid();
		if (name === 'prefix') return m.err_s3_prefix_invalid();
	}
	if (code === 'required') return m.err_required();
	return m.err_invalid();
}

/**
 * The text for a failed admin action on a user (disable, promote, delete,
 * reset, create). `self_action` and `last_admin` have their own text, the
 * rest is the network message or the generic one.
 */
export function adminErrorMessage(error: unknown): string {
	if (error instanceof ApiError) {
		if (error.code === 'cancelled') return m.confirm_cancelled_note();
		if (error.code === 'self_action') return m.admin_error_self();
		if (error.code === 'last_admin') return m.admin_error_last_admin();
		if (error.code === 'user_deletion_running') return m.admin_error_deletion_running();
		if (error.code === 'network') return m.err_network();
	}
	return m.err_generic();
}
