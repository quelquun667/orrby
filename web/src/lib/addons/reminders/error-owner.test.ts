import { describe, expect, it } from 'vitest';
import { parseError } from '#lib/api/client.ts';
import * as m from '#lib/paraglide/messages.js';
import { errorMessage } from './errors.ts';

/*
 * In someone else's list the owner pays the ceiling: the server names that
 * owner in the error's `details` (1.9.0), and the client reads it through
 * parseError, as the real client does, then the message says whose it is.
 */
async function conflict(details?: unknown): Promise<unknown> {
	return parseError(
		new Response(
			JSON.stringify({
				error: {
					code: 'reminders_too_many',
					message: 'x',
					...(details === undefined ? {} : { details })
				}
			}),
			{ status: 409 }
		)
	);
}

describe('the owner of a full list, read from the error details', () => {
	it('names the owner of the list that is full', async () => {
		const error = await conflict({ owner: 'Alex' });
		const text = errorMessage(error);
		expect(text).toBe(m.calendars_full_owner({ owner: 'Alex' }));
		expect(text).toContain('Alex');
		expect(text).not.toBe(m.reminders_limit_count());
	});

	it('says the plain limit when the error names nobody', async () => {
		expect(errorMessage(await conflict())).toBe(m.reminders_limit_count());
		expect(errorMessage(await conflict({}))).toBe(m.reminders_limit_count());
		expect(errorMessage(await conflict({ owner: '' }))).toBe(m.reminders_limit_count());
		expect(errorMessage(await conflict({ owner: 7 }))).toBe(m.reminders_limit_count());
	});
});
