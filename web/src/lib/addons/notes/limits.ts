/*
 * The messages for the ceilings the server puts on one account's notes
 * (internal/addons/notes): how many notes, how much text, and the free room
 * of the disk. They are shown where a note is made or saved, in place of the
 * generic failure, because trying again changes nothing until the person
 * deletes something (the first two) or an administrator frees the disk.
 */
import { ApiError } from '#lib/api/client.ts';
import * as m from '#lib/paraglide/messages.js';

/** The message of a ceiling error, or null for any other error. */
export function limitMessage(error: unknown): string | null {
	if (!(error instanceof ApiError)) return null;
	switch (error.code) {
		case 'notes_too_many_notes':
			return m.notes_limit_count();
		case 'notes_too_much_text':
			return m.notes_limit_text();
		case 'notes_disk_full':
			return m.notes_disk_full();
		default:
			return null;
	}
}
