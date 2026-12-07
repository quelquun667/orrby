/*
 * The messages of the errors a person can act on: the ceilings of the
 * account, the free room of the disk, and the fields of a form.
 */
import { ApiError } from '#lib/api/client.ts';
import * as m from '#lib/paraglide/messages.js';
import { ruleFieldsMessage } from '../shared/repeat.ts';

/** The message of a ceiling or field error, or null for any other error. */
export function errorMessage(error: unknown): string | null {
	if (!(error instanceof ApiError)) return null;
	// The 1.6.0 codes (#68) are not in ErrorCode of api/types.ts yet.
	switch (error.code as string) {
		case 'reminders_too_many':
			return m.reminders_limit_count();
		case 'reminders_too_much_text':
			return m.reminders_limit_text();
		case 'reminders_disk_full':
			return m.reminders_disk_full();
		case 'reminders_too_many_links':
			return m.reminders_link_too_many();
		case 'reminders_foreign_rule':
			return m.reminders_error_foreign_rule();
		case 'reminders_truncated':
			return m.reminders_error_truncated();
		case 'validation': {
			const fields = error.fields ?? {};
			if (fields.title === 'required') return m.reminders_error_title_required();
			if (fields.note === 'too_long') return m.reminders_error_note_too_long();
			if (fields.repeat === 'needs_date') return m.reminders_error_needs_date();
			return ruleFieldsMessage(fields) ?? m.reminders_error_invalid();
		}
		default:
			return null;
	}
}
