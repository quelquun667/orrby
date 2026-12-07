import { afterEach, describe, expect, it, vi } from 'vitest';
import { createHttpApi, onAddonNotFound } from '#lib/api/client.ts';
import { createCalendarApi } from './calendar/client.ts';
import { createConvertApi } from './convert/client.ts';
import { createDevicesApi } from './devices/client.ts';
import { createNotesApi } from './notes/client.ts';
import { createRemindersApi } from './reminders/client.ts';
import { videoMedia } from './videopreviews/client.ts';

/*
 * The 404 `addon_not_found` of a component's route reaches the hook of the
 * client (#78), whichever client of a component made the call: the notes,
 * calendar, reminders (the badge reads through them), devices, video previews,
 * convert and history clients. An administration route (`/admin/addons/...`)
 * answers the same for an unknown id and does not.
 */
const hook = vi.fn();

afterEach(() => {
	hook.mockClear();
	onAddonNotFound(() => {});
});

function reply(status: number, code: string, url = ''): typeof fetch {
	return (async () => {
		const response = new Response(
			JSON.stringify({ error: { code, message: 'No such component.' } }),
			{ status, headers: { 'Content-Type': 'application/json' } }
		);
		if (url !== '') Object.defineProperty(response, 'url', { value: url });
		return response;
	}) as typeof fetch;
}

const calls: [string, (fetchFn: typeof fetch) => Promise<unknown>][] = [
	['notes', (f) => createNotesApi(f).tags()],
	['calendar', (f) => createCalendarApi(f).linkedEvents('n1')],
	['reminders (the badge)', (f) => createRemindersApi(f).summary()],
	['devices', (f) => createDevicesApi(f).listDevices()],
	['video previews', (f) => videoMedia('n1', f)],
	['convert', (f) => createConvertApi(f).offers('n1')],
	['history', (f) => createHttpApi(f).historyUsage()]
];

describe('the clients of the components tell the 404 of a component that left', () => {
	for (const [name, call] of calls) {
		it(`${name}: 404 addon_not_found calls the hook once`, async () => {
			onAddonNotFound(hook);
			await call(reply(404, 'addon_not_found')).catch(() => undefined);
			expect(hook).toHaveBeenCalledTimes(1);
		});

		it(`${name}: another 404, or another error, does not`, async () => {
			onAddonNotFound(hook);
			await call(reply(404, 'not_found')).catch(() => undefined);
			await call(reply(503, 'addon_in_error')).catch(() => undefined);
			await call(reply(500, 'addon_not_found')).catch(() => undefined);
			expect(hook).not.toHaveBeenCalled();
		});
	}

	it('an administration route says it for an unknown id and does not call the hook', async () => {
		onAddonNotFound(hook);
		await createHttpApi(reply(404, 'addon_not_found'))
			.addonImpact('nope')
			.catch(() => undefined);
		await createHttpApi(reply(404, 'addon_not_found'))
			.addonSettings('nope')
			.catch(() => undefined);
		expect(hook).not.toHaveBeenCalled();
	});

	it('a client whose answer comes from an administration address does not call it either', async () => {
		onAddonNotFound(hook);
		const fetchFn = reply(
			404,
			'addon_not_found',
			'https://orrby.test/api/v1/admin/addons/nope/impact'
		);
		await createNotesApi(fetchFn)
			.tags()
			.catch(() => undefined);
		expect(hook).not.toHaveBeenCalled();
	});
});
