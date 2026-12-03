import {
	activity_error_bad_request,
	activity_error_mixed,
	activity_too_many,
	convert_failed_for,
	err_network
} from '#lib/paraglide/messages.js';
import { taskErrorText } from '#lib/tasks/error-text.ts';
import { ConvertError } from './client.ts';

/*
 * What the dialog says when `POST /convert` is refused: the texts of the
 * tasks' codes (the refusals use the same words), plus the codes only a
 * route answers. A refusal about one file of several names it.
 */

/** The sentence for a failed request. */
export function refusalText(error: unknown, names: ReadonlyMap<string, string>): string {
	if (!(error instanceof ConvertError)) return taskErrorText('internal');
	let reason: string;
	switch (error.code) {
		case 'network':
			return err_network();
		case 'too_many_tasks':
			return activity_too_many();
		case 'mixed':
			return activity_error_mixed();
		case 'bad_request':
			return activity_error_bad_request();
		default:
			reason = taskErrorText(error.code === 'unknown' ? 'internal' : error.code);
	}
	const name = error.node ? names.get(error.node) : undefined;
	return name && names.size > 1 ? convert_failed_for({ name, reason }) : reason;
}
