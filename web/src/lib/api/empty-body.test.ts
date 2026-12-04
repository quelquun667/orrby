import { describe, expect, it, vi } from 'vitest';
import { createHttpApi } from './client.ts';

/*
 * A 2xx answer without a body is a success, whatever its status. The restore
 * at setup (1.4) answers `POST /setup/restore` with 202 and an empty body, as
 * its contract says; the client used to read `json()` of it, which throws,
 * and the wizard then said "the restore failed" while the server restored.
 * These tests drive the real client against a fetch that answers like the
 * server, not a stand-in of the whole API.
 */

function answering(response: () => Response) {
	const calls: Array<{ method?: string; path: string; headers: Record<string, string> }> = [];
	const fetchFn = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
		calls.push({
			method: init?.method,
			path: String(input),
			headers: (init?.headers ?? {}) as Record<string, string>
		});
		return response();
	});
	return { api: createHttpApi(fetchFn as unknown as typeof fetch, '/api/v1'), calls };
}

const REQUEST = { source: { folder: 'orrby-backup-20261204T232331Z.orrby' }, passphrase: 'p' };

describe('a 2xx answer without a body', () => {
	it('starts the restore on a 202 with an empty body (POST /setup/restore)', async () => {
		const { api, calls } = answering(() => new Response('', { status: 202 }));
		await expect(
			api.serverBackup.restoreStart('ABCD-EFGH-JKLM', REQUEST)
		).resolves.toBeUndefined();
		expect(calls).toEqual([
			expect.objectContaining({
				method: 'POST',
				path: '/api/v1/setup/restore',
				headers: expect.objectContaining({ 'X-Setup-Code': 'ABCD-EFGH-JKLM' })
			})
		]);
	});

	it('reads a 202 with no body at all, and a 200 of length zero, as no answer', async () => {
		const empty = answering(() => new Response(null, { status: 202 }));
		await expect(empty.api.serverBackup.restoreStart('C', REQUEST)).resolves.toBeUndefined();
		const zero = answering(
			() => new Response('', { status: 200, headers: { 'Content-Length': '0' } })
		);
		await expect(zero.api.serverBackup.restoreState('C')).resolves.toBeUndefined();
	});

	it('still reads the JSON of a 2xx that has one', async () => {
		const state = {
			folder: { path: '/data/server-backups', archives: [] },
			upload: null,
			job: null
		};
		const { api } = answering(
			() =>
				new Response(JSON.stringify(state), {
					status: 200,
					headers: { 'Content-Type': 'application/json' }
				})
		);
		await expect(api.serverBackup.restoreState('C')).resolves.toEqual(state);
	});
});
