import { describe, expect, it } from 'vitest';
import { ApiError, createHttpApi } from './client.ts';
import { createMockApi } from './mock.ts';
import type { Api } from './types.ts';

/*
 * The settings routes of a configurable component: the client's paths, and
 * the mock's answers with the refusals written in types.ts.
 */

describe('client paths of the settings', () => {
	it('calls GET and PUT /admin/addons/{id}/settings', async () => {
		const calls: string[] = [];
		const api = createHttpApi(((url: string, init: RequestInit) => {
			calls.push(`${init.method} ${url}${init.body ? ` ${String(init.body)}` : ''}`);
			return Promise.resolve(new Response('{}', { status: 200 }));
		}) as typeof fetch);
		await api.addonSettings('history');
		await api.saveAddonSettings('his tory', { retentionDays: 7, unquotedMaxBytes: null });
		expect(calls).toEqual([
			'GET /api/v1/admin/addons/history/settings',
			'PUT /api/v1/admin/addons/his%20tory/settings {"retentionDays":7,"unquotedMaxBytes":null}'
		]);
	});
});

function mock(): Api {
	let saved: string | null = null;
	return createMockApi({
		latencyMs: 0,
		preset: 'ready',
		storage: { getItem: () => saved, setItem: (_key, value) => (saved = value) }
	});
}

async function failure(promise: Promise<unknown>): Promise<ApiError> {
	try {
		await promise;
	} catch (error) {
		if (error instanceof ApiError) return error;
		throw error;
	}
	throw new Error('the call did not fail');
}

describe('the mock settings of the version history', () => {
	it('answers {} while never set, then what was saved', async () => {
		const api = mock();
		expect(await api.addonSettings('history')).toEqual({ id: 'history', settings: {} });
		const body = { retentionDays: 90, unquotedMaxBytes: 5_000_000_000 };
		expect(await api.saveAddonSettings('history', body)).toEqual({
			id: 'history',
			settings: body
		});
		expect((await api.addonSettings('history')).settings).toEqual(body);
	});

	it('refuses a component without settings and an unknown one', async () => {
		const api = mock();
		expect((await failure(api.addonSettings('notes'))).code).toBe('addon_not_configurable');
		expect((await failure(api.saveAddonSettings('notes', {}))).status).toBe(409);
		expect((await failure(api.addonSettings('nothing'))).code).toBe('addon_not_found');
	});

	it('refuses a component that is not added', async () => {
		const api = mock();
		const { addons } = await api.adminAddons();
		const history = addons.find((a) => a.id === 'history')!;
		await api.applyAddons({
			changes: [
				{
					id: 'history',
					action: 'remove',
					data: 'erase',
					confirmName: 'history',
					from: 'added',
					...(history.addedAt === null ? {} : { addedAt: history.addedAt })
				}
			]
		});
		expect((await failure(api.addonSettings('history'))).code).toBe('addon_not_added');
	});

	it('names each refused field with its message key, saving nothing', async () => {
		const api = mock();
		const error = await failure(
			api.saveAddonSettings('history', {
				retentionDays: 0,
				unquotedMaxBytes: 5,
				other: true
			})
		);
		expect(error.status).toBe(422);
		expect(error.code).toBe('validation');
		expect(error.fields).toEqual({
			retentionDays: 'addon_history_settings_retention_range',
			unquotedMaxBytes: 'addon_history_settings_cap_range',
			other: 'addon_history_settings_unknown'
		});
		expect((await api.addonSettings('history')).settings).toEqual({});
	});

	it('refuses a body that is not an object', async () => {
		const api = mock();
		const error = await failure(api.saveAddonSettings('history', [] as never));
		expect(error.code).toBe('bad_request');
	});
});
