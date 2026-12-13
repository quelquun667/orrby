import { describe, expect, it } from 'vitest';
import { parseError } from '#lib/api/client.ts';
import * as m from '#lib/paraglide/messages.js';
import { errorMessage } from './errors.ts';

/*
 * In someone else's calendar the owner pays the ceiling: the server names that
 * owner in the error's `details` (1.9.0), and the client reads it through
 * parseError, as the real client does, then the message says whose it is.
 */
async function conflict(details?: unknown): Promise<unknown> {
	return parseError(
		new Response(
			JSON.stringify({
				error: {
					code: 'calendar_too_many',
					message: 'x',
					...(details === undefined ? {} : { details })
				}
			}),
			{ status: 409 }
		)
	);
}

describe('the owner of a full calendar, read from the error details', () => {
	it('names the owner of the calendar that is full', async () => {
		const error = await conflict({ owner: 'Alex' });
		const text = errorMessage(error);
		expect(text).toBe(m.calendars_full_owner({ owner: 'Alex' }));
		expect(text).toContain('Alex');
		expect(text).not.toBe(m.calendar_limit_count());
	});

	it('says the plain limit when the error names nobody', async () => {
		expect(errorMessage(await conflict())).toBe(m.calendar_limit_count());
		expect(errorMessage(await conflict({}))).toBe(m.calendar_limit_count());
		expect(errorMessage(await conflict({ owner: '' }))).toBe(m.calendar_limit_count());
		expect(errorMessage(await conflict({ owner: 7 }))).toBe(m.calendar_limit_count());
	});

	it('keeps no owner in the details of the error when it is empty or not a name', async () => {
		expect(((await conflict({ owner: '' })) as { details?: unknown }).details).toBeUndefined();
		expect(((await conflict({ owner: 7 })) as { details?: unknown }).details).toBeUndefined();
		expect(((await conflict({ owner: 'Alex' })) as { details?: unknown }).details).toEqual({
			owner: 'Alex'
		});
	});
});
