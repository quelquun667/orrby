/*
 * The messages of the errors a person can act on: the ceilings of the
 * account, the free room of the disk, and the fields of the form.
 */
import { ApiError } from '#lib/api/client.ts';
import * as m from '#lib/paraglide/messages.js';
import { ruleFieldsMessage } from '../shared/repeat.ts';

/** The message of a ceiling or field error, or null for any other error. */
export function errorMessage(error: unknown): string | null {
	if (!(error instanceof ApiError)) return null;
	// The 1.6.0 codes (#68) are not in ErrorCode of api/types.ts yet.
	switch (error.code as string) {
		case 'calendar_too_many':
			return m.calendar_limit_count();
		case 'calendar_too_many_exceptions':
			return m.calendar_limit_exceptions();
		case 'calendar_too_much_text':
			return m.calendar_limit_text();
		case 'calendar_disk_full':
			return m.calendar_disk_full();
		case 'calendar_too_many_links':
			return m.calendar_link_too_many();
		case 'calendar_foreign_rule':
			return m.calendar_error_foreign_rule();
		case 'calendar_truncated':
			return m.calendar_error_truncated();
		case 'validation': {
			const fields = error.fields ?? {};
			if (fields.title === 'required') return m.calendar_error_title_required();
			if (fields.end === 'before_start') return m.calendar_error_end_before_start();
			if (fields.end === 'too_long') return m.calendar_error_too_long();
			if (fields.until === 'before_start') return m.calendar_error_until_before_start();
			if (fields.description === 'too_long') return m.calendar_error_description_too_long();
			return ruleFieldsMessage(fields) ?? m.calendar_error_invalid();
		}
		default:
			return null;
	}
}
