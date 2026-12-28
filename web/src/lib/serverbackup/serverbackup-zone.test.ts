import { describe, expect, it, vi } from 'vitest';
import { createHttpServerBackup } from './client.ts';

/*
 * `?zone=` of GET /admin/backup (1.15, #168): the real client, with `request`
 * spied on, writes the address the server reads (the fake client does not).
 */
function client() {
	const request = vi.fn().mockResolvedValue({});
	const api = createHttpServerBackup({
		base: '/api/v1',
		request,
		confirmNow: () => Promise.resolve()
	});
	return { api, request };
}

describe('the state of the server backup, in a zone', () => {
	it('asks for the zone chosen, encoded', async () => {
		const { api, request } = client();
		await api.state({ zone: 'America/New_York' });
		expect(request).toHaveBeenCalledWith('GET', '/admin/backup?zone=America%2FNew_York');
	});

	it('sends no zone when none is given', async () => {
		const { api, request } = client();
		await api.state();
		await api.state({});
		expect(request).toHaveBeenNthCalledWith(1, 'GET', '/admin/backup');
		expect(request).toHaveBeenNthCalledWith(2, 'GET', '/admin/backup');
		for (const call of request.mock.calls) expect(String(call[1])).not.toContain('zone');
	});
});
