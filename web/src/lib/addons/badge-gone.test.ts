import { afterEach, describe, expect, it, vi } from 'vitest';
import { onAddonNotFound } from '#lib/api/client.ts';
import { FRONTENDS } from './frontends.ts';

/*
 * The Reminders badge reads `/addons/reminders/summary` by itself (not through
 * the Reminders client), every 60 s: its 404 `addon_not_found` must reach the
 * hook too, or a page left open on a component closed to this account stays
 * on screen (#78, contract: "the badge ... is enough to trigger it").
 */
const hook = vi.fn();
const badge = FRONTENDS.find((f) => f.id === 'reminders')!.badge!;
const URL = 'http://orrby.test/api/v1/addons/reminders/summary';

function answer(status: number, code: string): void {
	vi.stubGlobal(
		'fetch',
		vi.fn(async () => {
			const response = new Response(JSON.stringify({ error: { code, message: 'x' } }), {
				status,
				headers: { 'Content-Type': 'application/json' }
			});
			Object.defineProperty(response, 'url', { value: URL });
			return response;
		})
	);
}

afterEach(() => {
	vi.unstubAllGlobals();
	hook.mockClear();
	onAddonNotFound(() => {});
});

describe('the badge of Reminders and a component that left', () => {
	it('calls the hook once on 404 addon_not_found, and still fails', async () => {
		onAddonNotFound(hook);
		answer(404, 'addon_not_found');
		await expect(badge.load()).rejects.toThrow('404');
		expect(hook).toHaveBeenCalledTimes(1);
	});

	it('does not call it for another 404, another status or an answer that is not JSON', async () => {
		onAddonNotFound(hook);
		answer(404, 'not_found');
		await expect(badge.load()).rejects.toThrow('404');
		answer(503, 'addon_in_error');
		await expect(badge.load()).rejects.toThrow('503');
		answer(500, 'addon_not_found');
		await expect(badge.load()).rejects.toThrow('500');
		vi.stubGlobal(
			'fetch',
			vi.fn(async () => new Response('<html>', { status: 404 }))
		);
		await expect(badge.load()).rejects.toThrow('404');
		expect(hook).not.toHaveBeenCalled();
	});

	it('still returns the count when the answer is fine', async () => {
		onAddonNotFound(hook);
		vi.stubGlobal(
			'fetch',
			vi.fn(async () => new Response(JSON.stringify({ overdue: 4 }), { status: 200 }))
		);
		expect(await badge.load()).toBe(4);
		expect(hook).not.toHaveBeenCalled();
	});
});
