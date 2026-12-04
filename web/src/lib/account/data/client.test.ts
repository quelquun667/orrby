import { afterEach, describe, expect, it, vi } from 'vitest';
import { createHttpApi, onConfirmRequired } from '#lib/api/client.ts';
import type { ConfirmHow } from '#lib/api/types.ts';

/*
 * The calls of "My data" in the real client, with a stand-in for `fetch`:
 * where the browser's time zone goes (Calendar and Reminders, never Notes),
 * the raw file as the body with its type, and the refusal that asks for a
 * confirmation, answered by the same call once more with the same file.
 */

const PASSWORD_HOW: ConfirmHow = { method: 'password', needsCode: false };
const ZONE = 'Europe/Paris';

const json = (body: unknown, status = 200) =>
	new Response(JSON.stringify(body), {
		status,
		headers: { 'Content-Type': 'application/json' }
	});
const refusal = () =>
	json({ error: { code: 'confirm_required', message: 'Confirm', confirm: PASSWORD_HOW } }, 403);

/** A fetch that gives its answers in turn and keeps what it was asked. */
function scripted(...answers: Response[]) {
	const calls: { method?: string; path: string; body: unknown; type?: string }[] = [];
	const fetchFn = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
		calls.push({
			method: init?.method,
			path: String(input),
			body: init?.body,
			type: (init?.headers as Record<string, string> | undefined)?.['Content-Type']
		});
		const answer = answers.shift();
		if (!answer) throw new Error('no answer left');
		return answer;
	});
	return { fetchFn: fetchFn as unknown as typeof fetch, calls };
}

afterEach(() => onConfirmRequired(null));

describe('the import of the file of a component', () => {
	it.each([
		['calendar', 'text/calendar', `?tz=${encodeURIComponent(ZONE)}`],
		['reminders', 'text/calendar', `?tz=${encodeURIComponent(ZONE)}`],
		['notes', 'application/zip', '']
	] as const)(
		'sends %s as the raw file, with the zone only where it counts',
		async (addon, type, query) => {
			const { fetchFn, calls } = scripted(json({ added: 2 }));
			const file = new File(['x'], 'data');
			const result = await createHttpApi(fetchFn).myData.importFile(
				addon,
				'merge',
				file,
				ZONE
			);
			expect(calls).toHaveLength(1);
			expect(calls[0].method).toBe('POST');
			expect(calls[0].path).toBe(`/api/v1/addons/${addon}/import/merge${query}`);
			expect(calls[0].body).toBe(file);
			expect(calls[0].type).toBe(type);
			expect(result.added).toBe(2);
		}
	);

	it('sends no zone when the browser gave none', async () => {
		const { fetchFn, calls } = scripted(json({}));
		await createHttpApi(fetchFn).myData.importFile('calendar', 'replace', new File([], 'a'));
		expect(calls[0].path).toBe('/api/v1/addons/calendar/import/replace');
	});

	it('asks for the confirmation of a replace, then sends the same file again', async () => {
		const ask = vi.fn(async () => true);
		onConfirmRequired(ask);
		const { fetchFn, calls } = scripted(refusal(), json({ added: 1 }));
		const file = new File(['BEGIN:VCALENDAR'], 'a.ics');
		const result = await createHttpApi(fetchFn).myData.importFile(
			'calendar',
			'replace',
			file,
			ZONE
		);
		expect(ask).toHaveBeenCalledExactlyOnceWith(PASSWORD_HOW);
		expect(calls).toHaveLength(2);
		expect(calls[1]).toEqual(calls[0]);
		expect(calls[1].body).toBe(file);
		expect(result.added).toBe(1);
	});

	it('does not send again when the confirmation is closed', async () => {
		onConfirmRequired(async () => false);
		const { fetchFn, calls } = scripted(refusal());
		await expect(
			createHttpApi(fetchFn).myData.importFile('notes', 'replace', new File([], 'a.zip'))
		).rejects.toMatchObject({ code: 'cancelled' });
		expect(calls).toHaveLength(1);
	});
});
